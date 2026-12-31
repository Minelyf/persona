package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/platform/platformtest"
	"github.com/nwverse/persona/server/internal/assistant/task/taskapp"
	"github.com/nwverse/persona/server/internal/assistant/todo/journey"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/i18n"
)

var (
	reportTaskAt = time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)
	reportLinkAt = reportTaskAt.Add(time.Minute)
	reportDoneAt = reportTaskAt.Add(2 * time.Minute)
)

func reportTask(id string) fakeTask {
	return fakeTask{id: id, title: "Ship the report", dto: map[string]any{
		"id": id, "title": "Ship the report", "created_at": reportTaskAt,
		"agents":      []map[string]any{{"machine_id": "machine", "session_id": "session", "linked_at": reportLinkAt}},
		"supervision": map[string]any{"done_when": []string{}, "criteria": []any{}, "reviews": []any{}},
	}}
}

func reportFeedRow(id, kind, text string, at time.Time, evidence ...string) db.FeedRow {
	body, _ := json.Marshal(assistantwire.FeedReportBody{Kind: assistantwire.WorkerReportKind(kind), Text: text, Evidence: evidence})
	return db.FeedRow{ID: id, Kind: "report", Ref: "t1", At: at, Body: body}
}

func TestJourneyInputHydratesRecordedAgentReportFromTheFeed(t *testing.T) {
	st := &traceStore{MemStore: &platformtest.MemStore{}, feed: []db.FeedRow{
		reportFeedRow("f2", "done", "Finished the report.\nIt is ready for review.", reportDoneAt, " https://example.test/report "),
		reportFeedRow("f1", "blocked", "Older report", reportLinkAt.Add(30*time.Second)),
	}}
	base := platformtest.NewBase(t)
	base.SetStore(st)
	h := newHost(base)
	h.tasks["t1"] = reportTask("t1")
	c := New(h)

	in, err := c.JourneyInput(context.Background(), h.tasks["t1"], true, false)
	if err != nil {
		t.Fatal(err)
	}
	story := journey.Build(in).Story
	if in.Todo.Supervision == nil || in.Todo.Supervision.Progress == nil || !in.Todo.Supervision.Progress.At.Equal(reportDoneAt) {
		t.Fatalf("hydrated progress = %+v", in.Todo.Supervision)
	}
	if story.LatestReport == nil || story.LatestReport.Code != assistantwire.TodoJourneyEventAgentProgress ||
		story.LatestReport.Verification != assistantwire.TodoStoryVerificationReported ||
		story.LatestReport.Text != "Finished the report. It is ready for review." || !story.LatestReport.At.Equal(reportDoneAt) {
		t.Fatalf("latest report = %+v", story.LatestReport)
	}
	if story.LatestVerifiedChange != nil {
		t.Fatalf("an Agent report became verified evidence: %+v", story.LatestVerifiedChange)
	}
	if len(story.LatestReport.Evidence) != 2 ||
		!slices.ContainsFunc(story.LatestReport.Evidence, func(e assistantwire.TodoStoryEvidence) bool {
			return e.Kind == assistantwire.TodoStoryEvidenceAgentReport && e.Ref == "todo:t1/supervision/progress"
		}) ||
		!slices.ContainsFunc(story.LatestReport.Evidence, func(e assistantwire.TodoStoryEvidence) bool {
			return e.Kind == assistantwire.TodoStoryEvidenceAgentArtifact && e.Ref == "https://example.test/report" && e.URL == "https://example.test/report"
		}) {
		t.Fatalf("report evidence = %+v", story.LatestReport.Evidence)
	}
}

func TestJourneyInputDoesNotReadFeedForScopedOrUnsupervisedReads(t *testing.T) {
	st := &traceStore{MemStore: &platformtest.MemStore{}, feed: []db.FeedRow{reportFeedRow("f1", "done", "Private report", reportDoneAt)}}
	base := platformtest.NewBase(t)
	base.SetStore(st)
	h := newHost(base)
	h.tasks["t1"] = reportTask("t1")
	h.tasks["t2"] = newTask("t2", "Unsupervised")
	c := New(h)

	in, err := c.JourneyInput(context.Background(), h.tasks["t1"], true, false, false)
	if err != nil || in.Todo.Supervision == nil || in.Todo.Supervision.Progress != nil {
		t.Fatalf("scoped read progress = %+v, %v", in.Todo.Supervision, err)
	}
	if slices.Contains(st.reads, "feed t1") {
		t.Fatalf("scoped read read the report feed: %v", st.reads)
	}
	if _, err := c.JourneyInput(context.Background(), h.tasks["t2"], true, false); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(st.reads, "feed t2") {
		t.Fatalf("unsupervised read read the report feed: %v", st.reads)
	}
}

