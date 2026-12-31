package launchers

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/node/agentexec"
	"github.com/nwverse/persona/server/internal/node/agentexec/claude"
	"github.com/nwverse/persona/server/internal/node/agentexec/modelpool"
	"github.com/nwverse/persona/server/internal/osproc"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/secretref"
	"github.com/nwverse/persona/server/internal/textfmt"
)

// RepairUpgrade is the one repair a node does by itself for the hub's launcher health (docs/server/launcher-health.md):
// update the Claude Code CLI a launcher runs. Fixed commands only: the hub cannot have the node run anything else.
const RepairUpgrade = "upgrade_cli"

// launcherRepairTimeout bounds one repair: an update downloads the CLI.
const launcherRepairTimeout = 5 * time.Minute

// launcherRepair runs one of the fixed repairs for launcher name. A repair that does not apply to the selected
// launcher's family (a Codex launcher, an unknown action) answers Unsupported, not an error.
func (n Resolver) Repair(ctx context.Context, name, action string, loginShell func(context.Context, string) *exec.Cmd) (proto.LauncherRepair, error) {
	if proto.IsExternalLauncher(name) {
		return proto.LauncherRepair{Unsupported: true}, nil
	}
	if action != RepairUpgrade {
		return proto.LauncherRepair{Unsupported: true, Output: fmt.Sprintf("unknown repair %q", action)}, nil
	}
	plan, err := n.Plan(ctx, proto.Launcher{Name: name}, agentexec.HealthProbe)
	if err != nil {
		return proto.LauncherRepair{Unsupported: true, Output: err.Error()}, nil
	}
	family := plan.Adapter.Family
	if !agentexec.DescriptorFact(n.registry, string(family), func(d agentexec.DriverDescriptor) bool {
		return d.Uses.LauncherRepair
	}) {
		return proto.LauncherRepair{Unsupported: true, Output: string(family) + " is not updated by the node"}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, launcherRepairTimeout)
	defer cancel()
	script := claude.UpdateCommand
	if runtime.GOOS != "windows" {
		script += " </dev/null"
	}
	cmd := loginShell(ctx, script)
	osproc.KillGroupOnCancel(cmd)
	out, err := cmd.CombinedOutput()
	res := proto.LauncherRepair{Output: textfmt.ClipText(secretref.MaskFreeText(osproc.LastLines(strings.TrimSpace(modelpool.DropShellStartupNoise(string(out))), 6)), 400)}
	switch {
	case ctx.Err() != nil:
		res.Output = strings.TrimSpace(res.Output + "\n" + fmt.Sprintf("timed out after %s", launcherRepairTimeout))
	case err != nil:
		if res.Output == "" {
			res.Output = err.Error()
		}
	default:
		res.OK = true
	}
	return res, nil
}
