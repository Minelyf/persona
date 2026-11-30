package db

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// TodoRecoveryState persists the latest active supervised run checkpoint and bounded
// restart recovery attempt counter for one linked session under a to-do (#18343).
type TodoRecoveryState struct {
	TodoID              string
	MachineID           string
	SessionID           string
	LastActiveBootEpoch string
	RecoveryAttempts    int
	LastRecoveredAt     *time.Time
	UpdatedAt           time.Time
	InterruptEpoch      string
	OperationID         string // nonempty until this interruption's delivery is settled
	ReportReason        string // nonempty for an intent to report to supervision
}

const todoRecoveryColumns = `todo_id, machine_id, session_id, last_active_boot_epoch,
	recovery_attempts, last_recovered_at, updated_at, interrupt_epoch, operation_id, report_reason`

// An older manager can move its single checkpoint to a session with a separate row.
// Prefer its checkpoint for that session, and read the other sessions independently.
const todoRecoveryCheckpoints = `(
	SELECT ` + todoRecoveryColumns + ` FROM todo_recovery_state
	UNION ALL
	SELECT ` + todoRecoveryColumns + ` FROM todo_recovery_session_state s
	WHERE NOT EXISTS (
		SELECT 1 FROM todo_recovery_state l
		WHERE (l.todo_id, l.machine_id, l.session_id) = (s.todo_id, s.machine_id, s.session_id)
	)
) AS checkpoints`

// RecordTodoActiveCheckpoint upserts the active supervised run checkpoint for a linked session.
// Existing recovery_attempts and last_recovered_at are preserved when updating an existing row.
func (d *DB) RecordTodoActiveCheckpoint(ctx context.Context, row TodoRecoveryState) error {
	row.TodoID = strings.TrimSpace(row.TodoID)
	row.MachineID = strings.TrimSpace(row.MachineID)
	row.SessionID = strings.TrimSpace(row.SessionID)
	row.LastActiveBootEpoch = strings.TrimSpace(row.LastActiveBootEpoch)
	if row.TodoID == "" || row.MachineID == "" || row.SessionID == "" || row.LastActiveBootEpoch == "" {
		return errors.New("todo recovery checkpoint requires todo_id, machine_id, session_id and last_active_boot_epoch")
	}
	if row.RecoveryAttempts < 0 {
		row.RecoveryAttempts = 0
	}
	if row.UpdatedAt.IsZero() {
		row.UpdatedAt = time.Now().UTC()
	}
	_, err := d.pool.Exec(ctx, `WITH legacy AS (
		INSERT INTO todo_recovery_state
			(todo_id, machine_id, session_id, last_active_boot_epoch, recovery_attempts, last_recovered_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (todo_id) DO UPDATE SET
			last_active_boot_epoch = EXCLUDED.last_active_boot_epoch,
			updated_at = EXCLUDED.updated_at
		WHERE (todo_recovery_state.machine_id, todo_recovery_state.session_id) = (EXCLUDED.machine_id, EXCLUDED.session_id)
		RETURNING 1
	)
	INSERT INTO todo_recovery_session_state
		(todo_id, machine_id, session_id, last_active_boot_epoch, recovery_attempts, last_recovered_at, updated_at)
	SELECT $1, $2, $3, $4, $5, $6, $7 WHERE NOT EXISTS (SELECT 1 FROM legacy)
	ON CONFLICT (todo_id, machine_id, session_id) DO UPDATE SET
			last_active_boot_epoch = EXCLUDED.last_active_boot_epoch,
			updated_at = EXCLUDED.updated_at`,
		row.TodoID, row.MachineID, row.SessionID, row.LastActiveBootEpoch,
		row.RecoveryAttempts, row.LastRecoveredAt, row.UpdatedAt.UTC())
	return err
}

// GetTodoRecoveryState returns the latest checkpoint for the task's diagnostic trace.
func (d *DB) GetTodoRecoveryState(ctx context.Context, todoID string) (TodoRecoveryState, bool, error) {
	todoID = strings.TrimSpace(todoID)
	if todoID == "" {
		return TodoRecoveryState{}, false, nil
	}
	var row TodoRecoveryState
	err := d.pool.QueryRow(ctx, `SELECT `+todoRecoveryColumns+`
		FROM `+todoRecoveryCheckpoints+` WHERE todo_id = $1
		ORDER BY updated_at DESC, machine_id DESC, session_id DESC LIMIT 1`, todoID).Scan(
		&row.TodoID, &row.MachineID, &row.SessionID, &row.LastActiveBootEpoch,
		&row.RecoveryAttempts, &row.LastRecoveredAt, &row.UpdatedAt, &row.InterruptEpoch, &row.OperationID, &row.ReportReason)
	if errors.Is(err, pgx.ErrNoRows) {
		return TodoRecoveryState{}, false, nil
	}
	if err != nil {
		return TodoRecoveryState{}, false, err
	}
	return row, true, nil
}

