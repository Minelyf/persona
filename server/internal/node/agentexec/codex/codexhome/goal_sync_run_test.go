package codexhome

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
)

type savedGoalOwnership struct {
	id         string
	released   bool
	generation string
	digest     string
}

func testGoalSyncLedgerOf(hasProof, released bool) string {
	switch {
	case hasProof:
		return "guard"
	case released:
		return "released"
	default:
		return ""
	}
}

func testGoalSyncResumable(ledger string, owned, live bool) bool {
	return owned || ledger == "guard" || live && ledger != "released"
}

func testGoalSyncNextLedger(ledger, action, status string) (string, bool) {
	switch {
	case action == assistantwire.GoalSyncPaused:
		return "guard", true
	case action == assistantwire.GoalSyncResumed, status == "active" && ledger != "released":
		return "released", true
	default:
		return ledger, false
	}
}

func TestRunGoalSyncOwnershipWhenWakeCheckFails(t *testing.T) {
	t.Run("resumed goal releases ownership even when wakeCheck fails", func(t *testing.T) {
		state := NewSyncState("park-1", true, true, "", "", false, time.Time{})
		hasProof, released := true, false
		var saves []savedGoalOwnership
		wakeErr := errors.New("another message is being typed; wake delivery was not confirmed")

		var gotResumable []bool
		callCount := 0
		ports := NewSyncRunPorts(
			nil,
			func(string) SyncState { return state },
			func(_ string, change func(*SyncState)) { change(&state) },
			func(string) (bool, bool) { return hasProof, released },
			testGoalSyncLedgerOf,
			func(id string, rel bool, generation, digest string) {
				saves = append(saves, savedGoalOwnership{id: id, released: rel, generation: generation, digest: digest})
				hasProof = generation != "" || digest != ""
				released = rel
			},
			"guard",
			"released",
			testGoalSyncResumable,
			testGoalSyncNextLedger,
			func(_ context.Context, _ string, _ bool, resumable bool) (string, string, error) {
				callCount++
				gotResumable = append(gotResumable, resumable)
				if callCount == 1 {
					return assistantwire.GoalSyncResumed, "active", nil
				}
				return assistantwire.GoalSyncUnchanged, "paused", nil
			},
			func(context.Context, string) error { return wakeErr },
			func(error) assistantwire.GoalSyncErrorCode { return "" },
			func(string) string { return "" },
			func(string) string { return "" },
			5*time.Second,
		)

		reply := RunGoalSync(context.Background(), "sess-1", assistantwire.GoalSyncParams{
			Waiting:    false,
			Generation: "wake-1",
			WakeCheck:  true,
		}, ports)

		if reply.Action != assistantwire.GoalSyncFailed {
			t.Fatalf("reply.Action = %q, want %q", reply.Action, assistantwire.GoalSyncFailed)
		}
		if reply.Goal != assistantwire.GoalSyncStatusActive {
			t.Fatalf("reply.Goal = %q, want %q", reply.Goal, assistantwire.GoalSyncStatusActive)
		}
		if state.LastFailure() != wakeErr.Error() {
			t.Fatalf("state.LastFailure() = %q, want %q", state.LastFailure(), wakeErr.Error())
		}
		if state.PauseOwned() {
			t.Fatal("state.PauseOwned() stayed true after goal was resumed and wakeCheck failed")
		}
		if len(saves) != 1 || !saves[0].released || saves[0].generation != "" || saves[0].digest != "" {
			t.Fatalf("saveOwnership calls = %+v, want one released ownership record", saves)
		}

		// A subsequent live wake after the owner manually pauses their goal must see
		// resumable=false because ownership was already released.
		_ = RunGoalSync(context.Background(), "sess-1", assistantwire.GoalSyncParams{
			Waiting:    false,
			Generation: "wake-2",
			Live:       true,
		}, ports)
		if len(gotResumable) != 2 || gotResumable[1] {
			t.Fatalf("second sync resumable = %v, want false so owner manual pause is preserved", gotResumable)
		}
	})

	t.Run("unchanged active goal releases ownership even when wakeCheck fails", func(t *testing.T) {
		state := NewSyncState("park-1", true, true, "", "", false, time.Time{})
		hasProof, released := true, false
		var saves []savedGoalOwnership
		wakeErr := errors.New("terminal has a pending approval dialog")

		ports := NewSyncRunPorts(
			nil,
			func(string) SyncState { return state },
			func(_ string, change func(*SyncState)) { change(&state) },
			func(string) (bool, bool) { return hasProof, released },
			testGoalSyncLedgerOf,
			func(id string, rel bool, generation, digest string) {
				saves = append(saves, savedGoalOwnership{id: id, released: rel, generation: generation, digest: digest})
				hasProof = generation != "" || digest != ""
				released = rel
			},
			"guard",
			"released",
			testGoalSyncResumable,
			testGoalSyncNextLedger,
			func(context.Context, string, bool, bool) (string, string, error) {
				return assistantwire.GoalSyncUnchanged, "active", nil
			},
			func(context.Context, string) error { return wakeErr },
			func(error) assistantwire.GoalSyncErrorCode { return "" },
			func(string) string { return "" },
			func(string) string { return "" },
			5*time.Second,
		)

		reply := RunGoalSync(context.Background(), "sess-2", assistantwire.GoalSyncParams{
			Waiting:    false,
			Generation: "wake-dialog",
			WakeCheck:  true,
		}, ports)

		if reply.Action != assistantwire.GoalSyncFailed {
			t.Fatalf("reply.Action = %q, want %q", reply.Action, assistantwire.GoalSyncFailed)
		}
		if state.PauseOwned() {
			t.Fatal("state.PauseOwned() stayed true after observing active goal and wakeCheck failed")
		}
		if len(saves) != 1 || !saves[0].released {
			t.Fatalf("saveOwnership calls = %+v, want one released ownership record", saves)
		}
	})

	t.Run("sync failure does not mutate ownership or call wakeCheck", func(t *testing.T) {
		state := NewSyncState("park-1", true, true, "", "", false, time.Time{})
		hasProof, released := true, false
		var saves []savedGoalOwnership
		wakeCalled := false
		syncErr := errors.New("rpc timeout")

		ports := NewSyncRunPorts(
			nil,
			func(string) SyncState { return state },
			func(_ string, change func(*SyncState)) { change(&state) },
			func(string) (bool, bool) { return hasProof, released },
			testGoalSyncLedgerOf,
			func(id string, rel bool, generation, digest string) {
				saves = append(saves, savedGoalOwnership{id: id, released: rel, generation: generation, digest: digest})
			},
			"guard",
			"released",
			testGoalSyncResumable,
			testGoalSyncNextLedger,
			func(context.Context, string, bool, bool) (string, string, error) {
				return assistantwire.GoalSyncResumed, "active", syncErr
			},
			func(context.Context, string) error {
				wakeCalled = true
				return nil
			},
			func(error) assistantwire.GoalSyncErrorCode { return "" },
			func(string) string { return "" },
			func(string) string { return "" },
			5*time.Second,
		)

		reply := RunGoalSync(context.Background(), "sess-3", assistantwire.GoalSyncParams{
			Waiting:    false,
			Generation: "wake-fail",
			WakeCheck:  true,
		}, ports)

		if reply.Action != assistantwire.GoalSyncFailed {
			t.Fatalf("reply.Action = %q, want %q", reply.Action, assistantwire.GoalSyncFailed)
		}
		if wakeCalled {
			t.Fatal("wakeCheck must not run when sync failed")
		}
		if !state.PauseOwned() {
			t.Fatal("state.PauseOwned() must remain true when sync failed")
		}
		if len(saves) != 0 {
			t.Fatalf("saveOwnership called on sync failure: %+v", saves)
		}
	})
}

