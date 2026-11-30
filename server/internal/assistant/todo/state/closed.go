package state

import (
	"github.com/nwverse/persona/server/internal/domainkit/defect"
	"github.com/nwverse/persona/server/internal/domainkit/fail"
	"github.com/nwverse/persona/server/internal/domainkit/instant"
	"github.com/nwverse/persona/server/internal/domainkit/outcome"
)

// Wake is a wake as state knows it: manual, on event or at time. The zero Wake is nil. Only its constructors make one.
type Wake interface {
	Accept(v WakeVisitor)
	wake()
}

// WakeVisitor is told which wake it is, with what it holds.
type WakeVisitor interface {
	VisitManual()
	VisitOnEvent()
	VisitAtTime(at instant.Instant)
}

// wakeManual is the manual wake.
type wakeManual struct{}

// wakeOnEvent is the on event wake.
type wakeOnEvent struct{}

// wakeAtTime is the at time wake, with its at.
type wakeAtTime struct{ at instant.Instant }

// WakeManual is the manual wake.
func WakeManual() Wake { return wakeManual{} }

// WakeOnEvent is the on event wake.
func WakeOnEvent() Wake { return wakeOnEvent{} }

// WakeAtTime is the at time wake with its at. Passing the zero instant raises a defect.
func WakeAtTime(at instant.Instant) Wake {
	var noInstant instant.Instant
	if at == noInstant {
		defect.Raise("state.WakeAtTime", "the zero Instant")
	}
	return wakeAtTime{at: at}
}

func (wakeManual) Accept(v WakeVisitor)   { v.VisitManual() }
func (wakeOnEvent) Accept(v WakeVisitor)  { v.VisitOnEvent() }
func (x wakeAtTime) Accept(v WakeVisitor) { v.VisitAtTime(x.at) }
func (wakeManual) wake()                  {}
func (wakeOnEvent) wake()                 {}
func (wakeAtTime) wake()                  {}

// CloseReason is a close reason as state knows it: user done, accepted, concern reported or merged into.
// The zero CloseReason is no close reason; only its constructors make one, and Accept raises a defect on it.
type CloseReason struct{ closeReason uint8 }

// CloseReasonUserDone is the user done close reason.
func CloseReasonUserDone() CloseReason { return CloseReason{closeReason: 1} }

// CloseReasonAccepted is the accepted close reason.
func CloseReasonAccepted() CloseReason { return CloseReason{closeReason: 2} }

// CloseReasonConcernReported is the concern reported close reason.
func CloseReasonConcernReported() CloseReason { return CloseReason{closeReason: 3} }

// CloseReasonMergedInto is the merged into close reason.
func CloseReasonMergedInto() CloseReason { return CloseReason{closeReason: 4} }

// CloseReasonVisitor is told which close reason it is.
type CloseReasonVisitor interface {
	VisitUserDone()
	VisitAccepted()
	VisitConcernReported()
	VisitMergedInto()
}

// Accept tells v which close reason it is; the zero CloseReason is a defect.
func (c CloseReason) Accept(v CloseReasonVisitor) {
	switch c.closeReason {
	case 1:
		v.VisitUserDone()
	case 2:
		v.VisitAccepted()
	case 3:
		v.VisitConcernReported()
	case 4:
		v.VisitMergedInto()
	default:
		defect.Raise("state.CloseReason.Accept", "the zero CloseReason")
	}
}

// WaitActor is a wait actor as state knows it: supervisor or owner. The zero WaitActor is no wait actor; only its
// constructors make one, and Accept raises a defect on it.
type WaitActor struct{ waitActor uint8 }

// WaitActorSupervisor is the supervisor wait actor.
func WaitActorSupervisor() WaitActor { return WaitActor{waitActor: 1} }

// WaitActorOwner is the owner wait actor.
func WaitActorOwner() WaitActor { return WaitActor{waitActor: 2} }

// WaitActorVisitor is told which wait actor it is.
type WaitActorVisitor interface {
	VisitSupervisor()
	VisitOwner()
}

