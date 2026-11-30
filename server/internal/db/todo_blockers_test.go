package db

import "testing"

func TestTodoTopologyMigrationImportsLegacyWaits(t *testing.T) {
	ctx := t.Context()
	url := freshDatabase(t)
	d, _ := tracedDB(t, url)
	d.sets = ManagerSet
	old := buildOf(t, func(version int64) bool { return version < 20261130121000 }, nil)
	if err := d.migrateFrom(ctx, old); err != nil {
		t.Fatal(err)
	}
	if _, err := d.pool.Exec(ctx, `
		INSERT INTO todos (id, title, after_ids)
		VALUES ('upstream', 'Build', '{}'), ('downstream', 'Publish', '{upstream}'),
		    ('after_only', 'Verify', '{upstream}'), ('reopened', 'Reopened build', '{}');
		UPDATE todos SET reopened_at = now() + interval '1 second' WHERE id = 'reopened';
		INSERT INTO todo_blockers (id, todo_id, kind, target_ref, state, resolved_at, wake_pending, condition_json)
		VALUES ('stage', 'downstream', 'todo_stage', 'upstream', 'active', NULL, false, '{"stage":"review"}'),
		    ('merged', 'downstream', 'external_pr', 'https://github.com/example/app/pull/12', 'resolved', now(), true, '{}'),
		    ('retired', 'downstream', 'merge_train', 'https://github.com/example/app/pull/13', 'resolved', now() + interval '1 minute', true, '{}'),
		    ('reopened-edge', 'after_only', 'todo_done', 'reopened', 'resolved', now(), true, '{}');
		INSERT INTO task_plans (id, conversation, state, tasks) VALUES
		('plan', 'main', 'started', '[{"todo_id":"downstream","queue":{},"blocked_by_pr":["https://github.com/example/app/pull/12","https://github.com/example/app/pull/14"]}]')
	`); err != nil {
		t.Fatal(err)
	}
	if err := d.migrate(ctx); err != nil {
		t.Fatal(err)
	}
	active, err := d.ListActiveTodoBlockers(ctx)
	if err != nil || len(active) != 4 {
		t.Fatalf("active waits = %+v, %v", active, err)
	}
	for _, row := range active {
		if row.ID == "reopened-edge" {
			if row.EdgeEpoch != 2 || row.ObservedAt != nil || row.WakePending {
				t.Fatalf("imported a stale settlement for a reopened upstream: %+v", row)
			}
			continue
		}
		if row.Kind == "todo_done" && (!row.LegacyAfter || row.TargetRef != "upstream") {
			t.Fatalf("After edge was not translated: %+v", row)
		}
	}
	rows, err := d.ListTodoBlockersByTodo(ctx, "downstream")
	if err != nil || len(rows) != 4 {
		t.Fatalf("migrated waits = %+v, %v", rows, err)
	}
	for _, row := range rows {
		switch row.ID {
		case "stage":
			if row.Kind != "todo_done" || row.ConditionJSON != `{"stage":"review"}` {
				t.Fatalf("legacy context was lost: %+v", row)
			}
		case "merged":
			if row.Kind != "pr_merged" || row.State != TodoBlockerStateSatisfied || row.ObservedAt == nil || !row.WakePending {
				t.Fatalf("merged fact was not preserved: %+v", row)
			}
		case "retired":
			if row.State != TodoBlockerStateCancelled || row.WakePending {
				t.Fatalf("legacy merge-train receipt can still wake: %+v", row)
			}
		}
	}
	wakes, err := d.PendingTodoBlockerWakes(ctx)
	if err != nil || len(wakes) != 1 || wakes[0].ID != "merged" {
		t.Fatalf("pending wakes = %+v, %v", wakes, err)
	}
	if err := d.DeleteTodo(ctx, "downstream"); err != nil {
		t.Fatal(err)
	}
	if rows, err := d.ListTodoBlockersByTodo(ctx, "downstream"); err != nil || len(rows) != 0 {
		t.Fatalf("deleted owner retained blockers: %+v, %v", rows, err)
	}
}
