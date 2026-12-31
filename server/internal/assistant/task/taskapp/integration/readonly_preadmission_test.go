package integration_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
)

// The feed also reads pending plans from the continuation store.
type preAdmissionStore struct{ *autonomousContStore }

func (s *preAdmissionStore) OpenTaskPlans(ctx context.Context) ([]db.TaskPlanRow, error) {
	plans, err := s.TaskPlansMadeSince(ctx, time.Time{})
	return slices.DeleteFunc(plans, func(p db.TaskPlanRow) bool { return p.State != "open" }), err
}

// TestAutomaticAdmissionReadonlyOverlapPreAdmission verifies that a fresh automatic task_plan blocked by the
// strict read-only scope gate (even with distinct_from) is refused before any plan, card, to-do or agent start is
// created (#40773).
func TestAutomaticAdmissionReadonlyOverlapPreAdmission(t *testing.T) {
	// A continuation needs a store for the handoff from the first Agent.
	store := &preAdmissionStore{&autonomousContStore{dispositionTestStore: newDispositionTestStore()}}
	s, h := newReadonlyFollowupServiceStore(t, store)
	t.Cleanup(s.Close)
	const title = "Audit login crash"
	auditID, firstSession := startReadonlyAudit(t, s, h, title, false)

	_, body := resumeHTTPJSON(t, s, http.MethodGet, "/api/v1/task-plans?conversation=conv1", nil)
	var before struct {
		Plans []json.RawMessage `json:"plans"`
	}
	if err := json.Unmarshal(body, &before); err != nil {
		t.Fatal(err)
	}
	planCards := func() []string {
		t.Helper()
		var feed struct {
			Items []assistantwire.FeedItem
			Plans map[string]assistant.TaskPlan
		}
		raw := requireCleanupHTTP(t, s, http.MethodGet, "/api/v1/assistant/conversations/conv1/feed", nil)
		if err := json.Unmarshal(raw, &feed); err != nil {
			t.Fatal(err)
		}
		var refs []string
		for _, item := range feed.Items {
			if item.Kind != "plan" {
				continue
			}
			plan := feed.Plans[item.Ref]
			if plan.State != "started" || len(plan.Tasks) != 1 ||
				plan.Tasks[0].Error != "" || plan.Tasks[0].Skipped || !plan.Tasks[0].Readonly {
				t.Fatalf("unexpected handoff for %s: %+v", item.Ref, plan)
			}
			refs = append(refs, item.Ref)
		}
		return refs
	}
	beforeCards := planCards()
	if len(beforeCards) != 1 {
		t.Fatalf("want one audit card, got %v", beforeCards)
	}
	startsBefore := h.cleanupStarts()

	_, err := runToolJSON(t, s, "conv1", "task_plan", map[string]any{"tasks": []map[string]any{{
		"title":      title,
		"goal":       "Implement the crash fix",
		"role":       "worker",
		"machine":    "box",
		"cwd":        "/code/app",
		"workspace":  "none",
		"permission": "bypassPermissions",
		"readonly":   false,
		"why":        "box has the repository",
		"prompt":     "Fix the login crash.",
		"done_when":  []string{"Crash fixed and tested"},
		"distinct_from": []map[string]string{{
			"todo_id": auditID,
			"reason":  "Separate writable implementation after the read-only audit",
		}},
	}}})
	if err == nil {
		t.Fatal("expected the read-only scope gate to refuse the automatic plan")
	}
	if !strings.Contains(err.Error(), auditID) || !strings.Contains(err.Error(), "needs_user") {
		t.Fatalf("expected the readonly_overlap refusal naming %s and needs_user: %v", auditID, err)
	}
	if !strings.Contains(err.Error(), "Nothing was dispatched") && !strings.Contains(err.Error(), "未派发任何任务") {
		t.Fatalf("refusal must say nothing was dispatched: %v", err)
	}

	if got := h.cleanupStarts(); got != startsBefore {
		t.Fatalf("refusal launched %d extra agent start(s): %d before", got-startsBefore, startsBefore)
	}
	code, todoBody := resumeHTTPJSON(t, s, http.MethodGet, "/api/v1/todos", nil)
	if code != http.StatusOK {
		t.Fatalf("todos status %d: %s", code, todoBody)
	}
	var todos struct {
		Todos []struct {
			ID string `json:"id"`
		} `json:"todos"`
	}
	if err := json.Unmarshal(todoBody, &todos); err != nil {
		t.Fatal(err)
	}
	if len(todos.Todos) != 1 || todos.Todos[0].ID != auditID {
		t.Fatalf("refusal created to-dos: %+v", todos.Todos)
	}

	code, body = resumeHTTPJSON(t, s, http.MethodGet, "/api/v1/task-plans?conversation=conv1", nil)
	if code != http.StatusOK {
		t.Fatalf("plans status %d: %s", code, body)
	}
	var after struct {
		Plans []json.RawMessage `json:"plans"`
	}
	if err := json.Unmarshal(body, &after); err != nil {
		t.Fatal(err)
	}
	if len(after.Plans) != len(before.Plans) {
		t.Fatalf("refusal persisted a plan: %d before, %d after", len(before.Plans), len(after.Plans))
	}

	if got := planCards(); !slices.Equal(got, beforeCards) {
		t.Fatalf("refusal changed plan cards: %v -> %v", beforeCards, got)
	}

	// Correct the request in the same turn by staying within the audit's read-only scope (#21809).
	out, err := runToolJSON(t, s, "conv1", "task_plan", map[string]any{"tasks": []map[string]any{{
		"title": title, "role": "worker", "readonly": true,
		"machine": "box", "cwd": "/code/app", "workspace": "none", "why": "box has the repository",
		"goal":      "Identify the cause of the login crash",
		"prompt":    "Trace the login crash and report the cause without editing files.",
		"done_when": []string{"Cause reported"},
		"continues": auditID, "continues_why": "The audit still needs the crash cause",
	}}})
	planID := cleanupPlanID.FindString(out)
	if err != nil || planID == "" || planID == beforeCards[0] {
		t.Fatalf("expected a new read-only continuation: %v (%s)", err, out)
	}
	plan := staleContinuationPlan(t, s, planID)
	if len(plan.Tasks) != 1 || plan.Tasks[0].TodoID != auditID || plan.Tasks[0].Error != "" {
		t.Fatalf("expected the correction on %s, got %s", auditID, out)
	}
	waitWorkspaceCond(t, "the corrected plan to link a new Agent", func() bool {
		id, startErr, _, agents, _ := findTodoByTitle(t, s, title)
		if startErr != "" {
			t.Fatalf("audit failed to start: %s", startErr)
		}
		return id == auditID && slices.ContainsFunc(agents, func(sid string) bool {
			return sid != "" && sid != firstSession
		})
	})
	if got := h.cleanupStarts(); got != startsBefore+1 {
		t.Fatalf("correction launched %d Agents, want one", got-startsBefore)
	}
	if got := planCards(); len(got) != 2 || !slices.Contains(got, beforeCards[0]) || !slices.Contains(got, planID) {
		t.Fatalf("want the audit and only its correction %s, got %v", planID, got)
	}
}