// Accept tells v which wait actor it is; the zero WaitActor is a defect.
func (w WaitActor) Accept(v WaitActorVisitor) {
	switch w.waitActor {
	case 1:
		v.VisitSupervisor()
	case 2:
		v.VisitOwner()
	default:
		defect.Raise("state.WaitActor.Accept", "the zero WaitActor")
	}
}

// DisplaySection is a display section as state knows it: needs you, can wait, working, waiting, pending review, done,
// cancelled, someday or todo. The zero DisplaySection is no display section; only its constructors make one, and Accept
// raises a defect on it.
type DisplaySection struct{ displaySection string }

// DisplaySectionNeedsYou is the needs you display section.
func DisplaySectionNeedsYou() DisplaySection { return DisplaySection{displaySection: "needs_you"} }

// DisplaySectionCanWait is the can wait display section.
func DisplaySectionCanWait() DisplaySection { return DisplaySection{displaySection: "can_wait"} }

// DisplaySectionWorking is the working display section.
func DisplaySectionWorking() DisplaySection { return DisplaySection{displaySection: "working"} }

// DisplaySectionWaiting is the waiting display section.
func DisplaySectionWaiting() DisplaySection { return DisplaySection{displaySection: "waiting"} }

// DisplaySectionPendingReview is the pending review display section.
func DisplaySectionPendingReview() DisplaySection {
	return DisplaySection{displaySection: "pending_review"}
}

// DisplaySectionDone is the done display section.
func DisplaySectionDone() DisplaySection { return DisplaySection{displaySection: "done"} }

// DisplaySectionCancelled is the cancelled display section.
func DisplaySectionCancelled() DisplaySection { return DisplaySection{displaySection: "cancelled"} }

// DisplaySectionSomeday is the someday display section.
func DisplaySectionSomeday() DisplaySection { return DisplaySection{displaySection: "someday"} }

// DisplaySectionTodo is the todo display section.
func DisplaySectionTodo() DisplaySection { return DisplaySection{displaySection: "todo"} }

// DisplaySectionVisitor is told which display section it is.
type DisplaySectionVisitor interface {
	VisitNeedsYou()
	VisitCanWait()
	VisitWorking()
	VisitWaiting()
	VisitPendingReview()
	VisitDone()
	VisitCancelled()
	VisitSomeday()
	VisitTodo()
}

// Accept tells v which display section it is; the zero DisplaySection is a defect.
func (x DisplaySection) Accept(v DisplaySectionVisitor) {
	switch x.displaySection {
	case "needs_you":
		v.VisitNeedsYou()
	case "can_wait":
		v.VisitCanWait()
	case "working":
		v.VisitWorking()
	case "waiting":
		v.VisitWaiting()
	case "pending_review":
		v.VisitPendingReview()
	case "done":
		v.VisitDone()
	case "cancelled":
		v.VisitCancelled()
	case "someday":
		v.VisitSomeday()
	case "todo":
		v.VisitTodo()
	default:
		defect.Raise("state.DisplaySection.Accept", "the zero DisplaySection")
	}
}

// Wire is the canonical display section. Adapters only.
func (s DisplaySection) Wire() string { return s.displaySection }

// TodoLifecycle is a todo lifecycle as state knows it: open, someday, delivered, closed or cancelled.
// The zero TodoLifecycle is nil. Only its constructors make one.
type TodoLifecycle interface {
	Accept(v TodoLifecycleVisitor)
	todoLifecycle() lifecycleKind
}

// TodoLifecycleVisitor is told which todo lifecycle it is, with what it holds.
type TodoLifecycleVisitor interface {
	VisitOpen()
	VisitSomeday()
	VisitDelivered()
	VisitClosed(closeReason CloseReason)
	VisitCancelled()
}

// todoLifecycleOpen is the open todo lifecycle.
type todoLifecycleOpen struct{}

// todoLifecycleSomeday is the someday todo lifecycle.
type todoLifecycleSomeday struct{}

// todoLifecycleDelivered is the delivered todo lifecycle.
type todoLifecycleDelivered struct{}

