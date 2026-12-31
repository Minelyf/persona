package fleetinventory_test

import (
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/fleetinventory"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestChangedOriginMachinesFindsTheConversationHostWithoutALinkedAgent(t *testing.T) {
	sessions := map[string]assistantwire.SessionView{
		"space-conv": {MachineID: "machine-a", SessionID: "space-conv"},
	}
	old := map[string]proto.WorkState{}
	next := map[string]proto.WorkState{"space-conv": {Running: 1}}
	got := fleetinventory.ChangedOriginMachines(old, next, sessions, "", "", "")
	if len(got) != 1 || got[0] != "machine-a" {
		t.Fatalf("changed machines = %v, want machine-a", got)
	}
	main := fleetinventory.ChangedOriginMachines(old, map[string]proto.WorkState{"main-conv": {Failed: 1}}, nil,
		"main-conv", "", "machine-b")
	if len(main) != 1 || main[0] != "machine-b" {
		t.Fatalf("main fallback machines = %v, want machine-b", main)
	}
}

func TestSupervisionRepublishesEvenWithIdenticalCounts(t *testing.T) {
	hosts := map[string]assistantwire.SessionView{"parent": {MachineID: "host"}}
	work := map[string]proto.WorkState{"parent": {Phase: proto.WorkBlocked}}
	for _, next := range []map[string]proto.WorkState{{"parent": {Phase: proto.WorkWorking}}, {}} {
		changed := fleetinventory.ChangedOriginMachines(work, next, hosts, "", "", "")
		if fleetinventory.SameOriginWork(work, next) || len(changed) != 1 || changed[0] != "host" {
			t.Fatalf("changed machines = %v", changed)
		}
	}
	base := proto.Session{Assistant: true, MachineID: "host", SessionID: "parent", Status: proto.StatusIdle, State: proto.StateIdle}
	rows := []proto.Session{base}
	fleetinventory.ProjectSupervision(rows, work, hosts)
	if rows[0].State != proto.StateWorking || !rows[0].BackgroundWaiting {
		t.Fatal("seen parent lost the wait")
	}
	for _, change := range []func(*proto.Session){
		func(s *proto.Session) { s.Assistant = false },
		func(s *proto.Session) { s.MachineID = "other" },
		func(s *proto.Session) { s.Status = proto.StatusDone; s.State = proto.StateUnread },
		func(s *proto.Session) { s.State = proto.StateNeedsYou },
		func(s *proto.Session) { s.TurnError = "failed" },
		func(s *proto.Session) { s.PendingInteractions = 1 },
		func(s *proto.Session) { s.Status = proto.StatusWorking; s.State = proto.StateWorking },
		func(s *proto.Session) { s.Status = proto.StatusOffline; s.State = proto.StateOffline },
	} {
		rows[0] = base
		change(&rows[0])
		state := rows[0].State
		fleetinventory.ProjectSupervision(rows, work, hosts)
		if rows[0].State != state || rows[0].BackgroundWorking || rows[0].BackgroundWaiting {
			t.Fatalf("overrode %s on %s: got state=%s bg=%v wait=%v", state, rows[0].MachineID, rows[0].State, rows[0].BackgroundWorking, rows[0].BackgroundWaiting)
		}
	}
	// Also verify WorkWorking does not overwrite StateUnread, while seen StatusDone projects to Working.
	workingWork := map[string]proto.WorkState{"parent": {Phase: proto.WorkWorking}}
	unread := proto.Session{Assistant: true, MachineID: "host", SessionID: "parent", Status: proto.StatusDone, State: proto.StateUnread}
	rows = []proto.Session{unread}
	fleetinventory.ProjectSupervision(rows, workingWork, hosts)
	if rows[0].State != proto.StateUnread || rows[0].BackgroundWorking || rows[0].BackgroundWaiting {
		t.Fatalf("WorkWorking overwrote unread: state=%s bg=%v wait=%v", rows[0].State, rows[0].BackgroundWorking, rows[0].BackgroundWaiting)
	}
	seenDone := proto.Session{Assistant: true, MachineID: "host", SessionID: "parent", Status: proto.StatusDone, State: proto.StateIdle}
	rows = []proto.Session{seenDone}
	fleetinventory.ProjectSupervision(rows, workingWork, hosts)
	if rows[0].State != proto.StateWorking || !rows[0].BackgroundWorking || rows[0].BackgroundWaiting {
		t.Fatalf("seen StatusDone did not project WorkWorking: state=%s bg=%v wait=%v", rows[0].State, rows[0].BackgroundWorking, rows[0].BackgroundWaiting)
	}
}
