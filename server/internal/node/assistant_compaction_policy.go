package node

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"time"

	nodeassistant "github.com/nwverse/persona/server/internal/node/assistant"
	"github.com/nwverse/persona/server/internal/node/machineops/launchers"
	mprobe "github.com/nwverse/persona/server/internal/node/machineops/probe"
	"github.com/nwverse/persona/server/internal/node/sessionexec/assistant"
	"github.com/nwverse/persona/server/internal/proto"
)

// assistantCompaction is what a conversation's launcher declares about compaction (#3066). Persona sets no target of
// its own but one: the main conversation and each leader conversation on a managed launcher or a native Claude Code
// launcher (plain claude, shell functions/aliases, PATH wrapper scripts) are held to the window the manager sends with
// them (assistant.main_compact_window, #7314, #15318) unless the launcher declares a smaller one. With no launcher or
// manager limit, the agent uses its model's default window.
type assistantCompaction struct {
	cacheProxyBase         string
	cacheProxyNoProxyUpper string
	cacheProxyNoProxyLower string
	assistant.CompactPolicy
	ownSettings string
	// profile: the conversation's Claude config directory as the policy resolves it, "" for none (assistantUserSetup).
	profile string
	// endpoint: the ANTHROPIC_BASE_URL a Claude start's requests go to, "" Anthropic's own API, as the layers below give
	// it (claudeEndpoint); endpointKnown: they could tell (a managed provider, a launcher the probe saw); ownToolSearch:
	// the launcher sets ENABLE_TOOL_SEARCH itself. toolSearchOff: the start writes ENABLE_TOOL_SEARCH=false into its
	// settings (toolSearchFor's forceOff, #10365).
	endpoint                     string
	endpointKnown, ownToolSearch bool
	toolSearchOff                bool
	// direct: a conversation under the direct prompt profile (direct_prompt.go) keeps Claude Code's bundled skills and
	// its own skills on.
	direct bool
	// probe holds the kept probe already read for an unmanaged Claude launcher so
	// cache-proxy setup can resolve its effective proxy environment without re-probing.
	probe *mprobe.Probe
	// origin and originKnown carry the start's attested origin so Inbox AI-twin starts disable auto-memory even before
	// session state is read.
	origin      string
	originKnown bool
}

// Resolve the start's actual launcher and profile once. A failed probe
// leaves the process environment and settings files as the available inputs.
func (n *Node) assistantCompactionPolicy(launcher, cwd, settings string, e modelExecution) assistantCompaction {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	configDir := os.Getenv("CLAUDE_CONFIG_DIR")
	if e.ConfigDir != "" {
		configDir = n.profiles().ConfigPath(e.ConfigDir)
	} else if dir := n.claudeStartDir.Load(); dir != nil && *dir != "" {
		configDir = proto.ExpandHome(*dir, n.home)
	}
	d := nodeassistant.NewCompactLauncher(n.home, configDir, n.codexHome()).ForAgent(n.assistantAgent(ctx, launcher))
	if l, ok := n.managed.Launcher(launcher); ok {
		d = d.Managed(l)
	} else if p, err := n.keptProbe(ctx, launcher); err == nil {
		d = d.Probed(p, claudeManagedEnvLayers())
	}
	launch := nodeassistant.CompactionPolicy(d, launcher, cwd, settings, e.Execution, launchers.ReadSettings)
	c := assistantCompaction{origin: e.Origin, originKnown: e.OriginKnown}
	c.CompactPolicy, c.ownSettings, c.profile = launch.StartProfile()
	c.endpoint, c.endpointKnown, c.ownToolSearch, c.probe = launch.CacheRoute()
	return c
}

// claudeEndpoint is where a claude a launcher starts sends its requests (an ANTHROPIC_BASE_URL, "" Anthropic's own
// API), and whether the launcher sets ENABLE_TOOL_SEARCH itself, read as Claude Code reads them.
func claudeEndpoint(p mprobe.Probe, own, configDir, cwd, home string) (endpoint string, ownToolSearch bool) {
	return nodeassistant.ClaudeEndpoint(nodeassistant.NewProbeEnv(p.Args, p.Env, p.Shell, p.Unset), own, configDir, cwd, home,
		toolSearchEnv, nodeassistant.LauncherSettings(launchers.ReadSettings).StringEnv, claudeManagedEnvLayers)
}

// claudeEffectiveEnv reads key using the same precedence as claudeEndpoint. Returns "" when unset.
func claudeEffectiveEnv(p mprobe.Probe, own, configDir, cwd, home, key string) string {
	return nodeassistant.ClaudeEffectiveEnv(nodeassistant.NewProbeEnv(p.Args, p.Env, p.Shell, p.Unset), own, configDir, cwd, home,
		toolSearchEnv, key, nodeassistant.LauncherSettings(launchers.ReadSettings).StringEnv, claudeManagedEnvLayers)
}

func claudeEnvLayers(p mprobe.Probe, own, configDir, cwd, home string) ([]map[string]string, map[string]string) {
	return nodeassistant.ClaudeEnvLayers(nodeassistant.NewProbeEnv(p.Args, p.Env, p.Shell, p.Unset), own, configDir, cwd, home,
		nodeassistant.LauncherSettings(launchers.ReadSettings).StringEnv, claudeManagedEnvLayers)
}

func (n *Node) mainWindowOn(launcher string, window int) int {
	_, managed := n.managed.Launcher(launcher)
	return nodeassistant.MainWindowOn(managed, launcher, window, n.assistantAgent)
}

func (n *Node) assistantCompactionSettings(id, cwd, settings string, c assistantCompaction) (string, error) {
	load := func(arg string) (map[string]any, error) {
		if arg == "" {
			return nil, nil
		}
		doc, err := launchers.ReadSettings(arg, cwd, n.home)
		if os.IsNotExist(err) {
			return nil, nil
		}
		return doc, err
	}
	doc, err := load(settings)
	if err != nil {
		return "", err
	}
	if doc == nil {
		doc = map[string]any{}
	}
	// A probe can name an ephemeral launcher file that no longer exists.
	theirs, err := load(c.ownSettings)
	if err != nil {
		return "", err
	}
	if theirs != nil {
		env := map[string]any{}
		for _, d := range []map[string]any{theirs, doc} {
			layer, _ := d["env"].(map[string]any)
			maps.Copy(env, layer)
		}
		doc = launchers.MergeClaudeSettings(theirs, doc)
		doc["env"] = env
	}
	opts := nodeassistant.NewCompactSettings(c.Env(), c.toolSearchOff, c.direct)
	opts.Apply(doc, c.cacheProxyBase, c.cacheProxyNoProxyUpper, c.cacheProxyNoProxyLower)
	n.assistantUserSetup(doc, cwd, c.profile)
	origin := c.origin
	if !c.originKnown && origin != originInbox {
		origin = n.assistantOrigin(id)
	}
	isolated := nodeassistant.CompactMemoryOff(origin, n.sessionFlags().Visitor(id), cwd, n.localMemoryOff)
	var memory string
	if !isolated {
		memory = n.memoryOwner().ConversationDir(id, cwd)
	}
	nodeassistant.SetCompactMemory(doc, isolated, memory)
	b, err := json.Marshal(doc)
	if err != nil {
		return "", err
	}
	dir := n.dir
	if dir == "" {
		dir = filepath.Join(n.home, ".persona")
	}
	return launchers.WriteSettings(dir, "assistant-compact-"+id+".json", b)
}