// todoLifecycleClosed is the closed todo lifecycle, with its close reason.
type todoLifecycleClosed struct{ closeReason CloseReason }

// todoLifecycleCancelled is the cancelled todo lifecycle.
type todoLifecycleCancelled struct{}

// TodoLifecycleOpen is the open todo lifecycle.
func TodoLifecycleOpen() TodoLifecycle { return todoLifecycleOpen{} }

// TodoLifecycleSomeday is the someday todo lifecycle.
func TodoLifecycleSomeday() TodoLifecycle { return todoLifecycleSomeday{} }

// TodoLifecycleDelivered is the delivered todo lifecycle.
func TodoLifecycleDelivered() TodoLifecycle { return todoLifecycleDelivered{} }

// TodoLifecycleClosed is the closed todo lifecycle with its close reason. Passing the zero reason raises a defect.
func TodoLifecycleClosed(closeReason CloseReason) TodoLifecycle {
	var noCloseReason CloseReason
	if closeReason == noCloseReason {
		defect.Raise("state.TodoLifecycleClosed", "the zero CloseReason")
	}
	return todoLifecycleClosed{closeReason: closeReason}
}

// TodoLifecycleCancelled is the cancelled todo lifecycle.
func TodoLifecycleCancelled() TodoLifecycle { return todoLifecycleCancelled{} }

func (todoLifecycleOpen) Accept(v TodoLifecycleVisitor)      { v.VisitOpen() }
func (todoLifecycleSomeday) Accept(v TodoLifecycleVisitor)   { v.VisitSomeday() }
func (todoLifecycleDelivered) Accept(v TodoLifecycleVisitor) { v.VisitDelivered() }
func (x todoLifecycleClosed) Accept(v TodoLifecycleVisitor)  { v.VisitClosed(x.closeReason) }
func (todoLifecycleCancelled) Accept(v TodoLifecycleVisitor) { v.VisitCancelled() }
func (todoLifecycleOpen) todoLifecycle() lifecycleKind       { return lifecycleOpen }
func (todoLifecycleSomeday) todoLifecycle() lifecycleKind    { return lifecycleSomeday }
func (todoLifecycleDelivered) todoLifecycle() lifecycleKind  { return lifecycleDelivered }
func (todoLifecycleClosed) todoLifecycle() lifecycleKind     { return lifecycleClosed }
func (todoLifecycleCancelled) todoLifecycle() lifecycleKind  { return lifecycleCancelled }

// ExecutionState is an execution state as state knows it: idle, queued, running, waiting agent input, waiting owner,
// waiting external, needs review or start failed. The zero ExecutionState is nil. Only its constructors make one.
type ExecutionState interface {
	Accept(v ExecutionStateVisitor)
	executionState() executionKind
}

// ExecutionStateVisitor is told which execution state it is, with what it holds.
type ExecutionStateVisitor interface {
	VisitIdle()
	VisitQueued()
	VisitRunning()
	VisitWaitingAgentInput(ask AskID, actor WaitActor)
	VisitWaitingOwner(ask AskID, canWait CanWait)
	VisitWaitingExternal(target WaitTarget, wake Wake)
	VisitNeedsReview()
	VisitStartFailed()
}

// executionStateIdle is the idle execution state.
type executionStateIdle struct{}

// executionStateQueued is the queued execution state.
type executionStateQueued struct{}

// executionStateRunning is the running execution state.
type executionStateRunning struct{}

// executionStateWaitingAgentInput is the waiting agent input execution state, with its agent input.
type executionStateWaitingAgentInput struct {
	ask   AskID
	actor WaitActor
}

// executionStateWaitingOwner is the waiting owner execution state, with its owner input.
type executionStateWaitingOwner struct {
	ask     AskID
	canWait CanWait
}

// executionStateWaitingExternal is the waiting external execution state, with its external wait.
type executionStateWaitingExternal struct {
	target WaitTarget
	wake   Wake
}

// executionStateNeedsReview is the needs review execution state.
type executionStateNeedsReview struct{}

// executionStateStartFailed is the start failed execution state.
type executionStateStartFailed struct{}

