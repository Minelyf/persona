// Package stateadapt converts the to-do FSM to and from manager storage records.
//
//persona:layer adapter
package stateadapt

import (
	"errors"
	"fmt"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/todo/state"
	"github.com/nwverse/persona/server/internal/domainkit/instant"
	"github.com/nwverse/persona/server/internal/domainkit/outcome"
)

// Record is the manager's stored state and its repository revision. An empty axis is read from the legacy facts.
type Record struct {
	Lifecycle, CloseReason, ExecutionState string
	AskID, WaitActor                       string
	CanWait                                *bool
	WaitSource, WaitReference, Wake        string
	WakeAt                                 *int64
	ReopenEpoch, RunEpoch, RepoRevision    int64
}

// Store records both axes and their guards.
func Store(snapshot state.Snapshot) Record {
	var r writer
	snapshot.Accept(&r)
	return r.Record
}

type writer struct{ Record }

func (w *writer) VisitSnapshot(lifecycle state.TodoLifecycle, execution state.ExecutionState, epochs state.Epochs) {
	lifecycle.Accept(w)
	execution.Accept(w)
	epochs.Accept(w)
}

func (w *writer) VisitEpochs(reopen state.ReopenEpoch, run state.RunEpoch, repo state.RepoRevision) {
	w.ReopenEpoch, w.RunEpoch, w.RepoRevision = reopen.Wire(), run.Wire(), repo.Wire()
}

func (w *writer) VisitOpen()      { w.Lifecycle = "open" }
func (w *writer) VisitSomeday()   { w.Lifecycle = "someday" }
func (w *writer) VisitDelivered() { w.Lifecycle = "delivered" }
func (w *writer) VisitCancelled() { w.Lifecycle = "cancelled" }
func (w *writer) VisitClosed(reason state.CloseReason) {
	w.Lifecycle = "closed"
	reason.Accept(w)
}
func (w *writer) VisitUserDone()        { w.CloseReason = "user_done" }
func (w *writer) VisitAccepted()        { w.CloseReason = "accepted" }
func (w *writer) VisitConcernReported() { w.CloseReason = "concern_reported" }
func (w *writer) VisitMergedInto()      { w.CloseReason = "merged_into" }

func (w *writer) VisitIdle()        { w.ExecutionState = "idle" }
func (w *writer) VisitQueued()      { w.ExecutionState = "queued" }
func (w *writer) VisitRunning()     { w.ExecutionState = "running" }
func (w *writer) VisitNeedsReview() { w.ExecutionState = "needs_review" }
func (w *writer) VisitStartFailed() { w.ExecutionState = "start_failed" }
func (w *writer) VisitWaitingAgentInput(ask state.AskID, actor state.WaitActor) {
	w.ExecutionState, w.AskID = "waiting_agent_input", ask.Wire()
	actor.Accept(w)
}
func (w *writer) VisitWaitingOwner(ask state.AskID, canWait state.CanWait) {
	canWaitValue := canWait.Wire()
	w.ExecutionState, w.AskID, w.CanWait = "waiting_owner", ask.Wire(), &canWaitValue
}
func (w *writer) VisitWaitingExternal(target state.WaitTarget, wake state.Wake) {
	w.ExecutionState = "waiting_external"
	target.Accept(w)
	wake.Accept(w)
}
func (w *writer) VisitSupervisor() { w.WaitActor = "supervisor" }
func (w *writer) VisitOwner()      { w.WaitActor = "owner" }

func (w *writer) VisitWaitTarget(source state.WaitSource, ref state.WaitReference) {
	w.WaitSource, w.WaitReference = source.Wire(), ref.Wire()
}
func (w *writer) VisitManual()  { w.Wake = "manual" }
func (w *writer) VisitOnEvent() { w.Wake = "on_event" }
func (w *writer) VisitAtTime(at instant.Instant) {
	wakeAt := at.Wire()
	w.Wake = "at_time"
	w.WakeAt = &wakeAt
}

// Restore reads the canonical axes and derives each missing axis from the observed legacy facts.
func Restore(r Record, completion state.LegacyCompletion, activity state.LegacyActivity) (state.Snapshot, error) {
	var axes reader
	epochs, f := outcome.Unpack(state.ParseEpochs(r.ReopenEpoch, r.RunEpoch, r.RepoRevision))
	if f != nil {
		var zero state.Snapshot
		return zero, errors.New("invalid stored todo state epochs")
	}
	if r.Lifecycle == "" || r.ExecutionState == "" {
		state.DeriveLegacy(completion, activity, epochs).Accept(&axes)
	}
	var err error
	if r.Lifecycle != "" {
		axes.lifecycle, err = RestoreLifecycle(r)
		if err != nil {
			var zero state.Snapshot
			return zero, err
		}
	}
	if r.ExecutionState != "" {
		axes.execution, err = RestoreExecution(r)
		if err != nil {
			var zero state.Snapshot
			return zero, err
		}
	}
	snapshot, f := outcome.Unpack(state.RestoreSnapshot(axes.lifecycle, axes.execution, epochs))
	if f != nil {
		return snapshot, errors.New("invalid stored todo state")
	}
	return snapshot, nil
}

