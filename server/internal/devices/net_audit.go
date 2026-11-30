package devices

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/apierr"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/nodeproto"
	"github.com/nwverse/persona/server/internal/rpc"
)

// Tunnel audit persistence, logging, net.audit RPC and GET /api/v1/net/audit HTTP handler (#18406).

// netTunnelAuditStore keeps the tunnel audit (db.DB); a store without it leaves only the log line.
type netTunnelAuditStore interface {
	AddNetTunnelAudit(ctx context.Context, a db.NetTunnelAudit) error
	EndNetTunnelAudit(ctx context.Context, id string, end db.NetTunnelEnd) (bool, error)
	CloseOpenNetTunnelAudits(ctx context.Context, at time.Time, code string) (int64, error)
	NetTunnelAudits(ctx context.Context, machine string, limit int) ([]db.NetTunnelAudit, error)
}

var _ netTunnelAuditStore = (*db.DB)(nil)

func (d *Devices) netAuditStore() netTunnelAuditStore {
	st, _ := d.opts.Store.(netTunnelAuditStore)
	return st
}

// closeOpenNetTunnels ends any open rows a stopped manager left behind before this manager bridges anything.
func (d *Devices) closeOpenNetTunnels(ctx context.Context) {
	st := d.netAuditStore()
	if st == nil {
		return
	}
	sctx, cancel := context.WithTimeout(ctx, nodeStoreWait)
	defer cancel()
	n, err := st.CloseOpenNetTunnelAudits(sctx, time.Now().UTC(), string(nodeproto.NetCutManagerRestart))
	if err != nil {
		d.logf("net: close open tunnel audits: %v", err)
		return
	}
	if n > 0 {
		d.logf("net: closed %d open tunnel audit row(s) from before restart", n)
	}
}

// netCutMessage returns a concise English sentence describing why the manager cut a tunnel.
func netCutMessage(code nodeproto.NetCode) string {
	switch code {
	case nodeproto.NetCodePending:
		return "Tunnel cut because a computer is waiting to be confirmed."
	case nodeproto.NetCutRemoved:
		return "Tunnel cut because a computer was removed from the configuration."
	case nodeproto.NetCutCredentialRevoked:
		return "Tunnel cut because a computer's link credential was revoked."
	case nodeproto.NetCodeOffline:
		return "Tunnel cut because a computer went offline."
	case nodeproto.NetCodeNotExposed:
		return "Tunnel cut because the port is no longer exposed."
	case nodeproto.NetCutManagerRestart:
		return "Tunnel cut because the manager restarted."
	default:
		if code != "" {
			return "Tunnel cut (" + string(code) + ")."
		}
		return "Tunnel cut by the manager."
	}
}

func (d *Devices) netWriteRefusedAudit(m *Machine, id nodeproto.NetTunnelID, fromMachine, toMachine string, port int, via nodeproto.NetVia, code nodeproto.NetCode, msg string) {
	now := time.Now().UTC()
	row := db.NetTunnelAudit{
		ID:          string(id),
		StartedAt:   now,
		EndedAt:     &now,
		FromMachine: fromMachine,
		ToMachine:   toMachine,
		Port:        port,
		Via:         string(via),
		State:       string(nodeproto.NetStateRefused),
		Code:        string(code),
		Error:       msg,
	}
	viaLabel := string(via)
	if viaLabel == "" {
		viaLabel = "-"
	}
	d.logf("net: tunnel %s %s -> %s:%d via %s: %s %s (0/0 bytes, 0s) %s",
		row.ID, row.FromMachine, row.ToMachine, row.Port, viaLabel, row.State, row.Code, row.Error)
	st := d.netAuditStore()
	if st == nil {
		return
	}
	sctx, cancel := m.storeCtx()
	defer cancel()
	if err := st.AddNetTunnelAudit(sctx, row); err != nil {
		d.logf("net: tunnel %s: the refused audit row was not written: %v", row.ID, err)
	}
}

func (d *Devices) netWriteOpenAudit(m *Machine, tun *netTunnel) {
	st := d.netAuditStore()
	if st == nil {
		return
	}
	row := db.NetTunnelAudit{
		ID:          string(tun.id),
		StartedAt:   tun.startedAt,
		FromMachine: tun.fromMachine,
		ToMachine:   tun.toMachine,
		Port:        tun.port,
		Via:         string(tun.via),
		State:       string(nodeproto.NetStateOpen),
	}
	sctx, cancel := m.storeCtx()
	defer cancel()
	if err := st.AddNetTunnelAudit(sctx, row); err != nil {
		d.logf("net: tunnel %s: the open audit row was not written: %v", row.ID, err)
	}
}

