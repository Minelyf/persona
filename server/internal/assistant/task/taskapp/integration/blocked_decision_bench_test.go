package integration_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistant/agentdelivery"
	"github.com/nwverse/persona/server/internal/assistant/task/acceptance"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/proto"
)

type countingListHub struct {
	*replyImageHub
	listCalls atomic.Int64
}

func (h *countingListHub) DeviceCall(ctx context.Context, p assistant.DeviceCall) (json.RawMessage, error) {
	if p.Method == assistantwire.DeviceSessionsList && p.Device == "box" {
		h.listCalls.Add(1)
	}
	return h.replyImageHub.DeviceCall(ctx, p)
}

func setupBlockedListBenchService(tb testing.TB, count int, blocked, preUpgradeAlias bool) (*assistant.Service, *countingListHub) {
	tb.Helper()
	store := newReplyImageTestStore()
	hub := &countingListHub{
		replyImageHub: &replyImageHub{
			recentWorkerHub: &recentWorkerHub{resumeFakeHub: newResumeFakeHub()},
		},
	}
	if err := store.PutSetting(context.Background(), "assistant", map[string]any{
		"machine_id": "server",
		"main":       "main0001",
	}); err != nil {
		tb.Fatalf("PutSetting assistant: %v", err)
	}
	hub.setSessions("server",
		proto.Session{SessionID: "main0001", MachineID: "server", Assistant: true, Status: proto.StatusIdle, Cwd: "/home/u/.persona/assistant"},
	)

	now := time.Now().UTC()
	sessions := make([]proto.Session, 0, count)
	asks := make(map[string]acceptance.Ask, count)

	for i := range count {
		todoID := fmt.Sprintf("todo_blk_%03d", i)
		memberSID := fmt.Sprintf("wrk_blk_%03d", i)
		probeSID := memberSID
		sess := proto.Session{
			SessionID: memberSID, MachineID: "box", Agent: "claude", Launcher: "claude",
			Cwd: "/code/app", Status: proto.StatusIdle, State: proto.StateIdle,
			UpdatedAt: now, Capabilities: &proto.SessionCapabilities{Send: true},
		}
		if preUpgradeAlias {
			probeSID = fmt.Sprintf("wrk_cur_%03d", i)
			sess.SessionID = probeSID
			sess.SetAliases([]string{memberSID})
		}
		sessions = append(sessions, sess)

		if err := store.CreateTodo(context.Background(), db.TodoRow{
			ID: todoID, Title: fmt.Sprintf("Blocked task %d", i),
			Origin:    "main0001",
			CreatedAt: now.Add(-10 * time.Minute), UpdatedAt: now.Add(-time.Minute),
		}); err != nil {
			tb.Fatalf("CreateTodo %s: %v", todoID, err)
		}
		if _, err := store.LinkTodoAgentWithSource(context.Background(), todoID, "box", memberSID, "worker", "/code/app", "claude", "", "manual", "", now.Add(-9*time.Minute)); err != nil {
			tb.Fatalf("LinkTodoAgentWithSource %s: %v", todoID, err)
		}
		if blocked {
			askedAt := now.Add(-5 * time.Minute)
			answeredAt := now.Add(-4 * time.Minute)
			asks[todoID] = acceptance.Ask{
				Conclusion: true, Outcome: acceptance.OutcomeDecide,
				MachineID: "box", SessionID: memberSID,
				AskedAt: askedAt, AcceptedAt: answeredAt, Chosen: "Compact",
				PriorAgentsKnown: true,
				PriorAgents:      []assistantwire.SessionRef{{MachineID: "box", SessionID: memberSID}},
				Answer: &agentdelivery.DecisionAnswerReceipt{
					Delivery: "blocked", Choice: "Compact", Answer: "Compact",
					DecisionAskedAt: askedAt, NeedsReconcile: true,
					ProbeMachine: "box", ProbeSession: probeSID,
				},
			}
		}
	}
	if err := store.PutSetting(context.Background(), "assistant.acceptance", asks); err != nil {
		tb.Fatalf("PutSetting acceptance: %v", err)
	}
	hub.setSessions("box", sessions...)
	svc := newService(assistant.Options{Hub: hub, Store: func() assistant.Store { return store }, Logf: tb.Logf})
	tb.Cleanup(svc.Close)

	// Warm initial resident load once before measuring list projection.
	rec := httptest.NewRecorder()
	svc.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/todos", nil))
	if rec.Code != http.StatusOK {
		tb.Fatalf("warm GET /api/v1/todos: %d %s", rec.Code, rec.Body.String())
	}
	hub.listCalls.Store(0)
	return svc, hub
}

func TestBlockedListSameMachineSessionListBudget(t *testing.T) {
	run := func(t *testing.T, blocked, preUpgradeAlias bool) int64 {
		t.Helper()
		svc, hub := setupBlockedListBenchService(t, 40, blocked, preUpgradeAlias)
		rec := httptest.NewRecorder()
		svc.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/todos", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/v1/todos: %d %s", rec.Code, rec.Body.String())
		}
		return hub.listCalls.Load()
	}
	baseline := run(t, false, false)
	t.Run("ExactID40BlockedAddsZeroSessionListCalls", func(t *testing.T) {
		if got := run(t, true, false); got != baseline {
			t.Fatalf("exact-ID 40 blocked tasks called DeviceSessionsList %d times, want baseline %d (+0)", got, baseline)
		}
	})
	t.Run("PreUpgradeAlias40BlockedAddsSingleCachedListCall", func(t *testing.T) {
		if got := run(t, true, true); got != baseline+1 {
			t.Fatalf("pre-upgrade alias 40 blocked tasks called DeviceSessionsList %d times, want baseline+1 = %d", got, baseline+1)
		}
	})
}

func BenchmarkTodosListBlockedSameMachine(b *testing.B) {
	for _, tc := range []struct {
		name            string
		blocked         bool
		preUpgradeAlias bool
	}{
		{"Baseline40Unblocked", false, false},
		{"ExactID40Blocked", true, false},
		{"PreUpgradeAlias40Blocked", true, true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			svc, hub := setupBlockedListBenchService(b, 40, tc.blocked, tc.preUpgradeAlias)
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				rec := httptest.NewRecorder()
				svc.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/todos", nil))
				if rec.Code != http.StatusOK {
					b.Fatalf("GET /api/v1/todos: %d", rec.Code)
				}
			}
			b.ReportMetric(float64(hub.listCalls.Load())/float64(b.N), "list_calls/op")
		})
	}
}
