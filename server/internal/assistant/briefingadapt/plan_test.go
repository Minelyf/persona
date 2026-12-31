package briefingadapt

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/modapi"
)

func testResolve(context.Context) Call {
	return func(_ context.Context, raw json.RawMessage, result any) error {
		var facts projection
		if err := json.Unmarshal(raw, &facts); err != nil {
			return err
		}
		waiting := max(facts.Waiting, 0)
		accept := max(facts.Accept, 0)
		out := plan{
			FallbackOnly: facts.Report,
			Checkpoint:   !facts.Report && !facts.Truncated,
			WaitingRows:  min(waiting, ModelRows),
			AcceptRows:   min(accept, ModelRows),
		}
		add := func(section string, total int) {
			if total > 0 {
				out.Summary = append(out.Summary, section)
			}
		}
		if !facts.WaitingUnknown {
			add("waiting", waiting)
		}
		add("failed", facts.Failed)
		add("done", facts.Done)
		add("accept", accept)
		add("later", facts.Later)
		add("topics", facts.Topics)
		if facts.Incomplete || facts.Truncated {
			out.Summary = append(out.Summary, "incomplete")
		}
		recentDisable := facts.UndatedDisable || (facts.DisabledAt != nil && !facts.DisabledAt.IsZero() && !facts.DisabledAt.Before(facts.At.Add(-12*time.Hour)))
		out.Quiet = !facts.Report && !facts.WaitingUnknown && len(out.Summary) == 0 &&
			facts.Progress <= 0 && facts.Decisions <= 0 && facts.Followups <= 0 && facts.Changes <= 0 &&
			facts.Captures <= 0 && facts.Suggestions <= 0 && facts.Contributions <= 0 && !facts.Day &&
			!facts.Activity && !facts.Confirmations && !facts.LeaderUpdate && !facts.DirectionUpdate && !recentDisable
		if len(out.Summary) == 0 {
			if facts.WaitingUnknown {
				out.Summary = []string{"waiting_unknown"}
			} else {
				out.Summary = []string{"none"}
			}
		}
		b, err := json.Marshal(out)
		if err != nil {
			return err
		}
		return json.Unmarshal(b, result)
	}
}

func testPlan(test *testing.T, facts *modapi.BriefSnapshot) plan {
	test.Helper()
	if facts.At.IsZero() {
		facts.At = time.Now()
	}
	result, err := testResolve(test.Context()).prepare(test.Context(), facts, false, false)
	if err != nil {
		test.Fatal(err)
	}
	return result
}

func TestOnlyBoundedSignalsLeaveTheHost(test *testing.T) {
	ctx := test.Context()
	facts := &modapi.BriefSnapshot{At: time.Now(), Web: "private", Captures: []string{"private"},
		Waiting: make([]modapi.BriefBoardRow, 5000), SourceSync: []string{"private"}}
	facts.Waiting[0] = modapi.BriefBoardRow{ID: "private", Summary: "private", Link: "private"}
	facts.Progress = []modapi.BriefTaskProgress{{ID: "private", Stage: "private"}}
	facts.InboxDue = []modapi.BriefFollow{{Who: "private", Next: "private"}}
	facts.Day = &modapi.BriefDay{
		Parts: []modapi.BriefDayPart{{Summary: "private"}}, Gaps: []modapi.BriefDayGap{{Reason: "private"}},
		Timeline: []modapi.BriefDayEntry{{Title: "private"}}, Actions: []modapi.BriefDayAction{{What: "private"}},
	}
	var call Call = func(ctx context.Context, raw json.RawMessage, result any) error {
		if len(raw) > 4096 || bytes.Contains(raw, []byte("private")) {
			test.Fatal("the projection included private text or grew with the number of rows")
		}
		return testResolve(ctx)(ctx, raw, result)
	}
	if result, err := call.prepare(ctx, facts, false, false); err != nil || result.WaitingRows != ModelRows || result.Quiet {
		test.Fatalf("bounded plan: %+v, %v", result, err)
	}
}

func TestRetainedRunFinishesAfterDisable(test *testing.T) {
	ctx, at := test.Context(), time.Now().UTC()
	host := newFakeHost(test)
	runner := newRunner(host)
	task := modapi.BriefTaskInfo{ID: "morning", Facts: true}
	if _, _, prepared := runner.Prepare(ctx, task, at, nil); !prepared {
		test.Fatal("active extension did not prepare a run")
	}
	runner.resolve = func(context.Context) Call { return nil }
	if _, _, prepared := runner.Prepare(ctx, task, at.Add(time.Minute), nil); prepared || runner.Enabled(ctx) {
		test.Fatal("disabled extension accepted a new run")
	}
	runner.Sent(modapi.BriefScheduleRun{RefID: task.ID, SessionID: "chat", Due: at})
	if card, duplicate := runner.Claim("chat", "⏰ Brief", "turn", false); card == nil || duplicate || !card.Facts.At.Equal(at) {
		test.Fatal("the accepted snapshot did not survive disable")
	}
	runner.resolve = testResolve
	if runner.Push("chat", "en", true) == "" || runner.Push("chat", "en", true) != "" || len(host.feed.items) != 1 {
		test.Fatal("switching producers dropped or repeated a delivery")
	}
}

func TestRejectedPlanDoesNotAdvanceDigest(test *testing.T) {
	host := newFakeHost(test)
	runner := newRunner(host)
	runner.resolve = func(context.Context) Call {
		return func(_ context.Context, _ json.RawMessage, result any) error {
			return json.Unmarshal([]byte(`{"Summary":["waiting"],"WaitingRows":31,"Checkpoint":true}`), result)
		}
	}
	_, skipped, prepared := runner.Prepare(test.Context(), modapi.BriefTaskInfo{ID: "morning", Facts: true}, time.Now(), nil)
	if prepared || skipped || host.tasks.digestMarked || runner.TaskRunCount() != 0 {
		test.Fatal("a rejected plan consumed a snapshot or advanced the digest")
	}
}