func TestJourneyInputKeepsNewerLiveProgressAndReplacesOlder(t *testing.T) {
	live := reportTask("t1")
	liveProgress := map[string]any{"text": "Live progress", "at": reportDoneAt}
	live.dto.(map[string]any)["supervision"].(map[string]any)["progress"] = liveProgress
	st := &traceStore{MemStore: &platformtest.MemStore{}, feed: []db.FeedRow{reportFeedRow("f1", "done", "Durable old report", reportLinkAt)}}
	base := platformtest.NewBase(t)
	base.SetStore(st)
	h := newHost(base)
	h.tasks["t1"] = live
	in, err := New(h).JourneyInput(context.Background(), live, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if in.Todo.Supervision.Progress == nil || in.Todo.Supervision.Progress.Text != "Live progress" {
		t.Fatalf("newer live progress replaced: %+v", in.Todo.Supervision.Progress)
	}

	older := reportTask("t1")
	older.dto.(map[string]any)["supervision"].(map[string]any)["progress"] = map[string]any{"text": "Stale live progress", "at": reportLinkAt}
	olderFeed := []db.FeedRow{reportFeedRow("f1", "blocked", "Newer durable report", reportDoneAt)}
	st.feed = olderFeed
	h.tasks["t1"] = older
	in, err = New(h).JourneyInput(context.Background(), older, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if in.Todo.Supervision.Progress == nil || in.Todo.Supervision.Progress.Text != "Newer durable report" || !in.Todo.Supervision.Progress.At.Equal(reportDoneAt) {
		t.Fatalf("newer durable report ignored: %+v", in.Todo.Supervision.Progress)
	}
}

func TestJourneyInputSkipsStaleReportsOnReopenAndSupersededSessions(t *testing.T) {
	for name, mutate := range map[string]func(*fakeTask, *[]db.FeedRow){
		"reopened": func(task *fakeTask, feed *[]db.FeedRow) {
			task.dto.(map[string]any)["reopened_at"] = reportDoneAt.Add(time.Minute)
		},
		"newer agent": func(task *fakeTask, _ *[]db.FeedRow) {
			task.dto.(map[string]any)["agents"] = []map[string]any{
				{"machine_id": "machine", "session_id": "old", "linked_at": reportLinkAt},
				{"machine_id": "machine", "session_id": "new", "linked_at": reportDoneAt.Add(time.Minute)},
			}
		},
		"no agent": func(task *fakeTask, _ *[]db.FeedRow) {
			task.dto.(map[string]any)["agents"] = []map[string]any{}
		},
	} {
		t.Run(name, func(t *testing.T) {
			task := reportTask("t1")
			feed := []db.FeedRow{reportFeedRow("f1", "done", "Stale report", reportDoneAt)}
			mutate(&task, &feed)
			st := &traceStore{MemStore: &platformtest.MemStore{}, feed: feed}
			base := platformtest.NewBase(t)
			base.SetStore(st)
			h := newHost(base)
			h.tasks["t1"] = task
			in, err := New(h).JourneyInput(context.Background(), task, true, false)
			if err != nil {
				t.Fatal(err)
			}
			if in.Todo.Supervision.Progress != nil || journey.Build(in).Story.LatestReport != nil {
				t.Fatalf("stale report surfaced: progress=%+v story=%+v", in.Todo.Supervision.Progress, journey.Build(in).Story.LatestReport)
			}
		})
	}
}

func TestJourneyInputKeepsReportWhenLaterAgentFailedToStart(t *testing.T) {
	task := reportTask("t1")
	task.dto.(map[string]any)["agents"] = []map[string]any{
		{"machine_id": "machine", "session_id": "working", "linked_at": reportLinkAt},
		{"machine_id": "machine", "session_id": "failed", "linked_at": reportDoneAt.Add(time.Minute), "start_error": "launcher unavailable"},
	}
	st := &traceStore{MemStore: &platformtest.MemStore{}, feed: []db.FeedRow{reportFeedRow("f1", "done", "Reported before the failed start", reportDoneAt)}}
	base := platformtest.NewBase(t)
	base.SetStore(st)
	h := newHost(base)
	h.tasks["t1"] = task
	in, err := New(h).JourneyInput(context.Background(), task, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if in.Todo.Supervision.Progress == nil || in.Todo.Supervision.Progress.Text != "Reported before the failed start" {
		t.Fatalf("failed start hid the previous Agent report: %+v", in.Todo.Supervision.Progress)
	}
}

func TestJourneyInputUsesLatestEligibleReportAfterReopen(t *testing.T) {
	task := reportTask("t1")
	reopenedAt := reportDoneAt.Add(time.Minute)
	task.dto.(map[string]any)["reopened_at"] = reopenedAt
	after := reopenedAt.Add(time.Minute)
	st := &traceStore{MemStore: &platformtest.MemStore{}, feed: []db.FeedRow{
		reportFeedRow("f3", "blocked", "Waiting after reopen", after),
		reportFeedRow("f2", "done", "Before reopen", reportDoneAt),
		reportFeedRow("f1", "done", "First round", reportLinkAt),
	}}
	base := platformtest.NewBase(t)
	base.SetStore(st)
	h := newHost(base)
	h.tasks["t1"] = task
	in, err := New(h).JourneyInput(context.Background(), task, true, false)
	if err != nil {
		t.Fatal(err)
	}
	story := journey.Build(in).Story
	if story.LatestReport == nil || story.LatestReport.Text != "Waiting after reopen" || !story.LatestReport.At.Equal(after) {
		t.Fatalf("latest report after reopen = %+v", story.LatestReport)
	}
}

func TestJourneyInputSkipsMalformedAndCodexReportsAndTreatsFeedErrorsAsUnknown(t *testing.T) {
	codex, _ := json.Marshal(assistantwire.FeedReportBody{Kind: "progress", Text: i18n.T(i18n.En, taskapp.CodexRouteNoticeKey)})
	st := &traceStore{MemStore: &platformtest.MemStore{}, feed: []db.FeedRow{
		{ID: "bad", Kind: "report", Ref: "t1", At: reportDoneAt, Body: json.RawMessage(`not json`)},
		{ID: "codex", Kind: "report", Ref: "t1", At: reportDoneAt.Add(-time.Second), Body: codex},
		reportFeedRow("good", "question", "Need a decision", reportLinkAt.Add(time.Minute)),
	}}
	base := platformtest.NewBase(t)
	base.SetStore(st)
	h := newHost(base)
	h.tasks["t1"] = reportTask("t1")
	in, err := New(h).JourneyInput(context.Background(), h.tasks["t1"], true, false)
	if err != nil {
		t.Fatal(err)
	}
	story := journey.Build(in).Story
	if story.LatestReport == nil || story.LatestReport.Text != "Need a decision" {
		t.Fatalf("eligible report after invalid rows = %+v", story.LatestReport)
	}

	st.feed = nil
	st.feedErr = errors.New("feed unavailable")
	live := reportTask("t1")
	live.dto.(map[string]any)["supervision"].(map[string]any)["progress"] = map[string]any{"text": "Existing progress", "at": reportLinkAt}
	h.tasks["t1"] = live
	in, err = New(h).JourneyInput(context.Background(), live, true, false)
	if err != nil {
		t.Fatalf("feed failure failed the journey: %v", err)
	}
	if in.Todo.Supervision.Progress == nil || in.Todo.Supervision.Progress.Text != "Existing progress" {
		t.Fatalf("feed failure lost progress: %+v", in.Todo.Supervision.Progress)
	}
	if logs := base.Logs(); !slices.ContainsFunc(logs, func(line string) bool { return strings.Contains(line, "report progress feed") }) {
		t.Fatalf("feed failure was not logged: %v", logs)
	}
}
