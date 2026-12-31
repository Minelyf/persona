package node

import (
	"context"

	nodeassistant "github.com/nwverse/persona/server/internal/node/assistant"
)

// Resolve launcher-specific model names only after the process accepts a live change.
func (n *Node) liveSwitch(ctx context.Context, p *nodeassistant.Process, launcher string, execution modelExecution) bool {
	catalog, known := n.managed.Catalog(launcher)
	before, setModel, allowed, reason := p.LiveChange(launcher, execution.Execution, catalog, known)
	if !allowed {
		if reason != "" {
			if reason == "procKey mismatch" {
				reason += ": " + n.processKeyDiff(launcher, executionOf(p, before), execution)
			}
			n.logf("assistant %s: live switch skipped (%s): %s/%s -> %s/%s", short(p.ID()), reason, before.Model, before.Effort, execution.Model, execution.Effort)
		}
		return false
	}
	if setModel {
		targetModel := execution.Model
		if targetModel == "" {
			if l, ok := n.managed.Launcher(launcher); ok && l.Model != "" {
				targetModel = l.Model
			}
		}
		wire, err := n.launcherConfig().ResolveClaudeModelArg(ctx, launcher, targetModel)
		if err != nil || wire == "" {
			n.logf("assistant %s: live switch skipped (wire empty for %q: %v)", short(p.ID()), execution.Model, err)
			return false // the launcher's default has no name to switch to: a new process starts on it
		}
		if err := p.Control(ctx, map[string]any{"subtype": "set_model", "model": wire}); err != nil {
			n.logf("assistant %s: live model switch to %s refused: %v; restarting instead", short(p.ID()), execution.Model, err)
			return false
		}
	}
	p.Fingerprinted(n.executionFingerprint(launcher, executionOf(p, p.SwitchedTo(execution.Execution))))
	n.logf("assistant %s: live switch to %s/%s", short(p.ID()), execution.Model, execution.Effort)
	return true
}