type reader struct {
	lifecycle state.TodoLifecycle
	execution state.ExecutionState
}

func (r *reader) VisitSnapshot(lifecycle state.TodoLifecycle, execution state.ExecutionState, _ state.Epochs) {
	r.lifecycle, r.execution = lifecycle, execution
}

// RestoreLifecycle reads the lifecycle in a stored record or a write command.
func RestoreLifecycle(r Record) (state.TodoLifecycle, error) {
	switch r.Lifecycle {
	case "open":
		return state.TodoLifecycleOpen(), nil
	case "someday":
		return state.TodoLifecycleSomeday(), nil
	case "delivered":
		return state.TodoLifecycleDelivered(), nil
	case "cancelled":
		return state.TodoLifecycleCancelled(), nil
	case "closed":
		switch r.CloseReason {
		case "user_done":
			return state.TodoLifecycleClosed(state.CloseReasonUserDone()), nil
		case "accepted":
			return state.TodoLifecycleClosed(state.CloseReasonAccepted()), nil
		case "concern_reported":
			return state.TodoLifecycleClosed(state.CloseReasonConcernReported()), nil
		case "merged_into":
			return state.TodoLifecycleClosed(state.CloseReasonMergedInto()), nil
		default:
			return nil, fmt.Errorf("unknown todo close reason %q", r.CloseReason)
		}
	default:
		return nil, fmt.Errorf("unknown todo lifecycle %q", r.Lifecycle)
	}
}

// RestoreExecution reads the execution state in a stored record or a write command.
func RestoreExecution(r Record) (state.ExecutionState, error) {
	switch r.ExecutionState {
	case "idle":
		return state.ExecutionStateIdle(), nil
	case "queued":
		return state.ExecutionStateQueued(), nil
	case "running":
		return state.ExecutionStateRunning(), nil
	case "needs_review":
		return state.ExecutionStateNeedsReview(), nil
	case "start_failed":
		return state.ExecutionStateStartFailed(), nil
	case "waiting_agent_input":
		return agentInput(r.AskID, r.WaitActor)
	case "waiting_owner":
		if r.CanWait == nil {
			return nil, errors.New("owner wait is missing can_wait")
		}
		return ownerInput(r.AskID, *r.CanWait)
	case "waiting_external":
		return externalWait(r.WaitSource, r.WaitReference, r.Wake, r.WakeAt)
	default:
		return nil, fmt.Errorf("unknown todo execution state %q", r.ExecutionState)
	}
}

func agentInput(id, who string) (state.ExecutionState, error) {
	var actor state.WaitActor
	switch who {
	case "owner":
		actor = state.WaitActorOwner()
	case "supervisor":
		actor = state.WaitActorSupervisor()
	default:
		return nil, fmt.Errorf("unknown todo wait actor %q", who)
	}
	ask, f := outcome.Unpack(state.ParseAskID(id))
	if f != nil {
		return nil, errors.New("invalid todo ask ID")
	}
	wait, f := outcome.Unpack(state.ExecutionStateWaitingAgentInput(ask, actor))
	if f != nil {
		return nil, errors.New("invalid agent input wait")
	}
	return wait, nil
}

func ownerInput(id string, canWait bool) (state.ExecutionState, error) {
	ask, f := outcome.Unpack(state.ParseAskID(id))
	if f != nil {
		return nil, errors.New("invalid todo ask ID")
	}
	waitPolicy := state.CanWaitNo()
	if canWait {
		waitPolicy = state.CanWaitYes()
	}
	wait, f := outcome.Unpack(state.ExecutionStateWaitingOwner(ask, waitPolicy))
	if f != nil {
		return nil, errors.New("invalid owner input wait")
	}
	return wait, nil
}

func externalWait(source, reference, when string, at *int64) (state.ExecutionState, error) {
	target, f := outcome.Unpack(state.ParseWaitTarget(source, reference))
	if f != nil {
		return nil, errors.New("invalid todo wait target")
	}
	var wake state.Wake
	switch when {
	case "manual":
		wake = state.WakeManual()
	case "on_event":
		wake = state.WakeOnEvent()
	case "at_time":
		if at == nil || *at == 0 {
			return nil, errors.New("timed wait is missing its wake time")
		}
		wake = state.WakeAtTime(instant.At(time.Unix(0, *at)))
	default:
		return nil, fmt.Errorf("unknown todo wake %q", when)
	}
	wait, f := outcome.Unpack(state.ExecutionStateWaitingExternal(target, wake))
	if f != nil {
		return nil, errors.New("invalid external wait")
	}
	return wait, nil
}

// RestoreAskID reads the ask ID carried by an answer command.
func RestoreAskID(id string) (state.AskID, state.Fail) {
	return outcome.Unpack(state.ParseAskID(id))
}