// ListTodoRecoveryStates returns all persisted restart recovery checkpoints ordered deterministically.
func (d *DB) ListTodoRecoveryStates(ctx context.Context) ([]TodoRecoveryState, error) {
	rows, err := d.pool.Query(ctx, `SELECT `+todoRecoveryColumns+` FROM `+todoRecoveryCheckpoints+`
		ORDER BY updated_at, todo_id, machine_id, session_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TodoRecoveryState
	for rows.Next() {
		var r TodoRecoveryState
		if err := rows.Scan(
			&r.TodoID, &r.MachineID, &r.SessionID, &r.LastActiveBootEpoch,
			&r.RecoveryAttempts, &r.LastRecoveredAt, &r.UpdatedAt, &r.InterruptEpoch, &r.OperationID, &r.ReportReason); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// UpdateTodoRecoveryState compares the interruption and attempt ledger when reserving or settling a delivery.
// A periodic checkpoint refresh in the same boot does not invalidate the intent.
func (d *DB) UpdateTodoRecoveryState(ctx context.Context, before, after TodoRecoveryState) (bool, error) {
	const change = `
		SET last_active_boot_epoch = $10, recovery_attempts = $11, last_recovered_at = $12,
			updated_at = GREATEST(updated_at, $13), interrupt_epoch = $14, operation_id = $15, report_reason = $16
		WHERE (todo_id, machine_id, session_id) = ($1, $2, $3)
			AND last_active_boot_epoch = $4 AND recovery_attempts = $5 AND last_recovered_at IS NOT DISTINCT FROM $6
			AND (interrupt_epoch, operation_id, report_reason) = ($7, $8, $9)`
	var updated bool
	err := d.pool.QueryRow(ctx, `WITH legacy AS (
		UPDATE todo_recovery_state`+change+` RETURNING 1
	), additional AS (
		UPDATE todo_recovery_session_state`+change+`
		AND NOT EXISTS (
			SELECT 1 FROM todo_recovery_state
			WHERE (todo_id, machine_id, session_id) = ($1, $2, $3)
		)
		RETURNING 1
	)
	SELECT EXISTS (SELECT 1 FROM legacy) OR EXISTS (SELECT 1 FROM additional)`,
		before.TodoID, before.MachineID, before.SessionID, before.LastActiveBootEpoch, before.RecoveryAttempts, before.LastRecoveredAt,
		before.InterruptEpoch, before.OperationID, before.ReportReason,
		after.LastActiveBootEpoch, after.RecoveryAttempts, after.LastRecoveredAt, after.UpdatedAt.UTC(),
		after.InterruptEpoch, after.OperationID, after.ReportReason).Scan(&updated)
	return updated, err
}

// WithTodoRecoverySweep serializes dispatch across overlapping manager processes. The lock owns no
// checkpoint writes, so the intent commits before the RPC and survives the connection that owns the lock.
func (d *DB) WithTodoRecoverySweep(ctx context.Context, sweep func() error) error {
	return pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		var locked bool
		err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended('persona.todo_recovery', 0))`).Scan(&locked)
		if err != nil || !locked {
			return err
		}
		return sweep()
	})
}

// ResetTodoRecoveryState resets recovery_attempts to 0 and clears last_recovered_at when a task
// resumes normal progress or completes.
func (d *DB) ResetTodoRecoveryState(ctx context.Context, todoID string, at time.Time) error {
	todoID = strings.TrimSpace(todoID)
	if todoID == "" {
		return nil
	}
	if at.IsZero() {
		at = time.Now().UTC()
	}
	const reset = ` SET recovery_attempts = 0, last_recovered_at = NULL, operation_id = '', report_reason = '',
		updated_at = $2 WHERE todo_id = $1`
	_, err := d.pool.Exec(ctx, `WITH legacy AS (UPDATE todo_recovery_state`+reset+`)
		UPDATE todo_recovery_session_state`+reset, todoID, at.UTC())
	return err
}

// DeleteTodoRecoveryState removes the persisted restart recovery state for todoID.
func (d *DB) DeleteTodoRecoveryState(ctx context.Context, todoID string) error {
	todoID = strings.TrimSpace(todoID)
	if todoID == "" {
		return nil
	}
	_, err := d.pool.Exec(ctx, `WITH legacy AS (DELETE FROM todo_recovery_state WHERE todo_id = $1)
		DELETE FROM todo_recovery_session_state WHERE todo_id = $1`, todoID)
	return err
}
