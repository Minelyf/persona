package hub

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

// The owner's message to the main conversation while its runtime compacts (node: runtimeCompactingRefusal) goes
// through the real manager's assistant.send_params and assistant.keep_undelivered: the hub answers 202 delivered
// "later" with the kept message, never a plain 409 compacting refusal.
func TestSendDuringCompactionIsKeptByTheRealManager(t *testing.T) {
	h, n := quietRelayHub(t)
	n.mu.Lock()
	n.sendErr = func(map[string]any) error {
		return &rpc.Error{Code: assistantwire.CodeConversationCompacting, Message: "对话仍在压缩中。", Data: json.RawMessage(`{"delivered":"none"}`)}
	}
	n.mu.Unlock()
	const id = "00000000-0000-4000-8000-0000000000bb"
	w := postUserMessage(h, n.m, "main-0001", `{"text":"hello","client_msg_id":"`+id+`"}`)
	if w.Code != http.StatusAccepted || !strings.Contains(w.Body.String(), `"delivered":"later"`) || !strings.Contains(w.Body.String(), id) {
		t.Fatalf("answer: %d %s, want 202 delivered:later with the kept message", w.Code, w.Body)
	}
}

// A cold resume refused before the write uses the same durable intake as a busy
// turn. The response must have a matching stored message, including the image.
func TestColdAssistantBusyReceipt(t *testing.T) {
	h, n := quietRelayHub(t)
	n.mu.Lock()
	n.sendErr = func(map[string]any) error {
		return &rpc.Error{Code: assistantwire.CodeConversationBusy, Data: json.RawMessage(`{"delivered":"none"}`)}
	}
	n.mu.Unlock()
	const first = `{"text":"Check this image","client_msg_id":"cold-input","images":[{"mime":"image/png","data":"aW1hZ2U="}]}`
	for _, body := range []string{first, first, `{"text":"Follow up","client_msg_id":"next-input"}`} {
		w := postUserMessage(h, n.m, "main-0001", body)
		if w.Code != http.StatusAccepted || !strings.Contains(w.Body.String(), `"delivered":"later"`) {
			t.Fatalf("send: %d %s", w.Code, w.Body)
		}
		var saved map[string][]struct {
			ID     string
			Params struct{ Images []proto.Image }
		}
		ok, err := h.store.Setting(t.Context(), "assistant.undelivered", &saved)
		q := saved["main-0001"]
		if !ok || err != nil || len(q) == 0 || q[0].ID != "cold-input" || len(q[0].Params.Images) != 1 || q[0].Params.Images[0].Data != "aW1hZ2U=" {
			t.Fatalf("missing saved input at acknowledgement: %+v, %v", q, err)
		}
		if body == first && len(q) != 1 || body != first && (len(q) != 2 || q[1].ID != "next-input") {
			t.Fatalf("kept out of order: %+v", q)
		}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.sends) != 1 {
		t.Fatalf("got %d direct sends, want one", len(n.sends))
	}
}
