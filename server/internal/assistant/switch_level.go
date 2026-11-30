package assistant

import (
	"cmp"
	"context"
	"slices"

	"github.com/nwverse/persona/server/internal/proto"
)

// The switch levels (docs/assistant/execution-spec.md "Switch levels"): what changing a conversation from one execution
// to another takes, decided once by classifySwitch from the dimensions that change. Only a handoff makes a summary and a
// new segment; a live switch and a resume keep the conversation, its session and its epoch, and go as a pick does (the
// next turn runs on it; the computer switches the running process, or restarts it with the same session).
const (
	// switchLive: same computer, runtime and channel; only what the runtime switches in a running process changes.
	switchLive = proto.SwitchLive
	// switchResume: same computer and runtime, the process restarted on the same session: another channel the runtime
	// resumes across, or a model or effort it does not switch live.
	switchResume = proto.SwitchResume
	// switchHandoff: another computer or runtime, a runtime that cannot resume on the new channel, an external adapter,
	// or an execution the declarations cannot say: a summary and a new segment (beginLogicalSwitch).
	switchHandoff = proto.SwitchHandoff
)

// switchSpec is e as a spec: its own runtime and channel, else its launcher's; the model canonical. false for an
// external adapter or a launcher no declaration stands for.
func (d execDecl) switchSpec(e conversationExecution) (proto.ExecutionSpec, bool) {
	if proto.IsExternalLauncher(e.Launcher) {
		return proto.ExecutionSpec{}, false
	}
	spec := proto.ExecutionSpec{Runtime: e.Runtime, Channel: e.Channel, Model: e.Model, Effort: e.Effort}.Trimmed()
	if spec.Runtime == "" || spec.Channel == "" {
		got, ok := d.specOfLauncher(e.Launcher, spec.Model, spec.Effort)
		if !ok {
			return proto.ExecutionSpec{}, false
		}
		spec = got
	}
	if spec.Model != "" {
		v := d.judge(spec, "")
		spec.Model = v.spec.Model
		spec.Effort = cmp.Or(spec.Effort, v.spec.Effort)
	}
	return spec, true
}

// classifySwitch is the level of switching a conversation from before to after, both on their computers.
func (d execDecl) classifySwitch(before, after conversationExecution) proto.SwitchLevel {
	if before.Machine != "" && after.Machine != "" && before.Machine != after.Machine {
		return switchHandoff
	}
	if cmp.Or(before.PermissionMode, "default") != cmp.Or(after.PermissionMode, cmp.Or(before.PermissionMode, "default")) {
		return switchHandoff // a permission mode goes with a prepared segment
	}
	from, ok := d.switchSpec(before)
	if !ok {
		return switchHandoff
	}
	to, ok := d.switchSpec(after)
	if !ok || from.Runtime != to.Runtime {
		return switchHandoff
	}
	rc, ok := d.runtimes[to.Runtime]
	if !ok {
		return switchHandoff
	}
	outFrom, okFrom := d.execTurnOf(from)
	outTo, okTo := d.execTurnOf(to)
	if !okTo {
		return switchHandoff // the target does not run: nothing to resume on
	}
	if from.Channel != to.Channel {
		if rc.ResumeAcrossChannel {
			return switchResume
		}
		return switchHandoff
	}
	if !okFrom {
		return switchResume
	}
	var changed []string
	if outFrom.turn.WireModel != outTo.turn.WireModel || outFrom.launcher != outTo.launcher {
		changed = append(changed, "model")
	}
	if outFrom.turn.WireEffort != outTo.turn.WireEffort {
		changed = append(changed, "effort")
	}
	for _, dim := range changed {
		if !slices.Contains(rc.LiveSwitch, dim) {
			return switchResume
		}
	}
	return switchLive
}

// normalExecution is e as a fence compares it: its spec filled from its launcher and its model canonical, so a
// session row (the wire model it ran) and a kept target (the canonical one) of the same execution compare equal.
func (d execDecl) normalExecution(e conversationExecution) conversationExecution {
	spec, ok := d.switchSpec(e)
	if !ok {
		return e
	}
	e.Runtime, e.Channel, e.Model = spec.Runtime, spec.Channel, spec.Model
	if e.Effort == "" {
		e.Effort = spec.Effort
	}
	return e
}

// sameExecutionNow is sameConversationExecution of a and b as the declarations read them (normalExecution).
func (s *Service) sameExecutionNow(ctx context.Context, a, b conversationExecution) bool {
	if sameConversationExecution(a, b) {
		return true
	}
	d := s.execDecl(ctx)
	return sameConversationExecution(d.normalExecution(a), d.normalExecution(b))
}
