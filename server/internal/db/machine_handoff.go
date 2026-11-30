package db

import (
	"context"
	"encoding/json"
	"time"
)

// PendingMachineHandoffs lists the durable jobs that still have work to do.
func (d *DB) PendingMachineHandoffs(ctx context.Context) ([]FeedRow, error) {
	rows, err := d.pool.Query(ctx, `SELECT id, conversation, at, kind, ref, body FROM assistant_feed
		WHERE kind = 'machine_handoff' AND body->>'state' = 'pending' ORDER BY at, id`)
	if err != nil {
		return nil, err
	}
	return scanFeed(rows)
}

// UpdateMachineHandoff advances the same feed item without changing its position. Only the worker
// that observed the current body may claim the next step or record its result.
func (d *DB) UpdateMachineHandoff(ctx context.Context, id string, before, after json.RawMessage, at time.Time) (bool, error) {
	tag, err := d.pool.Exec(ctx, `UPDATE assistant_feed SET body = $3, updated_at = $4
		WHERE id = $1 AND kind = 'machine_handoff' AND body = $2::jsonb`, id, []byte(before), []byte(after), at)
	return tag.RowsAffected() == 1, err
}
