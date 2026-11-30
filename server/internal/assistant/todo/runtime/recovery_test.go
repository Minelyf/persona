package runtime_test

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/todo/runtime"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/db/dbtest"
	"github.com/nwverse/persona/server/internal/proto"
)

type recoveryNode struct {
	session proto.Session
	resume  func(db.TodoRecoveryState, int) (bool, error)
	receipt string
}

func (n *recoveryNode) RecoveryTarget(context.Context, db.TodoRecoveryState) (proto.Session, bool, error) {
	return n.session, true, nil
}

func (n *recoveryNode) RecoveryReceipt(_ context.Context, rec db.TodoRecoveryState) (bool, error) {
	return n.receipt == rec.OperationID, nil
}

func (n *recoveryNode) ResumeRecovery(_ context.Context, rec db.TodoRecoveryState, _ proto.Session, attempt, _ int) (bool, error) {
	return n.resume(rec, attempt)
}

func (*recoveryNode) ReportRecovery(context.Context, db.TodoRecoveryState) error {
	return errors.New("unexpected supervisor report")
}

func TestRecoveryPostgresReplaysIntentAcrossManagerCrash(t *testing.T) {
	for _, delivered := range []bool{false, true} {
		name := "before_send"
		if delivered {
			name = "after_send"
		}
		t.Run(name, func(t *testing.T) {
			first, _ := openOutbox(t)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			todo := "todo_recovery_" + name
			now := time.Now().UTC().Truncate(time.Microsecond)
			if err := first.CreateTodo(ctx, db.TodoRow{ID: todo, Title: "Verify the release", CreatedAt: now, UpdatedAt: now}); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := first.DeleteTodo(context.Background(), todo); err != nil {
					t.Error(err)
				}
			})
			const machineID, sessionID = "worker", "coding-session"
			if err := first.RecordTodoActiveCheckpoint(ctx, db.TodoRecoveryState{
				TodoID: todo, MachineID: machineID, SessionID: sessionID, LastActiveBootEpoch: "boot-active",
				RecoveryAttempts: 1,
			}); err != nil {
				t.Fatal(err)
			}
			node := &recoveryNode{session: proto.Session{
				MachineID: machineID, SessionID: sessionID, Status: proto.StatusInterrupted, UpdatedAt: now.Add(-time.Second),
			}}
			var operationID string
			crash := errors.New("manager exited without settling the delivery")
			node.resume = func(rec db.TodoRecoveryState, attempt int) (bool, error) {
				operationID = rec.OperationID
				if operationID == "" || attempt != 2 {
					t.Fatalf("first dispatch = %+v, attempt %d", rec, attempt)
				}
				if delivered {
					node.receipt = operationID
				}
				panic(crash)
			}
			func() {
				defer func() {
					if got := recover(); got != crash {
						t.Fatalf("expected crash at the dispatch boundary, got %v", got)
					}
				}()
				_ = runtime.SweepRecovery(ctx, first, node, runtime.AutoResume(), "boot-reserve", now)
			}()

			fresh, err := db.Open(ctx, os.Getenv(dbtest.Env), db.ManagerSet)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(fresh.Close)
			pending, found, err := fresh.GetTodoRecoveryState(ctx, todo)
			if err != nil || !found || pending.OperationID != operationID || pending.InterruptEpoch == "" || pending.RecoveryAttempts != 1 {
				t.Fatalf("checkpoint after crash = %+v, found %t, error %v", pending, found, err)
			}

			entered, unblock := make(chan struct{}), make(chan struct{})
			replayed := 0
			node.resume = func(rec db.TodoRecoveryState, attempt int) (bool, error) {
				if delivered {
					return false, errors.New("an already-receipted recovery was sent again")
				}
				replayed++
				if rec.OperationID != operationID || attempt != 2 {
					t.Errorf("replay changed the operation or budget: %+v, attempt %d", rec, attempt)
				}
				close(entered)
				<-unblock
				return true, nil
			}
			run := func(store *db.DB) error {
				return runtime.SweepRecovery(ctx, store, node, runtime.AutoResume(), "boot-replay", now.Add(time.Minute))
			}
			if delivered {
				node.session.State = proto.StateWorking
				if err := run(fresh); err != nil {
					t.Fatal(err)
				}
			} else {
				var races sync.WaitGroup
				races.Go(func() {
					if err := run(fresh); err != nil {
						t.Error(err)
					}
				})
				select {
				case <-entered:
				case <-ctx.Done():
					t.Error("restarted manager did not send the reserved operation")
				}
				// A different pool cannot replay an intent while its dispatch is running.
				if err := run(first); err != nil {
					t.Error(err)
				}
				close(unblock)
				races.Wait()
				if replayed != 1 {
					t.Errorf("replayed %d times, want 1", replayed)
				}
			}
			settled, found, err := first.GetTodoRecoveryState(ctx, todo)
			if err != nil || !found || settled.RecoveryAttempts != 2 || settled.OperationID != "" ||
				settled.InterruptEpoch != pending.InterruptEpoch {
				t.Fatalf("settled recovery = %+v, found %t, error %v", settled, found, err)
			}
			if err := run(first); err != nil {
				t.Fatal(err)
			}
		})
	}
}
