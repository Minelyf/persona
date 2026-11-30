package topology

// BlockerState is the lifecycle of a persisted prerequisite. Its zero value is unknown.
type BlockerState struct{ name string }

func BlockerStateActive() BlockerState    { return BlockerState{"active"} }
func BlockerStateSatisfied() BlockerState { return BlockerState{"satisfied"} }
func BlockerStateCancelled() BlockerState { return BlockerState{"cancelled"} }

func (s BlockerState) transition(next BlockerState) bool {
	return s == BlockerStateActive() && (next == BlockerStateSatisfied() || next == BlockerStateCancelled()) ||
		s == BlockerStateSatisfied() && next == BlockerStateActive()
}

const (
	TodoDone   = "todo_done"
	PRMerged   = "pr_merged"
	ManualWait = "manual_wait"
)
