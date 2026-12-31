package logicalhistory

import (
	"context"
	"testing"

	"github.com/nwverse/persona/server/internal/conversationlog/logwire"
	"github.com/nwverse/persona/server/internal/db"
)

func retainedRootFixture() *db.LogicalConversation {
	return &db.LogicalConversation{
		MachineID: "server", SessionID: "side-chat",
		Segments: []logwire.Segment{
			{MachineID: "server", SessionID: "side-chat", State: "retired"},
			{MachineID: "mobile", SessionID: "mobile-chat", State: "retired"},
			{MachineID: "linux", SessionID: "linux-chat", State: "active"},
		},
	}
}

func TestRetainedInputRootResolvesPhysicalAndLegacyKeys(t *testing.T) {
	conv := retainedRootFixture()
	ix := &retainedInputRootIndex{
		rows: []db.LogicalConversation{*conv},
		index: map[[2]string]*db.LogicalConversation{
			{"server", "side-chat"}:   conv,
			{"mobile", "mobile-chat"}: conv,
			{"linux", "linux-chat"}:   conv,
		},
		aliases:     func(machine string) []string { return []string{machine} },
		sameMachine: func(a, b string) bool { return a == b },
	}
	for _, tc := range []struct{ machine, session string }{
		{"mobile", "mobile-chat"},
		{"linux", "linux-chat"},
		{"forgotten", "side-chat"}, // old computer no longer listed, unique public session
	} {
		got, err := ix.resolve(tc.machine, tc.session)
		if err != nil || got == nil || got.MachineID != "server" || got.SessionID != "side-chat" {
			t.Fatalf("resolve %s/%s = %+v, %v", tc.machine, tc.session, got, err)
		}
	}
	if got, err := ix.resolve("unknown", "other-chat"); err != nil || got != nil {
		t.Fatalf("unrelated session resolved as %+v, %v", got, err)
	}
}

func TestRetainedInputRootDoesNotGuessBetweenAmbiguousRoots(t *testing.T) {
	first := retainedRootFixture()
	second := retainedRootFixture()
	second.MachineID = "other"
	ix := &retainedInputRootIndex{
		rows:        []db.LogicalConversation{*first, *second},
		index:       map[[2]string]*db.LogicalConversation{},
		aliases:     func(machine string) []string { return []string{machine} },
		sameMachine: func(a, b string) bool { return a == b },
	}
	got, err := ix.resolve("forgotten", "side-chat")
	if err != nil || got != nil {
		t.Fatalf("ambiguous public session resolved as %+v, %v", got, err)
	}
}

type ownerLookupStore struct {
	logicalInputDeadlineStore
	convs []db.LogicalConversation
}

func (s *ownerLookupStore) LogicalConversation(_ context.Context, machine, session string) (*db.LogicalConversation, error) {
	for i := range s.convs {
		c := &s.convs[i]
		if c.MachineID == machine && c.SessionID == session {
			return c, nil
		}
	}
	return nil, nil
}

func (s *ownerLookupStore) LogicalConversationsForSession(_ context.Context, session string) ([]db.LogicalConversation, error) {
	var out []db.LogicalConversation
	for _, c := range s.convs {
		if c.SessionID == session {
			out = append(out, c)
		}
	}
	return out, nil
}

func TestCanonicalInputOwnerUsesTheUniqueRootAndSegmentMachine(t *testing.T) {
	conv := retainedRootFixture()
	other := retainedRootFixture()
	other.MachineID = "other"
	other.Segments = nil
	store := &ownerLookupStore{convs: []db.LogicalConversation{*conv, *other}}
	component := &Component{}

	got, err := component.canonicalInputOwner(t.Context(), store, "linux", "side-chat")
	if err != nil || got == nil || got.MachineID != "server" {
		t.Fatalf("segment machine owner = %+v, %v", got, err)
	}

	store.convs = store.convs[:1]
	got, err = component.canonicalInputOwner(t.Context(), store, "unrelated-old-machine", "side-chat")
	if err != nil || got == nil || got.MachineID != "server" {
		t.Fatalf("unique root with stale machine = %+v, %v", got, err)
	}
}
