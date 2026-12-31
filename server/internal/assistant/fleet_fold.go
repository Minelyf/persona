package assistant

import (
	"context"

	"github.com/nwverse/persona/server/internal/assistant/archiveread"
	"github.com/nwverse/persona/server/internal/assistant/fleetinventory"
	"github.com/nwverse/persona/server/internal/assistant/fleetstate"
	"github.com/nwverse/persona/server/internal/assistant/logicalhistory"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/proto"
)

func (s *Service) foldPlacement(machine, sid string) (underMachine, under, as, side string, via []string) {
	return s.fleet.foldBook.Placement(machine, sid)
}

func (s *Service) reviewerHiddenFor(machine string) map[string]bool {
	rev, keys := s.sessionReviewComp().ReviewerKeys(context.Background())
	return s.todos.reviewersOn(machine, rev, keys)
}

// foldSeedMachine builds lightweight fold entries for another machine that has not yet entered foldMeta (for instance
// when a cross-machine child arrives after its parent machine was already folded via the single-machine fast path).
func (s *Service) foldSeedMachine(machine string, opts ...inventoryOption) []fleetinventory.Entry {
	if !s.fleetOn() {
		return nil
	}
	raw, _ := s.nodeSessions(machine, nil, false)
	if len(raw) == 0 {
		return nil
	}
	rows := s.decorateInventory(machine, raw, false, opts...)
	if snap := s.agentArchives.snapshot.Load(); snap != nil {
		release := s.agentArchives.snapshot.Read()
		archiveread.MarkSessions(machine, rows, *snap, nil, 0)
		release()
	}
	for i := range rows {
		rows[i].SetHiddenByDirectory(s.hiddenByDirectory(machine, rows[i]))
	}
	s.agentPrefs().ApplyHiddenSessions(machine, rows)
	return fleetinventory.Entries(rows, s.reviewerHiddenFor(machine))
}

// foldPresenceKeep is the fleet-membership predicate the fold book uses to prune removed machines. It composes the
// logical-device index read lazily (the book calls it under the fold lock, as before) without running that read here.
func (s *Service) foldPresenceKeep() func(machine string) bool {
	if s.devs == nil {
		return nil
	}
	if d, ok := s.devs.(*logicalhistory.LogicalDevices); ok {
		return fleetinventory.FoldMachinePresence(d.Devices.Has, func() ([]db.LogicalConversation, error) {
			rows, _, err := s.logicalHistory().ReadLogicalIndex(true)
			return rows, err
		})
	}
	return s.devs.Has
}

// foldEffects is the root effect adapter the fold book triggers after releasing its lock.
type foldEffects struct{ s *Service }

func (e foldEffects) Publish(machine string) {
	if e.s.fleetOn() {
		go e.s.publishSessions(machine)
	}
}

func (e foldEffects) RefreshCards() {
	if e.s.fleetOn() {
		go e.s.refreshPendingCards()
	}
}

func (e foldEffects) HasPendingCardOn(machines map[string]bool) bool {
	if !e.s.fleetOn() {
		return false
	}
	return e.s.hasPendingCardOn(machines)
}

func (s *Service) hasPendingCardOn(machines map[string]bool) bool {
	if len(machines) == 0 {
		return false
	}
	return hasPendingCardOn(s.fleet.cards.Views(), machines)
}

// hasPendingCardOn reports whether an unclaimed active card exists for one of the machines.
func hasPendingCardOn(views []fleetstate.ActiveCardView, machines map[string]bool) bool {
	for _, v := range views {
		if !v.Claimed() && machines[v.MachineID()] {
			return true
		}
	}
	return false
}

// foldInventory folds machine's complete list: unrelated machines (neither hosting nor referenced by a cross-machine
// subagent) take the single-machine fast path inside fleetinventory.
func (s *Service) foldInventory(machine string, list []proto.Session, opts ...inventoryOption) {
	s.foldInventoryWithRetained(machine, list, archiveread.Part{}, opts...)
}

// foldInventoryWithRetained folds list (which may exclude archived sessions under Hello.ArchivedApart) while keeping
// archived sessions in the per-machine subagent negative-cache retention set so alternating publish and live-refresh
// rounds do not evict archived entries. The root prepares and decorates the list; the FoldBook owns the index, lock
// and cross-machine recomputation.
func (s *Service) foldInventoryWithRetained(machine string, list []proto.Session, archived archiveread.Part, opts ...inventoryOption) {
	// Include remembered archive rows added after live inventory decoration, then prune negative lookup cache entries
	// against the machine's full visible + archived retention set.
	s.decorateSubagents(context.Background(), machine, list)
	s.pruneSubagentChecked(machine, list, archived)
	for i := range list {
		list[i].SetHiddenByDirectory(s.hiddenByDirectory(machine, list[i]))
	}
	s.agentPrefs().ApplyHiddenSessions(machine, list)
	hidden := s.reviewerHiddenFor(machine)
	todoOrigins := s.todos.sessionIndex().Origins()

	s.fleet.foldBook.FoldWithRetained(
		machine, list, hidden, todoOrigins,
		func(parent string) []fleetinventory.Entry { return s.foldSeedMachine(parent, opts...) },
		s.foldPresenceKeep(),
		foldEffects{s},
	)
}

// foldSubset puts on rows decorated without the rest of their machine's list what its last complete list folded them
// as: a single row pushed on its own keeps its folded_under, folded_under_machine_id, folded_as, folded_side and children.
func (s *Service) foldSubset(machine string, list []proto.Session) {
	s.fleet.foldBook.ApplySubset(machine, list)
}

// foldedUnderWithMachine is the session machine's session sid folded under in its last complete list, with that one's
// machine ("" when same machine or none), why when it is no child and the side session it belongs to when through one.
func (s *Service) foldedUnderWithMachine(machine, sid string) (underMachine, under, as, side string) {
	return s.fleet.foldBook.FoldedUnder(machine, sid)
}

// pruneRemovedFoldMachines drops any removed machine's cached cross-machine fold entries and republishes affected
// remaining machines through the book.
func (s *Service) pruneRemovedFoldMachines() {
	if !s.fleetOn() {
		return
	}
	s.fleet.foldBook.PruneRemoved(s.foldPresenceKeep(), foldEffects{s})
}
