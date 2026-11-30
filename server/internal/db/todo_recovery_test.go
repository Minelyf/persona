package db

import (
	"context"
	"testing"
	"time"
)

func TestTodoRecoveryStateCRUD(t *testing.T) {
	d, ctx := open(t), context.Background()
	t0 := time.Date(2026, 11, 25, 16, 0, 0, 0, time.UTC)

	for _, id := range []string{"todo_rec_a", "todo_rec_b"} {
		if err := d.CreateTodo(ctx, TodoRow{
			ID:        id,
			Title:     "Supervised task " + id,
			CreatedAt: t0,
			UpdatedAt: t0,
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Missing row returns found=false, err=nil.
	if _, found, err := d.GetTodoRecoveryState(ctx, "todo_rec_a"); err != nil || found {
		t.Fatalf("expected missing recovery state, got found=%t err=%v", found, err)
	}

	// An older manager's original checkpoint remains readable and its upsert remains valid.
	if _, err := d.pool.Exec(ctx, `INSERT INTO todo_recovery_state (todo_id, machine_id, session_id, last_active_boot_epoch, updated_at)
		VALUES ('todo_rec_a', 'mac-1', 'sess-a1', 'boot-1', $1)
		ON CONFLICT (todo_id) DO UPDATE SET machine_id = EXCLUDED.machine_id, session_id = EXCLUDED.session_id,
			last_active_boot_epoch = EXCLUDED.last_active_boot_epoch, updated_at = EXCLUDED.updated_at`, t0); err != nil {
		t.Fatal(err)
	}
	if err := d.RecordTodoActiveCheckpoint(ctx, TodoRecoveryState{
		TodoID:              "todo_rec_b",
		MachineID:           "mac-2",
		SessionID:           "sess-b1",
		LastActiveBootEpoch: "boot-1",
		UpdatedAt:           t0.Add(time.Second),
	}); err != nil {
		t.Fatal(err)
	}

	// List returns deterministic ordering by updated_at ASC, todo_id ASC.
	list, err := d.ListTodoRecoveryStates(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].TodoID != "todo_rec_a" || list[1].TodoID != "todo_rec_b" {
		t.Fatalf("unexpected list order: %+v", list)
	}

	// Reserve an attempt against the legacy checkpoint and reject a second reservation from the same snapshot.
	t1 := t0.Add(2 * time.Minute)
	original := list[0]
	inc := original
	inc.RecoveryAttempts, inc.LastActiveBootEpoch, inc.LastRecoveredAt, inc.UpdatedAt = 1, "boot-2", &t1, t1
	if ok, err := d.UpdateTodoRecoveryState(ctx, original, inc); err != nil || !ok {
		t.Fatalf("reserve legacy attempt: updated=%t err=%v", ok, err)
	}
	if ok, err := d.UpdateTodoRecoveryState(ctx, original, inc); err != nil || ok {
		t.Fatalf("stale attempt reservation: updated=%t err=%v", ok, err)
	}

	// Refreshing a checkpoint preserves its own attempts. A same-machine sibling has a separate ledger.
	t2 := t0.Add(3 * time.Minute)
	refresh := original
	refresh.LastActiveBootEpoch, refresh.UpdatedAt = "boot-2", t2
	if err := d.RecordTodoActiveCheckpoint(ctx, refresh); err != nil {
		t.Fatal(err)
	}
	got, found, err := d.GetTodoRecoveryState(ctx, "todo_rec_a")
	if err != nil || !found || got.SessionID != "sess-a1" || got.RecoveryAttempts != 1 || got.LastRecoveredAt == nil || !got.LastRecoveredAt.Equal(t1) {
		t.Fatalf("checkpoint refresh did not preserve attempts: %+v found=%t err=%v", got, found, err)
	}

	sibling := refresh
	sibling.SessionID = "sess-a2"
	if err := d.RecordTodoActiveCheckpoint(ctx, sibling); err != nil {
		t.Fatal(err)
	}
	list, err = d.ListTodoRecoveryStates(ctx)
	if err != nil || len(list) != 3 || list[1].SessionID != "sess-a1" || list[1].RecoveryAttempts != 1 ||
		list[2].SessionID != "sess-a2" || list[2].RecoveryAttempts != 0 {
		t.Fatalf("expected separate recovery state for both siblings: %+v err=%v", list, err)
	}
	reserved := sibling
	reserved.RecoveryAttempts, reserved.LastRecoveredAt = 1, &t2
	if ok, err := d.UpdateTodoRecoveryState(ctx, sibling, reserved); err != nil || !ok {
		t.Fatalf("reserve sibling attempt: updated=%t err=%v", ok, err)
	}
	if ok, err := d.UpdateTodoRecoveryState(ctx, reserved, sibling); err != nil || !ok {
		t.Fatalf("refund sibling attempt: updated=%t err=%v", ok, err)
	}
	got, found, err = d.GetTodoRecoveryState(ctx, "todo_rec_a")
	if err != nil || !found || got.SessionID != "sess-a2" || got.RecoveryAttempts != 0 || got.LastRecoveredAt != nil {
		t.Fatalf("sibling refund did not restore its checkpoint: %+v found=%t err=%v", got, found, err)
	}

	// Reset clears attempts and last_recovered_at.
	t3 := t0.Add(4 * time.Minute)
	if err := d.ResetTodoRecoveryState(ctx, "todo_rec_a", t3); err != nil {
		t.Fatal(err)
	}
	list, err = d.ListTodoRecoveryStates(ctx)
	if err != nil || len(list) != 3 {
		t.Fatalf("list after resetting task: %+v err=%v", list, err)
	}
	for _, row := range list {
		if row.RecoveryAttempts != 0 || row.LastRecoveredAt != nil {
			t.Errorf("expected reset attempts=0 and nil last_recovered_at, got %+v", row)
		}
	}

	// Explicit delete removes the row.
	if err := d.DeleteTodoRecoveryState(ctx, "todo_rec_a"); err != nil {
		t.Fatal(err)
	}
	if _, found, err := d.GetTodoRecoveryState(ctx, "todo_rec_a"); err != nil || found {
		t.Fatalf("expected deleted row to be absent, found=%t err=%v", found, err)
	}

	// Deleting parent todo cascades to todo_recovery_state.
	if err := d.DeleteTodo(ctx, "todo_rec_b"); err != nil {
		t.Fatal(err)
	}
	if _, found, err := d.GetTodoRecoveryState(ctx, "todo_rec_b"); err != nil || found {
		t.Fatalf("expected cascade delete to remove recovery row, found=%t err=%v", found, err)
	}
}

func TestTodoRecoveryLegacyCheckpointDoesNotMoveAnIntent(t *testing.T) {
	d, ctx := open(t), t.Context()
	const id = "todo_legacy_checkpoint"
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := d.CreateTodo(ctx, TodoRow{ID: id, Title: "Track recovery checkpoints", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.pool.Exec(ctx, `INSERT INTO todo_recovery_state (todo_id, machine_id, session_id, last_active_boot_epoch)
		VALUES ($1, 'worker', 'original', 'older-boot')`, id); err != nil {
		t.Fatal(err)
	}
	if err := d.RecordTodoActiveCheckpoint(ctx, TodoRecoveryState{
		TodoID: id, MachineID: "worker", SessionID: "sibling", LastActiveBootEpoch: "sibling-boot", UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	rows, err := d.ListTodoRecoveryStates(ctx)
	if err != nil || len(rows) != 2 {
		t.Fatalf("legacy and sibling checkpoints = %+v, %v", rows, err)
	}
	for _, row := range rows {
		reserved := row
		reserved.InterruptEpoch, reserved.OperationID = "interruption", "operation-"+row.SessionID
		if ok, err := d.UpdateTodoRecoveryState(ctx, row, reserved); err != nil || !ok {
			t.Fatalf("persist intent on %s: %t, %v", row.SessionID, ok, err)
		}
	}
	// An older manager can replace its single row without knowing about any delivery fields.
	if _, err := d.pool.Exec(ctx, `UPDATE todo_recovery_state SET session_id = 'replacement',
		last_active_boot_epoch = 'rollback-boot' WHERE todo_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	rows, err = d.ListTodoRecoveryStates(ctx)
	if err != nil || len(rows) != 2 {
		t.Fatalf("checkpoints after legacy write = %+v, %v", rows, err)
	}
	for _, row := range rows {
		switch row.SessionID {
		case "replacement":
			if row.LastActiveBootEpoch != "rollback-boot" || row.OperationID != "" || row.InterruptEpoch != "" {
				t.Errorf("legacy writer moved an unrelated intent: %+v", row)
			}
		case "sibling":
			if row.LastActiveBootEpoch != "sibling-boot" || row.OperationID != "operation-sibling" || row.InterruptEpoch != "interruption" {
				t.Errorf("legacy writer altered the sibling intent: %+v", row)
			}
		default:
			t.Errorf("unexpected checkpoint: %+v", row)
		}
	}
}
