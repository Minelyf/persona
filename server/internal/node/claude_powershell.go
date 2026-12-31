package node

import (
	"context"
	"runtime"

	"github.com/nwverse/persona/server/internal/node/agentexec/claude"
	"github.com/nwverse/persona/server/internal/node/machineops/launchers"
)

func (n *Node) claudePowerShellStartSettings(ctx context.Context, launcher, cwd, settings string) (string, error) {
	if runtime.GOOS != "windows" {
		return settings, nil
	}
	if m, managed := n.managed.Launcher(launcher); !claude.ApplyPowerShellStartSettingsForLauncher(launcher, managed, m.Local) {
		// An opaque launcher owns its settings/auth: prefer PowerShell via process env, not replaced config.
		return settings, nil
	}

	return launchers.ClaudePowerShellSettings(ctx, n.dir, settings, cwd, n.home)
}
