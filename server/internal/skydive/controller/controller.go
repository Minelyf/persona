// Package controller holds the Skydive co-pilot / autopilot / emergency-stop state machine.
//
//persona:layer library
package controller

import (
	"fmt"
	"sync"

	skydive "github.com/nwverse/persona/server/internal/skydive"
)

type cancelEntry struct {
	id     uint64
	cancel func()
}

// Controller is the state machine for one machine or session. It is safe for concurrent use.
type Controller struct {
	mu           sync.Mutex
	state        skydive.State
	queue        []string
	inFlight     []cancelEntry
	nextCancelID uint64
	leaseFloor   int64
	interrupt    func(skydive.InterruptKind)
}

// New returns a controller in the safe default: co-pilot, running, no lease.
func New() *Controller {
	return &Controller{state: skydive.State{Mode: skydive.ModeCopilot, Phase: skydive.PhaseRunning}}
}

// SetInterruptHook registers the callback invoked synchronously when an interruption (barge-in, human preemption or
// emergency stop) must cut the model turn. It never blocks the caller's lock: the hook is called after unlocking.
func (c *Controller) SetInterruptHook(fn func(skydive.InterruptKind)) {
	c.mu.Lock()
	c.interrupt = fn
	c.mu.Unlock()
}

// Snapshot returns the current state.
func (c *Controller) Snapshot() skydive.State {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.state
	s.Queued = len(c.queue)
	return s
}

// GrantLease binds the controller to an approved control lease. It fails closed in stopped or emergency-stop state.
func (c *Controller) GrantLease(leaseEpoch, approvalRevision int64) error {
	if leaseEpoch <= 0 || approvalRevision <= 0 {
		return &skydive.Error{Code: skydive.CodeLeaseRequired, Message: "lease_epoch and approval_revision must be positive"}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state.Mode == skydive.ModeEmergencyStop || c.state.Phase == skydive.PhaseStopped {
		return &skydive.Error{Code: skydive.CodeStopped, Message: "emergency stop is latched; reset before granting a lease"}
	}
	if c.state.HumanPreempted || c.state.Phase == skydive.PhasePaused {
		return &skydive.Error{Code: skydive.CodePaused, Message: "co-pilot is paused after human preemption; reset before granting a lease"}
	}
	if leaseEpoch <= c.leaseFloor {
		return &skydive.Error{Code: skydive.CodeStaleLease, Message: "lease_epoch must increase monotonically"}
	}
	c.leaseFloor = leaseEpoch
	c.state.LeaseEpoch = leaseEpoch
	c.state.ApprovalRevision = approvalRevision
	c.state.Revoked = false
	c.state.Reason = ""
	return nil
}

// AuthorizeBatch checks that a control batch's bindings still match the active lease and that the controller is not
// stopped or paused. It is the fail-closed gate before any ControlBatch reaches the native control channel.
func (c *Controller) AuthorizeBatch(leaseEpoch, approvalRevision int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state.Mode == skydive.ModeEmergencyStop || c.state.Phase == skydive.PhaseStopped {
		return &skydive.Error{Code: skydive.CodeStopped, Message: "emergency stop is latched"}
	}
	if c.state.HumanPreempted || c.state.Phase == skydive.PhasePaused {
		return &skydive.Error{Code: skydive.CodePaused, Message: "co-pilot is paused after human preemption"}
	}
	if c.state.Mode != skydive.ModeAutopilot {
		return &skydive.Error{Code: skydive.CodeInvalidMode, Message: "control batches run only in autopilot mode"}
	}
	if c.state.Revoked || leaseEpoch <= 0 || leaseEpoch != c.state.LeaseEpoch {
		return &skydive.Error{Code: skydive.CodeStaleLease, Message: "lease_epoch does not match the active lease"}
	}
	if approvalRevision <= 0 || approvalRevision != c.state.ApprovalRevision {
		return &skydive.Error{Code: skydive.CodeStaleApproval, Message: "approval_revision does not match the active approval"}
	}
	return nil
}

// Queue records a pending instruction. Only an active autopilot session accepts queued instructions; any other state
// drops it immediately so nothing can be replayed later.
func (c *Controller) Queue(instruction string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state.Mode != skydive.ModeAutopilot || c.state.Phase != skydive.PhaseRunning || c.state.Revoked || c.state.HumanPreempted {
		return false
	}
	c.queue = append(c.queue, instruction)
	return true
}

// Queued returns how many instructions are waiting.
func (c *Controller) Queued() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.queue)
}

// RegisterInFlight registers a cancellation function for one in-flight control call or batch. The returned done
// function unregisters it. Emergency stop and human preemption call every registered cancel synchronously.
func (c *Controller) RegisterInFlight(cancel func()) (done func()) {
	if cancel == nil {
		cancel = func() {}
	}
	c.mu.Lock()
	stopped := c.state.Mode == skydive.ModeEmergencyStop || c.state.Phase == skydive.PhaseStopped
	preempted := c.state.HumanPreempted
	if stopped || preempted {
		c.mu.Unlock()
		cancel()
		return func() {}
	}
	c.nextCancelID++
	id := c.nextCancelID
	c.inFlight = append(c.inFlight, cancelEntry{id: id, cancel: cancel})
	c.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			c.mu.Lock()
			for i, e := range c.inFlight {
				if e.id == id {
					c.inFlight = append(c.inFlight[:i], c.inFlight[i+1:]...)
					break
				}
			}
			c.mu.Unlock()
		})
	}
}

