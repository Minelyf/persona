package ai

import (
	"context"
	"io"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// wakeState says whether the gate holds a wake channel and how many requests it counts as waiting, read under its lock.
func wakeState(g *gate) (wake bool, waiting int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.wake != nil, g.waiting
}

// noWakeKept fails t if the gate holds a wake channel or counts a request as waiting.
func noWakeKept(t *testing.T, g *gate, when string) {
	t.Helper()
	if wake, waiting := wakeState(g); wake || waiting != 0 {
		t.Fatalf("%s: wake channel held %v, %d waiting; want neither", when, wake, waiting)
	}
}

// waitsWithWake fails t unless the gate holds a wake channel and counts n requests waiting for it.
func waitsWithWake(t *testing.T, g *gate, n int, when string) {
	t.Helper()
	if wake, waiting := wakeState(g); !wake || waiting != n {
		t.Fatalf("%s: wake channel held %v, %d waiting; want one channel and %d waiting", when, wake, waiting, n)
	}
}

// admitted is what a request's admit returned.
type admitted struct {
	turn turn
	err  error
}

// admitLater asks g for a turn on a goroutine of its own and hands back what admit returned.
func admitLater(ctx context.Context, g *gate) <-chan admitted {
	got := make(chan admitted, 1)
	go func() {
		t, err := g.admit(ctx)
		got <- admitted{t, err}
	}()
	return got
}

// A request waiting for a slot under the cap goes out at the change that frees one, and the gate keeps a wake
// channel only while it waits: a request that goes out at once makes none, and the change that wakes the last
// waiter leaves none behind. A missed wakeup leaves the request waiting with nothing left to wake it, which the
// bubble reports as a deadlock.
func TestAWaitingRequestGoesOutWhenASlotFrees(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := &gate{host: "wake", cap: 1}
		first, err := g.admit(t.Context())
		if err != nil {
			t.Fatalf("the first request: %v", err)
		}
		noWakeKept(t, g, "a request that went out at once")

		second := admitLater(t.Context(), g)
		synctest.Wait() // it waits for the slot
		waitsWithWake(t, g, 1, "a request waiting for the slot")

		if err := g.done(first, false, true, nil); err != nil {
			t.Fatalf("the first request's end: %v", err)
		}
		got := <-second
		if got.err != nil {
			t.Fatalf("the waiting request: %v", got.err)
		}
		noWakeKept(t, g, "the waiting request went out")
		if err := g.done(got.turn, false, true, nil); err != nil {
			t.Fatalf("the second request's end: %v", err)
		}
		noWakeKept(t, g, "nothing out, nobody waiting")
	})
}

// A request that stops waiting without a slot (out of time, or a background request past its while) leaves the
// channel to the ones still waiting, and the last to stop drops it: dropping it while another still waited would
// leave that one with a channel no change closes.
func TestARequestThatStopsWaitingLeavesTheChannelToTheOthers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := &gate{host: "give-up", cap: 1}
		first, err := g.admit(t.Context())
		if err != nil {
			t.Fatalf("the first request: %v", err)
		}
		short, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		outOfTime := admitLater(short, g)
		background := admitLater(Background(t.Context()), g)
		patient := admitLater(t.Context(), g)
		synctest.Wait()
		waitsWithWake(t, g, 3, "three requests waiting")

		if got := <-outOfTime; !IsPaused(got.err) {
			t.Fatalf("the request out of time: %v, want put off", got.err)
		}
		waitsWithWake(t, g, 2, "one stopped waiting")
		if got := <-background; !IsPaused(got.err) {
			t.Fatalf("the background request past its while: %v, want put off", got.err)
		}
		waitsWithWake(t, g, 1, "two stopped waiting")

		if err := g.done(first, false, true, nil); err != nil {
			t.Fatalf("the first request's end: %v", err)
		}
		got := <-patient
		if got.err != nil {
			t.Fatalf("the request still waiting: %v", got.err)
		}
		if err := g.done(got.turn, false, true, nil); err != nil {
			t.Fatalf("its end: %v", err)
		}
		noWakeKept(t, g, "nothing out, nobody waiting")

		// The last waiter to stop without a slot drops the channel itself: no change comes to close it.
		first, err = g.admit(t.Context())
		if err != nil {
			t.Fatalf("a request with the slot free: %v", err)
		}
		short, cancel = context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if got := <-admitLater(short, g); !IsPaused(got.err) {
			t.Fatalf("the lone request out of time: %v, want put off", got.err)
		}
		noWakeKept(t, g, "the lone waiter gave up")
		if err := g.done(first, false, true, nil); err != nil {
			t.Fatalf("the request's end: %v", err)
		}
	})
}

