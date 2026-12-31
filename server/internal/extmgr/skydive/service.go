// Package skydive is the extension manager's Skydive control plane: per-machine co-pilot / autopilot / emergency-stop
// state, the fail-closed ControlBatch authorization gate, and the thin HTTP handlers the hub relays to the manager.
//
//persona:layer application
package skydive

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"

	"github.com/nwverse/persona/server/internal/nodeproto"
	"github.com/nwverse/persona/server/internal/protectedapps"
	"github.com/nwverse/persona/server/internal/proto"
	skydivecore "github.com/nwverse/persona/server/internal/skydive"
	skydivectl "github.com/nwverse/persona/server/internal/skydive/controller"
)

// BatchOutcome is what the host adapter reports for one ControlBatch execution.
type BatchOutcome = skydivecore.BatchOutcome

// Host is the thin seam to the existing computer.call ControlBatch channel and node capability table. The extmgr root
// implements it with its existing computerMachine/computerCall path, so this package never imports the module or
// duplicates approval, lease and protected-app checks.
type Host interface {
	SkydiveCapable(machine string) bool
	RunControlBatch(ctx context.Context, machine, session, conversation, app string, batch proto.ControlBatch) (BatchOutcome, error)
}

// Service owns one state machine per machine.
type Service struct {
	host Host

	mu          sync.Mutex
	controllers map[string]*skydivectl.Controller
}

// NewService returns a service backed by host.
func NewService(host Host) *Service {
	return &Service{host: host, controllers: map[string]*skydivectl.Controller{}}
}

// Controller returns the controller for machine, creating it in the safe co-pilot default.
func (s *Service) Controller(machine string) *skydivectl.Controller {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.controllers[machine]
	if c == nil {
		c = skydivectl.New()
		s.controllers[machine] = c
	}
	return c
}

// State returns the machine's state and whether its node advertises the Skydive capability. A read-only call for an
// unknown machine returns the safe default without creating a controller entry, so repeated reads cannot grow the map.
func (s *Service) State(machine string) (skydivecore.State, bool) {
	capable := s.host != nil && s.host.SkydiveCapable(machine)
	s.mu.Lock()
	c := s.controllers[machine]
	s.mu.Unlock()
	if c == nil {
		return skydivecore.State{Mode: skydivecore.ModeCopilot, Phase: skydivecore.PhaseRunning}, capable
	}
	return c.Snapshot(), capable
}

// SetMode applies an explicit mode change. When leaseEpoch and approvalRevision are positive they bind a new lease
// before entering autopilot.
func (s *Service) SetMode(machine string, mode skydivecore.Mode, leaseEpoch, approvalRevision int64, reason string) (skydivecore.Report, error) {
	c := s.Controller(machine)
	if mode == skydivecore.ModeEmergencyStop {
		return c.EmergencyStop(reason), nil
	}
	if mode == skydivecore.ModeAutopilot && leaseEpoch > 0 && approvalRevision > 0 {
		st := c.Snapshot()
		if st.LeaseEpoch != leaseEpoch || st.ApprovalRevision != approvalRevision || st.Revoked {
			if err := c.GrantLease(leaseEpoch, approvalRevision); err != nil {
				return skydivecore.Report{State: c.Snapshot()}, err
			}
		}
	}
	return c.SetMode(mode)
}

// EmergencyStop latches the stopped state, revokes the lease, cancels in-flight batches and drops queued work.
func (s *Service) EmergencyStop(machine, reason string) skydivecore.Report {
	return s.Controller(machine).EmergencyStop(reason)
}

// HumanPreempted applies the native HID arbiter's physical-input preemption.
func (s *Service) HumanPreempted(machine string, humanEpoch int64) skydivecore.Report {
	return s.Controller(machine).HumanPreempted(humanEpoch)
}

// Reset leaves a paused or stopped state on an explicit owner action.
func (s *Service) Reset(machine string) skydivecore.State {
	return s.Controller(machine).Reset()
}

// RegisterInFlight registers an in-flight control call or batch cancellation with the machine controller.
func (s *Service) RegisterInFlight(machine string, cancel func()) func() {
	return s.Controller(machine).RegisterInFlight(cancel)
}

// AuthorizeBatch checks that batch bindings match the active lease and that the machine is not stopped or paused.
func (s *Service) AuthorizeBatch(machine string, batch proto.ControlBatch) error {
	if err := batch.Validate(); err != nil {
		return &skydivecore.Error{Code: skydivecore.CodeBatchInvalid, Message: err.Error()}
	}
	return s.Controller(machine).AuthorizeBatch(batch.LeaseEpoch, batch.ApprovalRevision)
}

// ValidateBatch enforces the static DSL, protected-app and secret-plaintext boundaries before a batch reaches the
// node. Secret fills stay on the existing zero-plaintext fill ticket and are refused here.
func ValidateBatch(app string, batch proto.ControlBatch) error {
	if err := batch.Validate(); err != nil {
		return &skydivecore.Error{Code: skydivecore.CodeBatchInvalid, Message: err.Error()}
	}
	if app != "" && (protectedapps.Is(app, app) || protectedapps.IsProtectedOrVaultApp(app, app)) {
		return &skydivecore.Error{Code: skydivecore.CodeProtectedApp, Message: "protected apps cannot receive control batches"}
	}
	for _, step := range batch.Steps {
		if stepHasSecretPlaintext(step) {
			return &skydivecore.Error{Code: skydivecore.CodeSecretPlaintext, Message: "secret references and plaintext fills are refused in ControlBatch; use the existing fill ticket"}
		}
	}
	return nil
}