// ExecutionStateIdle is the idle execution state.
func ExecutionStateIdle() ExecutionState { return executionStateIdle{} }

// ExecutionStateQueued is the queued execution state.
func ExecutionStateQueued() ExecutionState { return executionStateQueued{} }

// ExecutionStateRunning is the running execution state.
func ExecutionStateRunning() ExecutionState { return executionStateRunning{} }

// ExecutionStateWaitingAgentInput records an agent ask for the specified actor.
func ExecutionStateWaitingAgentInput(ask AskID, actor WaitActor) (out outcome.Of[ExecutionState, Fail]) {
	var parts []fail.Invalid
	parts = wrong(parts, ask != (AskID{}), "state.agent_input.no_ask", "ask")
	parts = wrong(parts, actor != (WaitActor{}), "state.agent_input.no_actor", "actor")
	if len(parts) > 0 {
		return out.Err(invalidParts(parts))
	}
	return out.Ok(executionStateWaitingAgentInput{ask: ask, actor: actor})
}

// ExecutionStateWaitingOwner records an owner decision and whether it can wait.
func ExecutionStateWaitingOwner(ask AskID, canWait CanWait) (out outcome.Of[ExecutionState, Fail]) {
	if ask == (AskID{}) {
		return out.Err(invalidParts(wrong(nil, false, "state.owner_input.no_ask", "ask")))
	}
	return out.Ok(executionStateWaitingOwner{ask: ask, canWait: canWait})
}

// ExecutionStateWaitingExternal records the target and wake of a durable external wait.
func ExecutionStateWaitingExternal(target WaitTarget, wake Wake) (out outcome.Of[ExecutionState, Fail]) {
	var parts []fail.Invalid
	parts = wrong(parts, target != (WaitTarget{}), "state.external_wait.no_target", "target")
	parts = wrong(parts, wake != nil, "state.external_wait.no_wake", "wake")
	if len(parts) > 0 {
		return out.Err(invalidParts(parts))
	}
	return out.Ok(executionStateWaitingExternal{target: target, wake: wake})
}

// ExecutionStateNeedsReview is the needs review execution state.
func ExecutionStateNeedsReview() ExecutionState { return executionStateNeedsReview{} }

// ExecutionStateStartFailed is the start failed execution state.
func ExecutionStateStartFailed() ExecutionState { return executionStateStartFailed{} }

func (executionStateIdle) Accept(v ExecutionStateVisitor)    { v.VisitIdle() }
func (executionStateQueued) Accept(v ExecutionStateVisitor)  { v.VisitQueued() }
func (executionStateRunning) Accept(v ExecutionStateVisitor) { v.VisitRunning() }
func (x executionStateWaitingAgentInput) Accept(v ExecutionStateVisitor) {
	v.VisitWaitingAgentInput(x.ask, x.actor)
}
func (x executionStateWaitingOwner) Accept(v ExecutionStateVisitor) {
	v.VisitWaitingOwner(x.ask, x.canWait)
}
func (x executionStateWaitingExternal) Accept(v ExecutionStateVisitor) {
	v.VisitWaitingExternal(x.target, x.wake)
}
func (executionStateNeedsReview) Accept(v ExecutionStateVisitor) { v.VisitNeedsReview() }
func (executionStateStartFailed) Accept(v ExecutionStateVisitor) { v.VisitStartFailed() }
func (executionStateIdle) executionState() executionKind         { return executionIdle }
func (executionStateQueued) executionState() executionKind       { return executionQueued }
func (executionStateRunning) executionState() executionKind      { return executionRunning }
func (executionStateWaitingAgentInput) executionState() executionKind {
	return executionWaitingAgentInput
}
func (executionStateWaitingOwner) executionState() executionKind    { return executionWaitingOwner }
func (executionStateWaitingExternal) executionState() executionKind { return executionWaitingExternal }
func (executionStateNeedsReview) executionState() executionKind     { return executionNeedsReview }
func (executionStateStartFailed) executionState() executionKind     { return executionStartFailed }
