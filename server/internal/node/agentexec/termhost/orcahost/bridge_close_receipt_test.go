package orcahost

import (
	"encoding/json"
	"testing"

	"github.com/nwverse/persona/server/internal/orcart/orcarttest"
)

// #12475: a continuation that moves a to-do off this computer closes its Orca chat through the bridge, and the manager
// lets the chat's Agent go only on the ok receipt. Terminal-only session.stop never reaches Orca; session.close goes to
// Orca under the chat's own id; a close Orca refuses or cannot account for is an error, never a receipt.
func TestContinuationCloseOfAnOrcaChatNeedsOrcasReceipt(t *testing.T) {
	c := watchedChat(t)
	params := json.RawMessage(`{"session_id":"` + openedID + `"}`)
	if got, err := c.b.request(t.Context(), "session.stop", params); err == nil {
		t.Fatalf("terminal stop answered %+v for an Orca chat", got)
	}
	if n := c.fake.Count("agentSession.close"); n != 0 {
		t.Fatalf("session.stop closed the chat in Orca %d times", n)
	}
	for _, refused := range []any{
		orcarttest.Fail{Code: "agent_session_operation_unknown"},
		orcarttest.Refuse("agent_session_busy", "the chat is answering"),
	} {
		c.fake.Handle("agentSession.close", func(orcarttest.Params) any { return refused })
		if got, err := c.b.request(t.Context(), "session.close", params); err == nil {
			t.Fatalf("a close Orca did not confirm answered %+v", got)
		}
	}
	c.fake.Handle("agentSession.close", func(orcarttest.Params) any { return orcarttest.Params{"ok": true, "value": orcarttest.Params{}} })
	got, err := c.b.request(t.Context(), "session.close", params)
	raw, _ := json.Marshal(got)
	var receipt struct {
		OK bool `json:"ok"`
	}
	if err != nil || json.Unmarshal(raw, &receipt) != nil || !receipt.OK {
		t.Fatalf("confirmed close answered %s %v, want the ok receipt", raw, err)
	}
	closes := c.fake.Params("agentSession.close")
	if len(closes) != 3 {
		t.Fatalf("%d closes in Orca, want 3", len(closes))
	}
	for _, p := range closes {
		if p["sessionId"] != pagedID {
			t.Fatalf("closed %v in Orca, want the chat %s", p, pagedID)
		}
	}
}