func stepHasSecretPlaintext(step proto.ControlBatchStep) bool {
	for _, text := range []string{step.Query, step.Title, step.Expected} {
		if hasSecretMarker(text) {
			return true
		}
	}
	if step.Action != nil {
		if hasSecretMarker(step.Action.Text) || hasSecretMarker(step.Action.Key) {
			return true
		}
	}
	if step.Fallback != nil {
		return stepHasSecretPlaintext(*step.Fallback)
	}
	return false
}

func hasSecretMarker(s string) bool {
	low := strings.ToLower(strings.TrimSpace(s))
	return strings.Contains(low, "op://") || strings.Contains(low, "secret://") || strings.HasPrefix(low, "onepassword:")
}

// RunBatch authorizes and runs one ControlBatch through the host seam. On human_preempted it immediately applies the
// preemption to the state machine and returns the typed outcome; queued work is never replayed.
func (s *Service) RunBatch(ctx context.Context, machine, session, conversation, app string, batch proto.ControlBatch) (BatchOutcome, error) {
	if err := ValidateBatch(app, batch); err != nil {
		return BatchOutcome{}, err
	}
	if err := s.Controller(machine).AuthorizeBatch(batch.LeaseEpoch, batch.ApprovalRevision); err != nil {
		return BatchOutcome{}, err
	}
	if s.host == nil || !s.host.SkydiveCapable(machine) {
		return BatchOutcome{}, &skydivecore.Error{Code: skydivecore.CodeSkydiveUnavail, Message: "node does not advertise persona_skydive_v1"}
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := s.RegisterInFlight(machine, cancel)
	defer done()
	defer cancel()
	outcome, err := s.host.RunControlBatch(runCtx, machine, session, conversation, app, batch)
	if outcome.Code == skydivecore.CodeHumanPreempted {
		s.HumanPreempted(machine, outcome.HumanEpoch)
	}
	if err != nil {
		return outcome, err
	}
	if outcome.Code != "" {
		return outcome, &skydivecore.Error{Code: outcome.Code, Message: outcome.Reason}
	}
	return outcome, nil
}

// ManagerHost adapts the extmgr root's machine, capability and computer.call facts to Host. The root supplies the
// callbacks, so this package never imports the manager or duplicates approval, lease and protected-app checks.
type ManagerHost struct {
	Capable func(machine string) bool
	Facts   func(machine string) (ok bool, reason string)
	Backend func(machine string) (backend string, failClosed bool, reason string)
	Batch   func(ctx context.Context, machine, session, conversation, app string, batch proto.ControlBatch) ([]byte, error)
}

// NewManagerService returns a Service backed by the extmgr root's callbacks.
func NewManagerService(capable func(string) bool, facts func(string) (bool, string), backend func(string) (string, bool, string), batch func(context.Context, string, string, string, string, proto.ControlBatch) ([]byte, error)) *Service {
	return NewService(ManagerHost{Capable: capable, Facts: facts, Backend: backend, Batch: batch})
}

func (h ManagerHost) SkydiveCapable(machine string) bool {
	return h.Capable != nil && h.Capable(machine)
}

// RunControlBatch routes one authorized ControlBatch through the existing computer.call channel with the
// persona_native backend. Protected apps, missing capabilities, a non-native backend or a node refusal fail closed;
// nothing falls back to cua/lcu and no secret material crosses this path.
func (h ManagerHost) RunControlBatch(ctx context.Context, machine, session, conversation, app string, batch proto.ControlBatch) (BatchOutcome, error) {
	if ok, reason := h.Facts(machine); !ok {
		return BatchOutcome{Code: skydivecore.CodeSkydiveUnavail, Reason: reason}, errors.New(reason)
	}
	backend, failClosed, reason := h.Backend(machine)
	if failClosed || backend != nodeproto.PersonaControlBackend {
		if reason == "" {
			reason = "persona_native batch backend is unavailable"
		}
		return BatchOutcome{Code: skydivecore.CodeSkydiveUnavail, Reason: reason}, errors.New(reason)
	}
	if app != "" && (protectedapps.Is(app, app) || protectedapps.IsProtectedOrVaultApp(app, app)) {
		return BatchOutcome{Code: skydivecore.CodeProtectedApp, Reason: "protected app refused"}, errors.New("protected app refused")
	}
	output, err := h.Batch(ctx, machine, session, conversation, app, batch)
	if err != nil {
		return BatchOutcome{Code: skydivecore.CodeSkydiveUnavail, Reason: err.Error()}, err
	}
	var out proto.PersonaControlResult
	if len(output) > 0 {
		_ = json.Unmarshal(output, &out)
	}
	outcome := BatchOutcome{
		Code:       skydivecore.ErrorCode(out.Code),
		Reason:     out.Reason,
		HumanEpoch: out.HumanEpoch,
	}
	if out.Batch != nil {
		outcome.Receipt = *out.Batch
	} else {
		outcome.Receipt = proto.ControlBatchReceipt{
			OK:               out.OK,
			Code:             out.Code,
			Reason:           out.Reason,
			Executed:         out.Accepted,
			Halted:           !out.OK,
			LeaseEpoch:       out.LeaseEpoch,
			HumanEpoch:       out.HumanEpoch,
			ApprovalRevision: out.ApprovalRevision,
			TreeRevision:     out.TreeRevision,
		}
	}
	if out.Code == string(skydivecore.CodeHumanPreempted) {
		outcome.Code = skydivecore.CodeHumanPreempted
	}
	if out.Code == string(skydivecore.CodeProtectedApp) {
		outcome.Code = skydivecore.CodeProtectedApp
	}
	return outcome, nil
}
