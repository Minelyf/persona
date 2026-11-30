package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/todo/topology"
	"github.com/nwverse/persona/server/internal/db"
)

// memBlockerStore embeds memStore and implements todoBlockerStore in memory so unit tests
// can exercise persistence and Service restarts cleanly without external dependencies.
type memBlockerStore struct {
	memStore
	bmu      sync.Mutex
	blockers map[string]db.TodoBlockerRow
}

func newMemBlockerStore() *memBlockerStore {
	return &memBlockerStore{
		blockers: make(map[string]db.TodoBlockerRow),
	}
}

func (m *memBlockerStore) UpsertTodoBlocker(_ context.Context, r db.TodoBlockerRow) (*db.TodoBlockerRow, error) {
	m.bmu.Lock()
	defer m.bmu.Unlock()
	return m.putBlockerLocked(r), nil
}

func (m *memBlockerStore) Blockers(ctx context.Context, id string) ([]db.TodoBlockerRow, error) {
	return m.ListTodoBlockersByTodo(ctx, id)
}

func (m *memBlockerStore) Bind(_ context.Context, r db.TodoBlockerRow) (*db.TodoBlockerRow, error) {
	m.bmu.Lock()
	defer m.bmu.Unlock()
	for _, saved := range m.blockers {
		if saved.TodoID == r.TodoID && saved.Kind == r.Kind && saved.State != db.TodoBlockerStateCancelled &&
			topology.SameTarget(r.Kind, saved.TargetRef, r.TargetRef) {
			saved.LegacyAfter = saved.LegacyAfter || r.LegacyAfter
			return m.putBlockerLocked(saved), nil
		}
	}
	return m.putBlockerLocked(r), nil
}

func (m *memBlockerStore) Remove(ctx context.Context, edge db.TodoBlockerRow, _ bool) (*db.TodoBlockerRow, error) {
	if edge.State == db.TodoBlockerStateSatisfied {
		m.bmu.Lock()
		delete(m.blockers, edge.ID)
		m.bmu.Unlock()
		return nil, nil
	}
	return m.CancelTodoBlocker(ctx, edge.ID, time.Now())
}

func (m *memBlockerStore) Observe(ctx context.Context, edge db.TodoBlockerRow, at time.Time, _ *db.TodoRow) (*db.TodoBlockerRow, error) {
	if at.Before(edge.CreatedAt) {
		return nil, nil
	}
	return m.ResolveTodoBlocker(ctx, edge.ID, at)
}

func (m *memBlockerStore) putBlockerLocked(r db.TodoBlockerRow) *db.TodoBlockerRow {
	if r.ConditionJSON == "" {
		r.ConditionJSON = "{}"
	}
	if r.State == "" {
		r.State = db.TodoBlockerStateActive
	}
	if r.CreatedAt.IsZero() {
		r.CreatedAt = time.Now().UTC()
	}
	if r.UpdatedAt.IsZero() {
		r.UpdatedAt = r.CreatedAt
	}
	if r.EdgeEpoch == 0 {
		r.EdgeEpoch = 1
	}
	m.blockers[r.ID] = r
	return &r
}

