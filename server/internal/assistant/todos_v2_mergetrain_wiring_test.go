package assistant

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/todo/mergetrain"
)

func setMergeTrainTodosV2Flag(t *testing.T, s *Service, want, expected bool) {
	t.Helper()
	body, err := json.Marshal(map[string]any{"todos_v2": want, "expected_todos_v2": expected})
	if err != nil {
		t.Fatal(err)
	}
	w, _ := permissionSettingsRequest(t, s, "PUT", "/api/v1/assistant", s.managerIdentity(), "full", string(body))
	if w.Code != http.StatusOK {
		t.Fatalf("PUT todos_v2=%v: code=%d body=%s", want, w.Code, w.Body.String())
	}
}

func newMergeTrainTask(t *testing.T, s *Service, title, prURL string) Todo {
	t.Helper()
	ctx := context.Background()
	task, err := s.createTodo(ctx, title, "Track merge train PR status.", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	s.superviseTodo(ctx, task.ID, "conv1", []string{"The PR is merged."}, 0)
	s.setTaskStage(ctx, task.ID, "review", prURL)
	return todoNow(s, task.ID)
}

func readMergeTrainSnapshot(t *testing.T, s *Service) mergetrain.Snapshot {
	t.Helper()
	snap, err := s.readMergeTrain(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

func observeMergeTrainPR(t *testing.T, s *Service, task Todo, status TodoPRStatus) {
	t.Helper()
	if status.URL == "" {
		status.URL = task.PRURL
	}
	if status.CheckedAt.IsZero() {
		status.CheckedAt = time.Now()
	}
	if err := s.applyPRStatus(t.Context(), task, status); err != nil {
		t.Fatal(err)
	}
}

func TestTodosV2MergeTrainOffBypassAndRestore(t *testing.T) {
	s, _ := newQuietServiceTimed(t, newMemBlockerStore(), heldSuperviseTimings())
	task := newMergeTrainTask(t, s, "Conflicting PR", "https://github.com/example/repo/pull/10")
	open := TodoPRStatus{State: "open", HeadOID: "head-one", Conflicts: true}
	observeMergeTrainPR(t, s, task, open)
	if snap := readMergeTrainSnapshot(t, s); len(snap.Repos) != 0 {
		t.Fatalf("queue visible with Labs off: %+v", snap.Repos)
	}
	setMergeTrainTodosV2Flag(t, s, true, false)
	observeMergeTrainPR(t, s, task, open)
	first, ok := readMergeTrainSnapshot(t, s).Head("github.com/example/repo")
	if !ok || first.TodoID != task.ID {
		t.Fatalf("expected active conflict at the head: %+v", first)
	}
	setMergeTrainTodosV2Flag(t, s, false, true)
	if snap := readMergeTrainSnapshot(t, s); len(snap.Repos) != 0 {
		t.Fatalf("rollback left the queue visible: %+v", snap.Repos)
	}
	setMergeTrainTodosV2Flag(t, s, true, false)
	if head, ok := readMergeTrainSnapshot(t, s).Head("github.com/example/repo"); !ok || head != first {
		t.Fatalf("re-enabling Labs changed saved membership: got %+v, want %+v", head, first)
	}
}

func TestTodosV2MergeTrainSnapshotTracksSiblingPRs(t *testing.T) {
	s, _ := newQuietServiceTimed(t, newMemBlockerStore(), heldSuperviseTimings())
	setMergeTrainTodosV2Flag(t, s, true, false)
	const first, second = "https://github.com/example/repo/pull/15", "https://github.com/example/repo/pull/16"
	task := newMergeTrainTask(t, s, "Two PRs for one task", first)
	observeMergeTrainPR(t, s, task, TodoPRStatus{URL: first, State: "open"})
	s.setTaskStage(t.Context(), task.ID, "review", second)
	observeMergeTrainPR(t, s, task, TodoPRStatus{URL: second, State: "open"})
	snap := buildMergeTrainSnapshotResponse(readMergeTrainSnapshot(t, s), nil)
	if b := snap.ByTodo[task.ID]; b.Position != 1 {
		t.Fatalf("sibling PR overwrote the head badge: %+v", b)
	}
	observeMergeTrainPR(t, s, task, TodoPRStatus{URL: first, State: "merged"})
	after := buildMergeTrainSnapshotResponse(readMergeTrainSnapshot(t, s), nil)
	if len(after.Repos) != 1 || after.Repos[0].Head == nil || after.Repos[0].Head.PRURL != second || len(after.Repos[0].Queue) != 0 {
		t.Fatalf("snapshot after a sibling merged: %+v", after)
	}
	if g, ok := pendingMergeTrainTurn(s, task.ID); ok {
		t.Fatalf("merge of a sibling emitted a promotion: %+v", g)
	}
}

func TestTodosV2PRConflictObservationDoesNotBindOrPromote(t *testing.T) {
	st := newMemBlockerQueueStore()
	s, _ := newQuietServiceTimed(t, st, heldSuperviseTimings())
	ctx := t.Context()
	setTodosV2Enabled(t, s, true)
	first := newMergeTrainTask(t, s, "First PR", "https://github.com/example/repo/pull/1")
	second := newMergeTrainTask(t, s, "Conflicting PR", "https://github.com/example/repo/pull/2")
	observeMergeTrainPR(t, s, first, TodoPRStatus{State: "open", HeadOID: "a"})
	observeMergeTrainPR(t, s, second, TodoPRStatus{State: "open", HeadOID: "b", Conflicts: true})
	if observed := todoNow(s, second.ID).PRStatus; observed == nil || !observed.Conflicts {
		t.Fatalf("missing observed conflict: %+v", observed)
	}
	rows, err := st.ListTodoBlockersByTodo(ctx, second.ID)
	if err != nil || len(rows) != 0 {
		t.Errorf("observed conflict created blockers: %+v, %v", rows, err)
	}
	if r, err := s.taskTodoReadiness(ctx, todoNow(s, second.ID), PlanTask{}); err != nil || !r.ready() {
		t.Errorf("observed conflict affected start readiness: %+v, %v", r, err)
	}
	observeMergeTrainPR(t, s, first, TodoPRStatus{State: "merged", HeadOID: "a"})
	if g, ok := pendingMergeTrainTurn(s, second.ID); ok {
		t.Errorf("merge emitted a promotion signal: %+v", g)
	}
}
