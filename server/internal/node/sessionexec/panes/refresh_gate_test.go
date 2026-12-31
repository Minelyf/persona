package panes

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
)

func TestRefreshGateBlocksNewDisplayRefreshesWhileStrictActive(t *testing.T) {
	var gate RefreshGate
	strictEntered := make(chan struct{})
	strictRelease := make(chan struct{})
	displayStarted := make(chan struct{})
	displayDone := make(chan error, 1)
	strictDone := make(chan error, 1)

	go func() {
		strictDone <- gate.RunRefresh(context.Background(), true, false, func() error {
			close(strictEntered)
			<-strictRelease
			return nil
		})
	}()
	<-strictEntered

	go func() {
		displayDone <- gate.RunRefresh(context.Background(), false, false, func() error {
			close(displayStarted)
			return nil
		})
	}()

	// Wait deterministically until the display waiter has registered its notify channel.
	for {
		gate.mu.Lock()
		waiting := gate.notify != nil
		gate.mu.Unlock()
		if waiting {
			break
		}
		runtime.Gosched()
	}
	select {
	case <-displayStarted:
		t.Fatal("display refresh started while strict refresh held gate")
	default:
	}

	close(strictRelease)
	if err := <-strictDone; err != nil {
		t.Fatalf("strict refresh: %v", err)
	}
	<-displayStarted
	if err := <-displayDone; err != nil {
		t.Fatalf("display refresh: %v", err)
	}
}

func TestRefreshGateRetriesPureSupersessionAndFailsClosedOtherwise(t *testing.T) {
	for _, tc := range []struct {
		name         string
		errs         []error
		wantErr      error
		wantAttempts int
	}{
		{
			name:         "recovers after inventory and merge supersession",
			errs:         []error{ErrInventorySuperseded, ErrMergeSuperseded, nil},
			wantAttempts: 3,
		},
		{
			name:         "bounds repeated pure supersession",
			errs:         []error{ErrSuperseded, ErrInventorySuperseded, ErrMergeSuperseded, ErrInventorySuperseded, nil},
			wantErr:      ErrInventorySuperseded,
			wantAttempts: strictRefreshMaxAttempts,
		},
		{
			name:         "engine change fails immediately without retry",
			errs:         []error{ErrEngineChanged, nil},
			wantErr:      ErrEngineChanged,
			wantAttempts: 1,
		},
		{
			name:         "host set change fails immediately without retry",
			errs:         []error{ErrHostSetChanged, nil},
			wantErr:      ErrHostSetChanged,
			wantAttempts: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gate RefreshGate
			attempts := 0
			err := gate.RunRefresh(context.Background(), true, false, func() error {
				e := tc.errs[attempts]
				attempts++
				return e
			})
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if attempts != tc.wantAttempts {
				t.Fatalf("attempts = %d, want %d", attempts, tc.wantAttempts)
			}
		})
	}
}

func TestRefreshGateProofPathNeverRetries(t *testing.T) {
	var gate RefreshGate
	attempts := 0
	err := gate.RunRefresh(context.Background(), true, true, func() error {
		attempts++
		return ErrInventorySuperseded
	})
	if !errors.Is(err, ErrInventorySuperseded) || attempts != 1 {
		t.Fatalf("proof path: err=%v attempts=%d, want ErrInventorySuperseded / 1", err, attempts)
	}
}

func TestRefreshGateRespectsContextCancellation(t *testing.T) {
	var gate RefreshGate
	release, err := gate.AcquireStrict(context.Background())
	if err != nil {
		t.Fatalf("AcquireStrict: %v", err)
	}
	defer release()

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := gate.WaitDisplay(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("WaitDisplay canceled: %v", err)
	}
	if _, err := gate.AcquireStrict(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("AcquireStrict canceled: %v", err)
	}
}

func TestRefreshGateAllowsConcurrentDisplayRefreshes(t *testing.T) {
	var gate RefreshGate
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	var wg sync.WaitGroup
	var active atomic.Int32
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := gate.RunRefresh(context.Background(), false, false, func() error {
				active.Add(1)
				entered <- struct{}{}
				<-release
				return nil
			}); err != nil {
				t.Errorf("display refresh: %v", err)
			}
		}()
	}
	<-entered
	<-entered
	if active.Load() != 2 {
		t.Fatalf("active display refreshes = %d, want 2", active.Load())
	}
	close(release)
	wg.Wait()
}
