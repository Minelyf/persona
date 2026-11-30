package db

import (
	"context"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	// TodoBlockerStateActive indicates a blocker edge is currently blocking its to-do.
	TodoBlockerStateActive = "active"
	// TodoBlockerStateSatisfied indicates the blocker condition was satisfied by ground-truth state.
	TodoBlockerStateSatisfied = "satisfied"
	// TodoBlockerStateCancelled indicates the blocker edge was explicitly cancelled.
	TodoBlockerStateCancelled = "cancelled"
)

// TodoBlockerRow persists one pull-based blocker edge for a to-do under todos_v2 (#15731).
type TodoBlockerRow struct {
	EdgeEpoch     int64
	ObservedAt    *time.Time
	LegacyAfter   bool
	WakePending   bool
	ID            string
	TodoID        string
	Kind          string
	TargetRef     string
	ConditionJSON string
	State         string
	Attempts      int
	CreatedAt     time.Time
	UpdatedAt     time.Time
	ResolvedAt    *time.Time
}

const TodoBlockerColumns = `id, todo_id, kind, target_ref, condition_json, state, attempts, created_at, updated_at, resolved_at, edge_epoch, observed_at, legacy_after, wake_pending`

func ScanTodoBlocker(row pgx.Row) (*TodoBlockerRow, error) {
	var r TodoBlockerRow
	err := row.Scan(
		&r.ID,
		&r.TodoID,
		&r.Kind,
		&r.TargetRef,
		&r.ConditionJSON,
		&r.State,
		&r.Attempts,
		&r.CreatedAt,
		&r.UpdatedAt,
		&r.ResolvedAt, &r.EdgeEpoch, &r.ObservedAt, &r.LegacyAfter, &r.WakePending,
	)
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func scanTodoBlockerRows(rows pgx.Rows) ([]TodoBlockerRow, error) {
	var out []TodoBlockerRow
	for rows.Next() {
		r, err := ScanTodoBlocker(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ListActiveTodoBlockers returns all active blocker edges ordered deterministically by creation time and id.
func (d *DB) ListActiveTodoBlockers(ctx context.Context) ([]TodoBlockerRow, error) {
	rows, err := d.pool.Query(ctx,
		`SELECT `+TodoBlockerColumns+` FROM todo_blockers WHERE state = $1 ORDER BY created_at ASC, id ASC`,
		TodoBlockerStateActive)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanTodoBlockerRows(rows)
}

// ListTodoReadinessBlockers reads the saved dependency graph for one list window.
func (d *DB) ListTodoReadinessBlockers(ctx context.Context, todoIDs []string) ([]TodoBlockerRow, error) {
	rows, err := d.pool.Query(ctx, `SELECT `+TodoBlockerColumns+` FROM todo_blockers
		WHERE todo_id = ANY($1)
		ORDER BY created_at ASC, id ASC`, todoIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanTodoBlockerRows(rows)
}

// ListTodoBlockersByTodo returns all blocker edges (any state) attached to todoID.
func (d *DB) ListTodoBlockersByTodo(ctx context.Context, todoID string) ([]TodoBlockerRow, error) {
	return listTodoBlockersByTodo(ctx, d.pool, todoID, false)
}

// ListTodoBlockersTx reads and locks the current bindings after their owning todo is locked.
func ListTodoBlockersTx(ctx context.Context, tx pgx.Tx, todoID string) ([]TodoBlockerRow, error) {
	return listTodoBlockersByTodo(ctx, tx, todoID, true)
}

func listTodoBlockersByTodo(ctx context.Context, q rowQuerier, todoID string, lock bool) ([]TodoBlockerRow, error) {
	query := `SELECT ` + TodoBlockerColumns + ` FROM todo_blockers WHERE todo_id = $1 ORDER BY created_at ASC, id ASC`
	if lock {
		query += ` FOR UPDATE`
	}
	rows, err := q.Query(ctx, query, strings.TrimSpace(todoID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanTodoBlockerRows(rows)
}

// ListActiveTodoBlockersByTarget returns all active blocker edges waiting on targetRef
// using case-insensitive matching so mixed-case PR URLs hit the event-driven fast path.
func (d *DB) ListActiveTodoBlockersByTarget(ctx context.Context, targetRef string) ([]TodoBlockerRow, error) {
	rows, err := d.pool.Query(ctx,
		`SELECT `+TodoBlockerColumns+` FROM todo_blockers WHERE LOWER(target_ref) = LOWER($1) AND state = $2 ORDER BY created_at ASC, id ASC`,
		strings.TrimSpace(targetRef), TodoBlockerStateActive)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanTodoBlockerRows(rows)
}

// ListTodoIncomingBlockersTx reads active to-do edges pointing to a merge source.
func ListTodoIncomingBlockersTx(ctx context.Context, tx pgx.Tx, target string) ([]TodoBlockerRow, error) {
	rows, err := tx.Query(ctx, `SELECT `+TodoBlockerColumns+` FROM todo_blockers
		WHERE kind = 'todo_done' AND state = 'active' AND target_ref = $1 ORDER BY id`, target)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanTodoBlockerRows(rows)
}

// PendingTodoBlockerWakes returns the newest live receipt per to-do.
func (d *DB) PendingTodoBlockerWakes(ctx context.Context) ([]TodoBlockerRow, error) {
	rows, err := d.pool.Query(ctx, `SELECT DISTINCT ON (todo_id) `+TodoBlockerColumns+`
		FROM todo_blockers WHERE wake_pending
		ORDER BY todo_id, resolved_at DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanTodoBlockerRows(rows)
}

// AckTodoBlockerWake retires this receipt and any earlier receipts for the same to-do.
func (d *DB) AckTodoBlockerWake(ctx context.Context, row TodoBlockerRow) error {
	_, err := d.pool.Exec(ctx, `UPDATE todo_blockers SET wake_pending = false
		WHERE todo_id = $1 AND wake_pending AND (resolved_at, id) <= ($2, $3) AND (id <> $3 OR edge_epoch = $4)`,
		row.TodoID, row.ResolvedAt, row.ID, row.EdgeEpoch)
	return err
}
