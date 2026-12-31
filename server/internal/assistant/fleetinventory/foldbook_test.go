package fleetinventory

import (
	"testing"

	"github.com/nwverse/persona/server/internal/proto"
)

type foldTestEffects struct{}

func (foldTestEffects) Publish(string) {}
func (foldTestEffects) RefreshCards()  {}
func (foldTestEffects) HasPendingCardOn(map[string]bool) bool {
	return false
}

// Adding an outgoing cross-machine edge to an already-cached parent is never treated as a cache hit even when the
// cached entries are identical: the graph update must recompute the parent rollup.
func TestFoldBookAddedOutgoingEdgeIsCacheMiss(t *testing.T) {
	b := &FoldBook{}
	macList := []proto.Session{{SessionID: "lead", State: proto.StateIdle, MachineID: "mac"}}
	relayList := []proto.Session{{
		SessionID: "mid", State: proto.StateWorking, MachineID: "relay", IsSubagent: true,
		ParentSessionID: "lead",
	}}
	relayList[0].SetParentMachineID("mac")
	// Simulate both machines cached in foldMeta (e.g. via seeding) without the relay -> mac edge recorded yet.
	b.meta = map[string][]Entry{
		"mac":   Entries(macList, nil),
		"relay": Entries(relayList, nil),
	}
	b.folds = map[string]Fold{}

	b.FoldWithRetained("relay", relayList, nil, nil, nil, nil, foldTestEffects{})
	if relayList[0].FoldedUnder() != "lead" || relayList[0].FoldedUnderMachineID() != "mac" {
		t.Fatalf("added outgoing edge was short-circuited: folded=%q machine=%q", relayList[0].FoldedUnder(), relayList[0].FoldedUnderMachineID())
	}
	b.FoldFor("mac").Apply(macList)
	if got := macList[0].Children(); got != (proto.SessionChildren{Total: 1, Working: 1}) {
		t.Fatalf("parent rollup not computed after added outgoing edge: %+v", got)
	}
}
