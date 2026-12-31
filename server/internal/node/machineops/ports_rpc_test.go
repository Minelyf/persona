package machineops

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/node/screenport"
	"github.com/nwverse/persona/server/internal/rpc"
	"github.com/nwverse/persona/server/internal/streams"
	"pgregory.net/rapid"
)

type blockingLinks struct {
	gate       *ScreenLinks
	endEntered chan struct{}
	endRelease chan struct{}
	opened     atomic.Int32
	unlocked   atomic.Int32
}

func (b *blockingLinks) checkLocked() {
	if b.gate != nil && b.gate.mu.TryLock() {
		b.unlocked.Add(1)
		b.gate.mu.Unlock()
	}
}

func (b *blockingLinks) Get(string) screenport.Session { return nil }

func (b *blockingLinks) Open(_ string, rfb io.ReadWriteCloser) io.ReadWriteCloser {
	b.checkLocked()
	b.opened.Add(1)
	return rfb
}

func (b *blockingLinks) EndAll() {
	b.checkLocked()
	if b.endEntered != nil {
		close(b.endEntered)
	}
	if b.endRelease != nil {
		<-b.endRelease
	}
}

func (b *blockingLinks) Len() int { return int(b.opened.Load()) }

func TestScreenLinksOpenSerializesWithEndAll(t *testing.T) {
	raw := &blockingLinks{
		endEntered: make(chan struct{}),
		endRelease: make(chan struct{}),
	}
	var gate ScreenLinks
	raw.gate = &gate
	gate.Set(raw)
	var on atomic.Bool
	on.Store(true)

	endDone := make(chan struct{})
	go func() {
		defer close(endDone)
		on.Store(false)
		gate.EndAll()
	}()
	<-raw.endEntered

	a, b := net.Pipe()
	t.Cleanup(func() { a.Close(); b.Close() })
	openDone := make(chan bool, 1)
	go func() {
		_, ok := gate.Open(func() bool {
			raw.checkLocked()
			return on.Load()
		}, "pair-1", a)
		openDone <- ok
	}()

	close(raw.endRelease)
	<-endDone
	if ok := <-openDone; ok || raw.opened.Load() != 0 || raw.unlocked.Load() != 0 {
		t.Fatalf("Open admitted after EndAll: ok=%v opened=%d unlocked=%d", ok, raw.opened.Load(), raw.unlocked.Load())
	}
}

func TestRapidScreenLinksSerializesAdmissionAndEndAll(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		count := rapid.IntRange(1, 16).Draw(rt, "count")
		mask := rapid.Uint64().Draw(rt, "enabled")
		var gate ScreenLinks
		raw := &blockingLinks{gate: &gate}
		gate.Set(raw)

		start := make(chan struct{})
		var wg sync.WaitGroup
		wantOpens := 0
		for i := range count {
			end := i%4 == 0
			enabled := mask&(1<<i) != 0
			if !end && enabled {
				wantOpens++
			}
			wg.Add(1)
			go func(end, enabled bool) {
				defer wg.Done()
				<-start
				if end {
					gate.EndAll()
					return
				}
				_, _ = gate.Open(func() bool {
					raw.checkLocked()
					return enabled
				}, "pair-1", nil)
			}(end, enabled)
		}
		close(start)
		wg.Wait()
		if got := raw.unlocked.Load(); got != 0 {
			rt.Fatalf("admission or EndAll ran outside the gate lock %d times", got)
		}
		if got := raw.opened.Load(); got != int32(wantOpens) {
			rt.Fatalf("opens = %d, want %d", got, wantOpens)
		}
	})
}

// The approval is a host decision for one configured machine. A stale cleanup
// must not revoke the next grant, even when it uses the same dial function.
func TestScreenProviderSelection(t *testing.T) {
	var g ScreenLinks
	on := func() bool { return true }
	dial := func(context.Context) (net.Conn, error) { t.Fatal("unexpected dial"); return nil, nil }
	if _, ok := g.BindProvider(on, "chosen", dial); ok {
		t.Fatal("bound without a transport")
	}
	g.Set(&blockingLinks{})
	if _, ok := g.BindProvider(on, "chosen", dial); ok {
		t.Fatal("bound before the authenticated handoff")
	}
	g.SetMachine("other")
	if _, ok := g.BindProvider(on, "chosen", dial); ok {
		t.Fatal("unselected node advertised a source")
	}
	g.SetMachine("chosen")
	if _, ok := g.BindProvider(func() bool { return false }, "chosen", dial); ok {
		t.Fatal("bound while disabled")
	}
	stop, ok := g.BindProvider(on, "chosen", dial)
	if !ok {
		t.Fatal("selected node refused")
	}
	if _, ok := g.BindProvider(on, "chosen", dial); ok {
		t.Fatal("second provider displaced the first")
	}
	g.EndAll()
	if g.provider != nil {
		t.Fatal("disable retained the binding")
	}
	release, ok := g.BindProvider(on, "chosen", dial)
	if !ok {
		t.Fatal("fresh selection refused")
	}
	stop()
	if g.provider == nil {
		t.Fatal("stale stop revoked the new provider")
	}
	release()
	if g.provider != nil {
		t.Fatal("stop retained the binding")
	}
	g.Set(nil)
	if _, ok := g.BindProvider(on, "chosen", dial); ok {
		t.Fatal("disconnected node advertised a source")
	}
}

func TestScreenProviderRevokedDuringDial(t *testing.T) {
	var g ScreenLinks
	raw := &blockingLinks{}
	g.Set(raw)
	g.SetMachine("chosen")
	on := func() bool { return true }
	mux := streams.New(func(string, any) error { return nil })
	t.Cleanup(mux.CloseAll)
	conn, peer := net.Pipe()
	defer peer.Close()
	entered := make(chan struct{})
	stop, ok := g.BindProvider(on, "chosen", func(ctx context.Context) (net.Conn, error) {
		close(entered)
		<-ctx.Done()
		return conn, nil // a late success cannot become a link or a plain stream
	})
	if !ok {
		t.Fatal("bind refused")
	}
	d := NewPortDialer(nil, mux, &g, on, nil, nil, nil)
	done := make(chan error, 1)
	go func() {
		_, err := d.Dial(t.Context(), []byte(`{"id":"late","port":5900,"pair":"pair","link":true}`))
		done <- err
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("provider did not start")
	}
	stop()
	select {
	case err := <-done:
		var re *rpc.Error
		if !errors.As(err, &re) || re.Code != "session_gone" || mux.Len() != 0 || raw.opened.Load() != 0 {
			t.Fatalf("revoked dial = %v, streams = %d, opens = %d", err, mux.Len(), raw.opened.Load())
		}
	case <-time.After(time.Second):
		t.Fatal("revocation did not cancel the dial")
	}
	_ = peer.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := peer.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("late connection not closed: %v", err)
	}
}