// SetMode switches between co-pilot and autopilot, or latches emergency stop. Autopilot requires an active,
// unrevoked lease; leaving stopped requires an explicit Reset, never a mode switch.
func (c *Controller) SetMode(mode skydive.Mode) (skydive.Report, error) {
	if !mode.Valid() {
		return skydive.Report{State: c.Snapshot()}, &skydive.Error{Code: skydive.CodeInvalidMode, Message: fmt.Sprintf("unknown mode %q", mode)}
	}
	if mode == skydive.ModeEmergencyStop {
		return c.EmergencyStop("mode set to emergency_stop"), nil
	}
	c.mu.Lock()
	if c.state.Mode == skydive.ModeEmergencyStop || c.state.Phase == skydive.PhaseStopped {
		s := c.state
		s.Queued = len(c.queue)
		c.mu.Unlock()
		return skydive.Report{State: s}, &skydive.Error{Code: skydive.CodeStopped, Message: "emergency stop is latched"}
	}
	if mode == skydive.ModeAutopilot && (c.state.LeaseEpoch <= 0 || c.state.Revoked) {
		s := c.state
		s.Queued = len(c.queue)
		c.mu.Unlock()
		return skydive.Report{State: s}, &skydive.Error{Code: skydive.CodeLeaseRequired, Message: "autopilot requires an active control lease"}
	}
	// Leaving autopilot drops queued instructions immediately so nothing can be replayed in co-pilot mode.
	dropped := 0
	if mode != skydive.ModeAutopilot {
		dropped = len(c.queue)
		c.queue = nil
	}
	c.state.Mode = mode
	c.state.Phase = skydive.PhaseRunning
	c.state.Reason = ""
	s := c.state
	s.Queued = len(c.queue)
	c.mu.Unlock()
	return skydive.Report{State: s, DroppedQueued: dropped}, nil
}

// EmergencyStop immediately revokes the active lease, cancels every in-flight call and batch, drops queued
// instructions and interrupts the model turn. It is idempotent and fail-closed: the controller stays stopped.
func (c *Controller) EmergencyStop(reason string) skydive.Report {
	c.mu.Lock()
	c.state.Mode = skydive.ModeEmergencyStop
	c.state.Phase = skydive.PhaseStopped
	if c.state.LeaseEpoch > 0 {
		c.state.Revoked = true
	}
	c.state.Reason = reason
	dropped := len(c.queue)
	c.queue = nil
	cancels := c.takeInFlightLocked()
	hook := c.interrupt
	s := c.state
	s.Queued = 0
	c.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	if hook != nil {
		hook(skydive.InterruptEmergencyStop)
	}
	return skydive.Report{State: s, Cancelled: len(cancels), DroppedQueued: dropped, Replayed: 0, Interrupted: hook != nil}
}

// HumanPreempted is the native HID arbiter's physical-input preemption. It immediately cancels in-flight control
// calls, downgrades autopilot to paused co-pilot, drops queued instructions and never replays them.
func (c *Controller) HumanPreempted(humanEpoch int64) skydive.Report {
	c.mu.Lock()
	if humanEpoch > c.state.HumanEpoch {
		c.state.HumanEpoch = humanEpoch
	}
	if c.state.Mode == skydive.ModeEmergencyStop || c.state.Phase == skydive.PhaseStopped {
		dropped := len(c.queue)
		c.queue = nil
		cancels := c.takeInFlightLocked()
		s := c.state
		s.Queued = 0
		c.mu.Unlock()
		for _, cancel := range cancels {
			cancel()
		}
		return skydive.Report{State: s, Cancelled: len(cancels), DroppedQueued: dropped, Replayed: 0}
	}
	if c.state.Mode == skydive.ModeAutopilot {
		c.state.Mode = skydive.ModeCopilot
	}
	c.state.Phase = skydive.PhasePaused
	c.state.HumanPreempted = true
	if c.state.LeaseEpoch > 0 {
		c.state.Revoked = true
	}
	c.state.Reason = "human_preempted"
	dropped := len(c.queue)
	c.queue = nil
	cancels := c.takeInFlightLocked()
	hook := c.interrupt
	s := c.state
	s.Queued = 0
	c.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	if hook != nil {
		hook(skydive.InterruptHumanPreempt)
	}
	return skydive.Report{State: s, Cancelled: len(cancels), DroppedQueued: dropped, Replayed: 0, Interrupted: hook != nil}
}

// Reset explicitly leaves the paused or stopped state into running co-pilot with no lease. It is only for an
// explicit owner action after an emergency stop or human preemption. It clears both latches, increments the
// generation and raises the lease floor to the last lease epoch so an old batch can never replay; entering
// autopilot again still requires a new lease.
func (c *Controller) Reset() skydive.State {
	c.mu.Lock()
	if c.state.LeaseEpoch > c.leaseFloor {
		c.leaseFloor = c.state.LeaseEpoch
	}
	generation := c.state.Generation + 1
	c.state = skydive.State{
		Mode:       skydive.ModeCopilot,
		Phase:      skydive.PhaseRunning,
		HumanEpoch: c.state.HumanEpoch,
		Generation: generation,
	}
	c.queue = nil
	cancels := c.takeInFlightLocked()
	s := c.state
	c.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	return s
}

func (c *Controller) takeInFlightLocked() []func() {
	out := make([]func(), 0, len(c.inFlight))
	for _, e := range c.inFlight {
		out = append(out, e.cancel)
	}
	c.inFlight = nil
	return out
}
