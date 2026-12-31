package node

import (
	"context"

	"github.com/nwverse/persona/server/internal/node/agentexec/agy/panebind"
	"github.com/nwverse/persona/server/internal/node/machineops/launchers"
	"github.com/nwverse/persona/server/internal/proto"
)

// agyLaunchSettingsJSON encodes an inline `--settings` JSON payload combining modelProvider and orchestrator roles.
func agyLaunchSettingsJSON(provider string, orch *proto.OrchestratorConfig, catalog []proto.AgentModel) string {
	return panebind.AgyLaunchSettingsJSON(provider, orch, catalog)
}

// agyManagedChannel is the managed agy launcher name names, with its secrets fetched when they were withheld, the
// environment its channel gives an agy process (managedEnv: base URL, key, proxy, the launcher's own environment) and
// the provider that implies. managed is false for a launcher that is not a managed agy launcher, or whose secrets could
// not be fetched (its run then reports that itself).
func (n *Node) agyManagedChannel(ctx context.Context, name string) (l proto.ManagedLauncher, env []string, provider string, managed bool) {
	if _, ok := n.managed.Launcher(name); !ok {
		return proto.ManagedLauncher{}, nil, "", false
	}
	if err := n.managed.Ensure(ctx, name, n); err != nil {
		return proto.ManagedLauncher{}, nil, "", false
	}
	l, ok := n.managed.Launcher(name)
	if !ok || l.Withheld || l.AgentType() != agyAgent {
		return proto.ManagedLauncher{}, nil, "", false
	}
	env = launchers.ManagedEnv(l)
	return l, env, launchers.AgyLauncherProvider(env), true
}
