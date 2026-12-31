package a2ahop_test

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistant/a2ahop"
	"github.com/nwverse/persona/server/internal/assistant/dbpools/pooltest"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/db/dbtest"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/testhome"
)

func TestMain(m *testing.M) { os.Exit(testhome.Main(func() int { return dbtest.Main(m) })) }

// Keep the manager's logical send path between the receipt engine and the physical node.
type receiptHub struct {
	assistant.Hub
	rows   map[a2ahop.Ref]proto.Session
	hidden a2ahop.Ref
	sent   []assistant.DeviceCall
}

func (h *receiptHub) Hello(context.Context) (assistant.Hello, error) {
	var hello assistant.Hello
	hello.Agents.A2A = assistantwire.A2AConfig{Machines: []string{"mac", "box"}, PublicURL: "https://persona.example.com"}
	return hello, nil
}

func (h *receiptHub) DeviceCall(_ context.Context, call assistant.DeviceCall) (json.RawMessage, error) {
	switch call.Method {
	case assistant.DeviceDevicesList:
		return json.RawMessage(`{"devices":[{"id":"mac","online":true,"reachable":true},{"id":"box","online":true,"reachable":true}]}`), nil
	case assistant.DeviceSessionGet:
		var p struct {
			Session string `json:"session_id"`
		}
		if err := json.Unmarshal(call.Params, &p); err != nil {
			return nil, err
		}
		ref := a2ahop.Ref{Machine: call.Device, Session: p.Session}
		if ref == h.hidden {
			return json.RawMessage(`{"ok":false}`), nil
		}
		row, ok := h.rows[ref]
		return json.Marshal(map[string]any{"ok": ok, "session": row})
	case "session.a2a.send":
		h.sent = append(h.sent, call)
	}
	return json.RawMessage(`{}`), nil
}

func receiptFixture(t *testing.T) (*a2ahop.ReceiptFixture, *receiptHub) {
	t.Helper()
	st, err := db.Open(t.Context(), pooltest.Migrated(t, db.ManagerSet, false), db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	parent, child := a2ahop.Ref{Machine: "mac", Session: "caller-0001"}, a2ahop.Ref{Machine: "box", Session: "runtime.worker-0001"}
	h := &receiptHub{rows: map[a2ahop.Ref]proto.Session{
		parent: {SessionID: parent.Session, Status: proto.StatusWorking, Agent: "codex"},
		child:  {SessionID: child.Session, Status: proto.StatusIdle, Agent: "pi", SourceKind: "runtime", Capabilities: &proto.SessionCapabilities{Send: true, Read: true}},
	}}
	s := assistant.New(assistant.Options{Hub: h, Store: func() assistant.Store { return st }})
	return a2ahop.NewReceiptFixture(t, st, s, h.rows, parent, child), h
}

func TestA2AFinishedTaskReceiptForRefusedSender(t *testing.T) {
	for _, aged := range []bool{false, true} {
		f, _ := receiptFixture(t)
		f.CheckRefused(t, aged)
	}
}

func TestA2AReceiptForSenderSessionGetHides(t *testing.T) {
	f, h := receiptFixture(t)
	h.hidden = f.SwitchSender(t)
	f.CheckSwitched(t, func() []assistantwire.DeviceCall { return h.sent })
}
