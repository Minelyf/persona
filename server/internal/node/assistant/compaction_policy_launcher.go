package assistant

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/nwverse/persona/server/internal/compaction"
	"github.com/nwverse/persona/server/internal/node/agentexec/modelswitch"
	mprobe "github.com/nwverse/persona/server/internal/node/machineops/probe"
	sessionassistant "github.com/nwverse/persona/server/internal/node/sessionexec/assistant"
	"github.com/nwverse/persona/server/internal/node/sessionexec/record"
	"github.com/nwverse/persona/server/internal/proto"
)

const (
	toolSearchEnvName    = "ENABLE_TOOL_SEARCH"
	loopbackNoProxyBase  = "127.0.0.1,localhost"
	compactPolicyTimeout = 10 * time.Second
)

// CompactLauncher holds the results of launcher discovery for one start.
// Only an unmanaged launcher has a probe. Reuse it for cache proxy routing.
type CompactLauncher struct {
	home, configDir, codexHome string
	managed                    *proto.ManagedLauncher
	probe                      *mprobe.Probe
	managedLayers              []string
	agent                      string
	agentError                 error
}

func NewCompactLauncher(home, configDir, codexHome string) CompactLauncher {
	return CompactLauncher{home: home, configDir: configDir, codexHome: codexHome}
}

func (d CompactLauncher) ForAgent(agent string, err error) CompactLauncher {
	d.agent, d.agentError = agent, err
	return d
}

func (d CompactLauncher) Managed(l proto.ManagedLauncher) CompactLauncher {
	d.managed = &l
	return d
}

func (d CompactLauncher) Probed(p mprobe.Probe, layers []string) CompactLauncher {
	d.probe, d.managedLayers = &p, layers
	return d
}

// CompactLaunch preserves the route and settings resolved by the same
// discovery as the effective window. The probe must not be repeated.
type CompactLaunch struct {
	policy                         sessionassistant.CompactPolicy
	ownSettings, profile, endpoint string
	endpointKnown, ownToolSearch   bool
	probe                          *mprobe.Probe
}

func (l CompactLaunch) StartProfile() (policy sessionassistant.CompactPolicy, settings, profile string) {
	return l.policy, l.ownSettings, l.profile
}

func (l CompactLaunch) CacheRoute() (endpoint string, known, toolSearch bool, probe *mprobe.Probe) {
	return l.endpoint, l.endpointKnown, l.ownToolSearch, l.probe
}

// LauncherSettings reads one inline argument or settings file.
type LauncherSettings func(arg, cwd, home string) (map[string]any, error)

func (read LauncherSettings) env(arg, cwd, home string) (map[string]string, error) {
	doc, err := read(arg, cwd, home)
	if err != nil {
		return nil, err
	}
	env, _ := doc["env"].(map[string]any)
	out := make(map[string]string, len(env))
	for k, v := range env {
		out[k] = EnvValueString(v)
	}
	return out, nil
}