func (m *memBlockerStore) listFiltered(keep func(db.TodoBlockerRow) bool) []db.TodoBlockerRow {
	m.bmu.Lock()
	defer m.bmu.Unlock()
	var out []db.TodoBlockerRow
	for _, r := range m.blockers {
		if keep(r) {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b db.TodoBlockerRow) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return out
}

func (m *memBlockerStore) ListActiveTodoBlockers(_ context.Context) ([]db.TodoBlockerRow, error) {
	return m.listFiltered(func(r db.TodoBlockerRow) bool { return r.State == db.TodoBlockerStateActive }), nil
}

func (m *memBlockerStore) ListTodoReadinessBlockers(_ context.Context, todoIDs []string) ([]db.TodoBlockerRow, error) {
	return m.listFiltered(func(r db.TodoBlockerRow) bool {
		return slices.Contains(todoIDs, r.TodoID)
	}), nil
}

func (m *memBlockerStore) ListTodoBlockersByTodo(_ context.Context, todoID string) ([]db.TodoBlockerRow, error) {
	return m.listFiltered(func(r db.TodoBlockerRow) bool { return r.TodoID == todoID }), nil
}

func (m *memBlockerStore) ListActiveTodoBlockersByTarget(_ context.Context, targetRef string) ([]db.TodoBlockerRow, error) {
	want := strings.TrimSpace(targetRef)
	return m.listFiltered(func(r db.TodoBlockerRow) bool {
		return r.State == db.TodoBlockerStateActive && strings.EqualFold(r.TargetRef, want)
	}), nil
}

func (m *memBlockerStore) ResolveTodoBlocker(_ context.Context, id string, at time.Time) (*db.TodoBlockerRow, error) {
	m.bmu.Lock()
	defer m.bmu.Unlock()
	r, ok := m.blockers[id]
	if !ok || r.State != db.TodoBlockerStateActive {
		return nil, nil
	}
	r.State = db.TodoBlockerStateSatisfied
	r.ObservedAt = &at
	r.UpdatedAt = at
	if r.ResolvedAt == nil {
		t := at
		r.ResolvedAt = &t
	}
	m.blockers[id] = r
	cp := r
	return &cp, nil
}

func (m *memBlockerStore) CancelTodoBlocker(_ context.Context, id string, at time.Time) (*db.TodoBlockerRow, error) {
	m.bmu.Lock()
	defer m.bmu.Unlock()
	r, ok := m.blockers[id]
	if !ok || r.State != db.TodoBlockerStateActive {
		return nil, nil
	}
	r.State = db.TodoBlockerStateCancelled
	r.UpdatedAt = at
	if r.ResolvedAt == nil {
		t := at
		r.ResolvedAt = &t
	}
	m.blockers[id] = r
	cp := r
	return &cp, nil
}

func (m *memBlockerStore) IncrementTodoBlockerAttempts(_ context.Context, id string, at time.Time) (*db.TodoBlockerRow, error) {
	m.bmu.Lock()
	defer m.bmu.Unlock()
	r, ok := m.blockers[id]
	if !ok || r.State != db.TodoBlockerStateActive {
		return nil, nil
	}
	r.Attempts++
	r.UpdatedAt = at
	m.blockers[id] = r
	cp := r
	return &cp, nil
}

func setBlockersTodosV2Flag(t *testing.T, s *Service, want, expected bool) {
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

func TestTodosV2BlockersBypassWhenFlagOff(t *testing.T) {
	st := newMemBlockerStore()
	s, _ := newQuietServiceOn(t, st)
	ctx := context.Background()

	if s.settings(ctx).todosV2On() {
		t.Fatal("expected todos_v2 default to be false")
	}

	task, err := s.createTodo(ctx, "Wait on external PR", "", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}

	// addTodoBlocker must bypass with zero DB writes when todos_v2=false.
	row, err := s.AddTodoBlocker(ctx, task.ID, todoBlockerKindPRMerged, "https://github.com/example/repo/pull/50", "")
	if err != nil || row != nil {
		t.Fatalf("todos_v2=false addTodoBlocker = (%+v, %v), want (nil, nil)", row, err)
	}
	if active, _ := st.ListActiveTodoBlockers(ctx); len(active) != 0 {
		t.Fatalf("todos_v2=false wrote blockers to store: %+v", active)
	}

	// Even if a blocker already exists in storage, reconcilePersistedTodoBlockers and sharedActiveTodoBlockerGroups must bypass.
	_, _ = st.UpsertTodoBlocker(ctx, db.TodoBlockerRow{
		ID:        "blk_preexisting",
		TodoID:    task.ID,
		Kind:      todoBlockerKindPRMerged,
		TargetRef: "https://github.com/example/repo/pull/50",
	})
	woke := false
	s.setTodoBlockerUnblockedHook(func(_ context.Context, _ string) { woke = true })

	summary, err := s.reconcilePersistedTodoBlockers(ctx, "")
	if err != nil {
		t.Fatalf("reconcilePersistedTodoBlockers off: %v", err)
	}
	if len(summary.ResolvedIDs) != 0 || len(summary.UnblockedTodoIDs) != 0 || woke {
		t.Fatalf("todos_v2=false reconciled unexpectedly: summary=%+v woke=%v", summary, woke)
	}
	shared, err := s.sharedActiveTodoBlockerGroups(ctx)
	if err != nil || len(shared) != 0 {
		t.Fatalf("todos_v2=false sharedActiveTodoBlockerGroups = (%+v, %v), want empty", shared, err)
	}
}

func TestTodosV2BlockersExternalPRAutoWakeAndSharedAggregation(t *testing.T) {
	st := newMemBlockerStore()
	s, _ := newQuietServiceOn(t, st)
	setBlockersTodosV2Flag(t, s, true, false)
	ctx := context.Background()

	prereq, err := s.createTodo(ctx, "Upstream fix", "", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	todoA, err := s.createTodo(ctx, "Resume after PR merge", "", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	todoB, err := s.createTodo(ctx, "Resume after PR merge and prereq", "", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}

	prURL := "https://github.com/example/repo/pull/777"
	if _, err := st.UpsertTodoBlocker(ctx, db.TodoBlockerRow{
		ID:        "blk_a_pr",
		TodoID:    todoA.ID,
		Kind:      todoBlockerKindPRMerged,
		TargetRef: prURL,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertTodoBlocker(ctx, db.TodoBlockerRow{
		ID:        "blk_b_pr",
		TodoID:    todoB.ID,
		Kind:      todoBlockerKindPRMerged,
		TargetRef: prURL,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertTodoBlocker(ctx, db.TodoBlockerRow{
		ID:        "blk_b_dep",
		TodoID:    todoB.ID,
		Kind:      todoBlockerKindTodoDone,
		TargetRef: prereq.ID,
	}); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var wokeIDs []string
	s.setTodoBlockerUnblockedHook(func(_ context.Context, todoID string) {
		mu.Lock()
		wokeIDs = append(wokeIDs, todoID)
		mu.Unlock()
	})

	// While PR is open, nothing resolves and both todos aggregate under prURL.
	sum1, err := s.reconcilePersistedTodoBlockers(ctx, "")
	if err != nil {
		t.Fatalf("reconcile open: %v", err)
	}
	if len(sum1.ResolvedIDs) != 0 || len(sum1.UnblockedTodoIDs) != 0 {
		t.Fatalf("expected nothing resolved while PR open, got %+v", sum1)
	}
	if len(sum1.SharedGroups) != 1 || sum1.SharedGroups[0].TargetRef != prURL || sum1.SharedGroups[0].Count != 2 {
		t.Fatalf("expected shared blocker group on %s with count 2, got %+v", prURL, sum1.SharedGroups)
	}

	// A targeted observation resolves both PR edges and wakes only the ready to-do.
	sum2, err := s.reconcileTodoBlockersForPR(ctx, TodoPRStatus{URL: prURL, State: "merged", CheckedAt: time.Now()})
	if err != nil {
		t.Fatalf("reconcile merged PR: %v", err)
	}
	if !reflect.DeepEqual(sum2.ResolvedIDs, []string{"blk_a_pr", "blk_b_pr"}) {
		t.Fatalf("ResolvedIDs = %v, want [blk_a_pr blk_b_pr]", sum2.ResolvedIDs)
	}
	if !reflect.DeepEqual(sum2.UnblockedTodoIDs, []string{todoA.ID}) {
		t.Fatalf("UnblockedTodoIDs = %v, want [%s]", sum2.UnblockedTodoIDs, todoA.ID)
	}
	mu.Lock()
	gotWoke := append([]string(nil), wokeIDs...)
	mu.Unlock()
	if !reflect.DeepEqual(gotWoke, []string{todoA.ID}) {
		t.Fatalf("wokeIDs = %v, want [%s]", gotWoke, todoA.ID)
	}

	// Once prereq finishes, full sweep resolves blk_b_dep and wakes todoB.
	doneNow := time.Now().UTC()
	s.todos.mu.Lock()
	s.todos.todos[prereq.ID].DoneAt = &doneNow
	s.todos.mu.Unlock()
	sum3, err := s.reconcilePersistedTodoBlockers(ctx, "")
	if err != nil {
		t.Fatalf("reconcile prereq done: %v", err)
	}
	if !reflect.DeepEqual(sum3.ResolvedIDs, []string{"blk_b_dep"}) {
		t.Fatalf("ResolvedIDs = %v, want [blk_b_dep]", sum3.ResolvedIDs)
	}
	if !reflect.DeepEqual(sum3.UnblockedTodoIDs, []string{todoB.ID}) {
		t.Fatalf("UnblockedTodoIDs = %v, want [%s]", sum3.UnblockedTodoIDs, todoB.ID)
	}
}
