package outboundonce

import (
	"context"
	"testing"

	"github.com/nwverse/persona/server/internal/proto"
)

// scheduledWorld is a parent conversation "main" whose schedule runs in the independent session "run".
func scheduledWorld(t *testing.T) *world {
	t.Helper()
	w := newWorld()
	w.edit("home/run", func(row *proto.Session) {
		row.Assistant = true
		row.Cwd = "/home/me/.persona/assistant"
	})
	w.spaces["run"] = ""
	w.originFor = map[string][2]string{"run": {"home", "main"}}
	w.tasks["parent"] = NewTask(false, true, "main", nil, nil)
	w.taskOwners = map[string]map[string]bool{"parent": {"main": true}}
	return w
}

func TestScheduledOriginWritesParentTasksThroughSharedBoundary(t *testing.T) {
	tools := []string{
		"task_update", "todo_update", "task_gates", "task_links", "task_decisions", "task_external_run",
		"todo_complete", "todo_reopen", "task_complete", "task_reopen", "todo_workspace",
		"todo_repositories_set", "todo_repository_links_set", "todo_repository_links_add",
	}
	for _, tool := range tools {
		t.Run(tool, func(t *testing.T) {
			w := scheduledWorld(t)
			raw := `{"id":"parent","todo_id":"parent","notes":"progress"}`
			if !w.goes(context.Background(), "home", "run", "", "", tool, raw) {
				t.Fatalf("verified schedule origin was denied for %s", tool)
			}
			if len(w.cards) != 0 {
				t.Fatalf("cards = %d, want 0 for %s", len(w.cards), tool)
			}
		})
	}
}

func TestScheduleTaskOwnsTodoReusesTaskOwnershipAndPrivacyChecks(t *testing.T) {
	ctx := context.Background()

	t.Run("verified origin owns the parent todo", func(t *testing.T) {
		w := scheduledWorld(t)
		if !w.gate().ScheduleTaskOwnsTodo(ctx, "home", "run", "parent") {
			t.Fatal("verified schedule origin was rejected for an owned parent todo")
		}
	})

	t.Run("supervision transfer removes origin authority", func(t *testing.T) {
		w := scheduledWorld(t)
		w.taskOwners["parent"] = map[string]bool{"main": false}
		if w.gate().ScheduleTaskOwnsTodo(ctx, "home", "run", "parent") {
			t.Fatal("old schedule origin retained authority after supervision transfer")
		}
	})

	t.Run("restricted target todo is rejected", func(t *testing.T) {
		w := scheduledWorld(t)
		w.tasks["parent"] = NewTask(true, true, "main", nil, nil)
		if w.gate().ScheduleTaskOwnsTodo(ctx, "home", "run", "parent") {
			t.Fatal("restricted target todo was allowed through schedule origin")
		}
	})

	t.Run("missing provenance is rejected", func(t *testing.T) {
		w := scheduledWorld(t)
		delete(w.originFor, "run")
		if w.gate().ScheduleTaskOwnsTodo(ctx, "home", "run", "parent") {
			t.Fatal("missing schedule provenance was accepted")
		}
	})
}

func TestScheduledOriginCreatesParentScopedTasks(t *testing.T) {
	for _, tool := range []string{"task_create", "todo_create"} {
		t.Run(tool, func(t *testing.T) {
			w := scheduledWorld(t)
			raw := `{"title":"Parent work","direction_id":"main","conversation_id":"main"}`
			if !w.goes(context.Background(), "home", "run", "", "", tool, raw) {
				t.Fatalf("verified schedule origin was denied for %s", tool)
			}
		})
	}
}

