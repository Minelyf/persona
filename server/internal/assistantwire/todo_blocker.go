package assistantwire

import "github.com/nwverse/persona/server/internal/wireids"

// TodoBlockerID identifies one persisted blocker edge.
type TodoBlockerID string

// TodoActiveBlockerKind identifies the condition recorded on a blocker edge.
// Unknown values retain their wire string and fail Valid.
type TodoActiveBlockerKind string

const (
	TodoActiveBlockerKindManualWait    TodoActiveBlockerKind = "manual_wait"
	TodoActiveBlockerKindTodoDone      TodoActiveBlockerKind = "todo_done"
	TodoActiveBlockerKindTodoStage     TodoActiveBlockerKind = "todo_stage"
	TodoActiveBlockerKindExternalPR    TodoActiveBlockerKind = "external_pr"
	TodoActiveBlockerKindWriteConflict TodoActiveBlockerKind = "write_conflict"
	TodoActiveBlockerKindMergeTrain    TodoActiveBlockerKind = "merge_train"
	TodoActiveBlockerKindOwnerDecision TodoActiveBlockerKind = "owner_decision"
)

// Valid reports whether k identifies a recognized blocker condition.
func (k TodoActiveBlockerKind) Valid() bool {
	switch k {
	case TodoActiveBlockerKindManualWait, TodoActiveBlockerKindTodoDone, TodoActiveBlockerKindTodoStage, TodoActiveBlockerKindExternalPR,
		TodoActiveBlockerKindWriteConflict, TodoActiveBlockerKindMergeTrain, TodoActiveBlockerKindOwnerDecision:
		return true
	}
	return false
}

// TodoBlockerState describes the recorded lifecycle of a blocker edge.
// Unknown values retain their wire string and fail Valid.
type TodoBlockerState string

const (
	TodoBlockerStateActive    TodoBlockerState = "active"
	TodoBlockerStateResolved  TodoBlockerState = "resolved"
	TodoBlockerStateCancelled TodoBlockerState = "cancelled"
)

// Valid reports whether s is a recognized blocker lifecycle state.
func (s TodoBlockerState) Valid() bool {
	switch s {
	case TodoBlockerStateActive, TodoBlockerStateResolved, TodoBlockerStateCancelled:
		return true
	}
	return false
}

// TodoSharedBlockerKind identifies the common target of a group of blocked to-dos.
// Unknown values retain their wire string and fail Valid.
type TodoSharedBlockerKind string

const (
	TodoSharedBlockerKindPullRequest    TodoSharedBlockerKind = "pull_request"
	TodoSharedBlockerKindIssue          TodoSharedBlockerKind = "issue"
	TodoSharedBlockerKindExternalTarget TodoSharedBlockerKind = "external_target"
	TodoSharedBlockerKindTodo           TodoSharedBlockerKind = "todo"
)

// Valid reports whether k identifies a recognized shared blocker target.
func (k TodoSharedBlockerKind) Valid() bool {
	switch k {
	case TodoSharedBlockerKindPullRequest, TodoSharedBlockerKindIssue, TodoSharedBlockerKindExternalTarget, TodoSharedBlockerKindTodo:
		return true
	}
	return false
}

// TodoBlockerTargetStatus is the lifecycle status of a resolved prerequisite to-do.
type TodoBlockerTargetStatus string

const (
	TodoBlockerTargetOpen      TodoBlockerTargetStatus = "open"
	TodoBlockerTargetDone      TodoBlockerTargetStatus = "done"
	TodoBlockerTargetCancelled TodoBlockerTargetStatus = "cancelled"
)

// TodoActiveBlocker is an active blocker edge on a to-do row under todos_v2.
type TodoActiveBlocker struct {
	ID           TodoBlockerID           `json:"id"`
	Kind         TodoActiveBlockerKind   `json:"kind"`
	TargetRef    string                  `json:"target_ref"`
	State        TodoBlockerState        `json:"state"`
	Attempts     int                     `json:"attempts,omitempty"`
	TargetTitle  string                  `json:"target_title,omitempty"`
	TargetStatus TodoBlockerTargetStatus `json:"target_status,omitempty"`
}

// TodoSharedBlocker groups two or more open to-dos waiting on the same target under todos_v2.
type TodoSharedBlocker struct {
	Key          string                  `json:"key"`
	Kind         TodoSharedBlockerKind   `json:"kind"`
	Label        string                  `json:"label"`
	URL          string                  `json:"url,omitempty"`
	TodoIDs      []wireids.TodoID        `json:"todo_ids"`
	Count        int                     `json:"count"`
	TargetTodoID wireids.TodoID          `json:"target_todo_id,omitempty"`
	TargetStatus TodoBlockerTargetStatus `json:"target_status,omitempty"`
}