// #51883: the terminal wake input check waits for an active prompt/wake typing send to release the
// per-session write slot instead of failing the recovery attempt immediately.
func TestCheckTerminalWakeInputWaitsForWriteSlot(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var readyPane string
	ports := NewWakeInputPorts(
		func(string) string { return "w1:p1" },
		func(ctx context.Context, _ string) (func(), error) {
			close(entered)
			select {
			case <-release:
				return func() {}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
		func(_ context.Context, pane string) error {
			readyPane = pane
			return nil
		},
	)

	done := make(chan error, 1)
	go func() { done <- CheckTerminalWakeInput(context.Background(), "sess-1", ports) }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("EnterWrite was not called")
	}
	select {
	case err := <-done:
		t.Fatalf("wake input check returned while typing was active: %v", err)
	default:
	}

	close(release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("wake input check after the write released = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("wake input check did not complete after the write released")
	}
	if readyPane != "w1:p1" {
		t.Fatalf("CheckReady pane = %q, want w1:p1", readyPane)
	}
}

// A write wait that fails (the RPC deadline expired with the writer stuck) maps to the transient
// busy error so the hub keeps its retry and terminal-alert protection, and readiness is not checked.
func TestCheckTerminalWakeInputMapsWriteWaitFailure(t *testing.T) {
	readyCalled := false
	ports := NewWakeInputPorts(
		func(string) string { return "w1:p1" },
		func(ctx context.Context, _ string) (func(), error) {
			return nil, ctx.Err()
		},
		func(context.Context, string) error {
			readyCalled = true
			return nil
		},
	)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := CheckTerminalWakeInput(ctx, "sess-1", ports)
	if err == nil || err.Error() != WakeInputBusyError {
		t.Fatalf("error = %v, want %q", err, WakeInputBusyError)
	}
	if readyCalled {
		t.Fatal("CheckReady must not run when the write slot cannot be acquired")
	}
}

// Engine/screenless sessions have no terminal pane: the write queue is not touched.
func TestCheckTerminalWakeInputSkipsEmptyPane(t *testing.T) {
	enterCalled := false
	ports := NewWakeInputPorts(
		func(string) string { return "" },
		func(context.Context, string) (func(), error) {
			enterCalled = true
			return func() {}, nil
		},
		func(context.Context, string) error {
			t.Fatal("CheckReady must not run without a pane")
			return nil
		},
	)
	if err := CheckTerminalWakeInput(context.Background(), "sess-1", ports); err != nil {
		t.Fatalf("empty-pane check = %v", err)
	}
	if enterCalled {
		t.Fatal("EnterWrite must not be called for a screenless session")
	}
}
