package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime/debug"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistant/models"
	"github.com/nwverse/persona/server/internal/assistant/task/records"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

type incompleteListHub struct {
	*replyImageHub
	incomplete bool
	listErr    error
}

type deleteableTodoStore struct {
	*replyImageTestStore
	todoGroupCalls             atomic.Int64
	todoGroupCallsInTakeAnswer atomic.Int64
	armed                      atomic.Bool
	sawTaskAgentsList          atomic.Bool
	onAfterTodoNow             func()
}

var _ records.WindowStore = (*deleteableTodoStore)(nil)

func (s *deleteableTodoStore) PutCustody(context.Context, db.CustodyRow) error { return nil }

func (s *deleteableTodoStore) Custody(_ context.Context, machine, session string) (*db.CustodyRow, error) {
	// takeRecordedDecisionAnswer calls taskAgents (DeviceSessionsList) -> todoNow -> checkExecutionMode ->
	// executionOffer -> todoPredecessor -> resolvedLaunchFor -> Custody -> todos.writing.Lock(). Firing on
	// Custody after taskAgents's DeviceSessionsList places the delete strictly after pre-lock todoNow
	// succeeded and before todos.writing.Lock() takes the resident snapshot.
	if machine == "box" && session == "rev00001" && s.sawTaskAgentsList.Load() && s.onAfterTodoNow != nil && s.armed.CompareAndSwap(true, false) {
		s.onAfterTodoNow()
	}
	return nil, nil
}

func (s *deleteableTodoStore) DeleteTodo(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.todos, id)
	return nil
}

