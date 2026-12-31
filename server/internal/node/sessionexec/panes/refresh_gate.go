package panes

import (
	"context"
	"errors"
	"sync"
)

// ErrInventorySuperseded reports that a strict inventory snapshot was overtaken
// by a newer concurrent refresh of the same host set before its answers were
// accepted.
var ErrInventorySuperseded = errors.New("incomplete or superseded host inventory")

// ErrMergeSuperseded reports that a strict inventory merge was overtaken by a
// newer committed merge before it finished committing.
var ErrMergeSuperseded = errors.New("host inventory merge superseded")

// IsSuperseded reports whether err represents a pure concurrency supersession
// (snapshot sequence or merge generation advanced by a concurrent refresh)
// rather than a host error, engine switch, or incomplete target set.
func IsSuperseded(err error) bool {
	return errors.Is(err, ErrSuperseded) || errors.Is(err, ErrInventorySuperseded) || errors.Is(err, ErrMergeSuperseded)
}

const strictRefreshMaxAttempts = 4

// RefreshGate coordinates strict host-inventory refreshes against concurrent
// non-strict display refreshes so periodic display polling cannot repeatedly
// advance snapshot sequences or merge generations and livelock strict workspace
// checks.
//
// Strict refreshes without an update proof hold the exclusive gate (serializing
// against each other and briefly pausing new non-strict refreshes from starting)
// and retry up to a small bounded number of times on pure supersession (for
// example when a non-strict refresh that began before the strict one commits
// mid-flight). Non-strict display refreshes run concurrently with each other
// while no strict refresh is active. Update-proof refreshes bypass retry and
// fail closed immediately on any supersession.
//
// The zero value is ready to use.
type RefreshGate struct {
	mu           sync.Mutex
	strictActive bool
	strictWait   int
	notify       chan struct{}
}

func (g *RefreshGate) wakeLocked() {
	if g.notify != nil {
		close(g.notify)
		g.notify = nil
	}
}

func (g *RefreshGate) notifyLocked() <-chan struct{} {
	if g.notify == nil {
		g.notify = make(chan struct{})
	}
	return g.notify
}

// WaitDisplay waits until no strict host-inventory refresh is active or queued
// before a non-strict display refresh starts. It does not block display
// refreshes from running concurrently with each other, and it respects ctx
// cancellation.
func (g *RefreshGate) WaitDisplay(ctx context.Context) error {
	if g == nil {
		return nil
	}
	for {
		g.mu.Lock()
		if !g.strictActive && g.strictWait == 0 {
			g.mu.Unlock()
			return nil
		}
		ch := g.notifyLocked()
		g.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// AcquireStrict acquires exclusive strict-refresh admission, blocking new
// non-strict display refreshes until release is called. Respects ctx
// cancellation.
func (g *RefreshGate) AcquireStrict(ctx context.Context) (func(), error) {
	if g == nil {
		return func() {}, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	g.mu.Lock()
	g.strictWait++
	for g.strictActive {
		ch := g.notifyLocked()
		g.mu.Unlock()
		select {
		case <-ch:
			g.mu.Lock()
		case <-ctx.Done():
			g.mu.Lock()
			g.strictWait--
			if !g.strictActive && g.strictWait == 0 {
				g.wakeLocked()
			}
			g.mu.Unlock()
			return nil, ctx.Err()
		}
	}
	g.strictWait--
	g.strictActive = true
	g.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			g.mu.Lock()
			g.strictActive = false
			g.wakeLocked()
			g.mu.Unlock()
		})
	}, nil
}

// RunStrict runs fn under the strict refresh gate with bounded retry when fn
// fails solely with a pure concurrency supersession (IsSuperseded) and ctx is
// still live. Any other failure (host error, partial target set, engine change,
// scoped node, cancellation) returns immediately without retrying.
func (g *RefreshGate) RunStrict(ctx context.Context, fn func() error) error {
	release, err := g.AcquireStrict(ctx)
	if err != nil {
		return err
	}
	defer release()
	for attempt := 0; attempt < strictRefreshMaxAttempts; attempt++ {
		err = fn()
		if err == nil || !IsSuperseded(err) || ctx.Err() != nil {
			return err
		}
	}
	return err
}

// ErrHostSetChanged reports that the strict refresh target set does not match
// the currently registered hosts.
var ErrHostSetChanged = errors.New("host inventory target set differs from configured hosts")

// CheckStrictInventory classifies a strict host-inventory sequence/epoch check
// against the current pane-book view and host registry.
func CheckStrictInventory(v View, epoch uint64, sameSet, sameInventory bool) error {
	if v.Epoch() != epoch {
		return ErrEngineChanged
	}
	if !sameSet {
		return ErrHostSetChanged
	}
	if !sameInventory {
		return ErrInventorySuperseded
	}
	return nil
}

// RunRefresh dispatches one host-inventory refresh through g:
//   - strict && !hasProof: serialized under RunStrict with bounded retry on pure supersession;
//   - !strict: waits for any active/queued strict refresh via WaitDisplay before running;
//   - strict && hasProof (resident update idle proof): runs once without retry so any concurrent
//     supersession immediately fails closed.
func (g *RefreshGate) RunRefresh(ctx context.Context, strict, hasProof bool, fn func() error) error {
	if strict && !hasProof {
		return g.RunStrict(ctx, fn)
	}
	if !strict {
		if err := g.WaitDisplay(ctx); err != nil {
			return err
		}
	}
	return fn()
}
