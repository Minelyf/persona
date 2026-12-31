package fleetinventory

import (
	"maps"
	"slices"
	"sync"

	"github.com/nwverse/persona/server/internal/proto"
)

// FoldEffects are the root-owned effects the fold algorithm triggers after releasing its lock: republishing a
// machine's list and refreshing pending interaction cards. The root decides whether a fleet is on and runs them
// asynchronously; the book only decides which machines changed.
type FoldEffects interface {
	Publish(machine string)
	RefreshCards()
	HasPendingCardOn(machines map[string]bool) bool
}

// FoldBook owns the last complete fold per machine, the lightweight entries for machines participating in
// cross-machine subagent hierarchies, and the cross-machine parent/child index. Its mutex is the single fold lock the
// root's list decoration and publication paths took before the state moved here; maps are never handed out.
type FoldBook struct {
	mu sync.Mutex

	folds         map[string]Fold
	meta          map[string][]Entry
	crossParents  map[string]map[string]bool // childMachine -> referenced parentMachines
	crossChildren map[string]map[string]bool // parentMachine -> referencing childMachines
}

// FoldFor returns the last complete fold for a machine as a value snapshot (the Fold maps are unexported but its
// exported accessors read them).
func (b *FoldBook) FoldFor(machine string) Fold {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.folds[machine]
}

// Placement reports where session sid folds under in machine's last complete list, with the same-machine parent and
// the nearest-row chain via.
func (b *FoldBook) Placement(machine, sid string) (underMachine, under, as, side string, via []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	f := b.folds[machine]
	underMachine, under, as, side = f.Placement(sid)
	return underMachine, under, as, side, f.Via(sid)
}

// FoldedUnder returns the parent placement without the via chain.
func (b *FoldBook) FoldedUnder(machine, sid string) (underMachine, under, as, side string) {
	um, u, a, s, _ := b.Placement(machine, sid)
	return um, u, a, s
}

// MetaPresent reports whether machine has fold metadata cached.
func (b *FoldBook) MetaPresent(machine string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.meta[machine] != nil
}

// FoldPresent reports whether machine has a computed fold cached.
func (b *FoldBook) FoldPresent(machine string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, ok := b.folds[machine]
	return ok
}

// CrossParents returns a copy of the parent machines referenced by child machine.
func (b *FoldBook) CrossParents(machine string) map[string]bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if p := b.crossParents[machine]; len(p) > 0 {
		return maps.Clone(p)
	}
	return nil
}

// CrossChildren returns a copy of the child machines referencing parent machine.
func (b *FoldBook) CrossChildren(machine string) map[string]bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if c := b.crossChildren[machine]; len(c) > 0 {
		return maps.Clone(c)
	}
	return nil
}

// Edge reports the two directions of the parent/child index between child and parent.
func (b *FoldBook) Edge(child, parent string) (childReferencesParent, parentReferencesChild bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.crossParents[child][parent], b.crossChildren[parent][child]
}

// TodoLinked is the fold's todo-linked child counts for one machine, read under the fold lock.
func (b *FoldBook) TodoLinked(machine string) map[string]proto.SessionChildren {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.folds[machine].TodoLinked()
}

// ApplySubset puts on rows that were folded without the rest of their machine's list what the last complete list
// folded them as: a single row pushed on its own keeps its folded_under, folded_under_machine_id, folded_as,
// folded_side and children.
func (b *FoldBook) ApplySubset(machine string, list []proto.Session) {
	b.mu.Lock()
	f := b.folds[machine]
	b.mu.Unlock()
	f.Apply(list)
}

// RemovedMachinesLocked removes machines confirmed absent from the index and returns the machines whose
// cross-machine parent or child edge was broken by the removal. Caller holds b.mu.
func (b *FoldBook) removedMachinesLocked(keep func(string) bool) []string {
	if keep == nil || len(b.meta) == 0 {
		return nil
	}
	return DropRemovedFoldMachines(keep, b.meta, b.folds, b.crossParents, b.crossChildren)
}

// PruneRemoved drops any removed machine's cached cross-machine entries and republishes the remaining machines whose
// parent rollup or child fold changed. The root supplies the fleet-presence predicate and the publication effects.
func (b *FoldBook) PruneRemoved(keep func(string) bool, effects FoldEffects) {
	b.mu.Lock()
	if len(b.meta) == 0 {
		b.mu.Unlock()
		return
	}
	affected := b.removedMachinesLocked(keep)
	if len(affected) == 0 {
		b.mu.Unlock()
		return
	}
	comp := CrossComponent(b.crossParents, b.crossChildren, affected...)
	sub := make(map[string][]Entry, len(comp))
	for m := range comp {
		if rows, ok := b.meta[m]; ok {
			sub[m] = rows
		}
	}
	recomputed := FoldFleetEntries(sub)
	var changedOthers []string
	var cardChanged map[string]bool
	for m, next := range recomputed {
		prev := b.folds[m]
		b.folds[m] = next
		if !SameRows(prev, next) {
			changedOthers = append(changedOthers, m)
		}
		if !SamePlacement(prev, next) {
			if cardChanged == nil {
				cardChanged = map[string]bool{}
			}
			cardChanged[m] = true
		}
		if len(b.crossParents[m]) == 0 && len(b.crossChildren[m]) == 0 {
			delete(b.meta, m)
		}
	}
	if len(b.meta) == 0 {
		b.meta = nil
	}
	b.mu.Unlock()
	notifyFoldDependents(changedOthers, cardChanged, effects)
}