func TestScheduledOriginRejectsCrossScopeAndUnsafePayloads(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"external topic", `{"id":"parent","topic_message_id":"om_1"}`},
		{"other direction", `{"id":"parent","direction_id":"lead"}`},
		{"other conversation", `{"id":"parent","conversation_id":"lead"}`},
		{"audience", `{"id":"parent","audience":"autonomous"}`},
		{"part of", `{"id":"parent","part_of":"todo_other"}`},
		{"transfer supervision", `{"id":"parent","transfer_supervision":true}`},
		{"malformed json", `{"id":"parent"`},
		{"conflicting ids", `{"id":"parent","todo_id":"other"}`},
		{"case variant id", `{"ID":"parent"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := scheduledWorld(t)
			if w.goes(context.Background(), "home", "run", "", "", "task_update", tc.raw) {
				t.Fatalf("schedule origin allowed unsafe payload %s", tc.raw)
			}
			if len(w.cards) != 1 {
				t.Fatalf("cards = %d, want 1", len(w.cards))
			}
		})
	}
}

func TestScheduledOriginZeroRelaxation(t *testing.T) {
	t.Run("missing server provenance", func(t *testing.T) {
		w := scheduledWorld(t)
		delete(w.originFor, "run")
		if w.goes(context.Background(), "home", "run", "", "", "task_update", `{"id":"parent"}`) {
			t.Fatal("run without a verified schedule origin was allowed")
		}
	})

	t.Run("display-only scheduled title", func(t *testing.T) {
		w := scheduledWorld(t)
		delete(w.originFor, "run")
		w.edit("home/run", func(row *proto.Session) { row.Title = "Scheduled patrol" })
		if w.goes(context.Background(), "home", "run", "", "", "task_update", `{"id":"parent"}`) {
			t.Fatal("a title resembling a schedule was accepted as provenance")
		}
	})

	t.Run("another supervisor owns the task", func(t *testing.T) {
		w := scheduledWorld(t)
		w.tasks["parent"] = NewTask(false, false, "supervisor", nil, nil)
		w.taskOwners["parent"] = map[string]bool{"main": false}
		if w.goes(context.Background(), "home", "run", "", "", "task_update", `{"id":"parent"}`) {
			t.Fatal("verified origin was allowed after explicit supervision moved elsewhere")
		}
	})

	t.Run("unknown task", func(t *testing.T) {
		w := scheduledWorld(t)
		if w.goes(context.Background(), "home", "run", "", "", "task_update", `{"id":"missing"}`) {
			t.Fatal("unknown task was allowed")
		}
	})

	t.Run("empty id", func(t *testing.T) {
		w := scheduledWorld(t)
		if w.goes(context.Background(), "home", "run", "", "", "task_update", `{}`) {
			t.Fatal("empty task id was allowed")
		}
	})

	t.Run("guest run", func(t *testing.T) {
		w := scheduledWorld(t)
		w.guest = "run"
		if w.goes(context.Background(), "home", "run", "", "", "task_update", `{"id":"parent"}`) {
			t.Fatal("guest run was allowed")
		}
	})

	t.Run("outward reader", func(t *testing.T) {
		w := scheduledWorld(t)
		w.outward = "run"
		if w.goes(context.Background(), "home", "run", "", "", "task_update", `{"id":"parent"}`) {
			t.Fatal("outward reader run was allowed")
		}
	})

	t.Run("just me turn", func(t *testing.T) {
		w := scheduledWorld(t)
		w.justMe = "run"
		if w.goes(context.Background(), "home", "run", "", "", "task_update", `{"id":"parent"}`) {
			t.Fatal("Just Me turn was allowed")
		}
	})

	t.Run("deleted run", func(t *testing.T) {
		w := scheduledWorld(t)
		w.edit("home/run", func(row *proto.Session) {
			row.Hierarchy = &proto.SessionHierarchy{Deleted: true}
		})
		if w.goes(context.Background(), "home", "run", "", "", "task_update", `{"id":"parent"}`) {
			t.Fatal("deleted run was allowed")
		}
	})

	t.Run("manager mismatch", func(t *testing.T) {
		w := scheduledWorld(t)
		w.edit("home/run", func(row *proto.Session) { row.Manager = "other-manager" })
		if w.goes(context.Background(), "home", "run", "", "", "task_update", `{"id":"parent"}`) {
			t.Fatal("foreign-manager run was allowed")
		}
	})

	t.Run("restricted run spaces", func(t *testing.T) {
		for _, space := range []string{"confirm", "redact", "restricted"} {
			w := scheduledWorld(t)
			w.spaces["run"] = space
			w.edit("home/run", func(row *proto.Session) { row.Space = space })
			if w.goes(context.Background(), "home", "run", "", "", "task_update", `{"id":"parent"}`) {
				t.Fatalf("run in %s space was allowed", space)
			}
		}
	})

	t.Run("unknown run space", func(t *testing.T) {
		w := scheduledWorld(t)
		w.spaces["run"] = "unregistered"
		w.spaceKnown = map[string]bool{"run": false}
		w.edit("home/run", func(row *proto.Session) { row.Space = "unregistered" })
		if w.goes(context.Background(), "home", "run", "", "", "task_update", `{"id":"parent"}`) {
			t.Fatal("unknown run space was allowed")
		}
	})

	t.Run("noted space read error", func(t *testing.T) {
		w := scheduledWorld(t)
		w.notedErr = errUnread
		if w.goes(context.Background(), "home", "run", "", "", "task_update", `{"id":"parent"}`) {
			t.Fatal("unreadable noted spaces were allowed")
		}
	})

	t.Run("origin in a different space", func(t *testing.T) {
		w := scheduledWorld(t)
		w.originFor["run"] = [2]string{"home", "lead"}
		if w.goes(context.Background(), "home", "run", "", "", "task_update", `{"id":"parent"}`) {
			t.Fatal("origin session in a different space was allowed")
		}
	})

	t.Run("foreign machine origin", func(t *testing.T) {
		w := scheduledWorld(t)
		w.originFor["run"] = [2]string{"member-hub", "hub-worker"}
		if w.goes(context.Background(), "home", "run", "", "", "task_update", `{"id":"parent"}`) {
			t.Fatal("foreign-machine origin was allowed")
		}
	})

	t.Run("explicit target session keeps custody path", func(t *testing.T) {
		w := scheduledWorld(t)
		if w.goes(context.Background(), "home", "run", "box", "worker", "task_update", `{"id":"parent"}`) {
			t.Fatal("explicit target session was allowed without custody")
		}
		for _, call := range w.asked {
			if call == "schedule origin run" {
				t.Fatal("schedule origin was consulted for a target-session write")
			}
		}
	})

	t.Run("external send does not inherit schedule principal", func(t *testing.T) {
		w := scheduledWorld(t)
		if w.goes(context.Background(), "home", "run", "", "", "message_send", `{"text":"hello"}`) {
			t.Fatal("external message send was allowed through task principal")
		}
	})

	t.Run("agent dispatch keeps its own checks", func(t *testing.T) {
		w := scheduledWorld(t)
		// The run is a valid same-space caller, but agent_start must never consult the task origin principal.
		_ = w.goes(context.Background(), "home", "run", "box", "", "agent_start", `{"prompt":"work"}`)
		for _, call := range w.asked {
			if call == "schedule origin run" {
				t.Fatal("agent dispatch consulted schedule task origin")
			}
		}
	})
}
