package node

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"

	"github.com/nwverse/persona/server/internal/node/agentexec"
	"github.com/nwverse/persona/server/internal/node/agentexec/cursor"
	"github.com/nwverse/persona/server/internal/node/agentexec/usagequota"
	"github.com/nwverse/persona/server/internal/node/machineops/launchers"
	mprobe "github.com/nwverse/persona/server/internal/node/machineops/probe"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/quota"
)

// launchers lists the launchers of this machine's login shell: the `_claude_launchers` helper's (claude wrapper
// functions), then every alias that runs claude (`alias dmcc="ANTHROPIC_BASE_URL=… claude …"`), by name. A name
// the helper lists is not repeated. With no configured launcher, plain claude is listed when installed.
// A forced refresh requires a discovery started after the request arrived, and reports a failed scan even when
// an older list exists.
func (n *Node) launchers(ctx context.Context, refresh ...bool) ([]proto.Launcher, error) {
	list, err := localShell.List(ctx, refresh...)
	return n.withAgyProfileLaunchers(list), err
}

// cachedLaunchers never waits for the login shell: it returns the last list (possibly stale, nil before the first one)
// and refreshes a missing or old one in the background, telling the hub (launchers.changed) when the list changed.
func (n *Node) cachedLaunchers() []proto.Launcher {
	list, _ := mprobe.DefaultDiscovery.CachedWithSettings(localShell.Discover, launchers.RCStamp, n.notifyLaunchersChanged)
	return n.withAgyProfileLaunchers(list)
}

// notifyLaunchersChanged tells the hub when a background discovery read
// changed the launcher list.
func (n *Node) notifyLaunchersChanged(old, list []proto.Launcher) {
	if n.peer != nil && !reflect.DeepEqual(old, list) { // whoever got the old list asks again
		_ = n.peer.Notify("launchers.changed", map[string]any{})
	}
}

// inferLauncher names the launcher of a claude Persona did not start (typed in a terminal), from its canonical
// --settings file path (when uniquely matched to a discovered wrapper launcher) or from the endpoint, model, and
// config directory the scan saw in its environment. It returns "" when the launcher is unknown or ambiguous.
func (n *Node) inferLauncher(id string) string {
	env, ok := n.claudeDirsOwner().SessionEnv(id)
	if !ok {
		return ""
	}
	cached, cachedSettings := mprobe.DefaultDiscovery.CachedWithSettings(localShell.Discover, launchers.RCStamp, n.notifyLaunchersChanged)
	return n.launcherConfig().Infer(env, cached, cachedSettings)
}

func (n *Node) launcherUsageWindows(ctx context.Context, params json.RawMessage) (any, error) {
	return n.quotaWindows().Snapshot(), nil
}

type launchersListParams struct {
	CacheOnly bool   `json:"cache_only"`
	Host      string `json:"host"`
	Refresh   bool   `json:"refresh"`
	Source    string `json:"source"`
}

func (n *Node) launchersList(ctx context.Context, params json.RawMessage) (any, error) {
	var p launchersListParams
	if len(params) > 0 {
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
	}
	if p.Source == proto.ExternalLauncherSource {
		return n.externalLauncherList(ctx, p.Refresh)
	}
	if p.Host != "" {
		// What a start in that host can run (the manager's New Agent and its starts, #8140): where it is an engine
		// runtime that runs only its own launchers, its providers and what starts elsewhere whatever the host.
		if h := n.exclusiveRuntime(withStartHost(ctx, p.Host)); h != nil {
			ls := n.withAgyProfileLaunchers(n.engineHostLaunchers(h))
			if withDesktop, added := n.withDesktopLauncher(ls); added {
				ls = withDesktop
			}
			if withApp, added := n.withCodexAppLauncher(ls); added {
				ls = withApp
			}
			return agentexec.LauncherListReply{Launchers: typedLaunchers(ls, n.driverRegistry), Host: p.Host, HostRuntime: true}, nil
		}
	}
	forced := p.Refresh
	cacheOnly := p.CacheOnly && !forced && p.Host == "" && p.Source == ""
	ls, err := localShell.ForRequest(ctx, forced, cacheOnly, n.notifyLaunchersChanged)
	// Ordinary pickers keep independently usable overlays when shell discovery fails, marking the reply partial.
	// Forced recovery reads retain the error: a partial catalog is not fresh evidence that an alias disappeared.
	shellListMissing := ls == nil
	ls = n.withAgyProfileLaunchers(ls)
	overlay := slices.ContainsFunc(ls, func(l proto.Launcher) bool { return l.Source == agyProfileSource })
	if bl := n.runtimes.launchers(); len(bl) > 0 {
		ls, overlay = n.withRuntimeQuotaScopes(n.runtimes.withShell(bl, ls)), true
	}
	if !cacheOnly { // Desktop executable discovery can run through the login shell.
		if withDesktop, added := n.withDesktopLauncher(ls); added {
			ls, overlay = withDesktop, true
		}
		if withApp, added := n.withCodexAppLauncher(ls); added {
			ls, overlay = withApp, true
		}
	}
	partial, err := agentexec.ResolveLauncherListOutcome(err, shellListMissing, forced, overlay)
	shell, rcFile := launchers.ShellInfo(loginShellProgram(), shellFlag("bash"))
	launchers := typedLaunchers(usagequota.LauncherQuotaScopes(cursor.WithAssistantCap(n.withManagedCodexReadonly(ls), n.cursorAssistantCapable()), realPath), n.driverRegistry)
	return agentexec.LauncherListReply{Launchers: launchers, Shell: shell, RCFile: rcFile, Host: p.Host, Partial: partial}, err
}

