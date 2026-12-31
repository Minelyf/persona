package voice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/protectedapps"
	"github.com/nwverse/persona/server/internal/proto"
	skydivecore "github.com/nwverse/persona/server/internal/skydive"
)

// skydiveTools are the control-plane tools a Skydive call declares in addition to its ordinary tools.
var skydiveTools = []string{"skydive_control", "skydive_mode"}

// validateVoiceBatch mirrors the hub's static ControlBatch boundary locally: typed DSL validation, protected-app
// fail-closed and the zero-plaintext secret boundary. The hub re-checks all three authoritatively.
func validateVoiceBatch(app string, batch proto.ControlBatch) error {
	if err := batch.Validate(); err != nil {
		return &skydivecore.Error{Code: skydivecore.CodeBatchInvalid, Message: err.Error()}
	}
	if app != "" && (protectedapps.Is(app, app) || protectedapps.IsProtectedOrVaultApp(app, app)) {
		return &skydivecore.Error{Code: skydivecore.CodeProtectedApp, Message: "protected apps cannot receive control batches"}
	}
	for _, step := range batch.Steps {
		if voiceStepHasSecret(step) {
			return &skydivecore.Error{Code: skydivecore.CodeSecretPlaintext, Message: "secret references and plaintext fills are refused in ControlBatch; use the existing fill ticket"}
		}
	}
	return nil
}

func voiceStepHasSecret(step proto.ControlBatchStep) bool {
	for _, text := range []string{step.Query, step.Title, step.Expected} {
		if voiceSecretMarker(text) {
			return true
		}
	}
	if step.Action != nil && (voiceSecretMarker(step.Action.Text) || voiceSecretMarker(step.Action.Key)) {
		return true
	}
	if step.Fallback != nil {
		return voiceStepHasSecret(*step.Fallback)
	}
	return false
}

func voiceSecretMarker(s string) bool {
	low := strings.ToLower(strings.TrimSpace(s))
	return strings.Contains(low, "op://") || strings.Contains(low, "secret://") || strings.HasPrefix(low, "onepassword:")
}

func refusalJSON(code skydivecore.ErrorCode, reason string) string {
	b, _ := json.Marshal(map[string]any{"ok": false, "code": string(code), "reason": reason})
	return string(b)
}

func skydiveOKJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// skydiveToolOutput runs skydive_control or skydive_mode. Control batches go through the hub HTTP API and its
// existing ControlBatch channel with approval_revision, lease_epoch and tree_revision preserved; the voice module
// never imports the computer-use module and never carries secret material.
func (c *conversation) skydiveToolOutput(e event) string {
	sk := c.skydiveCall()
	if sk == nil {
		return refusalJSON(skydivecore.CodeSkydiveUnavail, "skydive is not active in this call")
	}
	switch e.name {
	case "skydive_mode":
		var in skydiveModeArgs
		if strings.TrimSpace(e.args) != "" {
			if err := json.Unmarshal([]byte(e.args), &in); err != nil {
				return refusalJSON(skydivecore.CodeInvalidMode, "bad arguments")
			}
		}
		machine := strings.TrimSpace(in.machine())
		if machine == "" {
			return refusalJSON(skydivecore.CodeInvalidMode, "machine_id is required")
		}
		mode, ok := skydivecore.ParseMode(string(in.Mode))
		if !ok {
			return refusalJSON(skydivecore.CodeInvalidMode, "unknown skydive mode")
		}
		// Apply locally first so emergency_stop cancels in-flight work and interrupts the model turn immediately.
		if mode == skydivecore.ModeEmergencyStop {
			sk.emergencyStop(in.Reason)
		} else if _, err := sk.setMode(mode, in.LeaseEpoch, in.ApprovalRevision); err != nil {
			var se *skydivecore.Error
			if errors.As(err, &se) {
				return refusalJSON(se.Code, se.Message)
			}
			return refusalJSON(skydivecore.CodeInvalidMode, err.Error())
		}
		ctx, cancel := context.WithTimeout(c.ctx, 10*time.Second)
		defer cancel()
		resp, err := c.pl.hub.skydiveMode(ctx, skydiveModeRequest{Machine: machine, Mode: mode,
			LeaseEpoch: in.LeaseEpoch, ApprovalRevision: in.ApprovalRevision, Reason: in.Reason})
		if err != nil {
			var he *hubError
			if errors.As(err, &he) && he.Code != "" {
				return refusalJSON(skydivecore.ErrorCode(he.Code), he.Message)
			}
			return refusalJSON(skydivecore.CodeSkydiveUnavail, "hub did not accept the mode change")
		}
		st := sk.snapshot()
		if resp.Report.State.Mode.Valid() {
			st = resp.Report.State
		}
		return skydiveOKJSON(map[string]any{"ok": true, "mode": st.Mode, "phase": st.Phase, "lease_epoch": st.LeaseEpoch, "approval_revision": st.ApprovalRevision})
	case "skydive_control":
		var in skydiveControlArgs
		if strings.TrimSpace(e.args) != "" {
			if err := json.Unmarshal([]byte(e.args), &in); err != nil {
				return refusalJSON(skydivecore.CodeBatchInvalid, "bad arguments")
			}
		}
		machine := strings.TrimSpace(in.machine())
		if machine == "" {
			return refusalJSON(skydivecore.CodeBatchInvalid, "machine_id is required")
		}
		if err := validateVoiceBatch(in.App, in.Batch); err != nil {
			var se *skydivecore.Error
			if errors.As(err, &se) {
				return refusalJSON(se.Code, se.Message)
			}
			return refusalJSON(skydivecore.CodeBatchInvalid, err.Error())
		}
		if err := sk.authorizeBatch(in.Batch.LeaseEpoch, in.Batch.ApprovalRevision); err != nil {
			var se *skydivecore.Error
			if errors.As(err, &se) {
				return refusalJSON(se.Code, se.Message)
			}
			return refusalJSON(skydivecore.CodeStaleLease, err.Error())
		}
		ctx, cancel := context.WithCancel(c.ctx)
		done := sk.registerInFlight(cancel)
		defer done()
		defer cancel()
		resp, err := c.pl.hub.skydiveBatch(ctx, machine, skydiveBatchRequest{Session: in.Session,
			Conversation: in.Conversation, App: in.App, Batch: in.Batch})
		if err != nil {
			var he *hubError
			if errors.As(err, &he) {
				if he.Code == string(skydivecore.CodeHumanPreempted) {
					sk.humanPreempted(0)
				}
				code := skydivecore.ErrorCode(he.Code)
				if code == "" {
					code = skydivecore.CodeSkydiveUnavail
				}
				return refusalJSON(code, he.Message)
			}
			if errors.Is(err, context.Canceled) {
				return refusalJSON(skydivecore.CodeStopped, "control batch cancelled")
			}
			return refusalJSON(skydivecore.CodeSkydiveUnavail, "hub did not accept the control batch")
		}
		state := sk.snapshot()
		if resp.State.Mode.Valid() {
			state = resp.State
		}
		return skydiveOKJSON(map[string]any{"ok": true, "receipt": json.RawMessage(resp.Receipt), "mode": state.Mode, "phase": state.Phase})
	default:
		return refusalJSON(skydivecore.CodeSkydiveUnavail, fmt.Sprintf("unknown skydive tool %q", e.name))
	}
}

func (c *conversation) skydiveCall() *skydiveCall {
	return c.skydive.Load()
}
