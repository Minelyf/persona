package state

import "github.com/nwverse/persona/server/internal/domainkit/defect"

// SectionOf places a to-do from its two canonical states. Waiting states carry their own actor or CanWait.
func SectionOf(lifecycle TodoLifecycle, execution ExecutionState) DisplaySection {
	if lifecycle == nil || execution == nil {
		defect.Raise("state.SectionOf", "a zero lifecycle or execution state")
	}
	switch lifecycle.todoLifecycle() {
	case lifecycleSomeday:
		return DisplaySectionSomeday()
	case lifecycleDelivered:
		return DisplaySectionNeedsYou()
	case lifecycleClosed:
		return DisplaySectionDone()
	case lifecycleCancelled:
		return DisplaySectionCancelled()
	}
	switch x := execution.(type) {
	case executionStateWaitingAgentInput:
		if x.actor == WaitActorOwner() {
			return DisplaySectionNeedsYou()
		}
		return DisplaySectionWorking()
	case executionStateWaitingOwner:
		if x.canWait == CanWaitYes() {
			return DisplaySectionCanWait()
		}
		return DisplaySectionNeedsYou()
	}
	table := [...]DisplaySection{
		executionIdle:            DisplaySectionTodo(),
		executionQueued:          DisplaySectionWorking(),
		executionRunning:         DisplaySectionWorking(),
		executionWaitingExternal: DisplaySectionWaiting(),
		executionNeedsReview:     DisplaySectionPendingReview(),
		executionStartFailed:     DisplaySectionNeedsYou(),
	}
	return table[execution.executionState()]
}
