package a2ahop

import (
	"context"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/proto"
)

// receiptRouteDeps answers only what a queued receipt's delivery asks before it can be sent: where the receipt goes,
// what session.get says there and what the node's own list says (#29537).
type receiptRouteDeps struct {
	Deps
	route  ReceiptRouteView
	listed map[Ref]bool // what session.get answers ok for; the node lists every session, so the probe never says absent
	asked  []Ref
}

func (d *receiptRouteDeps) ReceiptRoute(string, string) ReceiptRouteView { return d.route }

func (d *receiptRouteDeps) SessionNow(_ context.Context, machine, session string) (proto.Session, bool, error) {
	ref := Ref{Machine: machine, Session: session}
	d.asked = append(d.asked, ref)
	return proto.Session{MachineID: machine, SessionID: session}, d.listed[ref], nil
}

func (d *receiptRouteDeps) ProbeUnlistedSession(context.Context, string, string, bool) SessionPresenceView {
	return SessionPresenceView{Listed: true}
}

func receiptTask(waitingSince time.Time) *a2aTask {
	return &a2aTask{
		A2ARow: db.A2ARow{ID: "receipt-task", State: a2aComplete, SourceMachine: "mac", SourceSession: "segment-2",
			TargetMachine: "box", TargetSession: "worker"},
		TaskBody: a2aBody{Events: []a2aEvent{
			{ID: "m1", Kind: "message", Seq: 1, Delivery: a2aDelivered},
			{ID: "s2", Kind: "status", State: a2aComplete, Seq: 2, Delivery: a2aQueued, WaitingSince: waitingSince},
		}},
	}
}

// A receipt for a sender session.get hides while its node still lists it (a retired or deleted conversation's segment,
// or a row a hub deletion note hides) waits one confirmation window and then expires; it was requeued forever.
func TestA2AReceiptForHiddenSenderExpiresAfterWindow(t *testing.T) {
	for _, tc := range []struct {
		name  string
		since time.Time
		want  string
	}{{"fresh", time.Time{}, a2aQueued}, {"aged", time.Now().Add(-a2aConfirmFor - time.Minute), a2aExpired}} {
		t.Run(tc.name, func(t *testing.T) {
			deps := &receiptRouteDeps{route: ReceiptRouteView{Hidden: true}}
			st := &rapidMemStore{}
			eng := New(deps, &a2aWakeBook{NowFn: time.Now}, nil)
			task := receiptTask(tc.since)
			changed, err := eng.A2ADeliver(t.Context(), st, assistantwire.A2AConfig{}, task, 1, task.Source(), task.Target())
			if err != nil || !changed || st.updates != 1 {
				t.Fatalf("changed=%v err=%v updates=%d", changed, err, st.updates)
			}
			if e := task.Events[1]; e.Delivery != tc.want || e.WaitingSince.IsZero() {
				t.Fatalf("receipt %+v, want delivery %q with the wait started", e, tc.want)
			}
		})
	}
}

// A sender only listed by its node and not hidden keeps waiting for it as before: no clock starts.
func TestA2AReceiptForListedSenderKeepsWaiting(t *testing.T) {
	deps := &receiptRouteDeps{}
	st := &rapidMemStore{}
	eng := New(deps, &a2aWakeBook{NowFn: time.Now}, nil)
	task := receiptTask(time.Time{})
	changed, err := eng.A2ADeliver(t.Context(), st, assistantwire.A2AConfig{}, task, 1, task.Source(), task.Target())
	if err != nil || changed || st.updates != 0 || task.Events[1].Delivery != a2aQueued || !task.Events[1].WaitingSince.IsZero() {
		t.Fatalf("changed=%v err=%v updates=%d receipt=%+v", changed, err, st.updates, task.Events[1])
	}
}

// A receipt for a retired private segment asks session.get for the conversation's public root, which lists it, and
// a stale wait clock is cleared once the root answers.
func TestA2AReceiptForPrivateSegmentGoesToRoot(t *testing.T) {
	root := Ref{Machine: "mac", Session: "root-chat"}
	deps := &receiptRouteDeps{route: ReceiptRouteView{To: root}, listed: map[Ref]bool{root: true}}
	st := &rapidMemStore{}
	eng := New(deps, &a2aWakeBook{NowFn: time.Now}, nil)
	task := receiptTask(time.Now().Add(-time.Minute))
	changed, err := eng.A2ADeliver(t.Context(), st, assistantwire.A2AConfig{}, task, 1, task.Source(), task.Target())
	if err != nil || !changed || st.updates != 1 {
		t.Fatalf("changed=%v err=%v updates=%d", changed, err, st.updates)
	}
	if len(deps.asked) != 1 || deps.asked[0] != root {
		t.Fatalf("session.get asked %+v, want only the root %+v", deps.asked, root)
	}
	if e := task.Events[1]; e.Delivery != a2aQueued || !e.WaitingSince.IsZero() {
		t.Fatalf("receipt %+v, want queued with the wait cleared", e)
	}
}

// A finished task's receipts for a sender A2A no longer allows end after one window instead of staying queued.
func TestA2AExpireUnreachableReceipts(t *testing.T) {
	st := &rapidMemStore{}
	eng := New(nil, &a2aWakeBook{}, nil)
	task := receiptTask(time.Time{})
	task.Events = append(task.Events, a2aEvent{ID: "s3", Kind: "status", Seq: 3, Delivery: a2aSending, Attempted: time.Now().Add(-a2aConfirmFor - time.Second)})
	if err := eng.A2AExpireUnreachableReceipts(t.Context(), st, task); err != nil {
		t.Fatal(err)
	}
	if task.Events[1].Delivery != a2aQueued || task.Events[1].WaitingSince.IsZero() || task.Events[2].Delivery != a2aExpired || st.updates != 1 {
		t.Fatalf("first pass: %+v updates=%d", task.Events, st.updates)
	}
	if err := eng.A2AExpireUnreachableReceipts(t.Context(), st, task); err != nil || st.updates != 1 {
		t.Fatalf("a pass inside the window must not write: updates=%d err=%v", st.updates, err)
	}
	task.Events[1].WaitingSince = time.Now().Add(-a2aConfirmFor)
	if err := eng.A2AExpireUnreachableReceipts(t.Context(), st, task); err != nil {
		t.Fatal(err)
	}
	if task.Events[0].Delivery != a2aDelivered || task.Events[1].Delivery != a2aExpired || st.updates != 2 {
		t.Fatalf("aged pass: %+v updates=%d", task.Events, st.updates)
	}
}

// A hub deletion can hide the original row, but cannot override a live logical root.
func TestResolveReceiptRouteHubDeletion(t *testing.T) {
	lookup := func(machine, session string) (proto.Session, bool) {
		return proto.Session{MachineID: machine, SessionID: session}, true
	}
	deleted := func(machine string, row proto.Session) bool {
		return machine == "box" && row.SessionID == "sender"
	}
	unchanged := func(m, s string) (string, string, bool) { return m, s, false }
	if got := ResolveReceiptRoute("box", "sender", unchanged, lookup, deleted); got != (ReceiptRouteView{Hidden: true}) {
		t.Fatalf("hub-deleted sender route = %+v", got)
	}
	switched := func(string, string) (string, string, bool) { return "other", "root", false }
	if got := ResolveReceiptRoute("box", "sender", switched, lookup, deleted); got != (ReceiptRouteView{To: Ref{"other", "root"}}) {
		t.Fatalf("switched sender route = %+v", got)
	}
}
