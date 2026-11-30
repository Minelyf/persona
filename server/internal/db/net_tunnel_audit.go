package db

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// NetTunnelAudit is one row of net_tunnel_audit: one request for a tunnel between two of the user's computers that
// reached the manager (#18406, nodeproto.NetDial), refused or accepted. Machines, a port, times and byte counts only,
// never a byte of what went through. EndedAt is nil while State is nodeproto.NetStateOpen.
type NetTunnelAudit struct {
	ID          string     `json:"id"`
	StartedAt   time.Time  `json:"started_at"`
	EndedAt     *time.Time `json:"ended_at,omitempty"`
	FromMachine string     `json:"from_machine"`
	ToMachine   string     `json:"to_machine"`
	Port        int        `json:"port"`
	Via         string     `json:"via,omitempty"`
	BytesOut    int64      `json:"bytes_out"` // from FromMachine to ToMachine
	BytesIn     int64      `json:"bytes_in"`
	State       string     `json:"state"`
	Code        string     `json:"code,omitempty"`
	Error       string     `json:"error,omitempty"`
}

// NetTunnelEnd is how an open tunnel ended: when, the bytes each way, the state (done, cut or failed) and why.
type NetTunnelEnd struct {
	At       time.Time
	BytesOut int64
	BytesIn  int64
	State    string
	Code     string
	Error    string
}

const netTunnelColumns = `id, started_at, ended_at, from_machine, to_machine, port, via, bytes_out, bytes_in, state, code, error`

// AddNetTunnelAudit records one request: a refusal (State refused, EndedAt set) or a tunnel that opened (State open,
// no EndedAt). StartedAt zero is now.
func (d *DB) AddNetTunnelAudit(ctx context.Context, a NetTunnelAudit) error {
	if a.ID == "" || a.FromMachine == "" || a.ToMachine == "" || a.State == "" {
		return errors.New("net tunnel audit: id, machines and state are required")
	}
	if a.StartedAt.IsZero() {
		a.StartedAt = time.Now()
	}
	_, err := d.pool.Exec(ctx, `INSERT INTO net_tunnel_audit (`+netTunnelColumns+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
		a.ID, a.StartedAt, a.EndedAt, a.FromMachine, a.ToMachine, a.Port, a.Via, a.BytesOut, a.BytesIn, a.State, a.Code,
		a.Error)
	return err
}

// EndNetTunnelAudit records how open tunnel id ended; false when no open row has that id (it ended already, or
// never opened). End.At zero is now.
func (d *DB) EndNetTunnelAudit(ctx context.Context, id string, end NetTunnelEnd) (bool, error) {
	if id == "" || end.State == "" || end.State == "open" {
		return false, errors.New("net tunnel audit: an id and an end state are required")
	}
	if end.At.IsZero() {
		end.At = time.Now()
	}
	tag, err := d.pool.Exec(ctx, `UPDATE net_tunnel_audit SET ended_at = $2, bytes_out = $3, bytes_in = $4, state = $5,
		code = $6, error = $7 WHERE id = $1 AND state = 'open'`,
		id, end.At, end.BytesOut, end.BytesIn, end.State, end.Code, end.Error)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// CloseOpenNetTunnelAudits ends every row still open, as state cut with code (the manager that ran them stopped:
// nodeproto.NetCutManagerRestart), at at; how many it ended. A starting manager calls it before it bridges anything.
func (d *DB) CloseOpenNetTunnelAudits(ctx context.Context, at time.Time, code string) (int64, error) {
	if at.IsZero() {
		at = time.Now()
	}
	tag, err := d.pool.Exec(ctx, `UPDATE net_tunnel_audit SET ended_at = GREATEST($1, started_at), state = 'cut', code = $2
		WHERE state = 'open'`, at, code)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// NetTunnelAudits are the latest rows, newest first, at most limit (1–500; 100 when out of range), those where
// machine is either end when it is not "".
func (d *DB) NetTunnelAudits(ctx context.Context, machine string, limit int) ([]NetTunnelAudit, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := d.pool.Query(ctx, `SELECT `+netTunnelColumns+` FROM net_tunnel_audit
		WHERE $1 = '' OR from_machine = $1 OR to_machine = $1 ORDER BY started_at DESC, id LIMIT $2`, machine, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (NetTunnelAudit, error) {
		var a NetTunnelAudit
		err := r.Scan(&a.ID, &a.StartedAt, &a.EndedAt, &a.FromMachine, &a.ToMachine, &a.Port, &a.Via, &a.BytesOut,
			&a.BytesIn, &a.State, &a.Code, &a.Error)
		return a, err
	})
}
