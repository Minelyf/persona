package node

import (
	"context"
)

// liveSwitch is the L0 switch (docs/assistant/execution-spec.md, "Switch levels"): a send whose process key is the
// running process's own and whose model or effort is another goes into that process, with no restart, no compaction
// and no new segment. Claude Code takes the model by set_model (measured on 2.1.325: the same process; it checks the
// new model with one request and answers check_rejected, keeping the old one, when that fails) and the effort by
// apply_flag_settings, which syncAssistantModes sends before the message from the effort recorded here. Codex's
// app-server takes both with each turn/start (assistant_codex_thread.go), so recording them is the switch.
//
// It reports whether it switched; when not, nothing changed and the send's restart check replaces the process as
// before: another process key, a busy or interactive process, another agent, a model the launcher can only name by
// its default, a refused or unanswered set_model.
func (n *Node) liveSwitch(ctx context.Context, p *assistantProc, launcher string, execution modelExecution) bool {
	if p == nil || p.launcher != launcher || !p.alive() {
		return false
	}
	p.mu.Lock()
	before, key := p.model, p.procKey
	claude := p.agent == "claude" && !p.tui && p.cx == nil
	codex := p.agent == "codex" && p.cx != nil
	working := p.workingLocked()
	p.mu.Unlock()
	if working || !claude && !codex || key == "" || sameTurn(before, execution) || key != n.processKey(launcher, execution) {
		return false
	}
	if claude && before.Model != execution.Model {
		wire, err := n.resolveClaudeModelArg(ctx, launcher, execution.Model)
		if err != nil || wire == "" {
			return false // the launcher's default has no name to switch to: a new process starts on it
		}
		if err := p.control(ctx, map[string]any{"subtype": "set_model", "model": wire}); err != nil {
			n.logf("assistant %s: live model switch to %s refused: %v; restarting instead", short(p.id), execution.Model, err)
			return false
		}
	}
	p.mu.Lock()
	p.model.Model, p.model.ExplicitModel, p.model.ModelAliases = execution.Model, execution.ExplicitModel, execution.ModelAliases
	p.model.Effort, p.model.UseEffort = execution.Effort, execution.UseEffort
	p.model.Fingerprint, p.model.ProcFingerprint = execution.Fingerprint, execution.ProcFingerprint // the hub's includes the model
	model := p.model
	p.mu.Unlock()
	fingerprint := n.executionFingerprint(launcher, model)
	p.mu.Lock()
	p.fingerprint = fingerprint
	p.mu.Unlock()
	n.logf("assistant %s: live switch to %s/%s", short(p.id), execution.Model, execution.Effort)
	return true
}

// sameTurn: a and b run the same turn key (the model and effort a turn is sent with).
func sameTurn(a, b modelExecution) bool {
	return a.Model == b.Model && a.Effort == b.Effort && a.UseEffort == b.UseEffort
}
