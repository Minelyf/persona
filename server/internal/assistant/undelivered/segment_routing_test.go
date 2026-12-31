package undelivered

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/logicalrow"
	"github.com/nwverse/persona/server/internal/assistant/platform/platformtest"
	"github.com/nwverse/persona/server/internal/assistant/reconcile"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/conversationlog/logwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/proto"
)

type segmentResolverHost struct {
	*fakeHost
	conv *db.LogicalConversation
}

func (h *segmentResolverHost) LogicalInputConversation(context.Context, string, string) (*db.LogicalConversation, error) {
	return h.conv, nil
}

func segmentConversation() *db.LogicalConversation {
	return &db.LogicalConversation{
		MachineID: "server", SessionID: "side-chat", Epoch: 3,
		Segments: []logwire.Segment{
			{MachineID: "server", SessionID: "side-chat", State: "retired"},
			{MachineID: "mobile", SessionID: "mobile-chat", State: "retired"},
			{MachineID: "linux", SessionID: "linux-chat", State: "active"},
		},
	}
}

func newSegmentBook(t *testing.T, conv *db.LogicalConversation) (*Component, *segmentResolverHost) {
	t.Helper()
	base := &fakeHost{FakeBase: platformtest.NewBase(t), mu: new(sync.Mutex)}
	host := &segmentResolverHost{fakeHost: base, conv: conv}
	return New(host, host.mu), host
}

func keepSegmentMessage(t *testing.T, c *Component, machine, session, id, text, state string) {
	t.Helper()
	_, err := c.KeepUndelivered(t.Context(), assistantwire.KeepUndeliveredParams{
		MachineID: machine, SessionID: session, Human: true,
		Params: map[string]any{"text": text, "client_msg_id": id},
	})
	if err != nil {
		t.Fatalf("keep %s/%s: %v", session, id, err)
	}
	if state == proto.UndeliveredFailed {
		if err := c.ChangeKept(session, id, func(m *KeptMessage) {
			m.State = proto.UndeliveredFailed
			m.NextAt = time.Time{}
			m.Error = "the old computer could not take it"
		}); err != nil {
			t.Fatalf("fail %s/%s: %v", session, id, err)
		}
	}
}

func retainedRootMessages(t *testing.T, c *Component, h *segmentResolverHost) []proto.UndeliveredMessage {
	t.Helper()
	views, logical, ok := c.RetainedViews(t.Context(), h.LogicalInputConversation)
	if !ok {
		t.Fatal("retained views could not be read")
	}
	key := [2]string{"server", "side-chat"}
	if messages := views[key]; len(messages) > 0 && !logical[key] {
		t.Fatalf("root key %v was not marked logical: %+v", key, logical)
	}
	return views[key]
}

func assertInputDeliveryState(t *testing.T, messages []proto.UndeliveredMessage, want reconcile.ExecutionState, reason string) {
	t.Helper()
	row := proto.Session{Status: proto.StatusIdle, State: proto.StateIdle, Undelivered: &messages}
	view := reconcile.DeriveConversationState(reconcile.NewConversationSignals(row, false, 0, true, false, false, false, false, ""))
	if view.State() != want || view.Reason() != reason {
		t.Fatalf("execution = %s/%s, want %s/%s (messages %+v)", view.State(), view.Reason(), want, reason, messages)
	}
}

func segmentOwnerAction(t *testing.T, h *segmentResolverHost, method, id string, retry bool) *httptest.ResponseRecorder {
	t.Helper()
	action := "DELETE"
	pattern := "DELETE /api/v1/assistant/conversations/{id}/undelivered/{msg}"
	if retry {
		action = "POST"
		pattern = "POST /api/v1/assistant/conversations/{id}/undelivered/{msg}/retry"
	}
	req := httptest.NewRequest(action, "/api/v1/assistant/conversations/side-chat/undelivered/"+id, nil)
	req.SetPathValue("id", "side-chat")
	req.SetPathValue("msg", id)
	rec := httptest.NewRecorder()
	h.Route(pattern)(rec, req)
	return rec
}