// CompactionPolicy takes the smallest declaration, then applies the manager's
// limit only to a launcher that can enforce it.
func CompactionPolicy(d CompactLauncher, launcher, cwd, settings string, execution modelswitch.Execution, read LauncherSettings) CompactLaunch {
	var c CompactLaunch
	declare := func(window, capacity int) {
		c.policy.Window, c.policy.Capacity = SmallerCapacity(c.policy.Window, window), SmallerCapacity(c.policy.Capacity, capacity)
	}
	agent, agentErr := d.agent, d.agentError
	isCodex := agentErr == nil && agent == "codex"
	configDir, codexHome := d.configDir, os.Getenv("CODEX_HOME")
	if l := d.managed; l != nil {
		c.policy.Pin = true
		if isCodex {
			declare(l.CompactWindow, ProviderCapacity(*l, execution.Model))
			for _, kv := range modelswitch.LauncherEnvVars(l.Env) {
				if kv[0] == "CODEX_HOME" {
					codexHome = kv[1]
				}
			}
		} else {
			// What the launch itself would set (CompactWindow, else the model's window; its env last), and its settings.
			env := modelswitch.ProviderEnv(*l, execution.Model, "", true)
			declare(ContextLimit(env["CLAUDE_CODE_AUTO_COMPACT_WINDOW"]), ProviderCapacity(*l, execution.Model))
			c.ownSettings, _ = mprobe.SettingsArgIndex(l.Args)
			declare(SettingsCompaction(c.ownSettings, cwd, d.home, read.env))
			// Its gateway is pinned in the start's settings (mergeManagedSettings): no other layer moves it. A local
			// launcher's program chooses its own, known only when its owner wrote it in the environment.
			c.endpoint = modelswitch.ManagedBaseURL(*l)
			c.endpointKnown = !l.Local || c.endpoint != ""
			for _, kv := range modelswitch.LauncherEnvVars(l.Env) {
				c.ownToolSearch = c.ownToolSearch || kv[0] == toolSearchEnvName
			}
		}
	} else {
		p := d.probe
		if p != nil { // the probe the message's checks just read (#9097)
			declare(ContextLimit(p.Env["CLAUDE_CODE_AUTO_COMPACT_WINDOW"]), ContextLimit(p.Env["CLAUDE_CODE_MAX_CONTEXT_TOKENS"]))
			declare(0, compaction.CodexCapacity(p.Args))
			c.ownSettings, _ = mprobe.SettingsArgIndex(p.Args)
			declare(SettingsCompaction(c.ownSettings, cwd, d.home, read.env))
			if dir := p.Env["CLAUDE_CONFIG_DIR"]; dir != "" && execution.ConfigDir == "" {
				configDir = dir
			}
			if dir := p.Env["CODEX_HOME"]; dir != "" {
				codexHome = dir
			}
		}
		if !isCodex {
			declare(ContextLimit(os.Getenv("CLAUDE_CODE_AUTO_COMPACT_WINDOW")), ContextLimit(os.Getenv("CLAUDE_CODE_MAX_CONTEXT_TOKENS")))
			if configDir == "" {
				configDir = filepath.Join(d.home, ".claude")
			}
			declare(SettingsCompaction(filepath.Join(configDir, "settings.json"), cwd, d.home, read.env))
			for _, file := range []string{"settings.json", "settings.local.json"} {
				declare(SettingsCompaction(filepath.Join(cwd, ".claude", file), cwd, d.home, read.env))
			}
			if p != nil {
				c.probe = p
				c.endpoint, c.ownToolSearch = ClaudeEndpoint(NewProbeEnv(p.Args, p.Env, p.Shell, p.Unset), c.ownSettings, configDir, cwd, d.home,
					toolSearchEnvName, read.StringEnv, func() []string { return d.managedLayers })
				c.endpointKnown = true
			}
		}
	}
	c.profile = configDir
	if isCodex {
		if codexHome == "" {
			codexHome = d.codexHome
		}
		if b, err := os.ReadFile(filepath.Join(codexHome, "config.toml")); err == nil {
			declare(0, compaction.CodexCapacity([]string{string(b)}))
		}
	}
	declare(SettingsCompaction(settings, cwd, d.home, read.env))
	if c.policy.Window > 0 && c.policy.Capacity > 0 && c.policy.Capacity < c.policy.Window {
		c.policy.Window = c.policy.Capacity // no compaction window past the context window
	}
	if limit, pin := sessionassistant.CapWindow(c.policy.DeclaredWindow(), execution.MainCompactWindow, CanCapMainCompactWindow(c.policy.Pin, launcher, agent, agentErr)); pin {
		c.policy.Window, c.policy.PinWindow = limit, true
	}
	return c
}

// MainWindowOn is the window the manager sent with a conversation's start on
// launcher when that launcher applies it; elsewhere it is 0.
func MainWindowOn(managed bool, launcher string, window int, resolve func(context.Context, string) (string, error)) int {
	if window <= 0 {
		return 0
	}
	if managed {
		return window
	}
	if proto.IsExternalLauncher(launcher) {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), compactPolicyTimeout)
	defer cancel()
	agent, err := resolve(ctx, launcher)
	if CanCapMainCompactWindow(false, launcher, agent, err) {
		return window
	}
	return 0
}

// StringEnv stringifies a settings file's env object with the
// historical fmt.Sprint coercion used by the endpoint layers.
func (read LauncherSettings) StringEnv(arg, cwd, home string) (map[string]string, error) {
	s, err := read(arg, cwd, home)
	if err != nil {
		return nil, err
	}
	env, _ := s["env"].(map[string]any)
	out := map[string]string{}
	for k, v := range env {
		out[k] = fmt.Sprint(v)
	}
	return out, nil
}

// CompactThreshold is the smallest explicitly declared limit for the
// context meter. A reported model window can cap a threshold but cannot
// manufacture one when the launcher and manager declared none.
func (o *Owner) CompactThreshold(rows *record.Store, id string, declared, window int) int {
	threshold := 0
	if id != "" && rows != nil {
		if st, ok := rows.Get(id); ok && st.MainCompactWindow() > 0 {
			threshold = st.MainCompactWindow()
		}
	}
	if declared > 0 {
		threshold = SmallerCapacity(threshold, declared)
	}
	if id != "" {
		if ref, ok := o.Current(id); ok {
			if idn, _ := o.Read(ref); idn.DeclaredWindow > 0 && (window <= 0 || idn.DeclaredWindow < window) {
				threshold = SmallerCapacity(threshold, idn.DeclaredWindow)
			}
		}
	}
	if window > 0 && threshold > window {
		return window
	}
	return threshold
}

// WindowForStart distinguishes a local resume with no manager options from
// an explicit zero, which removes a previous cap.
func WindowForStart(saved record.View, requested modelswitch.Execution, provided bool) (main, leader bool, window int) {
	if !provided {
		return saved.IsMain(), saved.IsLeader(), saved.MainCompactWindow()
	}
	return requested.IsMain, requested.IsLeader, requested.MainCompactWindow
}
