package devices

import (
	"context"
	"testing"

	"github.com/nwverse/persona/server/internal/conversationlog/logwire"
	"github.com/nwverse/persona/server/internal/db"
)

type heldLogicalMem struct {
	*heldMem
	conv *db.LogicalConversation
}

func (s *heldLogicalMem) LogicalConversation(_ context.Context, machine, session string) (*db.LogicalConversation, error) {
	if s.conv == nil {
		return nil, nil
	}
	if s.conv.MachineID == machine && s.conv.SessionID == session {
		return s.conv, nil
	}
	for _, seg := range s.conv.Segments {
		if seg.MachineID == machine && seg.SessionID == session {
			return s.conv, nil
		}
	}
	return nil, nil
}

func (s *heldLogicalMem) LogicalConversationsForSession(_ context.Context, session string) ([]db.LogicalConversation, error) {
	if s.conv == nil || s.conv.SessionID != session {
		return nil, nil
	}
	return []db.LogicalConversation{*s.conv}, nil
}

func TestHeldOwnerActionFindsARetiredSegmentSession(t *testing.T) {
	st := &heldLogicalMem{
		heldMem: newHeldMem(),
		conv: &db.LogicalConversation{
			MachineID: "server", SessionID: "side-chat",
			Segments: []logwire.Segment{
				{MachineID: "server", SessionID: "side-chat", State: "retired"},
				{MachineID: "mobile", SessionID: "mobile-chat", State: "retired"},
				{MachineID: "linux", SessionID: "linux-chat", State: "active"},
			},
		},
	}
	d := newTestDevices(t)
	d.opts.Store = st
	d.held.rows = map[string][]*heldRow{
		"mobile": {newHeldRow(db.HeldOperation{MachineID: "mobile", SessionID: "mobile-chat", OpID: "failed-old", State: db.HeldFailed})},
	}

	r, err := d.heldFindForOwner(t.Context(), "server", "side-chat", "failed-old", true)
	if err != nil || r == nil || r.MachineID != "mobile" || r.SessionID != "mobile-chat" {
		t.Fatalf("owner lookup = %+v, %v; want mobile/mobile-chat", r, err)
	}
}