func (d *Devices) netEndAudit(end netAuditEnd) {
	dur := end.endAt.Sub(end.startedAt)
	if dur < 0 {
		dur = 0
	}
	viaLabel := string(end.via)
	if viaLabel == "" {
		viaLabel = "-"
	}
	if end.code != "" {
		d.logf("net: tunnel %s %s -> %s:%d via %s: %s %s (%d/%d bytes, %s)",
			end.id, end.fromMachine, end.toMachine, end.port, viaLabel, end.state, end.code,
			end.bytesOut, end.bytesIn, dur.Round(time.Millisecond))
	} else {
		d.logf("net: tunnel %s %s -> %s:%d via %s: %s (%d/%d bytes, %s)",
			end.id, end.fromMachine, end.toMachine, end.port, viaLabel, end.state,
			end.bytesOut, end.bytesIn, dur.Round(time.Millisecond))
	}
	st := d.netAuditStore()
	if st == nil {
		return
	}
	sctx, cancel := context.WithTimeout(context.Background(), nodeStoreWait)
	defer cancel()
	_, err := st.EndNetTunnelAudit(sctx, string(end.id), db.NetTunnelEnd{
		At:       end.endAt,
		BytesOut: end.bytesOut,
		BytesIn:  end.bytesIn,
		State:    string(end.state),
		Code:     string(end.code),
		Error:    end.errMsg,
	})
	if err != nil {
		d.logf("net: tunnel %s: the end audit row was not written: %v", end.id, err)
	}
}

func netAuditRow(a db.NetTunnelAudit) nodeproto.NetAuditRow {
	row := nodeproto.NetAuditRow{
		ID:          nodeproto.NetTunnelID(a.ID),
		StartedAt:   a.StartedAt.UTC().Format(time.RFC3339),
		FromMachine: nodeproto.NetMachineID(a.FromMachine),
		ToMachine:   nodeproto.NetMachineID(a.ToMachine),
		Port:        a.Port,
		Via:         nodeproto.NetVia(a.Via),
		BytesOut:    a.BytesOut,
		BytesIn:     a.BytesIn,
		State:       nodeproto.NetState(a.State),
	}
	if a.EndedAt != nil {
		row.EndedAt = a.EndedAt.UTC().Format(time.RFC3339)
	}
	if row.State != nodeproto.NetStateOpen && row.State != nodeproto.NetStateDone && (a.Code != "" || a.Error != "") {
		msg := a.Error
		if msg == "" && row.State == nodeproto.NetStateCut {
			msg = netCutMessage(nodeproto.NetCode(a.Code))
		}
		row.Failure = &nodeproto.NetFailure{
			Code:    nodeproto.NetCode(a.Code),
			Message: msg,
		}
	}
	return row
}

func (d *Devices) readNetAudit(ctx context.Context, machine string, limit int) (nodeproto.NetAudit, error) {
	out := nodeproto.NetAudit{Rows: []nodeproto.NetAuditRow{}}
	st := d.netAuditStore()
	if st == nil {
		return out, nil
	}
	if limit <= 0 || limit > nodeproto.NetAuditMostRows {
		limit = nodeproto.NetAuditDefaultRows
	}
	sctx, cancel := context.WithTimeout(ctx, nodeStoreWait)
	defer cancel()
	rows, err := st.NetTunnelAudits(sctx, machine, limit)
	if err != nil {
		return out, err
	}
	out.Rows = make([]nodeproto.NetAuditRow, 0, len(rows))
	for _, r := range rows {
		out.Rows = append(out.Rows, netAuditRow(r))
	}
	return out, nil
}

// onNetAudit answers a computer's net.audit request with the audit rows where it is either end.
func (m *Machine) onNetAudit(ctx context.Context, params json.RawMessage) (any, error) {
	var req nodeproto.NetAuditQuery
	if len(params) > 0 && string(params) != "null" {
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &rpc.Error{Code: string(nodeproto.NetCodeBadRequest), Message: "The net.audit request is malformed."}
		}
	}
	fromResolved := m.d.machineByID(m.cfg.ID)
	machineID := m.cfg.ID
	if fromResolved != nil {
		machineID = fromResolved.cfg.ID
	}
	out, err := m.d.readNetAudit(ctx, machineID, req.Limit)
	if err != nil {
		return nil, &rpc.Error{Code: string(nodeproto.NetCodeFailed), Message: "Failed to read tunnel audit: " + err.Error()}
	}
	return out, nil
}

// getNetAudit answers GET /api/v1/net/audit?machine=&limit= with nodeproto.NetAudit. Only a full device may read it.
func (d *Devices) getNetAudit(w http.ResponseWriter, r *http.Request) {
	if !fullRole(r) {
		writeErr(w, http.StatusForbidden, errors.New("only a signed-in device can read the tunnel audit"))
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	machine := strings.TrimSpace(r.URL.Query().Get("machine"))
	if machine != "" {
		machine = d.Canonical(machine)
	}
	out, err := d.readNetAudit(r.Context(), machine, limit)
	if err != nil {
		apierr.Call(w, err)
		return
	}
	writeJSON(w, out)
}