func (s *deleteableTodoStore) TodoSessionHolders(context.Context, string, string) ([]string, error) {
	return nil, nil
}
func (s *deleteableTodoStore) VisitTodoSessionDirs(context.Context, []string, func(string, string, string, string)) error {
	return nil
}
func (s *deleteableTodoStore) LatestClosedTodo(context.Context, string, string) (string, error) {
	return "", nil
}
func (s *deleteableTodoStore) TaskBriefWindow(context.Context, time.Time) ([]db.TaskBriefRow, map[string]db.TaskBriefHeader, []db.TaskBriefTodoRow, error) {
	return nil, map[string]db.TaskBriefHeader{}, nil, nil
}
func (s *deleteableTodoStore) TaskBriefsByID(context.Context, []string) ([]db.TaskBriefRow, error) {
	return nil, nil
}
func (s *deleteableTodoStore) TodoDetailsByID(context.Context, []string) ([]db.TodoDetail, error) {
	return nil, nil
}
func (s *deleteableTodoStore) ResidentTodoIDs(context.Context, time.Time) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make([]string, 0, len(s.todos))
	for id := range s.todos {
		ids = append(ids, id)
	}
	return ids, nil
}
func (s *deleteableTodoStore) TodoGroup(_ context.Context, id string) ([]string, error) {
	s.todoGroupCalls.Add(1)
	stack := debug.Stack()
	if bytes.Contains(stack, []byte("takeRecordedDecisionAnswer")) && !bytes.Contains(stack, []byte("checkExecutionMode")) {
		s.todoGroupCallsInTakeAnswer.Add(1)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.todos[id]; ok {
		return []string{id}, nil
	}
	return nil, nil
}
func (s *deleteableTodoStore) TodoHistoryPage(context.Context, string, []string, int) ([]string, error) {
	return nil, nil
}
func (s *deleteableTodoStore) ColdTodoCount(context.Context, []string) (int, error) { return 0, nil }
func (s *deleteableTodoStore) VisitColdTodos(context.Context, time.Time, []string, func(string, int64, time.Time, time.Time, bool)) error {
	return nil
}
func (s *deleteableTodoStore) TodoStagesByID(context.Context, []string, any) error { return nil }
func (s *deleteableTodoStore) PutTodoStage(context.Context, string, any, map[string]any) error {
	return nil
}

type deleteAfterTodoNowHub struct {
	*replyImageHub
	store *deleteableTodoStore
}

func (h *deleteAfterTodoNowHub) DeviceCall(ctx context.Context, p assistant.DeviceCall) (json.RawMessage, error) {
	if h.store != nil && h.store.armed.Load() && p.Method == assistantwire.DeviceSessionsList && p.Device == "box" {
		h.store.sawTaskAgentsList.Store(true)
	}
	return h.replyImageHub.DeviceCall(ctx, p)
}

func (h *incompleteListHub) DeviceCall(ctx context.Context, p assistant.DeviceCall) (json.RawMessage, error) {
	if p.Method == assistantwire.DeviceSessionsList && p.Device == "box" {
		if h.listErr != nil {
			return nil, h.listErr
		}
		if h.incomplete {
			return json.RawMessage(`{"sessions":[],"incomplete":true}`), nil
		}
	}
	return h.replyImageHub.DeviceCall(ctx, p)
}

type blockedTodoRow struct {
	ID  string `json:"id"`
	Ask *struct {
		Delivery string `json:"delivery"`
		Chosen   string `json:"chosen"`
	} `json:"ask"`
	View *struct {
		Section string `json:"section"`
		Asks    []struct {
			ID       string `json:"id"`
			Delivery string `json:"delivery"`
		} `json:"asks"`
	} `json:"view"`
}

func fetchBlockedTodoRow(t *testing.T, svc *assistant.Service, todoID string) blockedTodoRow {
	t.Helper()
	code, body := resumeHTTPJSON(t, svc, http.MethodGet, "/api/v1/todos", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /api/v1/todos: %d %s", code, body)
	}
	var list struct {
		Todos []blockedTodoRow `json:"todos"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatalf("decode todos: %v", err)
	}
	for _, row := range list.Todos {
		if row.ID == todoID {
			return row
		}
	}
	t.Fatalf("todo %s not found in %s", todoID, body)
	return blockedTodoRow{}
}

func fetchBlockedJourney(t *testing.T, svc *assistant.Service, todoID string) assistantwire.TodoJourney {
	t.Helper()
	code, body := resumeHTTPJSON(t, svc, http.MethodGet, "/api/v1/todos/"+todoID+"/journey", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /journey: %d %s", code, body)
	}
	var out assistantwire.TodoJourney
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode journey: %v", err)
	}
	return out
}

func setupBlockedDecisionEnv(t *testing.T) replyImageEnv {
	t.Helper()
	env := setupDecisionReplyImageEnv(t)
	env.hub.mu.Lock()
	env.hub.refuseSend = &rpc.Error{Code: "dialog_open", Message: "a dialog is open"}
	env.hub.mu.Unlock()
	code, body := resumeHTTPJSON(t, env.svc, http.MethodPost,
		"/api/v1/todos/"+env.todoID+"/asks/"+url.PathEscape(env.askID)+"/answer",
		map[string]any{"option": "Compact"})
	if code != http.StatusLocked {
		t.Fatalf("initial blocked answer = %d %s, want 423", code, body)
	}
	row := fetchBlockedTodoRow(t, env.svc, env.todoID)
	if row.Ask == nil || row.Ask.Delivery != "blocked" || row.View == nil || row.View.Section != string(assistantwire.TodoListSectionNeedsYou) {
		t.Fatalf("expected blocked ask in needs_you, got %+v", row)
	}
	env.hub.mu.Lock()
	env.hub.sends = nil
	env.hub.starts = nil
	env.hub.mu.Unlock()
	return env
}

func TestBlockedDecisionClearedOnContinuationSession(t *testing.T) {
	t.Run("ClearedOnReleaseThenContinuation", func(t *testing.T) {
		env := setupBlockedDecisionEnv(t)
		env.hub.mu.Lock()
		env.hub.refuseSend = nil
		env.hub.mu.Unlock()

		// Supervisor releases old session A and links a new continuation session B.
		if code, body := resumeHTTPJSON(t, env.svc, http.MethodDelete, "/api/v1/todos/"+env.todoID+"/agents/box/"+env.session, nil); code != http.StatusOK {
			t.Fatalf("release A: %d %s", code, body)
		}
		const sidB = "wrk00002"
		env.hub.setSessions("box",
			proto.Session{SessionID: env.session, MachineID: "box", Agent: "claude", Launcher: "claude", Cwd: "/code/app", Status: proto.StatusDone, UpdatedAt: time.Now().UTC()},
			proto.Session{SessionID: sidB, MachineID: "box", Agent: "claude", Launcher: "claude", Cwd: "/code/app", Status: proto.StatusWorking, State: proto.StateWorking, UpdatedAt: time.Now().UTC(), Capabilities: &proto.SessionCapabilities{Send: true}},
		)
		if code, body := resumeHTTPJSON(t, env.svc, http.MethodPut, "/api/v1/todos/"+env.todoID+"/agents/box/"+sidB, nil); code != http.StatusOK {
			t.Fatalf("link B: %d %s", code, body)
		}

		// 1. Needs you and Story no longer surface the old blocked card.
		row := fetchBlockedTodoRow(t, env.svc, env.todoID)
		if row.Ask != nil || (row.View != nil && row.View.Section == string(assistantwire.TodoListSectionNeedsYou)) {
			t.Fatalf("stale blocked ask remained on board: %+v", row)
		}
		j := fetchBlockedJourney(t, env.svc, env.todoID)
		if j.Story != nil && (j.Story.PendingDecision != nil || j.Story.NextAction.Action == assistantwire.TodoJourneyActionAnswerDecision) {
			t.Fatalf("stale blocked decision remained in story: %+v", j.Story)
		}

		// 2. Resend, accept, decline, and later all return 409 ask_stale with refreshed todo and 0 RPCs.
		for _, req := range []struct {
			name, path string
			body       map[string]any
		}{
			{"resend_answer", "/api/v1/todos/" + env.todoID + "/asks/" + url.PathEscape(env.askID) + "/answer", map[string]any{"option": "Compact"}},
			{"decline_answer", "/api/v1/todos/" + env.todoID + "/asks/" + url.PathEscape(env.askID) + "/answer", map[string]any{"outcome": "decline"}},
			{"later_answer", "/api/v1/todos/" + env.todoID + "/asks/" + url.PathEscape(env.askID) + "/answer", map[string]any{"outcome": "later"}},
			{"accept_resend", "/api/v1/todos/" + env.todoID + "/accept", map[string]any{"option": "Compact", "asked_at": env.askedAt}},
		} {
			code, resp := resumeHTTPJSON(t, env.svc, http.MethodPost, req.path, req.body)
			var parsed struct {
				Code      string          `json:"code"`
				Delivered string          `json:"delivered"`
				Todo      *blockedTodoRow `json:"todo"`
			}
			if err := json.Unmarshal(resp, &parsed); err != nil || code != http.StatusConflict || parsed.Code != "ask_stale" || parsed.Delivered != "none" || parsed.Todo == nil || parsed.Todo.Ask != nil {
				t.Fatalf("%s: status=%d body=%s, want 409 ask_stale with refreshed todo without ask", req.name, code, resp)
			}
		}
		env.hub.mu.Lock()
		sends, starts := len(env.hub.sends), len(env.hub.starts)
		env.hub.mu.Unlock()
		if sends != 0 || starts != 0 {
			t.Fatalf("unexpected RPCs after continuation takeover: sends=%d starts=%d", sends, starts)
		}

		// 3. Persisted acceptance keeps owner attribution (Superseded remains false).
		rawAcc, ok := env.store.Raw("assistant.acceptance")
		if !ok {
			t.Fatal("missing assistant.acceptance")
		}
		var saved map[string]struct {
			Chosen     string    `json:"chosen"`
			AcceptedAt time.Time `json:"accepted_at"`
			Superseded bool      `json:"superseded"`
		}
		if err := json.Unmarshal(rawAcc, &saved); err != nil {
			t.Fatal(err)
		}
		if s := saved[env.todoID]; s.Chosen != "Compact" || s.AcceptedAt.IsZero() || s.Superseded {
			t.Fatalf("owner attribution altered: %+v", s)
		}
	})

	t.Run("ClearedOnContinuationThenRelease", func(t *testing.T) {
		env := setupBlockedDecisionEnv(t)
		const sidB = "wrk00002"
		env.hub.setSessions("box",
			proto.Session{SessionID: env.session, MachineID: "box", Agent: "claude", Launcher: "claude", Cwd: "/code/app", Status: proto.StatusIdle, UpdatedAt: time.Now().UTC(), Capabilities: &proto.SessionCapabilities{Send: true}},
			proto.Session{SessionID: sidB, MachineID: "box", Agent: "claude", Launcher: "claude", Cwd: "/code/app", Status: proto.StatusWorking, UpdatedAt: time.Now().UTC(), Capabilities: &proto.SessionCapabilities{Send: true}},
		)
		// Linking B while A is still active must NOT prematurely clear the blocked card.
		if code, body := resumeHTTPJSON(t, env.svc, http.MethodPut, "/api/v1/todos/"+env.todoID+"/agents/box/"+sidB, nil); code != http.StatusOK {
			t.Fatalf("link B: %d %s", code, body)
		}
		if row := fetchBlockedTodoRow(t, env.svc, env.todoID); row.Ask == nil || row.Ask.Delivery != "blocked" {
			t.Fatalf("blocked card cleared while target A was still active: %+v", row)
		}
		// Once A is released, the blocked card clears immediately.
		if code, body := resumeHTTPJSON(t, env.svc, http.MethodDelete, "/api/v1/todos/"+env.todoID+"/agents/box/"+env.session, nil); code != http.StatusOK {
			t.Fatalf("release A: %d %s", code, body)
		}
		if row := fetchBlockedTodoRow(t, env.svc, env.todoID); row.Ask != nil || (row.View != nil && row.View.Section == string(assistantwire.TodoListSectionNeedsYou)) {
			t.Fatalf("blocked card still stuck after A released with active continuation B: %+v", row)
		}
	})

	t.Run("ReleasedTargetWithoutContinuationGuardsResend", func(t *testing.T) {
		env := setupBlockedDecisionEnv(t)
		env.hub.mu.Lock()
		env.hub.refuseSend = nil
		env.hub.mu.Unlock()
		// Release A with no continuation session B yet.
		if code, body := resumeHTTPJSON(t, env.svc, http.MethodDelete, "/api/v1/todos/"+env.todoID+"/agents/box/"+env.session, nil); code != http.StatusOK {
			t.Fatalf("release A: %d %s", code, body)
		}
		code, resp := resumeHTTPJSON(t, env.svc, http.MethodPost,
			"/api/v1/todos/"+env.todoID+"/asks/"+url.PathEscape(env.askID)+"/answer",
			map[string]any{"option": "Compact"})
		if code == http.StatusOK {
			t.Fatalf("resend against released session succeeded unexpectedly: %d %s", code, resp)
		}
		env.hub.mu.Lock()
		sends, starts := len(env.hub.sends), len(env.hub.starts)
		env.hub.mu.Unlock()
		if sends != 0 || starts != 0 {
			t.Fatalf("resend targeted released session A: sends=%d starts=%d", sends, starts)
		}
	})

	t.Run("SupervisorReleaseOnlyAndFailedContinuation", func(t *testing.T) {
		env := setupBlockedDecisionEnv(t)
		env.hub.mu.Lock()
		env.hub.refuseSend = nil
		env.hub.mu.Unlock()

		// Simulate pure supervisor release (released_at set, dismissed_at nil) and restart service to reload from store.
		relAt := time.Now().UTC().Add(time.Second)
		env.store.mu.Lock()
		for i := range env.store.agents {
			if env.store.agents[i].TodoID == env.todoID && env.store.agents[i].SessionID == env.session && env.store.agents[i].ReleasedAt == nil {
				env.store.agents[i].ReleasedAt = &relAt
			}
		}
		env.store.mu.Unlock()
		reloaded := newService(assistant.Options{Hub: env.hub, Store: func() assistant.Store { return env.store }, Logf: t.Logf})
		t.Cleanup(reloaded.Close)

		// Resend against supervisor-released session returns 502 accept_not_taken (not stale 423) with 0 sends/wakes.
		code, resp := resumeHTTPJSON(t, reloaded, http.MethodPost,
			"/api/v1/todos/"+env.todoID+"/asks/"+url.PathEscape(env.askID)+"/answer",
			map[string]any{"option": "Compact"})
		if code != http.StatusBadGateway {
			t.Fatalf("resend after supervisor release = %d %s, want 502", code, resp)
		}
		// Linking a failed continuation (start_error != "") must not clear the blocked card.
		if _, err := env.store.LinkTodoAgentWithSource(t.Context(), env.todoID, "box", "wrk_failed", "Failed worker", "/code/app", "claude", "spawn failed", "plan", "", time.Now().UTC().Add(2*time.Second)); err != nil {
			t.Fatalf("LinkTodoAgentWithSource(failed): %v", err)
		}
		reloaded2 := newService(assistant.Options{Hub: env.hub, Store: func() assistant.Store { return env.store }, Logf: t.Logf})
		t.Cleanup(reloaded2.Close)
		if row := fetchBlockedTodoRow(t, reloaded2, env.todoID); row.Ask == nil || row.Ask.Delivery != "blocked" {
			t.Fatalf("failed-start continuation cleared blocked ask prematurely: %+v", row)
		}
		// Once a healthy continuation B links, board clears and conversation route returns 409 without RPCs.
		if _, err := env.store.LinkTodoAgentWithSource(t.Context(), env.todoID, "box", "wrk00002", "Continuation", "/code/app", "claude", "", "plan", "", time.Now().UTC().Add(3*time.Second)); err != nil {
			t.Fatalf("LinkTodoAgentWithSource(B): %v", err)
		}
		reloaded3 := newService(assistant.Options{Hub: env.hub, Store: func() assistant.Store { return env.store }, Logf: t.Logf})
		t.Cleanup(reloaded3.Close)
		if row := fetchBlockedTodoRow(t, reloaded3, env.todoID); row.Ask != nil {
			t.Fatalf("blocked ask remained after supervisor release + continuation B: %+v", row)
		}
		routeCode, routeBody := resumeHTTPJSON(t, reloaded3, http.MethodPost, "/api/v1/assistant/conversations/main0001/route",
			map[string]any{"todo_id": env.todoID, "text": "Compact", "asked_at": env.askedAt})
		var routeResp struct {
			Code      string          `json:"code"`
			Delivered string          `json:"delivered"`
			Todo      *blockedTodoRow `json:"todo"`
		}
		if err := json.Unmarshal(routeBody, &routeResp); err != nil || routeCode != http.StatusConflict ||
			routeResp.Code != "ask_stale" || routeResp.Delivered != "none" ||
			routeResp.Todo == nil || routeResp.Todo.ID != env.todoID || routeResp.Todo.Ask != nil {
			t.Fatalf("conversation route after continuation = %d %s, want 409 ask_stale with refreshed todo without ask", routeCode, routeBody)
		}
		env.hub.mu.Lock()
		sends, starts := len(env.hub.sends), len(env.hub.starts)
		env.hub.mu.Unlock()
		if sends != 0 || starts != 0 {
			t.Fatalf("unexpected RPCs: sends=%d starts=%d", sends, starts)
		}
	})

	t.Run("AliasTargetActiveAllowsResendAndHelperDoesNotClear", func(t *testing.T) {
		env := setupDecisionReplyImageEnv(t)
		// Node now advertises primary session "wrk_current" with alias "wrk00001" (the linked task member).
		aliasedSess := proto.Session{
			SessionID: "wrk_current", MachineID: "box", Agent: "claude", Launcher: "claude",
			Cwd: "/code/app", Status: proto.StatusIdle, State: proto.StateIdle,
			UpdatedAt: time.Now().UTC(), Capabilities: &proto.SessionCapabilities{Send: true},
		}
		aliasedSess.SetAliases([]string{env.session})
		env.hub.setSessions("box",
			aliasedSess,
			proto.Session{
				SessionID: "wrk_helper", MachineID: "box", Agent: "claude", Launcher: "claude",
				Cwd: "/code/app", Status: proto.StatusWorking, State: proto.StateWorking,
				UpdatedAt: time.Now().UTC(), Capabilities: &proto.SessionCapabilities{Send: true},
			},
		)
		env.hub.mu.Lock()
		env.hub.refuseSend = &rpc.Error{Code: "dialog_open", Message: "a dialog is open"}
		env.hub.mu.Unlock()
		if code, body := resumeHTTPJSON(t, env.svc, http.MethodPost,
			"/api/v1/todos/"+env.todoID+"/asks/"+url.PathEscape(env.askID)+"/answer",
			map[string]any{"option": "Compact"}); code != http.StatusLocked {
			t.Fatalf("blocked alias answer = %d %s, want 423", code, body)
		}
		// Linking a new helper must NOT clear the blocked card while aliased target "old" is still active.
		if code, body := resumeHTTPJSON(t, env.svc, http.MethodPut, "/api/v1/todos/"+env.todoID+"/agents/box/wrk_helper", nil); code != http.StatusOK {
			t.Fatalf("link helper: %d %s", code, body)
		}
		if row := fetchBlockedTodoRow(t, env.svc, env.todoID); row.Ask == nil || row.Ask.Delivery != "blocked" {
			t.Fatalf("aliased active target cleared prematurely after adding helper: %+v", row)
		}
		// Also verify pre-upgrade receipt (missing probe_link_session) stays open and retryable via unique live alias.
		rawAcc, ok := env.store.Raw("assistant.acceptance")
		if !ok {
			t.Fatal("missing assistant.acceptance")
		}
		var rawMap map[string]map[string]any
		if err := json.Unmarshal(rawAcc, &rawMap); err != nil {
			t.Fatal(err)
		}
		ans, _ := rawMap[env.todoID]["answer_receipt"].(map[string]any)
		if ans == nil || ans["probe_session"] != "wrk_current" || ans["probe_link_session"] != env.session {
			t.Fatalf("unexpected recorded probe fields: %+v", ans)
		}
		delete(ans, "probe_link_session")
		if err := env.store.PutSetting(t.Context(), "assistant.acceptance", rawMap); err != nil {
			t.Fatal(err)
		}
		reloaded := newService(assistant.Options{Hub: env.hub, Store: func() assistant.Store { return env.store }, Logf: t.Logf})
		t.Cleanup(reloaded.Close)
		if row := fetchBlockedTodoRow(t, reloaded, env.todoID); row.Ask == nil || row.Ask.Delivery != "blocked" {
			t.Fatalf("pre-upgrade alias receipt cleared prematurely: %+v", row)
		}
		env.hub.mu.Lock()
		env.hub.refuseSend = nil
		env.hub.sends = nil
		env.hub.mu.Unlock()
		if code, resp := resumeHTTPJSON(t, reloaded, http.MethodPost,
			"/api/v1/todos/"+env.todoID+"/asks/"+url.PathEscape(env.askID)+"/answer",
			map[string]any{"option": "Compact"}); code != http.StatusOK {
			t.Fatalf("resend to active aliased target failed: %d %s", code, resp)
		}
		env.hub.mu.Lock()
		sends := len(env.hub.sends)
		env.hub.mu.Unlock()
		if sends != 1 {
			t.Fatalf("expected 1 send to active aliased target, got %d", sends)
		}
	})

	t.Run("HistoricalHelperRefreshDoesNotClearButNewContinuationDoes", func(t *testing.T) {
		env := setupDecisionReplyImageEnv(t)
		const helperID = "wrk_hist_helper"
		now := time.Now().UTC()
		env.hub.setSessions("box",
			proto.Session{SessionID: env.session, MachineID: "box", Agent: "claude", Launcher: "claude", Cwd: "/code/app", Status: proto.StatusWorking, State: proto.StateWorking, UpdatedAt: now, Capabilities: &proto.SessionCapabilities{Send: true}},
			proto.Session{SessionID: helperID, MachineID: "box", Agent: "claude", Launcher: "claude", Cwd: "/code/app", Status: proto.StatusIdle, State: proto.StateIdle, UpdatedAt: now.Add(-time.Minute), Capabilities: &proto.SessionCapabilities{Send: true}},
		)
		// Link historical helper H BEFORE the owner answers.
		if code, body := resumeHTTPJSON(t, env.svc, http.MethodPut, "/api/v1/todos/"+env.todoID+"/agents/box/"+helperID, nil); code != http.StatusOK {
			t.Fatalf("link pre-answer helper H: %d %s", code, body)
		}
		env.hub.mu.Lock()
		env.hub.refuseSend = &rpc.Error{Code: "dialog_open", Message: "a dialog is open"}
		env.hub.mu.Unlock()
		if code, body := resumeHTTPJSON(t, env.svc, http.MethodPost,
			"/api/v1/todos/"+env.todoID+"/asks/"+url.PathEscape(env.askID)+"/answer",
			map[string]any{"option": "Compact"}); code != http.StatusLocked {
			t.Fatalf("blocked answer = %d %s, want 423", code, body)
		}
		rawAcc, ok := env.store.Raw("assistant.acceptance")
		if !ok {
			t.Fatal("missing assistant.acceptance")
		}
		var saved map[string]struct {
			Answer struct {
				ProbeSession string `json:"probe_session"`
			} `json:"answer_receipt"`
		}
		if err := json.Unmarshal(rawAcc, &saved); err != nil || saved[env.todoID].Answer.ProbeSession != env.session {
			t.Fatalf("expected target A (%s) to be blocked target, got %+v (err=%v)", env.session, saved[env.todoID], err)
		}
		// Release target A, then repeatedly refresh active historical helper H.
		if code, body := resumeHTTPJSON(t, env.svc, http.MethodDelete, "/api/v1/todos/"+env.todoID+"/agents/box/"+env.session, nil); code != http.StatusOK {
			t.Fatalf("release A: %d %s", code, body)
		}
		if code, body := resumeHTTPJSON(t, env.svc, http.MethodPut, "/api/v1/todos/"+env.todoID+"/agents/box/"+helperID, nil); code != http.StatusOK {
			t.Fatalf("refresh active helper H: %d %s", code, body)
		}
		// Must stay open both in-memory and after reloading from store.
		if row := fetchBlockedTodoRow(t, env.svc, env.todoID); row.Ask == nil || row.Ask.Delivery != "blocked" {
			t.Fatalf("refreshing pre-answer active helper H cleared blocked card in memory: %+v", row)
		}
		reloaded := newService(assistant.Options{Hub: env.hub, Store: func() assistant.Store { return env.store }, Logf: t.Logf})
		t.Cleanup(reloaded.Close)
		if row := fetchBlockedTodoRow(t, reloaded, env.todoID); row.Ask == nil || row.Ask.Delivery != "blocked" {
			t.Fatalf("refreshing pre-answer active helper H cleared blocked card after reload: %+v", row)
		}
		// Contrast: linking a brand-new continuation session B (not active at answer time) clears the card.
		const contID = "wrk_new_cont"
		env.hub.setSessions("box",
			proto.Session{SessionID: env.session, MachineID: "box", Agent: "claude", Launcher: "claude", Cwd: "/code/app", Status: proto.StatusDone, UpdatedAt: now},
			proto.Session{SessionID: helperID, MachineID: "box", Agent: "claude", Launcher: "claude", Cwd: "/code/app", Status: proto.StatusIdle, UpdatedAt: now.Add(-time.Minute), Capabilities: &proto.SessionCapabilities{Send: true}},
			proto.Session{SessionID: contID, MachineID: "box", Agent: "claude", Launcher: "claude", Cwd: "/code/app", Status: proto.StatusWorking, State: proto.StateWorking, UpdatedAt: time.Now().UTC(), Capabilities: &proto.SessionCapabilities{Send: true}},
		)
		if code, body := resumeHTTPJSON(t, reloaded, http.MethodPut, "/api/v1/todos/"+env.todoID+"/agents/box/"+contID, nil); code != http.StatusOK {
			t.Fatalf("link new continuation B: %d %s", code, body)
		}
		if row := fetchBlockedTodoRow(t, reloaded, env.todoID); row.Ask != nil {
			t.Fatalf("new continuation B did not clear blocked card: %+v", row)
		}
	})

	t.Run("ReleasedExactHistoryDoesNotShadowActiveAlias", func(t *testing.T) {
		env := setupDecisionReplyImageEnv(t)
		// Seed a pre-answer released historical row with exact ID "wrk_current" while active member is "wrk00001".
		pastRel := time.Now().UTC().Add(-2 * time.Minute)
		env.store.mu.Lock()
		env.store.agents = append(env.store.agents, db.TodoAgentRow{
			TodoID: env.todoID, MachineID: "box", SessionID: "wrk_current",
			Title: "Historical", Cwd: "/code/app", Agent: "claude",
			LinkedAt: pastRel.Add(-time.Minute), ReleasedAt: &pastRel,
		})
		env.store.mu.Unlock()
		aliasedSess := proto.Session{
			SessionID: "wrk_current", MachineID: "box", Agent: "claude", Launcher: "claude",
			Cwd: "/code/app", Status: proto.StatusIdle, State: proto.StateIdle,
			UpdatedAt: time.Now().UTC(), Capabilities: &proto.SessionCapabilities{Send: true},
		}
		aliasedSess.SetAliases([]string{env.session})
		env.hub.setSessions("box",
			aliasedSess,
			proto.Session{SessionID: "wrk_helper", MachineID: "box", Agent: "claude", Launcher: "claude", Cwd: "/code/app", Status: proto.StatusWorking, UpdatedAt: time.Now().UTC(), Capabilities: &proto.SessionCapabilities{Send: true}},
		)
		reloaded := newService(assistant.Options{Hub: env.hub, Store: func() assistant.Store { return env.store }, Logf: t.Logf})
		t.Cleanup(reloaded.Close)
		env.hub.mu.Lock()
		env.hub.refuseSend = &rpc.Error{Code: "dialog_open", Message: "a dialog is open"}
		env.hub.mu.Unlock()
		if code, body := resumeHTTPJSON(t, reloaded, http.MethodPost,
			"/api/v1/todos/"+env.todoID+"/asks/"+url.PathEscape(env.askID)+"/answer",
			map[string]any{"option": "Compact"}); code != http.StatusLocked {
			t.Fatalf("blocked answer = %d %s, want 423", code, body)
		}
		rawAcc, ok := env.store.Raw("assistant.acceptance")
		if !ok {
			t.Fatal("missing assistant.acceptance")
		}
		var rawMap map[string]map[string]any
		if err := json.Unmarshal(rawAcc, &rawMap); err != nil {
			t.Fatal(err)
		}
		ans, _ := rawMap[env.todoID]["answer_receipt"].(map[string]any)
		if ans == nil || ans["probe_session"] != "wrk_current" || ans["probe_link_session"] != env.session {
			t.Fatalf("released exact row shadowed active alias during bind: %+v", ans)
		}
		// Add post-answer helper and verify pre-upgrade fallback (without probe_link_session) also keeps card open and retryable.
		if code, body := resumeHTTPJSON(t, reloaded, http.MethodPut, "/api/v1/todos/"+env.todoID+"/agents/box/wrk_helper", nil); code != http.StatusOK {
			t.Fatalf("link helper: %d %s", code, body)
		}
		delete(ans, "probe_link_session")
		if err := env.store.PutSetting(t.Context(), "assistant.acceptance", rawMap); err != nil {
			t.Fatal(err)
		}
		reloaded2 := newService(assistant.Options{Hub: env.hub, Store: func() assistant.Store { return env.store }, Logf: t.Logf})
		t.Cleanup(reloaded2.Close)
		if row := fetchBlockedTodoRow(t, reloaded2, env.todoID); row.Ask == nil || row.Ask.Delivery != "blocked" {
			t.Fatalf("pre-answer released exact row shadowed active alias on pre-upgrade receipt: %+v", row)
		}
		// Incomplete/failed session listing on pre-upgrade receipt must hold card open and block blind Resend (not 409 ask_stale, 0 RPCs).
		incompHub := &incompleteListHub{replyImageHub: env.hub, incomplete: true}
		incompSvc := newService(assistant.Options{Hub: incompHub, Store: func() assistant.Store { return env.store }, Logf: t.Logf})
		t.Cleanup(incompSvc.Close)
		if row := fetchBlockedTodoRow(t, incompSvc, env.todoID); row.Ask == nil || row.Ask.Delivery != "blocked" {
			t.Fatalf("incomplete session listing prematurely cleared blocked card: %+v", row)
		}
		env.hub.mu.Lock()
		env.hub.refuseSend = nil
		env.hub.sends = nil
		env.hub.starts = nil
		env.hub.mu.Unlock()
		if code, resp := resumeHTTPJSON(t, incompSvc, http.MethodPost,
			"/api/v1/todos/"+env.todoID+"/asks/"+url.PathEscape(env.askID)+"/answer",
			map[string]any{"option": "Compact"}); code != http.StatusBadGateway {
			t.Fatalf("resend under incomplete alias listing = %d %s, want 502 accept_not_taken", code, resp)
		}
		env.hub.mu.Lock()
		sends, starts := len(env.hub.sends), len(env.hub.starts)
		env.hub.mu.Unlock()
		if sends != 0 || starts != 0 {
			t.Fatalf("incomplete alias listing allowed blind RPC: sends=%d starts=%d", sends, starts)
		}
		// Complete listing with two live sessions both claiming active member "wrk00001" must also
		// hold the blocked card open and refuse Resend (not 409 ask_stale, 0 sends/starts).
		ambig1 := proto.Session{SessionID: "wrk_current", MachineID: "box", Agent: "claude", Launcher: "claude", Cwd: "/code/app", Status: proto.StatusIdle, UpdatedAt: time.Now().UTC(), Capabilities: &proto.SessionCapabilities{Send: true}}
		ambig1.SetAliases([]string{env.session})
		ambig2 := proto.Session{SessionID: "wrk_another", MachineID: "box", Agent: "claude", Launcher: "claude", Cwd: "/code/app", Status: proto.StatusIdle, UpdatedAt: time.Now().UTC(), Capabilities: &proto.SessionCapabilities{Send: true}}
		ambig2.SetAliases([]string{env.session})
		env.hub.setSessions("box",
			ambig1, ambig2,
			proto.Session{SessionID: "wrk_helper", MachineID: "box", Agent: "claude", Launcher: "claude", Cwd: "/code/app", Status: proto.StatusWorking, UpdatedAt: time.Now().UTC(), Capabilities: &proto.SessionCapabilities{Send: true}},
		)
		if row := fetchBlockedTodoRow(t, reloaded2, env.todoID); row.Ask == nil || row.Ask.Delivery != "blocked" {
			t.Fatalf("ambiguous complete alias inventory prematurely cleared blocked card: %+v", row)
		}
		if code, resp := resumeHTTPJSON(t, reloaded2, http.MethodPost,
			"/api/v1/todos/"+env.todoID+"/asks/"+url.PathEscape(env.askID)+"/answer",
			map[string]any{"option": "Compact"}); code != http.StatusBadGateway {
			t.Fatalf("resend under ambiguous complete alias inventory = %d %s, want 502 accept_not_taken", code, resp)
		}
		env.hub.mu.Lock()
		sends, starts = len(env.hub.sends), len(env.hub.starts)
		env.hub.mu.Unlock()
		if sends != 0 || starts != 0 {
			t.Fatalf("ambiguous complete alias inventory allowed blind RPC: sends=%d starts=%d", sends, starts)
		}
		// Mixed-alias case: wrk_current aliases BOTH wrk00001 and wrk_helper while wrk_another also
		// aliases wrk00001. Ambiguity on wrk00001 must still force targetUncertain (card kept, 502, 0 sends/starts).
		mixed1 := proto.Session{SessionID: "wrk_current", MachineID: "box", Agent: "claude", Launcher: "claude", Cwd: "/code/app", Status: proto.StatusIdle, UpdatedAt: time.Now().UTC(), Capabilities: &proto.SessionCapabilities{Send: true}}
		mixed1.SetAliases([]string{env.session, "wrk_helper"})
		mixed2 := proto.Session{SessionID: "wrk_another", MachineID: "box", Agent: "claude", Launcher: "claude", Cwd: "/code/app", Status: proto.StatusIdle, UpdatedAt: time.Now().UTC(), Capabilities: &proto.SessionCapabilities{Send: true}}
		mixed2.SetAliases([]string{env.session})
		env.hub.setSessions("box", mixed1, mixed2)
		if row := fetchBlockedTodoRow(t, reloaded2, env.todoID); row.Ask == nil || row.Ask.Delivery != "blocked" {
			t.Fatalf("mixed ambiguous alias inventory prematurely cleared blocked card: %+v", row)
		}
		if code, resp := resumeHTTPJSON(t, reloaded2, http.MethodPost,
			"/api/v1/todos/"+env.todoID+"/asks/"+url.PathEscape(env.askID)+"/answer",
			map[string]any{"option": "Compact"}); code != http.StatusBadGateway {
			t.Fatalf("resend under mixed ambiguous alias inventory = %d %s, want 502 accept_not_taken", code, resp)
		}
		env.hub.mu.Lock()
		sends, starts = len(env.hub.sends), len(env.hub.starts)
		env.hub.mu.Unlock()
		if sends != 0 || starts != 0 {
			t.Fatalf("mixed ambiguous alias inventory allowed blind RPC: sends=%d starts=%d", sends, starts)
		}
		// Restore unique session listing and verify Resend succeeds against the active aliased target.
		env.hub.setSessions("box",
			aliasedSess,
			proto.Session{SessionID: "wrk_helper", MachineID: "box", Agent: "claude", Launcher: "claude", Cwd: "/code/app", Status: proto.StatusWorking, UpdatedAt: time.Now().UTC(), Capabilities: &proto.SessionCapabilities{Send: true}},
		)
		if code, resp := resumeHTTPJSON(t, reloaded2, http.MethodPost,
			"/api/v1/todos/"+env.todoID+"/asks/"+url.PathEscape(env.askID)+"/answer",
			map[string]any{"option": "Compact"}); code != http.StatusOK {
			t.Fatalf("resend to active aliased target failed: %d %s", code, resp)
		}
	})

	t.Run("LegacyUnmigratedJSONWithoutPriorAgentsSnapshotKeepsCardOpen", func(t *testing.T) {
		env := setupDecisionReplyImageEnv(t)
		const helperID = "wrk_legacy_helper"
		now := time.Now().UTC()
		env.hub.setSessions("box",
			proto.Session{SessionID: env.session, MachineID: "box", Agent: "claude", Launcher: "claude", Cwd: "/code/app", Status: proto.StatusWorking, State: proto.StateWorking, UpdatedAt: now, Capabilities: &proto.SessionCapabilities{Send: true}},
			proto.Session{SessionID: helperID, MachineID: "box", Agent: "claude", Launcher: "claude", Cwd: "/code/app", Status: proto.StatusIdle, State: proto.StateIdle, UpdatedAt: now.Add(-time.Minute), Capabilities: &proto.SessionCapabilities{Send: true}},
		)
		if code, body := resumeHTTPJSON(t, env.svc, http.MethodPut, "/api/v1/todos/"+env.todoID+"/agents/box/"+helperID, nil); code != http.StatusOK {
			t.Fatalf("link pre-answer helper H: %d %s", code, body)
		}
		env.hub.mu.Lock()
		env.hub.refuseSend = &rpc.Error{Code: "dialog_open", Message: "a dialog is open"}
		env.hub.mu.Unlock()
		if code, body := resumeHTTPJSON(t, env.svc, http.MethodPost,
			"/api/v1/todos/"+env.todoID+"/asks/"+url.PathEscape(env.askID)+"/answer",
			map[string]any{"option": "Compact"}); code != http.StatusLocked {
			t.Fatalf("blocked answer = %d %s, want 423", code, body)
		}
		// Strip probe_link_session, prior_agents, and prior_agents_known to reproduce a pre-upgrade baseline Ask JSON.
		rawAcc, ok := env.store.Raw("assistant.acceptance")
		if !ok {
			t.Fatal("missing assistant.acceptance")
		}
		var rawMap map[string]map[string]any
		if err := json.Unmarshal(rawAcc, &rawMap); err != nil {
			t.Fatal(err)
		}
		delete(rawMap[env.todoID], "prior_agents")
		delete(rawMap[env.todoID], "prior_agents_known")
		if ans, _ := rawMap[env.todoID]["answer_receipt"].(map[string]any); ans != nil {
			delete(ans, "probe_link_session")
		}
		if err := env.store.PutSetting(t.Context(), "assistant.acceptance", rawMap); err != nil {
			t.Fatal(err)
		}
		reloaded := newService(assistant.Options{Hub: env.hub, Store: func() assistant.Store { return env.store }, Logf: t.Logf})
		t.Cleanup(reloaded.Close)
		// Release target A and refresh historical helper H; legacy card must conservatively stay open and refuse Resend to A.
		if code, body := resumeHTTPJSON(t, reloaded, http.MethodDelete, "/api/v1/todos/"+env.todoID+"/agents/box/"+env.session, nil); code != http.StatusOK {
			t.Fatalf("release A: %d %s", code, body)
		}
		if code, body := resumeHTTPJSON(t, reloaded, http.MethodPut, "/api/v1/todos/"+env.todoID+"/agents/box/"+helperID, nil); code != http.StatusOK {
			t.Fatalf("refresh H: %d %s", code, body)
		}
		if row := fetchBlockedTodoRow(t, reloaded, env.todoID); row.Ask == nil || row.Ask.Delivery != "blocked" {
			t.Fatalf("legacy unmigrated ask cleared prematurely after refreshing H: %+v", row)
		}
		env.hub.mu.Lock()
		env.hub.refuseSend = nil
		env.hub.sends = nil
		env.hub.starts = nil
		env.hub.mu.Unlock()
		if code, resp := resumeHTTPJSON(t, reloaded, http.MethodPost,
			"/api/v1/todos/"+env.todoID+"/asks/"+url.PathEscape(env.askID)+"/answer",
			map[string]any{"option": "Compact"}); code != http.StatusBadGateway {
			t.Fatalf("resend on legacy ask with released A = %d %s, want 502", code, resp)
		}
		env.hub.mu.Lock()
		sends, starts := len(env.hub.sends), len(env.hub.starts)
		env.hub.mu.Unlock()
		if sends != 0 || starts != 0 {
			t.Fatalf("legacy resend targeted released A: sends=%d starts=%d", sends, starts)
		}
	})

	t.Run("ConcurrentDeleteDuringAnswerSnapshotDoesNotFallbackToStaleOrDB", func(t *testing.T) {
		now := time.Now().UTC()
		delStore := &deleteableTodoStore{replyImageTestStore: newReplyImageTestStore()}
		if err := delStore.PutSetting(t.Context(), models.ModelRecordKey("agent.new"), models.ModelRecord{
			Revision: 1,
			Binding:  assistantwire.ModelBinding{Provider: "launcher.claude", PermissionMode: proto.ModeBypass},
		}); err != nil {
			t.Fatalf("seed agent.new: %v", err)
		}
		baseHub := &replyImageHub{
			recentWorkerHub: &recentWorkerHub{resumeFakeHub: newResumeFakeHub()},
			assistantCh:     make(chan json.RawMessage, 16),
		}
		for i := range baseHub.devices {
			if baseHub.devices[i].ID == "box" {
				baseHub.devices[i].Home = "/code"
			}
		}
		if err := delStore.PutSetting(t.Context(), "assistant", map[string]any{
			"machine_id": "server",
			"main":       "main0001",
		}); err != nil {
			t.Fatalf("seed assistant: %v", err)
		}
		baseHub.setSessions("server",
			proto.Session{SessionID: "main0001", MachineID: "server", Assistant: true, Status: proto.StatusIdle, Cwd: "/home/u/.persona/assistant"},
		)
		baseHub.setSessions("box", proto.Session{
			SessionID: "rev00001", MachineID: "box", Agent: "codex", Launcher: "codex",
			Cwd: "/code/app", PermissionMode: proto.ModePlan, Status: proto.StatusIdle, State: proto.StateIdle, UpdatedAt: now,
		})
		var svc *assistant.Service
		var todoID string
		var deletedCode int
		delStore.onAfterTodoNow = func() {
			// Delete on a separate goroutine strictly after takeRecordedDecisionAnswer's pre-lock todoNow(id)
			// succeeded and before todos.writing.Lock() takes the resident snapshot (isolating DELETE's own stack).
			done := make(chan int, 1)
			go func() {
				rec := httptest.NewRecorder()
				svc.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/v1/todos/"+todoID, nil))
				done <- rec.Code
			}()
			deletedCode = <-done
		}
		hookHub := &deleteAfterTodoNowHub{
			replyImageHub: baseHub,
			store:         delStore,
		}
		svc = newService(assistant.Options{Hub: hookHub, Store: func() assistant.Store { return delStore }, Logf: t.Logf})
		t.Cleanup(svc.Close)

		if _, err := runToolOn(t, svc, "server", "main0001", "agent_send", map[string]any{
			"machine": "box", "session_id": "rev00001", "text": "Review code",
			"task": map[string]any{"title": "Review", "readonly": true, "done_when": []string{"findings posted"}},
		}); err != nil {
			t.Fatalf("agent_send: %v", err)
		}
		code, rawTodos := resumeHTTPJSON(t, svc, http.MethodGet, "/api/v1/todos", nil)
		if code != http.StatusOK {
			t.Fatalf("list todos = %d %s", code, rawTodos)
		}
		var list struct {
			Todos []struct {
				ID string `json:"id"`
			} `json:"todos"`
		}
		if err := json.Unmarshal([]byte(rawTodos), &list); err != nil || len(list.Todos) != 1 {
			t.Fatalf("todos: %v (%s)", err, rawTodos)
		}
		todoID = list.Todos[0].ID

		res := svc.Tool(t.Context(), assistant.ToolCall{
			MachineID: "server", SessionID: "main0001", Name: "task_review",
			Arguments: json.RawMessage(`{"todo_id":"` + todoID + `","verdict":"needs_user","why_owner":"irreversible","prior_decision":"none","new_context":"review found a writable fix is needed","headline":"Choose next step","recommend":"Inspect","cost_of_waiting":"Blocked","options":[{"label":"Repair","leads_to":"Edit code","grants_execute":true},{"label":"Inspect","leads_to":"Keep reading"}]}`),
		})
		if res.IsError {
			t.Fatalf("task_review: %+v", res)
		}
		code, rawTodo := resumeHTTPJSON(t, svc, http.MethodGet, "/api/v1/todos/"+todoID, nil)
		if code != http.StatusOK {
			t.Fatalf("get todo = %d %s", code, rawTodo)
		}
		var todoResp struct {
			Todo struct {
				Ask *struct {
					AskedAt string `json:"asked_at"`
					Options []struct {
						Label               string                                 `json:"label"`
						ExecutionPermission *assistantwire.TodoExecutionPermission `json:"execution_permission"`
					} `json:"options"`
				} `json:"ask"`
			} `json:"todo"`
		}
		if err := json.Unmarshal([]byte(rawTodo), &todoResp); err != nil || todoResp.Todo.Ask == nil {
			t.Fatalf("todo ask: %v (%s)", err, rawTodo)
		}
		idx := slices.IndexFunc(todoResp.Todo.Ask.Options, func(o struct {
			Label               string                                 `json:"label"`
			ExecutionPermission *assistantwire.TodoExecutionPermission `json:"execution_permission"`
		}) bool {
			return o.Label == "Repair"
		})
		if idx < 0 || todoResp.Todo.Ask.Options[idx].ExecutionPermission == nil || todoResp.Todo.Ask.Options[idx].ExecutionPermission.Revision == "" {
			t.Fatalf("missing execution_permission offer on Repair option: %s", rawTodo)
		}
		offer := todoResp.Todo.Ask.Options[idx].ExecutionPermission

		baseHub.mu.Lock()
		baseHub.sends, baseHub.starts = nil, nil
		baseHub.mu.Unlock()
		delStore.todoGroupCalls.Store(0)
		delStore.todoGroupCallsInTakeAnswer.Store(0)
		delStore.sawTaskAgentsList.Store(false)
		delStore.armed.Store(true)
		reqBody, err := json.Marshal(map[string]any{
			"asked_at":           todoResp.Todo.Ask.AskedAt,
			"option":             "Repair",
			"execution_mode":     proto.ModeDefault,
			"execution_revision": offer.Revision,
		})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/todos/"+todoID+"/accept", bytes.NewReader(reqBody))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Persona-Role", "full")
		req.Header.Set(assistantwire.PersonHeader, "1")
		rec := httptest.NewRecorder()
		svc.ServeHTTP(rec, req)
		code, body := rec.Code, rec.Body.String()
		if code != http.StatusBadGateway || !bytes.Contains([]byte(body), []byte("todo not found")) {
			t.Fatalf("answer after post-todoNow concurrent delete = %d %s, want 502 todo not found", code, body)
		}
		if delStore.armed.Load() || !delStore.sawTaskAgentsList.Load() || deletedCode != http.StatusOK {
			t.Fatalf("expected delete hook to fire inside checkExecutionMode after pre-lock todoNow: armed=%v sawList=%v deletedCode=%d", delStore.armed.Load(), delStore.sawTaskAgentsList.Load(), deletedCode)
		}
		if got := delStore.todoGroupCallsInTakeAnswer.Load(); got != 0 {
			t.Fatalf("takeRecordedDecisionAnswer performed %d DB TodoGroup cold-reads under todos.writing lock, want 0", got)
		}
		delStore.mu.Lock()
		decisionsRecorded := len(delStore.decisions)
		delStore.mu.Unlock()
		if decisionsRecorded != 0 {
			t.Fatalf("answer after concurrent delete persisted %d decisions, want 0", decisionsRecorded)
		}
		baseHub.mu.Lock()
		sends, starts := len(baseHub.sends), len(baseHub.starts)
		baseHub.mu.Unlock()
		if sends != 0 || starts != 0 {
			t.Fatalf("answer after concurrent delete sent RPC: sends=%d starts=%d", sends, starts)
		}
		// Positive control: prove records.WindowStore is bound and TodoGroup fires when todoNow misses resident memory.
		beforeProbe := delStore.todoGroupCalls.Load()
		probeCode, _ := resumeHTTPJSON(t, svc, http.MethodGet, "/api/v1/todos/"+todoID, nil)
		if probeCode != http.StatusNotFound {
			t.Fatalf("positive control GET deleted todo = %d, want 404", probeCode)
		}
		if got := delStore.todoGroupCalls.Load(); got <= beforeProbe {
			t.Fatalf("positive control failed: WindowStore.TodoGroup was not invoked on deleted todo lookup (before=%d after=%d)", beforeProbe, got)
		}
	})

	t.Run("LegitimateRetrySucceedsWhileTargetActive", func(t *testing.T) {
		env := setupBlockedDecisionEnv(t)
		env.hub.mu.Lock()
		env.hub.refuseSend = nil
		env.hub.mu.Unlock()
		code, resp := resumeHTTPJSON(t, env.svc, http.MethodPost,
			"/api/v1/todos/"+env.todoID+"/asks/"+url.PathEscape(env.askID)+"/answer",
			map[string]any{"option": "Compact"})
		if code != http.StatusOK {
			t.Fatalf("legitimate resend failed: %d %s", code, resp)
		}
		env.hub.mu.Lock()
		sends := len(env.hub.sends)
		env.hub.mu.Unlock()
		if sends != 1 {
			t.Fatalf("expected 1 send to active session A, got %d", sends)
		}
		if row := fetchBlockedTodoRow(t, env.svc, env.todoID); row.Ask != nil {
			t.Fatalf("blocked ask remained after successful retry: %+v", row)
		}
	})
}