// Many requests at once under a cap of two, on real goroutines (run it with -race): every request that waits for
// as long as it takes goes out, never more than two are out at a time, and requests that give up waiting at once
// come and go among them. A lost wakeup leaves a request waiting until its minute is up, and it is put off.
func TestManyRequestsUnderACapAllGoOut(t *testing.T) {
	g := &gate{host: "crowd", cap: 2}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute) // only a lost wakeup reaches it
	defer cancel()
	gone, stop := context.WithCancel(context.Background())
	stop() // a request that gives up the moment it would wait

	var out, most, patientOut atomic.Int32
	var wg sync.WaitGroup
	const requests = 200
	for i := range requests {
		patient := i%3 != 0
		wg.Go(func() {
			rctx := ctx
			if !patient {
				rctx = gone
			}
			got, err := g.admit(rctx)
			if err != nil {
				if patient {
					t.Errorf("request %d was put off: %v", i, err)
				} else if !IsPaused(err) {
					t.Errorf("request %d giving up: %v, want put off", i, err)
				}
				return
			}
			n := out.Add(1)
			for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
			}
			if patient {
				patientOut.Add(1)
			}
			runtime.Gosched() // let others find the cap full
			out.Add(-1)
			// A dropped connection changes neither the cap nor the hold.
			_ = g.done(got, false, false, io.ErrUnexpectedEOF)
		})
	}
	wg.Wait()
	if want := int32(requests - (requests+2)/3); patientOut.Load() != want {
		t.Fatalf("%d of the %d requests that wait as long as it takes went out", patientOut.Load(), want)
	}
	if most.Load() > 2 {
		t.Fatalf("%d requests out at once under a cap of two", most.Load())
	}
	if _, _, inflight, _, limit := gateState(g); inflight != 0 || limit != 2 {
		t.Fatalf("at the end: %d in flight, cap %d; want none under a cap of two", inflight, limit)
	}
	noWakeKept(t, g, "every request done")
}

// Gates are process-wide and outlive the synctest bubble that used them, and a channel made in one bubble is fatal
// to close or wait on from another. Two bubbles one after the other use one shared CLI gate, each with a request
// waiting for the slot, as `go test -count=2` does with any test that reaches a shared gate (#18498, #18525).
func TestASharedGateServesOneBubbleAfterAnother(t *testing.T) {
	cfg := runConfig(t)
	for range 2 {
		synctest.Test(t, func(t *testing.T) {
			release := make(chan struct{})
			c := NewRun(cfg, func(ctx context.Context, r Request) (Reply, error) {
				<-release
				return Reply{}, nil
			})
			g := gateForRun(cfg)
			g.mu.Lock()
			g.cap = 1
			g.mu.Unlock()

			errs := make(chan error, 2)
			chat := func() {
				_, err := c.Chat(t.Context(), Request{})
				errs <- err
			}
			go chat()
			synctest.Wait() // the first is out, waiting for its reply
			go chat()
			synctest.Wait() // the second waits for the slot
			waitsWithWake(t, g, 1, "a request waiting for the slot")
			close(release)
			for range 2 {
				if err := <-errs; err != nil {
					t.Fatalf("a request: %v", err)
				}
			}
			noWakeKept(t, g, "both requests done")
		})
	}
}
