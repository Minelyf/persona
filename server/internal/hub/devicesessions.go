package hub

import (
	"context"
	"net/http"
	"net/netip"
	"time"

	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/hub/httpauth"
)

const deviceSessionRetention = 14 * 24 * time.Hour

// startDeviceSessions runs before serving requests and finishes before the database closes.
func (h *Hub) startDeviceSessions(ctx context.Context) (func(), error) {
	if h.store == nil {
		return func() {}, nil
	}
	if err := h.store.StopDeviceSessions(ctx, time.Now()); err != nil {
		return nil, err
	}
	// A skipped pass during a snapshot is repeated at the next tick: nothing
	// here is time-critical, and the snapshot's database has to stay still.
	prune := func() {
		if !h.quiesce.begin() {
			return
		}
		defer h.quiesce.end()
		pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if err := h.store.PruneLockTests(pctx, time.Now().Add(-deviceSessionRetention)); err != nil {
			h.logf("prune lock tests: %v", err)
		}
		if err := h.store.PruneDeviceSessions(pctx, time.Now().Add(-deviceSessionRetention)); err != nil {
			h.logf("prune device sessions: %v", err)
		}
	}
	prune()
	loopCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-loopCtx.Done():
				return
			case <-ticker.C:
				prune()
			}
		}
	}()
	return func() {
		cancel()
		<-done
		parent := context.Background()
		if h.shutdown != nil {
			parent = h.shutdown.start()
		}
		sctx, stop := context.WithTimeout(parent, shutdownStepTimeout)
		defer stop()
		if err := h.store.StopDeviceSessions(sctx, time.Now()); err != nil {
			h.logf("stop device sessions: %v", err)
		}
	}, nil
}

func (h *Hub) deviceSessionWriter() httpauth.DeviceSessionWriter {
	return httpauth.NewDeviceSessionWriter(h.store, h.quiesce.beginOrDefer, h.quiesce.end, func(run func()) {
		h.nodeWorkers.Add(1)
		go func() {
			defer h.nodeWorkers.Done()
			run()
		}()
	}, h.logf)
}

func (h *Hub) deviceSessionConnected(r *http.Request) *httpauth.DeviceSession {
	p := principalOf(r.Context())
	if h.store == nil || p.ID == "" || p.PairHash != "" || p.Role == roleReadOnly {
		return nil
	}
	source := ""
	if ip := remoteIP(r); ip.IsValid() {
		bits := 64
		if ip.Is4() {
			bits = 24
		}
		source = netip.PrefixFrom(ip, bits).Masked().String()
	}
	// A connection that arrives during a snapshot is served without a session
	// row: the row and its heartbeat would be writes the snapshot must not see.
	// The next connection records one.
	if !h.quiesce.begin() {
		return nil
	}
	defer h.quiesce.end()
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	id, err := h.store.InsertDeviceSession(ctx, db.DeviceSession{DeviceID: p.ID,
		ConnectedAt: time.Now(), Source: source, HeartbeatInterval: defaultHeartbeat().Interval})
	if err != nil {
		h.logf("insert device session: %v", err)
		return nil
	}
	return httpauth.NewDeviceSession(r.Context(), id)
}

func (h *Hub) deviceSessionDisconnected(s *httpauth.DeviceSession, c *client, readErr error) {
	if s == nil {
		return
	}
	reason := s.CloseReason(readErr, c.stopping.Load())
	c.recordSocketTraffic("websocket_close", reason, 0, 0)
	c.mu.Lock()
	interval := c.meta.heartbeat.Interval
	c.mu.Unlock()
	if interval == 0 {
		interval = defaultHeartbeat().Interval
	}
	h.deviceFinishes.Finish(h.deviceSessionWriter(), s.ID(), time.Now(), reason, interval)
}
