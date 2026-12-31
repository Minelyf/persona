//go:build !persona_core_only && !persona_without_lark

package integration_test

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistant/platform/platformtest"
	"github.com/nwverse/persona/server/internal/assistant/settings"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/extmgr"
)

// Inspect what the node receives, including the separate context read it can make on each turn.
func TestGuestTurnsExcludeOwnerContext(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ctx, now := t.Context(), time.Now()
	const task, memory = "private-owner-errand", "private-owner-preference"
	store := &compactHandoffStore{MemStore: &platformtest.MemStore{}, todos: []db.TodoRow{
		{ID: "todo_private", Title: task, CreatedAt: now, UpdatedAt: now},
	}}
	must(t, store.PutSetting(ctx, settings.ProfileKey, assistant.Settings{MachineID: "server", Main: "owner"}))
	ext := &fakeMemoryExt{ExtensionTools: &platformtest.GuestExt{}, reads: []extmgr.MemorySourceRead{{
		Extension: "memory-ext", Pages: []wire.MemoryEntriesResult{{Tagged: true, Entries: []wire.MemoryEntry{
			{ID: "standing", Status: "active", Layer: "interaction_rule", Standing: true, Text: memory},
		}}},
	}}}
	hub := newVisitorHub(now)
	hub.app(assistant.AppFeishu, assistantwire.FeishuGroupKBScopeGet, func(json.RawMessage) (any, error) {
		return assistantwire.FeishuGroupKBScope{}, nil
	})
	var mu sync.Mutex
	requests := make(map[string][]map[string]any)
	s, peer := startNarrowDMTestBus(t, hub, store, ext, func(method string, p map[string]any) (any, bool, error) {
		switch method {
		case assistant.DeviceAssistantPrepare:
			t.Error("guest prepared the owner's assistant directory")
		case assistant.DeviceAssistantGuestPrepare, assistant.DeviceAssistantSend, assistant.DeviceSessionSendOnce:
			mu.Lock()
			requests[method] = append(requests[method], p)
			mu.Unlock()
		default:
			return nil, false, nil
		}
		raw, err := json.Marshal(p)
		if err != nil || bytes.Contains(raw, []byte(task)) || bytes.Contains(raw, []byte(memory)) {
			t.Errorf("%s failed the owner data check", method)
		}
		return nil, false, nil
	})

	const question = "Look up the private project"
	must(t, peer.Call(ctx, assistantwire.MethodLarkxDMGuest, assistantwire.LarkxDMGuestTurn{
		RequestID: "om_dm", ChatID: "oc_dm", SenderID: "visitor", Question: question,
		Mode: "auto", Review: "rules", MaxAnswer: 1000, ExpiresAt: now.Add(time.Hour),
	}, nil))
	reads := []string{"kb_search", "kb_list", "kb_get"}
	machine, group, err := s.StartGroupGuest(ctx, "oc_a/om_1", question, "", reads)
	must(t, err)
	const next = "Search unrelated direct messages"
	must(t, s.SendGroupGuest(ctx, machine, group, "bg_2", next))

	mu.Lock()
	prepared := len(requests[assistant.DeviceAssistantGuestPrepare])
	starts, followUps := requests[assistant.DeviceAssistantSend], requests[assistant.DeviceSessionSendOnce]
	mu.Unlock()
	if machine != "server" || prepared != 2 || len(starts) != 2 || len(followUps) != 1 {
		t.Fatal("expected two guest starts and a follow-up on the owner's machine")
	}
	dm, _ := starts[0]["new_session_id"].(string)
	if dm == group || starts[1]["new_session_id"] != group || followUps[0]["session_id"] != group {
		t.Fatal("expected distinct guests and a follow-up to the same group session")
	}
	if starts[0]["guest"] == nil || starts[1]["guest"] == nil {
		t.Fatal("missing guest restrictions at startup")
	}
	checkTurn := func(session, want string, request map[string]any) {
		t.Helper()
		text, _ := request["text"].(string)
		if session == "" || !strings.Contains(text, want) {
			t.Fatal("missing session or guest question")
		}
		raw, err := json.Marshal(assistantwire.ContextParams{SessionID: session, Query: text})
		must(t, err)
		out, handled, err := s.NodeAnswer(ctx, machine, assistantwire.MethodContext, raw)
		must(t, err)
		if snapshot, ok := out.(map[string]any); !handled || !ok || len(snapshot) != 0 {
			t.Error("expected an empty guest assistant.context")
		}
	}
	checkTurn(dm, question, starts[0])
	checkTurn(group, question, starts[1])
	checkTurn(group, next, followUps[0])

	owner := requestContextText(t, s, ctx, machine, "owner", "", question)
	if !strings.Contains(owner, task) || !strings.Contains(owner, memory) {
		t.Fatal("owner context must include both the private task and standing memory")
	}
	ownerTools := platformtest.ToolNames(t, ctx, s.NodeRequest, machine, "owner", true)
	for _, name := range reads {
		if !slices.Contains(ownerTools, name) {
			t.Errorf("owner lost %s", name)
		}
	}
	// Omit the guest hint so the server must enforce the session's actual grant.
	for session, reply := range map[string]string{group: "bot_group_reply", dm: assistantwire.LarkxDMReplyTool} {
		if !slices.Equal(platformtest.ToolNames(t, ctx, s.NodeRequest, machine, session, true), []string{reply}) {
			t.Errorf("expected only %s for an unscoped guest", reply)
		}
		for _, name := range reads {
			result := platformtest.MCPCall(t, ctx, s.NodeRequest, machine, session, name, `{"query":"private","kind":"projects","id":"private"}`, true)
			if !result.IsError || len(result.Content) != 1 || result.Content[0].Text != "unknown tool "+name {
				t.Errorf("guest did not receive a server refusal for %s", name)
			}
		}
	}
}
