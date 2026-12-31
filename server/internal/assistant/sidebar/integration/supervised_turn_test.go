package integration_test

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistant/task/stages"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/devices"
	"github.com/nwverse/persona/server/internal/modapi"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestSupervisedTurnSnapshotAndResync(t *testing.T) {
	ctx := t.Context()
	now := time.Now().UTC()
	reopenedAt := now.Add(-time.Minute)
	earlier := now.Add(-10 * time.Minute)
	store := newDirectionTreeStore(t, assistant.Settings{MachineID: "box", MainMachineID: "box", Main: "main"})
	store.todos = []db.TodoRow{
		{ID: "live", Title: "Check document", Origin: "parent", CreatedAt: now, UpdatedAt: now},
		{ID: "closed", Title: "Earlier attempt", Origin: "parent", CreatedAt: now, UpdatedAt: now, DoneAt: &now, DoneBy: db.DoneByCancelled},
		{ID: "unstarted", Title: "Check later", Origin: "idle", Priority: "low", CreatedAt: now, UpdatedAt: now},
		{ID: "unlinked", Title: "Earlier work", Origin: "released", CreatedAt: now, UpdatedAt: now},
		{ID: "check", Title: "Optional verify", Origin: "check_only", CreatedAt: now, UpdatedAt: now},
		{ID: "decide", Title: "Owner decision", Origin: "decide_only", CreatedAt: now, UpdatedAt: now},
		{ID: "parked_t", Title: "Parked wait", Origin: "parked_conv", CreatedAt: now, UpdatedAt: now},
		{ID: "returned_t", Title: "Returned decision", Origin: "returned_conv", CreatedAt: earlier, UpdatedAt: now},
		{ID: "reopened_t", Title: "Reopened task", Origin: "reopened_conv", CreatedAt: earlier, UpdatedAt: now, ReopenedAt: &reopenedAt},
	}
	store.supervision = []db.TodoSupervisionRow{
		{TodoID: "live", Supervisor: "parent"},
		{TodoID: "closed", Supervisor: "parent", State: "cancelled"},
		{TodoID: "unstarted", Supervisor: "idle"},
		{TodoID: "unlinked", Supervisor: "released"},
		{TodoID: "check", Supervisor: "check_only", State: "user_check"},
		{TodoID: "decide", Supervisor: "decide_only", State: "needs_user", Reviews: []byte(`[{"verdict":"needs_user","reason":"Pick one"}]`)},
		{TodoID: "parked_t", Supervisor: "parked_conv", State: "parked", Reviews: []byte(`[{"verdict":"parked","reason":"waiting on CI","waiting_on":"external_event"}]`)},
		{TodoID: "returned_t", Supervisor: "returned_conv", State: "needs_user", Reviews: []byte(`[{"verdict":"needs_user","reason":"Stale decision","recheck_at":"` + now.Format(time.RFC3339Nano) + `"}]`)},
		{TodoID: "reopened_t", Supervisor: "reopened_conv", State: ""},
	}
	// A persisted legacy dispatch may have a linked Agent and no task stage.
	store.agents = []db.TodoAgentRow{
		{TodoID: "live", MachineID: "box", SessionID: "worker", LinkedAt: now},
		{TodoID: "unlinked", MachineID: "box", SessionID: "old-worker", LinkedAt: now, ReleasedAt: &now},
		{TodoID: "unlinked", MachineID: "box", SessionID: "unlinked-worker", LinkedAt: now, DismissedAt: &now},
	}
	if err := store.PutSetting(ctx, db.TodoStagesKey, map[string]stages.TodoStage{
		"reopened_t": {
			Phase:     assistantwire.TaskPhaseWaiting,
			RuntimeAt: earlier,
			WaitState: &assistantwire.TaskWaitState{WaitingOn: assistantwire.WaitUser, Reason: "old round"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	d := &inventory{Devices: devices.New(devices.Options{}), rows: map[string][]proto.Session{"box": {
		{MachineID: "box", SessionID: "parent", Assistant: true, Cwd: "/home/me/.persona/assistant", Title: "Request", Status: proto.StatusDone, UpdatedAt: now, LastText: "Work started"},
		{MachineID: "box", SessionID: "idle", Assistant: true, Cwd: "/home/me/.persona/assistant", Title: "Backlog", Status: proto.StatusIdle, UpdatedAt: now},
		{MachineID: "box", SessionID: "released", Assistant: true, Cwd: "/home/me/.persona/assistant", Title: "Earlier request", Status: proto.StatusIdle, UpdatedAt: now},
		{MachineID: "box", SessionID: "check_only", Assistant: true, Cwd: "/home/me/.persona/assistant", Title: "Optional check", Status: proto.StatusIdle, UpdatedAt: now, LastText: "Accepted, ready to verify"},
		{MachineID: "box", SessionID: "decide_only", Assistant: true, Cwd: "/home/me/.persona/assistant", Title: "Decision", Status: proto.StatusIdle, UpdatedAt: now, LastText: "Waiting for your decision"},
		{MachineID: "box", SessionID: "parked_conv", Assistant: true, Cwd: "/home/me/.persona/assistant", Title: "Parked", Status: proto.StatusDone, UpdatedAt: now, LastText: "Waiting on CI"},
		{MachineID: "box", SessionID: "returned_conv", Assistant: true, Cwd: "/home/me/.persona/assistant", Title: "Returned", Status: proto.StatusIdle, UpdatedAt: now, LastText: "Rechecking decision"},
		{MachineID: "box", SessionID: "reopened_conv", Assistant: true, Cwd: "/home/me/.persona/assistant", Title: "Reopened", Status: proto.StatusIdle, UpdatedAt: now, LastText: "Reopened work"},
	}}}
	h := &preserveHub{hub: &hub{changed: make(chan struct{}, 1), devices: []assistantwire.Device{{ID: "box", Home: "/home/me"}}}}
	svc := assistant.New(assistant.Options{ID: "assistant", Hub: h, Devices: d, Store: func() assistant.Store { return store }, Modules: []modapi.Module{}, Logf: t.Logf})
	rec := httptest.NewRecorder()
	svc.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, "GET", "/api/v1/todos", nil))
	if rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	svc.FleetEvent(ctx, assistantwire.EventFleetSessionsResync, []byte(`{"machine_id":"box"}`))

	// Before the owner views fresh replies, unread parents (active or parked) keep StateUnread (green dot);
	// user_check-only and needs_user-only seen parents remain StateIdle; returned decisions and reopened tasks
	// (despite stale pre-reopen WaitUser) project active supervision on seen parents.
	snapshot := getAssistantSnapshot(t, svc, "/api/v1/assistant")
	for name, rows := range map[string][]proto.Session{"snapshot": snapshot.Conversations, "published": h.published("box")} {
		byID := indexBySessionID(t, name, rows)
		parent := byID["parent"]
		if parent.State != proto.StateUnread || parent.BackgroundWorking || parent.BackgroundWaiting || parent.Status != proto.StatusDone || parent.Work == nil || parent.Work.Running != 1 {
			t.Fatalf("%s unread parent: id=%q status=%s state=%s bg=%v wait=%v work=%+v", name, parent.SessionID, parent.Status, parent.State, parent.BackgroundWorking, parent.BackgroundWaiting, parent.Work)
		}
		if name == "published" && (parent.View() == nil || parent.View().Phase != "done") {
			t.Fatalf("published unread parent view=%+v", parent.View())
		}
		parked := byID["parked_conv"]
		if parked.State != proto.StateUnread || parked.BackgroundWorking || parked.BackgroundWaiting {
			t.Fatalf("%s unread parked parent: state=%s bg=%v wait=%v", name, parked.State, parked.BackgroundWorking, parked.BackgroundWaiting)
		}
		for _, id := range []string{"idle", "released"} {
			row := byID[id]
			if row.State != proto.StateIdle || row.Status != proto.StatusIdle || row.BackgroundWorking || row.BackgroundWaiting || row.Work == nil || row.Work.Running != 1 {
				t.Fatalf("%s: id=%q status=%s state=%s background=%t waiting=%t work=%+v", name, id, row.Status, row.State, row.BackgroundWorking, row.BackgroundWaiting, row.Work)
			}
		}
		for _, sid := range []string{"check_only", "decide_only"} {
			row := byID[sid]
			if row.State != proto.StateIdle || row.BackgroundWorking || row.BackgroundWaiting || row.Work == nil || row.Work.NeedsYou != 1 {
				t.Fatalf("%s %s: status=%s state=%s bg=%v wait=%v work=%+v", name, sid, row.Status, row.State, row.BackgroundWorking, row.BackgroundWaiting, row.Work)
			}
			if name == "published" && (row.View() == nil || row.View().Phase != "idle") {
				t.Fatalf("published %s view=%+v", sid, row.View())
			}
		}
		for _, sid := range []string{"returned_conv", "reopened_conv"} {
			row := byID[sid]
			if row.State != proto.StateWorking || !row.BackgroundWorking || row.BackgroundWaiting {
				t.Fatalf("%s %s: state=%s bg=%v wait=%v", name, sid, row.State, row.BackgroundWorking, row.BackgroundWaiting)
			}
			if name == "published" && (row.View() == nil || row.View().Phase != "working") {
				t.Fatalf("published %s view=%+v", sid, row.View())
			}
		}
	}

	// Once the owner marks parent and parked_conv seen, they smoothly fall back to background working / waiting.
	for _, sid := range []string{"parent", "parked_conv"} {
		if !svc.FleetEvent(ctx, assistantwire.EventSeen, []byte(`{"machine_id":"box","session_id":"`+sid+`"}`)) {
			t.Fatalf("EventSeen %s not handled", sid)
		}
	}
	snapshot = getAssistantSnapshot(t, svc, "/api/v1/assistant")
	for name, rows := range map[string][]proto.Session{"snapshot": snapshot.Conversations, "published": h.published("box")} {
		byID := indexBySessionID(t, name, rows)
		row := byID["parent"]
		if row.State != proto.StateWorking || !row.BackgroundWorking || row.BackgroundWaiting || row.Status != proto.StatusDone || row.Work == nil || row.Work.Running != 1 {
			t.Fatalf("%s seen parent: id=%q status=%s state=%s bg=%v wait=%v work=%+v", name, row.SessionID, row.Status, row.State, row.BackgroundWorking, row.BackgroundWaiting, row.Work)
		}
		if name == "published" && (row.View() == nil || row.View().Phase != "working") {
			t.Fatalf("published seen parent view=%+v", row.View())
		}
		parked := byID["parked_conv"]
		if parked.State != proto.StateWorking || !parked.BackgroundWorking || !parked.BackgroundWaiting {
			t.Fatalf("%s seen parked parent: state=%s bg=%v wait=%v", name, parked.State, parked.BackgroundWorking, parked.BackgroundWaiting)
		}
		if name == "published" && (parked.View() == nil || parked.View().Phase != "working" || parked.View().Reason == nil || !parked.View().Reason.Waiting) {
			t.Fatalf("published seen parked parent view=%+v", parked.View())
		}
		for _, sid := range []string{"check_only", "decide_only"} {
			other := byID[sid]
			if other.State != proto.StateIdle || other.BackgroundWorking || other.BackgroundWaiting {
				t.Fatalf("%s %s after seen: state=%s bg=%v wait=%v", name, sid, other.State, other.BackgroundWorking, other.BackgroundWaiting)
			}
		}
		for _, id := range []string{"idle", "released"} {
			row := byID[id]
			if row.State != proto.StateIdle || row.Status != proto.StatusIdle || row.BackgroundWorking || row.BackgroundWaiting || row.Work == nil || row.Work.Running != 1 {
				t.Fatalf("%s: id=%q status=%s state=%s background=%t waiting=%t work=%+v", name, id, row.Status, row.State, row.BackgroundWorking, row.BackgroundWaiting, row.Work)
			}
		}
	}
}
