package node

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/nwverse/persona/server/internal/node/machineops/launchers"
	"github.com/nwverse/persona/server/internal/proto"
)

// modelCheckProbe is the model the override check asks the launcher to pass on (model_probe.go): any name the
// launcher does not fix itself.
const modelCheckProbe = "persona-model-override-check"

// launcherModels is the launcher's model list. agentType is the agent the user said the launcher runs (the hub's
// machine config); empty: what it runs. A launcher whose agent has no list to ask for (a compatible CLI, a runtime's) answers
// with its agent and no models.
func (n *Node) launcherModels(ctx context.Context, name, agentType string, refresh bool) (proto.LauncherModels, error) {
	if !launchers.ValidName(name) && n.runtimeOf(name) == nil {
		return proto.LauncherModels{}, fmt.Errorf("invalid launcher %q", name)
	}
	if proto.IsExternalLauncher(name) {
		return n.externalLauncherModels(ctx, name, refresh)
	}
	if strings.HasPrefix(name, agyProfilePrefix) {
		if _, err := n.agyChannelFor(ctx, name); err != nil {
			return proto.LauncherModels{}, err
		}
		result := proto.LauncherModels{Agent: agyAgent, Models: []proto.AgentModel{}}
		if h := n.runtimeOf(name); h != nil {
			return n.liveRuntimeModels(ctx, h, agyAgent, name, refresh, result)
		}
		return result, nil
	}
	if isDesktopLauncher(name) {
		return n.claudeDesktopLauncherModels(ctx, refresh)
	}
	if isCodexAppLauncher(name) {
		return n.codexAppLauncherModels(ctx, refresh)
	}
	// A runtime's launcher, as a start in ctx's host runs it (where that host's engine runs only its own launchers, its
	// provider of the name, #8140): static advertisement or native discovery.
	h, runtimeName := n.runtimeOfIn(ctx, name), name
	if h == nil {
		h = n.modelCatalogRuntime(name)
	}
	if h == nil {
		if m, ok := n.managed.Launcher(name); ok && m.AgentType() == agyAgent {
			h, runtimeName = n.runtimes.launcherRuntime(agyAgent), agyAgent
		}
	}
	if h != nil && !n.usesAgyPane(ctx, name, agentType) {
		res, _ := launcherModelsOf(h, runtimeName)
		if launchers.AssistantPurpose(ctx) && h.id() == agyAgent && launchers.HasDiscoveredAgyWrapperEnv(name) {
			runtimeName = agyAgent
			// The native catalog belongs to a different account when live discovery is unavailable.
			res = proto.LauncherModels{Agent: agyAgent}
		}
		res, err := n.liveRuntimeModels(ctx, h, runtimeName, name, refresh, res)
		if err != nil {
			return res, err
		}
		return launchers.WithLocalDefault(ctx, n.modelAdapterTable(), name, true, res), nil
	}
	return n.launcherConfig().CatalogModels(ctx, n.modelAdapterTable(), name, n.launcherModelsAgent(ctx, name, agentType), refresh, func() { n.notifySessionsSoon() })
}

// knownLauncher: asking a launcher for its models runs it under the login shell, so only what this machine offers as a
// launcher is asked. One the hub's hub.json names (a wrapper the node may not list) is the hub's to vouch for.
// runnableLauncher: what the hub asks about a launcher (its probe, gateway, models, whether it forwards --model) runs it in
// a login shell as `( name … )`, so it is asked only of a launcher this machine offers (knownLauncher) or one the hub's
// hub.json names (configured). Any other word would run as a command: `reboot` (#1185).
func (n *Node) runnableLauncher(ctx context.Context, name string, configured bool) error {
	if strings.HasPrefix(name, agyProfilePrefix) {
		_, err := n.agyChannelFor(ctx, name)
		return err
	}
	if proto.IsExternalLauncher(name) {
		_, err := n.externalInventoryTarget(ctx, name, false)
		return err
	}
	if configured || n.knownLauncher(ctx, name) {
		return nil
	}
	return fmt.Errorf("unknown launcher %q", name)
}

func (n *Node) knownLauncher(ctx context.Context, name string) bool {
	if proto.IsExternalLauncher(name) {
		_, err := n.externalInventoryTarget(ctx, name, false)
		return err == nil
	}
	if name == "claude" || name == traexAgent {
		return true
	}
	if _, ok := n.managed.Launcher(name); ok {
		return true
	}
	if isDesktopLauncher(name) {
		_, offered := n.withDesktopLauncher(nil)
		return offered
	}
	if isCodexAppLauncher(name) {
		_, offered := n.withCodexAppLauncher(nil)
		return offered
	}
	if n.modelCatalogRuntime(name) != nil || shellLauncherNames()[name] {
		return true // a runtime's live catalog or the shell's last list: no shell is needed to learn the models
	}
	list, err := n.launchers(ctx)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(list, func(l proto.Launcher) bool { return l.Name == name })
}

// launcherModelsAgent is the agent the launcher runs: the user's word for it, else what the node knows of it.
func (n *Node) launcherModelsAgent(ctx context.Context, name, agentType string) string {
	if kind := n.launcherConfig().CatalogAgent(name, agentType); kind != "" {
		return kind
	}
	if _, ok := n.codexLauncher(ctx, name); ok {
		return "codex"
	}
	if !shellLauncherNames()[name] {
		if h := n.modelCatalogRuntime(name); h != nil {
			launcher, _ := h.launcherNamed(name)
			if launcher.Agent != "" {
				return launcher.Agent
			}
			return h.agent()
		}
	}
	if d, _ := n.launcherConfig().ProbeCached(ctx, name, n.keptProbe); d.Agent != "" {
		return d.Agent
	}
	return "claude" // a probe that failed: as claude, like every other start
}
