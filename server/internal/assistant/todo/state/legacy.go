package state

import (
	"github.com/nwverse/persona/server/internal/domainkit/defect"
	"github.com/nwverse/persona/server/internal/domainkit/opt"
)

// LegacyCompletion is the evidence from done_at, done_by, seen_at and start_error. The zero LegacyCompletion is
// unfinished work without a start error.
type LegacyCompletion struct{ legacyCompletion legacyCompletion }

type legacyCompletion uint8

const (
	legacyUnfinished legacyCompletion = iota
	legacyStartFailed
	legacyUserDone
	legacyReviewed
	legacyReviewedSeen
	legacyAutoDone
	legacyAutoDoneSeen
	legacyReported
	legacyCancelled
)

// ParseLegacyCompletion classifies the old completion fields. Seen means a receipt at or after the completion
// time. A failed start used done_at without a completion author. An authored completion takes precedence.
func ParseLegacyCompletion(done bool, doneBy string, seen bool, startError string) LegacyCompletion {
	if done {
		switch doneBy {
		case "cancelled":
			return LegacyCompletion{legacyCancelled}
		case "reported":
			return LegacyCompletion{legacyReported}
		case "auto":
			if seen {
				return LegacyCompletion{legacyAutoDoneSeen}
			}
			return LegacyCompletion{legacyAutoDone}
		case "review":
			if seen {
				return LegacyCompletion{legacyReviewedSeen}
			}
			return LegacyCompletion{legacyReviewed}
		}
	}
	switch {
	case startError != "":
		return LegacyCompletion{legacyStartFailed}
	case done:
		return LegacyCompletion{legacyUserDone}
	default:
		return LegacyCompletion{}
	}
}

// LegacyActivity is the old supervision and schedule evidence. The zero LegacyActivity is unscheduled work with
// no supervision or observed wait.
type LegacyActivity struct {
	someday     legacySomeday
	supervision legacySupervision
	observed    opt.Option[ExecutionState]
}

type legacySomeday struct{ active bool }
type legacySupervision struct{ kind legacyReviewKind }
type legacyReviewKind uint8

const (
	legacyNoActiveReview legacyReviewKind = iota
	legacyPendingReview
	legacyRework
	legacyCancelledReview
)

// ParseLegacyActivity collects whether someday_until still applies and what the ledger knows about execution.
// An optional observed state carries durable ask or park details or a current run supplied by the caller.
func ParseLegacyActivity(someday bool, supervision string, observed opt.Option[ExecutionState]) LegacyActivity {
	review := legacyNoActiveReview
	switch supervision {
	case "pending_review", "needs_user", "parked", "user_check", "timed_out", "timeout_closing":
		review = legacyPendingReview
	case "rework":
		review = legacyRework
	case "cancelled":
		review = legacyCancelledReview
	}
	return LegacyActivity{legacySomeday{someday}, legacySupervision{review}, observed}
}

// DeriveLegacy produces the two state axes for legacy rows. A completion by the supervisor or judge awaits an
// acknowledgement unless seen_at covers that completion. Calls with no durable wait details leave the review pending.
func DeriveLegacy(completion LegacyCompletion, activity LegacyActivity, epochs Epochs) Snapshot {
	lifecycle := legacyLifecycle(completion.legacyCompletion, activity)
	return Snapshot{
		lifecycle: lifecycle,
		execution: legacyExecution(lifecycle.todoLifecycle(), completion.legacyCompletion, activity),
		epochs:    epochs,
	}
}

func legacyLifecycle(completion legacyCompletion, activity LegacyActivity) TodoLifecycle {
	switch completion {
	case legacyCancelled:
		return TodoLifecycleCancelled()
	case legacyReported:
		return TodoLifecycleClosed(CloseReasonConcernReported())
	case legacyUserDone:
		return TodoLifecycleClosed(CloseReasonUserDone())
	case legacyReviewed, legacyReviewedSeen:
		if activity.supervision.kind == legacyCancelledReview {
			return TodoLifecycleCancelled()
		}
		if completion == legacyReviewedSeen {
			return TodoLifecycleClosed(CloseReasonAccepted())
		}
		return TodoLifecycleDelivered()
	case legacyAutoDoneSeen:
		return TodoLifecycleClosed(CloseReasonAccepted())
	case legacyAutoDone:
		return TodoLifecycleDelivered()
	}
	if activity.someday.active {
		return TodoLifecycleSomeday()
	}
	return TodoLifecycleOpen()
}

func legacyExecution(lifecycle lifecycleKind, completion legacyCompletion, activity LegacyActivity) ExecutionState {
	if lifecycle == lifecycleClosed || lifecycle == lifecycleCancelled || lifecycle == lifecycleDelivered {
		return ExecutionStateIdle()
	}
	if completion == legacyStartFailed {
		return ExecutionStateStartFailed()
	}
	return opt.Fold(activity.observed, func(execution ExecutionState) ExecutionState {
		if execution == nil {
			defect.Raise("state.DeriveLegacy", "an observed zero execution state")
		}
		return execution
	}, func() ExecutionState {
		switch activity.supervision.kind {
		case legacyPendingReview:
			return ExecutionStateNeedsReview()
		case legacyRework:
			return ExecutionStateRunning()
		default:
			return ExecutionStateIdle()
		}
	})
}
