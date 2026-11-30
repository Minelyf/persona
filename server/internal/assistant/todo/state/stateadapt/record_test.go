package stateadapt_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/todo/state"
	"github.com/nwverse/persona/server/internal/assistant/todo/state/stateadapt"
)

func TestRecordRoundTrip(t *testing.T) {
	canWait, cannotWait := true, false
	wakeAt := int64(1795939200000000000)
	for _, tc := range []stateadapt.Record{
		{Lifecycle: "open", ExecutionState: "idle"},
		{Lifecycle: "someday", ExecutionState: "queued", RunEpoch: 3, RepoRevision: 7},
		{Lifecycle: "delivered", ExecutionState: "running", RunEpoch: 2},
		{Lifecycle: "closed", CloseReason: "user_done", ExecutionState: "idle"},
		{Lifecycle: "closed", CloseReason: "accepted", ExecutionState: "idle"},
		{Lifecycle: "closed", CloseReason: "concern_reported", ExecutionState: "idle"},
		{Lifecycle: "closed", CloseReason: "merged_into", ExecutionState: "needs_review", ReopenEpoch: 1},
		{Lifecycle: "cancelled", ExecutionState: "start_failed"},
		{Lifecycle: "open", ExecutionState: "waiting_agent_input", AskID: "ask-1", WaitActor: "owner"},
		{Lifecycle: "open", ExecutionState: "waiting_agent_input", AskID: "ask-1", WaitActor: "supervisor"},
		{Lifecycle: "open", ExecutionState: "waiting_owner", AskID: "ask-2", CanWait: &canWait},
		{Lifecycle: "open", ExecutionState: "waiting_owner", AskID: "ask-2", CanWait: &cannotWait},
		{Lifecycle: "open", ExecutionState: "waiting_external", WaitSource: "issue", WaitReference: "example/repo#1", Wake: "on_event"},
		{Lifecycle: "open", ExecutionState: "waiting_external", WaitSource: "person_reply", WaitReference: "request-1", Wake: "manual"},
		{Lifecycle: "open", ExecutionState: "waiting_external", WaitSource: "pull_request", WaitReference: "example/repo#2", Wake: "at_time", WakeAt: &wakeAt},
	} {
		got := stateadapt.Store(restore(t, tc, "", ""))
		if !reflect.DeepEqual(got, tc) {
			t.Fatalf("round trip = %+v, want %+v", got, tc)
		}
	}
}

func TestRestoreRejectsInvalidStoredState(t *testing.T) {
	var completion state.LegacyCompletion
	var activity state.LegacyActivity
	for _, r := range []stateadapt.Record{
		{Lifecycle: "unknown", ExecutionState: "idle"},
		{Lifecycle: "closed", ExecutionState: "idle"},
		{Lifecycle: "open", ExecutionState: "unknown"},
		{Lifecycle: "open", ExecutionState: "waiting_agent_input", AskID: "ask-1", WaitActor: "other"},
		{Lifecycle: "open", ExecutionState: "waiting_agent_input", WaitActor: "supervisor"},
		{Lifecycle: "open", ExecutionState: "waiting_owner", AskID: "ask-1"},
		{Lifecycle: "open", ExecutionState: "waiting_external", WaitSource: "issue", WaitReference: "example/repo#1", Wake: "at_time"},
		{Lifecycle: "open", ExecutionState: "idle", RunEpoch: -1},
	} {
		if _, err := stateadapt.Restore(r, completion, activity); err == nil {
			t.Errorf("invalid stored state restored: %+v", r)
		}
	}
}

func TestRestoreDerivesOnlyMissingAxis(t *testing.T) {
	r := stateadapt.Record{Lifecycle: "open", RunEpoch: 4, RepoRevision: 7}
	got := stateadapt.Store(restore(t, r, "needs_user", `{"verdict":"needs_user","at":"2026-11-29T09:00:00Z"}`))
	if got.ExecutionState != "waiting_owner" || got.AskID != "todo:decision@2026-11-29T09:00:00Z" ||
		got.CanWait == nil || *got.CanWait || got.Lifecycle != "open" || got.RunEpoch != 4 || got.RepoRevision != 7 {
		t.Fatalf("restored ask = %+v", got)
	}
	got = stateadapt.Store(restore(t, r, "needs_user", `{"verdict":"needs_user","at":"2026-11-29T09:00:00Z","recheck_at":"2026-11-29T10:00:00Z"}`))
	if got.ExecutionState != "needs_review" || got.AskID != "" {
		t.Fatalf("superseded ask = %+v", got)
	}

	got = stateadapt.Store(restore(t, r, "parked", `{
		"verdict":"parked","at":"2026-11-29T09:00:00Z","until":"2026-11-30T09:00:00Z",
		"evidence":{"kind":"merge_review","target":"Review","url":"https://github.com/example/repo/pull/1"}
	}`))
	wakeAt := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC).UnixNano()
	if got.ExecutionState != "waiting_external" || got.WaitSource != "merge_review" ||
		got.WaitReference != "https://github.com/example/repo/pull/1" || got.Wake != "at_time" ||
		got.WakeAt == nil || *got.WakeAt != wakeAt {
		t.Fatalf("restored park = %+v", got)
	}

	r = stateadapt.Record{ExecutionState: "running", RunEpoch: 3}
	var completion state.LegacyCompletion
	snapshot, err := stateadapt.Restore(r, completion, stateadapt.LegacyActivity(true, "parked", "todo-1", "", "", ""))
	if err != nil {
		t.Fatal(err)
	}
	if got := stateadapt.Store(snapshot); got.Lifecycle != "someday" || got.ExecutionState != "running" || got.RunEpoch != 3 {
		t.Fatalf("legacy lifecycle overrode the canonical execution state: %+v", got)
	}
}

func restore(t *testing.T, record stateadapt.Record, supervision, review string) state.Snapshot {
	t.Helper()
	var completion state.LegacyCompletion
	s, err := stateadapt.Restore(record, completion, stateadapt.LegacyActivity(false, supervision, "todo-1", review, "", ""))
	if err != nil {
		t.Fatal(err)
	}
	return s
}
