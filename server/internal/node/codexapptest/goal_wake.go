package codexapptest

import (
	"context"
	"runtime"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/keyqueue"
	"github.com/nwverse/persona/server/internal/wireids"
)

// CheckGoalWakeWriter holds the same FIFO slot as an active send. Only release
// it once the wake has joined the queue, so a late start cannot pass the test.
func CheckGoalWakeWriter(t *testing.T, id string, writes *keyqueue.Queue,
	syncGoal func(context.Context, assistantwire.GoalSyncParams) (assistantwire.GoalSyncReply, error),
	trace func(...string) []string, showDialog, rebind func()) {
	for _, name := range []string{"release", "cancel", "stuck", "dialog", "rebind"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			release := writes.Take(id)
			defer release()
			holder := writes.Tail(id)
			reads := len(trace("pane.read"))
			done := make(chan assistantwire.GoalSyncReply, 1)
			go func() {
				reply, err := syncGoal(ctx, assistantwire.GoalSyncParams{
					SessionID: wireids.SessionID(id), Generation: "wake:manual", WakeCheck: true, Live: true,
				})
				if err != nil {
					t.Errorf("goal sync: %v", err)
				}
				done <- reply
			}()
			for writes.Tail(id) == holder {
				select {
				case reply := <-done:
					t.Fatalf("wake returned while the writer held input: %+v", reply)
				case <-ctx.Done():
					t.Fatal("wake never queued behind the writer")
				default:
					runtime.Gosched()
				}
			}
			if len(trace("pane.read")) != reads {
				t.Fatal("wake inspected the screen before acquiring input")
			}
			switch name {
			case "cancel":
				cancel()
			case "stuck":
				// Keep the writer until the node's own limit expires.
			case "dialog":
				showDialog()
				release()
			case "rebind":
				rebind()
				release()
			default:
				release()
			}
			var reply assistantwire.GoalSyncReply
			select {
			case reply = <-done:
			case <-time.After(6 * time.Second):
				t.Fatal("wake did not return by the caller's deadline")
			}
			release()
			if tail := writes.Tail(id); tail != nil {
				select {
				case <-tail:
				case <-time.After(time.Second):
					t.Fatal("wake did not release the write queue")
				}
			}
			if name == "release" {
				if reply.Action != assistantwire.GoalSyncUnchanged || reply.Error != "" {
					t.Fatalf("wake after release = %+v", reply)
				}
			} else if reply.Action != assistantwire.GoalSyncFailed || reply.Error == "" || reply.Code != "" {
				t.Fatalf("expected a transient wake failure, got %+v", reply)
			}
			if name == "cancel" && string(reply.Error) != context.Canceled.Error() ||
				name == "stuck" && (ctx.Err() != nil || string(reply.Error) != context.DeadlineExceeded.Error()) {
				t.Fatalf("wrong cancellation or deadline: %+v, caller error %v", reply, ctx.Err())
			}
			if got := len(trace("pane.read")) - reads; (got > 0) != (name == "release" || name == "dialog") {
				t.Fatalf("unexpected screen reads: %d", got)
			}
			if sent := trace("agent.prompt", "pane.send_input", "pane.send_text", "pane.send_keys"); len(sent) != 0 {
				t.Fatalf("wake check sent input: %v", sent)
			}
		})
	}
}
