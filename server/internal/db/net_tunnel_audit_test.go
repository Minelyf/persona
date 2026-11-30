package db

import (
	"context"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/nodeproto"
)

// The tunnel audit is the manager's (#18406): a refusal is one finished row, an accepted tunnel an open row that is
// ended once; rows a stopped manager left open are cut when the next one starts; reads are newest first, all of them or
// one computer's (as either end).
func TestNetTunnelAudit(t *testing.T) {
	ctx := context.Background()
	d, err := Open(ctx, freshDatabase(t), ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	at := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	refusedAt := at.Add(time.Second)
	rows := []NetTunnelAudit{
		{ID: "n1", StartedAt: at, EndedAt: &refusedAt, FromMachine: "lab", ToMachine: "office", Port: 22,
			Via: string(nodeproto.NetViaSSHProxy), State: string(nodeproto.NetStateRefused), Code: string(nodeproto.NetCodeNotExposed),
			Error: "Port 22 is not exposed on office."},
		{ID: "n2", StartedAt: at.Add(time.Minute), FromMachine: "lab", ToMachine: "box", Port: 8080,
			Via: string(nodeproto.NetViaForward), State: string(nodeproto.NetStateOpen)},
		{ID: "n3", StartedAt: at.Add(2 * time.Minute), FromMachine: "box", ToMachine: "mini", Port: 5432,
			Via: string(nodeproto.NetViaSOCKS), State: string(nodeproto.NetStateOpen)},
	}
	for _, r := range rows {
		if err := d.AddNetTunnelAudit(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.AddNetTunnelAudit(ctx, NetTunnelAudit{ID: "n4"}); err == nil {
		t.Fatal("a row without machines and state was written")
	}
	// The table holds an open row with no end and every other row with one.
	if err := d.AddNetTunnelAudit(ctx, NetTunnelAudit{ID: "n5", FromMachine: "a", ToMachine: "b", State: string(nodeproto.NetStateRefused)}); err == nil {
		t.Fatal("a refusal without an end was written")
	}
	if err := d.AddNetTunnelAudit(ctx, NetTunnelAudit{ID: "n6", FromMachine: "a", ToMachine: "b", Port: 70000,
		State: string(nodeproto.NetStateOpen)}); err == nil {
		t.Fatal("a port outside 0-65535 was written")
	}

	endAt := at.Add(5 * time.Minute)
	ok, err := d.EndNetTunnelAudit(ctx, "n2", NetTunnelEnd{At: endAt, BytesOut: 1200, BytesIn: 34000, State: string(nodeproto.NetStateDone)})
	if err != nil || !ok {
		t.Fatalf("end n2: %v %v", ok, err)
	}
	if ok, err := d.EndNetTunnelAudit(ctx, "n2", NetTunnelEnd{State: string(nodeproto.NetStateCut)}); err != nil || ok {
		t.Fatalf("a second end of n2: %v %v", ok, err)
	}
	if _, err := d.EndNetTunnelAudit(ctx, "n3", NetTunnelEnd{State: string(nodeproto.NetStateOpen)}); err == nil {
		t.Fatal("ended a row as open")
	}

	n, err := d.CloseOpenNetTunnelAudits(ctx, at.Add(10*time.Minute), string(nodeproto.NetCutManagerRestart))
	if err != nil || n != 1 {
		t.Fatalf("closing the open rows: %d %v", n, err)
	}

	all, err := d.NetTunnelAudits(ctx, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 || all[0].ID != "n3" || all[1].ID != "n2" || all[2].ID != "n1" {
		t.Fatalf("all %+v", all)
	}
	if r := all[1]; r.State != string(nodeproto.NetStateDone) || r.BytesOut != 1200 || r.BytesIn != 34000 || r.EndedAt == nil ||
		!r.EndedAt.Equal(endAt) {
		t.Fatalf("n2 %+v", r)
	}
	if r := all[0]; r.State != string(nodeproto.NetStateCut) || r.Code != string(nodeproto.NetCutManagerRestart) || r.EndedAt == nil {
		t.Fatalf("n3 %+v", r)
	}
	if r := all[2]; r.State != string(nodeproto.NetStateRefused) || r.Code != string(nodeproto.NetCodeNotExposed) || r.EndedAt == nil ||
		!r.EndedAt.Equal(refusedAt) {
		t.Fatalf("n1 %+v", r)
	}

	lab, err := d.NetTunnelAudits(ctx, "lab", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(lab) != 2 || lab[0].ID != "n2" || lab[1].ID != "n1" {
		t.Fatalf("lab's %+v", lab)
	}
	mini, err := d.NetTunnelAudits(ctx, "mini", 1)
	if err != nil || len(mini) != 1 || mini[0].ID != "n3" {
		t.Fatalf("mini's %+v %v", mini, err)
	}
}