func TestRetainedSegmentInputsStayTogetherAndDeleteClearsTheBlock(t *testing.T) {
	conv := segmentConversation()
	c, h := newSegmentBook(t, conv)
	c.Routes()
	keepSegmentMessage(t, c, "mobile", "mobile-chat", "failed-old", "old failed", proto.UndeliveredFailed)
	// A historical record can keep the public session id while its computer disappeared from the segment list.
	keepSegmentMessage(t, c, "forgotten", "side-chat", "failed-root-key", "old failed", proto.UndeliveredFailed)
	keepSegmentMessage(t, c, "linux", "linux-chat", "waiting-new", "still waiting", proto.UndeliveredWaiting)

	messages := retainedRootMessages(t, c, h)
	if len(messages) != 3 {
		t.Fatalf("root messages = %+v, want both failures and the waiting input", messages)
	}
	failed := slices.DeleteFunc(slices.Clone(messages), func(m proto.UndeliveredMessage) bool {
		return m.State != proto.UndeliveredFailed
	})
	assertInputDeliveryState(t, failed, reconcile.StateBlocked, "input_delivery_failed")

	for _, id := range []string{"failed-old", "failed-root-key"} {
		rec := segmentOwnerAction(t, h, http.MethodDelete, id, false)
		if rec.Code != http.StatusOK {
			t.Fatalf("Delete %s: %d %s", id, rec.Code, rec.Body)
		}
	}
	messages = retainedRootMessages(t, c, h)
	if len(messages) != 1 || messages[0].ID != "waiting-new" || messages[0].State != proto.UndeliveredWaiting {
		t.Fatalf("waiting input was lost or changed: %+v", messages)
	}
	if !logicalrow.HasPendingInput(&proto.Session{Undelivered: &messages}) {
		t.Fatalf("waiting input no longer blocks idle work: %+v", messages)
	}
	assertInputDeliveryState(t, messages, reconcile.StateRecovering, "input_delivery_pending")

	rec := segmentOwnerAction(t, h, http.MethodDelete, "waiting-new", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("Delete waiting input: %d %s", rec.Code, rec.Body)
	}
	if messages = retainedRootMessages(t, c, h); len(messages) != 0 {
		t.Fatalf("inputs remain after Delete: %+v", messages)
	}
	assertInputDeliveryState(t, messages, reconcile.StateIdle, "")
}

func TestRetryFailedSegmentInputThroughLogicalRoot(t *testing.T) {
	c, h := newSegmentBook(t, segmentConversation())
	c.Routes()
	keepSegmentMessage(t, c, "forgotten", "side-chat", "failed-root-key", "old failed", proto.UndeliveredFailed)

	rec := segmentOwnerAction(t, h, http.MethodPost, "failed-root-key", true)
	if rec.Code != http.StatusOK {
		t.Fatalf("Retry through logical root: %d %s", rec.Code, rec.Body)
	}
	q := undeliveredOf(t, c, "side-chat")
	if len(q) != 1 || q[0].ID != "failed-root-key" || q[0].State != proto.UndeliveredWaiting {
		t.Fatalf("retry did not requeue the actual book record: %+v", q)
	}
}

func undeliveredOf(t *testing.T, c *Component, sid string) []KeptMessage {
	t.Helper()
	views, ok := c.Views(t.Context())
	if !ok {
		t.Fatal("kept messages could not be read")
	}
	return views[sid]
}

func TestDeliveryTargetFollowsTheActiveSegment(t *testing.T) {
	host := &segmentResolverHost{fakeHost: &fakeHost{}, conv: segmentConversation()}
	c := New(host, nil)
	machine, session := c.deliveryTarget(t.Context(), KeptMessage{Machine: "mobile", Session: "mobile-chat"})
	if machine != "linux" || session != "linux-chat" {
		t.Fatalf("delivery target = %s/%s, want linux/linux-chat", machine, session)
	}
}

func TestDeliveryTargetWithoutLogicalConversationKeepsOwner(t *testing.T) {
	host := &segmentResolverHost{fakeHost: &fakeHost{}}
	c := New(host, nil)
	machine, session := c.deliveryTarget(t.Context(), KeptMessage{Machine: "mobile", Session: "mobile-chat"})
	if machine != "mobile" || session != "mobile-chat" {
		t.Fatalf("delivery target = %s/%s, want the unchanged owner", machine, session)
	}
}
