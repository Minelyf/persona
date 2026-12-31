package assistant

import (
	"errors"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

func TestRuntimeCompactKeepsTheSendingGeneration(t *testing.T) {
	var runs RuntimeCompactions[string]
	row := proto.Session{SessionID: "conv", Status: proto.StatusDone, LastText: "last reply", UpdatedAt: time.Unix(10, 0)}
	row.Capabilities = &proto.SessionCapabilities{IdleCompactIfFull: true}
	start := func(gen string) *RuntimeCompact {
		t.Helper()
		c, err := runs.Begin(t.Context(), "sender", row.SessionID, row, true, true, gen)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	c := start("first")
	running := row
	runs.Project(&running)
	if !running.Compaction.Running() {
		t.Fatal("no running snapshot")
	}
	runs.Checkpoint("other", row.SessionID)
	select {
	case <-c.Checkpoint():
		t.Fatal("another connection released held input")
	default:
	}
	if runs.Notify("other", row.SessionID, "", "first", true) || runs.Notify("sender", row.SessionID, "", "stale", true) {
		t.Fatal("accepted another connection or generation")
	}
	if !runs.Notify("sender", row.SessionID, "", "first", true) {
		t.Fatal("sender could not settle the prompt")
	}
	if err := c.AwaitSettlement(t.Context().Done(), ""); err != nil {
		t.Fatal(err)
	}
	runs.Finish(row.SessionID, c, row, true, true, nil)
	if err := c.Wait(); err != nil || !running.Compaction.Running() {
		t.Fatal("settlement changed an earlier list or result", err)
	}
	next := start("next")
	runs.Finish(row.SessionID, c, row, false, false, errors.New("stale"))
	if runs.Active(row.SessionID) != next || runs.Notify("sender", row.SessionID, "", "first", true) {
		t.Fatal("late completion replaced the next compaction")
	}
	runs.Closed("sender", row.SessionID)
	if err := next.AwaitSettlement(t.Context().Done(), ""); err == nil {
		t.Fatal("closed session confirmed a checkpoint")
	}
}
