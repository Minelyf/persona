package httpauth

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// ErrDeviceSessionPongTimeout classifies a socket whose pong deadline expired.
var ErrDeviceSessionPongTimeout = fmt.Errorf("pong timeout: %w", context.DeadlineExceeded)

// DeviceSessionStore is the device-session persistence surface used after connection insertion.
// The hub's full Store is deliberately not passed to the finish queue.
type DeviceSessionStore interface {
	UpdateDeviceSessionHeartbeat(ctx context.Context, id int64, interval int) error
	FinishDeviceSession(ctx context.Context, id int64, at time.Time, reason string, interval int) error
}

// DeviceSessionWriter is the Hub-supplied environment for one flush round. It carries no Hub,
// client, full Store or queue lock. Launch starts a tracked goroutine.
type DeviceSessionWriter struct {
	store        DeviceSessionStore
	beginOrDefer func(func()) bool
	end          func()
	launch       func(func())
	logf         func(string, ...any)
}

// NewDeviceSessionWriter assembles the narrow persistence, write-gate, worker and logging
// capabilities used by session heartbeat and finish writes.
func NewDeviceSessionWriter(store DeviceSessionStore, beginOrDefer func(func()) bool, end func(), launch func(func()), logf func(string, ...any)) DeviceSessionWriter {
	return DeviceSessionWriter{store: store, beginOrDefer: beginOrDefer, end: end, launch: launch, logf: logf}
}

func (w DeviceSessionWriter) logError(format string, args ...any) {
	if w.logf != nil {
		w.logf(format, args...)
	}
}

// DeviceSession is one live socket's end reason and heartbeat state. It has no Hub, client or
// store pointer; the owning Hub supplies the narrow store and write gate per operation.
type DeviceSession struct {
	ctx context.Context
	id  int64

	mu       sync.Mutex
	writeErr error
}

// NewDeviceSession binds one inserted session row to its request context and finish function.
func NewDeviceSession(ctx context.Context, id int64) *DeviceSession {
	return &DeviceSession{ctx: ctx, id: id}
}

// ID is the inserted device_sessions row.
func (s *DeviceSession) ID() int64 {
	if s == nil {
		return 0
	}
	return s.id
}

// SetContext replaces the heartbeat context after the socket's final application context is known.
func (s *DeviceSession) SetContext(ctx context.Context) {
	if s != nil {
		s.ctx = ctx
	}
}

// WriterStopped remembers the write-side error, which takes precedence over the read error unless
// it is cancellation.
func (s *DeviceSession) WriterStopped(err error) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.writeErr = err
	s.mu.Unlock()
}

// Heartbeat records the socket's current heartbeat interval. A skipped beat while a snapshot
// pauses writes is written by the next one.
func (s *DeviceSession) Heartbeat(w DeviceSessionWriter, interval int) {
	if s == nil || w.store == nil || !w.beginOrDefer(nil) {
		return
	}
	defer w.end()
	ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
	defer cancel()
	if err := w.store.UpdateDeviceSessionHeartbeat(ctx, s.id, interval); err != nil {
		w.logError("update device session heartbeat: %v", err)
	}
}

// CloseReason classifies the socket close. hubStopped is the communication core's stopping flag,
// evaluated by the caller without passing the client into this package.
func (s *DeviceSession) CloseReason(readErr error, hubStopped bool) string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	err := s.writeErr
	s.mu.Unlock()
	if err == nil || errors.Is(err, context.Canceled) {
		err = readErr
	}
	reason := "error"
	var closeErr websocket.CloseError
	switch {
	case s.ctx.Err() != nil || hubStopped:
		reason = "hub_stopped"
	case errors.Is(err, ErrDeviceSessionPongTimeout):
		reason = "pong_timeout"
	case errors.As(err, &closeErr):
		if closeErr.Reason == "replaced" {
			reason = "replaced"
		} else if closeErr.Code == websocket.StatusNormalClosure || closeErr.Code == websocket.StatusGoingAway {
			reason = "closed"
		}
	}
	return reason
}

type deviceSessionFinish struct {
	id       int64
	at       time.Time
	reason   string
	interval int
}

// DeviceSessionFinishQueue serializes session-end writes without making disconnect paths wait on
// database latency. mu protects only the queue and scheduling state; flushMu serializes whole
// flush rounds. Neither lock is held while acquiring a write permit or touching the database.
type DeviceSessionFinishQueue struct {
	mu           sync.Mutex
	flushMu      sync.Mutex
	queue        []deviceSessionFinish
	running      bool
	resumeNeeded bool
}

// Finish appends one end before scheduling, preserving FIFO order without blocking disconnects.
func (q *DeviceSessionFinishQueue) Finish(w DeviceSessionWriter, id int64, at time.Time, reason string, interval int) {
	if w.store == nil {
		return
	}
	q.mu.Lock()
	q.queue = append(q.queue, deviceSessionFinish{id: id, at: at, reason: reason, interval: interval})
	q.mu.Unlock()
	q.Schedule(w)
}

// Schedule starts a worker after resume when a paused round left entries pending.
func (q *DeviceSessionFinishQueue) Schedule(w DeviceSessionWriter) {
	if w.store == nil {
		return
	}
	q.mu.Lock()
	if len(q.queue) == 0 || q.running {
		q.mu.Unlock()
		return
	}
	q.running = true
	q.resumeNeeded = false
	// Launch registers the tracked worker before returning; holding q.mu keeps Add ordered
	// before shutdown's Wait. The goroutine blocks on this lock until the section ends.
	w.launch(func() { q.flush(w) })
	q.mu.Unlock()
}

// flush writes ended sessions in the order they ended. flushMu guarantees FIFO even if a new
// worker starts while a paused worker is exiting.
func (q *DeviceSessionFinishQueue) flush(w DeviceSessionWriter) {
	q.flushMu.Lock()
	defer q.flushMu.Unlock()
	for {
		q.mu.Lock()
		if len(q.queue) == 0 {
			q.running = false
			q.resumeNeeded = false
			q.mu.Unlock()
			return
		}
		q.mu.Unlock()

		// Acquire a quiesce turn, or record the resume need and clear running atomically under
		// quiesce.mu. The queue lock is free on entry; onPaused takes it only while the pause
		// controller's mutex is held, giving quiesce.mu -> queue.mu.
		if !w.beginOrDefer(func() {
			q.mu.Lock()
			q.running = false
			q.resumeNeeded = true
			q.mu.Unlock()
		}) {
			return
		}
		q.mu.Lock()
		if len(q.queue) == 0 {
			q.running = false
			q.resumeNeeded = false
			q.mu.Unlock()
			w.end()
			return
		}
		next := q.queue[0]
		q.queue = q.queue[1:]
		q.mu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := w.store.FinishDeviceSession(ctx, next.id, next.at, next.reason, next.interval); err != nil {
			w.logError("finish device session: %v", err)
		}
		cancel()
		w.end()
	}
}

// Pending reports queue state for tests and diagnostics.
func (q *DeviceSessionFinishQueue) Pending() (queued int, running, resumeNeeded bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.queue), q.running, q.resumeNeeded
}