func (n *Node) launchersManaged(ctx context.Context, params json.RawMessage) (any, error) {
	var c struct {
		Launchers []proto.ManagedLauncher `json:"launchers"`
	}
	if err := json.Unmarshal(params, &c); err != nil {
		return nil, err
	}
	n.setManaged(c.Launchers)
	return map[string]any{"ok": true}, nil
}

func (n *Node) launchersCatalog(ctx context.Context, params json.RawMessage) (any, error) {
	var c struct {
		Launchers []proto.ManagedLauncher `json:"launchers"`
	}
	if err := json.Unmarshal(params, &c); err != nil {
		return nil, err
	}
	n.setCatalog(c.Launchers)
	return map[string]any{"ok": true}, nil
}

func (n *Node) launchersOwnService(ctx context.Context, params json.RawMessage) (any, error) {
	var a struct {
		Agent string `json:"agent"`
	}
	_ = json.Unmarshal(params, &a)
	return n.OwnService(ctx, a.Agent), nil
}

type launchersModelCheckParams struct {
	Configured   bool                      `json:"configured"`
	Host         string                    `json:"host"`
	Model        string                    `json:"model"`
	Name         string                    `json:"name"`
	Orchestrator *proto.OrchestratorConfig `json:"orchestrator"`
	Purpose      string                    `json:"purpose"`
	SessionID    string                    `json:"session_id"`
}

func (n *Node) launchersModelCheck(ctx context.Context, params json.RawMessage) (any, error) {
	var p launchersModelCheckParams
	if len(params) > 0 {
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
	}
	if err := n.runnableLauncher(ctx, p.Name, p.Configured); err != nil {
		return nil, err
	}
	probeCtx := launchers.WithPurpose(withStartHost(ctx, p.Host), p.Purpose)
	roles := p.Orchestrator.Normalized()
	out := map[string]any{"agent": ""}
	if p.Model != "" || roles == nil {
		agent, err := n.launcherModelCheck(probeCtx, p.Name, p.Model)
		if err != nil {
			return nil, err
		}
		out["agent"] = agent
	}
	if roles != nil {
		checked, err := n.launcherOrchestratorCheck(probeCtx, p.Name, p.Model, p.SessionID, roles)
		if err != nil {
			return nil, err
		}
		out["orchestrator_checked"] = checked
	}
	return out, nil
}

func (n *Node) launchersZshrc(ctx context.Context, params json.RawMessage) (any, error) {
	return n.zshrcLaunchers()
}

type launchersShowParams struct {
	Name string `json:"name"`
}

func (n *Node) launchersShow(ctx context.Context, params json.RawMessage) (any, error) {
	var p launchersShowParams
	if len(params) > 0 {
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
	}
	def, err := n.launcherConfig().Definition(ctx, p.Name)
	return map[string]any{"definition": def}, err
}

type launchersCheckParams struct {
	AssistantTurn bool   `json:"assistant_turn"`
	ConfigDir     string `json:"config_dir"`
	Conversation  string `json:"conversation"`
	Effort        string `json:"effort"`
	Host          string `json:"host"`
	Model         string `json:"model"`
	Name          string `json:"name"`
	Purpose       string `json:"purpose"`
	RefreshQuota  bool   `json:"refresh_quota"`
}

func (n *Node) launchersCheck(ctx context.Context, params json.RawMessage) (any, error) {
	var p launchersCheckParams
	if len(params) > 0 {
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
	}
	return n.launcherCheckWith(launchers.WithPurpose(withStartHost(ctx, p.Host), p.Purpose), p.Name, launcherCheckOpts{model: p.Model,
		refreshQuota: p.RefreshQuota, assistantTurn: p.AssistantTurn, effort: p.Effort, conversation: p.Conversation, configDir: p.ConfigDir}), nil
}

