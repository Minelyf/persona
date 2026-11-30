package topology_test

import (
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/todo/statestore"
	"github.com/nwverse/persona/server/internal/assistant/todo/topology"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/db/dbtest"
)

func TestMain(m *testing.M) { os.Exit(dbtest.Main(m)) }

func openTopology(t *testing.T, ids ...string) *db.DB {
	t.Helper()
	url := os.Getenv(dbtest.Env)
	if url == "" {
		t.Skip(dbtest.Env + " not set")
	}
	d, err := db.Open(t.Context(), url, db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	d.UseTodoState(statestore.Machine{})
	for _, id := range ids {
		at := time.Now().UTC()
		if err := d.CreateTodo(t.Context(), db.TodoRow{ID: id, Title: id, CreatedAt: at, UpdatedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func bindEdge(t *testing.T, d *db.DB, id, owner, kind, target string, at time.Time) db.TodoBlockerRow {
	t.Helper()
	ctx := t.Context()
	var stored *db.TodoBlockerRow
	if err := topology.Transact(ctx, d, at, func(w topology.Write) error {
		ids := []string{owner}
		if kind == topology.TodoDone {
			ids = append(ids, target)
		}
		if _, err := w.Lock(ctx, ids); err != nil {
			return err
		}
		var err error
		stored, err = w.Bind(ctx, db.TodoBlockerRow{ID: id, TodoID: owner, Kind: kind, TargetRef: target, ConditionJSON: "{}"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return *stored
}

func TestBlockerPostgresStaleFactAndConcurrentSettlement(t *testing.T) {
	ctx := t.Context()
	d := openTopology(t, "publish")
	at := time.Now().UTC().Truncate(time.Microsecond)
	edge := bindEdge(t, d, "release-check", "publish", topology.PRMerged, "https://github.com/example/app/pull/12", at)
	observe := func(edge db.TodoBlockerRow, observedAt time.Time) *db.TodoBlockerRow {
		var saved *db.TodoBlockerRow
		if err := topology.Transact(ctx, d, at.Add(time.Second), func(w topology.Write) error {
			var err error
			saved, err = w.Observe(ctx, edge, observedAt, nil)
			return err
		}); err != nil {
			t.Error(err)
		}
		return saved
	}
	if saved := observe(edge, at.Add(-time.Microsecond)); saved != nil {
		t.Fatalf("settled from a stale observation: %+v", saved)
	}

	var workers sync.WaitGroup
	var wins atomic.Int32
	start := make(chan struct{})
	for range 12 {
		workers.Go(func() {
			<-start
			if saved := observe(edge, at); saved != nil {
				if saved.State != db.TodoBlockerStateSatisfied || !saved.WakePending || saved.ObservedAt == nil || !saved.ObservedAt.Equal(at) {
					t.Errorf("satisfaction and its wake did not commit together: %+v", saved)
				}
				wins.Add(1)
			}
		})
	}
	close(start)
	workers.Wait()
	if wins.Load() != 1 {
		t.Fatalf("won %d settlements, want one", wins.Load())
	}
	wakes, err := d.PendingTodoBlockerWakes(ctx)
	if err != nil || len(wakes) != 1 || wakes[0].ID != edge.ID || wakes[0].EdgeEpoch != edge.EdgeEpoch {
		t.Fatalf("durable wake = %+v, %v", wakes, err)
	}
	if kept := bindEdge(t, d, "duplicate", edge.TodoID, edge.Kind, edge.TargetRef, at); kept.ID != edge.ID || kept.State != db.TodoBlockerStateSatisfied {
		t.Fatalf("an idempotent write replaced a satisfied binding: %+v", kept)
	}

	manual := bindEdge(t, d, "owner-check", "publish", topology.ManualWait, "Confirm the rollout", at)
	if err := topology.Transact(ctx, d, at, func(w topology.Write) error {
		if _, err := w.Lock(ctx, []string{manual.TodoID}); err != nil {
			return err
		}
		cancelled, err := w.Remove(ctx, manual, true)
		if err == nil && (cancelled == nil || cancelled.State != db.TodoBlockerStateCancelled) {
			t.Errorf("cancel did not settle the edge: %+v", cancelled)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if saved := observe(manual, at); saved != nil {
		t.Fatalf("a late observation overwrote cancellation: %+v", saved)
	}
	if fresh := bindEdge(t, d, "second-check", manual.TodoID, manual.Kind, manual.TargetRef, at); fresh.ID == manual.ID || fresh.State != db.TodoBlockerStateActive {
		t.Fatalf("a new wait reused a cancelled edge: %+v", fresh)
	}
}

func TestBlockerPostgresReopenInvalidatesThePreviousEpoch(t *testing.T) {
	ctx := t.Context()
	d := openTopology(t, "build", "verify", "deploy")
	at := time.Now().UTC().Truncate(time.Microsecond)
	done := true
	basis, err := d.EditTodo(ctx, "build", db.TodoEdit{Done: &done}, at)
	if err != nil {
		t.Fatal(err)
	}
	waiting := bindEdge(t, d, "verify-build", "verify", topology.TodoDone, "build", at)
	started := bindEdge(t, d, "deploy-build", "deploy", topology.TodoDone, "build", at)
	observe := func(edge db.TodoBlockerRow, at time.Time, basis *db.TodoRow) *db.TodoBlockerRow {
		t.Helper()
		var saved *db.TodoBlockerRow
		if err := topology.Transact(ctx, d, at, func(w topology.Write) error {
			var err error
			saved, err = w.Observe(ctx, edge, at, basis)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return saved
	}
	receipt := observe(waiting, at, basis)
	if receipt == nil || observe(started, at, basis) == nil {
		t.Fatal("expected both downstream edges to settle")
	}
	if err := d.StartTodoWork(ctx, "deploy"); err != nil {
		t.Fatal(err)
	}
	open := false
	if err := topology.Transact(ctx, d, at.Add(time.Second), func(w topology.Write) error {
		_, err := w.EditReopening(ctx, "build", db.TodoEdit{Done: &open}, nil)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	edges, err := d.ListTodoBlockersByTodo(ctx, "verify")
	if err != nil || len(edges) != 1 || edges[0].State != db.TodoBlockerStateActive ||
		edges[0].EdgeEpoch != waiting.EdgeEpoch+1 || edges[0].WakePending || edges[0].ObservedAt != nil {
		t.Fatalf("reopened edge = %+v, %v", edges, err)
	}
	if saved := observe(waiting, at.Add(2*time.Second), basis); saved != nil {
		t.Fatalf("stale round re-settled the wait: %+v", saved)
	}
	if saved := observe(edges[0], at.Add(2*time.Second), basis); saved != nil {
		t.Fatalf("stale upstream completion re-settled the wait: %+v", saved)
	}
	retained, err := d.ListTodoBlockersByTodo(ctx, "deploy")
	if err != nil || len(retained) != 1 || retained[0].State != db.TodoBlockerStateSatisfied || retained[0].EdgeEpoch != started.EdgeEpoch {
		t.Fatalf("reopening touched already-started work: %+v, %v", retained, err)
	}
	completedAgain := at.Add(3 * time.Second)
	basis, err = d.EditTodo(ctx, "build", db.TodoEdit{Done: &done}, completedAgain)
	if err != nil || observe(edges[0], completedAgain, basis) == nil {
		t.Fatalf("second completion did not settle the new round: %v", err)
	}
	if err := d.AckTodoBlockerWake(ctx, *receipt); err != nil {
		t.Fatal(err)
	}
	current, err := d.ListTodoBlockersByTodo(ctx, "verify")
	if err != nil || len(current) != 1 || !current[0].WakePending {
		t.Fatalf("an old receipt cleared the new round: %+v, %v", current, err)
	}
}

func TestBlockerPostgresConcurrentGraphChangesCannotCreateCycle(t *testing.T) {
	d := openTopology(t, "a", "b", "c", "d")
	ctx := t.Context()
	at := time.Now().UTC()
	bindEdge(t, d, "ab", "a", topology.TodoDone, "b", at)
	bindEdge(t, d, "cd", "c", topology.TodoDone, "d", at)

	var writers sync.WaitGroup
	start := make(chan struct{})
	var added atomic.Int32
	for _, ends := range [][2]string{{"b", "c"}, {"d", "a"}} {
		writers.Go(func() {
			<-start
			err := topology.TransactGraph(ctx, d, at, func(w topology.Write) error {
				if _, err := w.Lock(ctx, ends[:]); err != nil {
					return err
				}
				_, err := w.Bind(ctx, db.TodoBlockerRow{ID: ends[0] + ends[1], TodoID: ends[0],
					Kind: topology.TodoDone, TargetRef: ends[1], ConditionJSON: "{}"})
				return err
			})
			var conflict topology.Conflict
			switch {
			case err == nil:
				added.Add(1)
			case errors.As(err, &conflict):
			default:
				t.Error(err)
			}
		})
	}
	close(start)
	writers.Wait()
	if added.Load() != 1 {
		t.Fatalf("committed %d edits, want one", added.Load())
	}
}