// FoldWithRetained folds machine's already decorated and hidden-filtered list while keeping archived sessions in the
// negative-cache retention set the caller pruned. Hidden is the directory/reviewer hidden set and todoOrigins the
// current todo origin index; seed builds entries for a cross-machine parent that has not entered meta yet; keep
// reports fleet membership for removed-machine pruning. The root owns decoration and the seed loader; this method
// owns the fold index, its lock and the cross-machine recomputation.
func (b *FoldBook) FoldWithRetained(
	machine string,
	list []proto.Session,
	hidden map[string]bool,
	todoOrigins map[string]string,
	seed func(parentMachine string) []Entry,
	keep func(string) bool,
	effects FoldEffects,
) {
	crossRefs := CrossParentMachines(machine, list)

	b.mu.Lock()
	participates := len(crossRefs) > 0 || len(b.crossParents[machine]) > 0 || len(b.crossChildren[machine]) > 0
	if !participates {
		b.mu.Unlock()
		f := FoldSessionsWithTodos(list, hidden, todoOrigins)
		b.mu.Lock()
		// Recheck cross-machine membership under the lock before storing the local fold so we never overwrite a
		// cross-machine child rollup attached concurrently while FoldSessions ran.
		if len(b.crossParents[machine]) == 0 && len(b.crossChildren[machine]) == 0 {
			if b.folds == nil {
				b.folds = map[string]Fold{}
			}
			prev := b.folds[machine]
			b.folds[machine] = f
			b.mu.Unlock()
			f.Apply(list)
			if !SamePlacement(prev, f) && effects.HasPendingCardOn(map[string]bool{machine: true}) {
				effects.RefreshCards()
			}
			return
		}
		// Membership changed concurrently: stay on the lock and continue into the cross-machine path.
	}
	var missing []string
	for pm := range crossRefs {
		if pm != machine && b.meta[pm] == nil {
			missing = append(missing, pm)
		}
	}
	b.mu.Unlock()

	var seeded map[string][]Entry
	if len(missing) > 0 && seed != nil {
		seeded = make(map[string][]Entry, len(missing))
		for _, pm := range missing {
			if rows := seed(pm); rows != nil {
				seeded[pm] = rows
			}
		}
	}

	entries := EntriesWithTodos(list, hidden, todoOrigins)
	b.mu.Lock()
	removedAffected := b.removedMachinesLocked(keep)
	if b.meta == nil {
		b.meta = map[string][]Entry{}
	}
	seededAny := false
	for pm, rows := range seeded {
		if b.meta[pm] == nil {
			b.meta[pm] = rows
			seededAny = true
		}
	}
	prevEntries, hadEntries := b.meta[machine]
	addedParents, detachedParents := UpdateCrossEdges(&b.crossParents, &b.crossChildren, machine, crossRefs)
	b.meta[machine] = entries

	// Short-circuit only when fold inputs, graph edges (added or detached), and fleet membership are unchanged.
	if hadEntries && !seededAny && len(removedAffected) == 0 && len(addedParents) == 0 && len(detachedParents) == 0 && slices.Equal(prevEntries, entries) {
		cur := b.folds[machine]
		b.mu.Unlock()
		cur.Apply(list)
		return
	}

	seeds := make([]string, 0, 1+len(detachedParents)+len(removedAffected))
	seeds = append(seeds, machine)
	seeds = append(seeds, detachedParents...)
	seeds = append(seeds, removedAffected...)
	comp := CrossComponent(b.crossParents, b.crossChildren, seeds...)

	sub := make(map[string][]Entry, len(comp))
	for m := range comp {
		if rows, ok := b.meta[m]; ok {
			sub[m] = rows
		}
	}
	recomputed := FoldFleetEntries(sub)
	if b.folds == nil {
		b.folds = map[string]Fold{}
	}
	var changedOthers []string
	var cardChanged map[string]bool
	for m, next := range recomputed {
		prev := b.folds[m]
		b.folds[m] = next
		if m != machine && !SameRows(prev, next) {
			changedOthers = append(changedOthers, m)
		}
		if !SamePlacement(prev, next) {
			if cardChanged == nil {
				cardChanged = map[string]bool{}
			}
			cardChanged[m] = true
		}
		if len(b.crossParents[m]) == 0 && len(b.crossChildren[m]) == 0 {
			delete(b.meta, m)
		}
	}
	if len(b.meta) == 0 {
		b.meta = nil
	}
	cur := recomputed[machine]
	b.mu.Unlock()
	cur.Apply(list)
	notifyFoldDependents(changedOthers, cardChanged, effects)
}

// notifyFoldDependents republishes changed machines and refreshes pending cards when a folded target changed.
func notifyFoldDependents(republish []string, cardMachines map[string]bool, effects FoldEffects) {
	for _, other := range republish {
		effects.Publish(other)
	}
	if len(cardMachines) > 0 && effects.HasPendingCardOn(cardMachines) {
		effects.RefreshCards()
	}
}