type launcherClaudeAuthStatusParams struct {
	ConfigDir    string `json:"config_dir"`
	Conversation string `json:"conversation"`
	Name         string `json:"name"`
	Purpose      string `json:"purpose"`
}

func (n *Node) launcherClaudeAuthStatus(ctx context.Context, params json.RawMessage) (any, error) {
	var p launcherClaudeAuthStatusParams
	if len(params) > 0 {
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
	}
	return n.claudeAuthStatusWith(ctx, p.Name, claudeAuthOpts{purpose: p.Purpose, conversation: p.Conversation, configDir: p.ConfigDir})
}

type launchersRepairParams struct {
	Action string `json:"action"`
	Name   string `json:"name"`
}

func (n *Node) launchersRepair(ctx context.Context, params json.RawMessage) (any, error) {
	var p launchersRepairParams
	if len(params) > 0 {
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
	}
	if err := n.runnableLauncher(ctx, p.Name, false); err != nil {
		return nil, err
	}
	return n.launcherResolver(p.Name).Repair(ctx, p.Name, p.Action, loginShell)
}

type launchersProbeParams struct {
	Configured bool   `json:"configured"`
	Name       string `json:"name"`
}

func (n *Node) launchersProbe(ctx context.Context, params json.RawMessage) (any, error) {
	var p launchersProbeParams
	if len(params) > 0 {
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
	}
	if err := n.runnableLauncher(ctx, p.Name, p.Configured); err != nil {
		return nil, err
	}
	d, _ := n.launcherConfig().ProbeCached(ctx, p.Name, n.keptProbe)
	return map[string]any{"detail": d}, nil
}

type launchersModelsParams struct {
	AgentType  string `json:"agent_type"`
	Configured bool   `json:"configured"`
	Host       string `json:"host"`
	Name       string `json:"name"`
	Purpose    string `json:"purpose"`
	Refresh    bool   `json:"refresh"`
}

func (n *Node) launchersModels(ctx context.Context, params json.RawMessage) (any, error) {
	var p launchersModelsParams
	if len(params) > 0 {
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
	}
	if proto.IsExternalLauncher(p.Name) {
		return n.externalLauncherModels(ctx, p.Name, p.Refresh)
	}
	if !p.Configured && p.AgentType == "" && !n.knownLauncher(ctx, p.Name) { // either: the hub vouches, from hub.json
		return nil, fmt.Errorf("unknown launcher %q", p.Name)
	}
	modelCtx := launchers.WithPurpose(withStartHost(ctx, p.Host), p.Purpose) // in that host (#8140)
	res, err := n.launcherModels(modelCtx, p.Name, p.AgentType, p.Refresh)
	if err == nil && res.Agent == "codex" && n.terminalStartSpeedSupported(modelCtx, p.Name) {
		_, res.SupportsStartServiceTier = n.codexLauncher(modelCtx, p.Name)
	}
	return res, err
}

type launchersHttpParams struct {
	Configured bool           `json:"configured"`
	HTTP       *quota.Request `json:"http,omitempty"`
	Name       string         `json:"name"`
}

func (n *Node) launchersHttp(ctx context.Context, params json.RawMessage) (any, error) {
	var p launchersHttpParams
	if len(params) > 0 {
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
	}
	if err := n.runnableLauncher(ctx, p.Name, p.Configured); err != nil {
		return nil, err
	}
	return n.launcherHTTP(ctx, p.Name, p.HTTP)
}

func init() {
	nodeRequest("usage.windows", (*Node).launcherUsageWindows)
	nodeRequest("launchers.list", (*Node).launchersList)
	nodeRequest("launchers.managed", (*Node).launchersManaged)
	nodeRequest("launchers.catalog", (*Node).launchersCatalog)
	nodeRequest("launchers.own_service", (*Node).launchersOwnService)
	nodeRequest("launchers.model.check", (*Node).launchersModelCheck)
	nodeRequest("launchers.zshrc", (*Node).launchersZshrc)
	nodeRequest("launchers.show", (*Node).launchersShow)
	nodeRequest("launchers.check", (*Node).launchersCheck)
	nodeRequest("claude.auth_status", (*Node).launcherClaudeAuthStatus)
	nodeRequest("launchers.repair", (*Node).launchersRepair)
	nodeRequest("launchers.probe", (*Node).launchersProbe)
	nodeRequest("launchers.models", (*Node).launchersModels)
	nodeRequest("launchers.http", (*Node).launchersHttp)
}
