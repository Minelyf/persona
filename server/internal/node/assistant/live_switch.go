package assistant

import (
	"github.com/nwverse/persona/server/internal/node/agentexec/modelswitch"
	"github.com/nwverse/persona/server/internal/proto"
)

// LiveChange plans the L0 switch (docs/assistant/execution-spec.md, "Switch levels"): a send whose process key is the
// running process's own and whose model or effort is another goes into that process, with no restart, no compaction
// and no new segment. Claude Code takes the model by set_model (measured on 2.1.325: the same process; it checks the
// new model with one request and answers check_rejected, keeping the old one, when that fails) and the effort by
// apply_flag_settings, which Process.SyncSettings sends before the message from the effort recorded here. Codex's
// app-server takes both with each turn/start (the Codex thread adapter), so recording them is the switch.
//
// It reports whether it switched; when not, nothing changed and the send's restart check replaces the process as
// before: another process key, a busy or interactive process, another agent, a model the launcher can only name by
// its default, a refused or unanswered set_model.
func (p *Process) LiveChange(launcher string, execution modelswitch.Execution, catalog proto.ManagedLauncher, known bool) (before modelswitch.Execution, setModel, allowed bool, reason string) {
	if p == nil || p.start.Launcher != launcher || !p.Alive() || p.start.Visitor || execution.Visitor {
		return modelswitch.Execution{}, false, false, ""
	}
	before, key, fp, working := p.Execution()
	fingerprint := func(turn bool) string {
		return modelswitch.FingerprintBytes(modelswitch.FingerprintFields(execution, turn), execution.Model, catalog, known)
	}
	if modelswitch.SameTurn(before, execution) && (fp == "" || fp == fingerprint(true)) {
		return modelswitch.Execution{}, false, false, ""
	}
	claude := p.start.Agent == "claude" && !p.start.TUI && p.Codex() == nil
	switch {
	case working:
		reason = "working"
	case !claude && p.NativeCodex() == nil:
		reason = "set_model unsupported"
		if p.start.Agent == "claude" && p.start.TUI {
			reason = "interactive tui"
		}
	case key == "":
		reason = "empty procKey"
	case key != fingerprint(false):
		reason = "procKey mismatch"
	default:
		allowed = true
		setModel = claude && before.Model != execution.Model
	}
	return before, setModel, allowed, reason
}
