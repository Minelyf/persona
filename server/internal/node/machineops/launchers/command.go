package launchers

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/nwverse/persona/server/internal/extension/sandbox"
	"github.com/nwverse/persona/server/internal/identity"
	"github.com/nwverse/persona/server/internal/modelhttp"
	"github.com/nwverse/persona/server/internal/modelhttp/sourceproxy"
	"github.com/nwverse/persona/server/internal/node/agentexec/agy"
	"github.com/nwverse/persona/server/internal/node/agentexec/claude"
	"github.com/nwverse/persona/server/internal/node/agentexec/codex/codexstart"
	"github.com/nwverse/persona/server/internal/node/agentexec/modelswitch"
	nodeassistant "github.com/nwverse/persona/server/internal/node/assistant"
	"github.com/nwverse/persona/server/internal/node/launchhook"
	"github.com/nwverse/persona/server/internal/node/netdiag"
	"github.com/nwverse/persona/server/internal/node/nodekit"
	"github.com/nwverse/persona/server/internal/node/secgate/readonlyreport"
	"github.com/nwverse/persona/server/internal/osproc"
)

const CodexBypassEnv = "PERSONA_CODEX_BYPASS_PERMISSIONS"

const ManagedModelProbeEnv = "PERSONA_MANAGED_MODEL_PROBE"

// Sandbox applies the computer's sandbox to the resolved command.
type Sandbox func(agent string, original, command, env []string) ([]string, []string, sandbox.AgentStatus)

// Guard checks the workspace against the native CLI's sandbox requirements.
type Guard func(ctx context.Context, argv, env []string, cwd, home string) error

// Command selects one launch family for the entire authenticated launch.
// Preparation runs before the caller redeems a single-use secret ticket.
type Command struct {
	agent     string
	response  launcherEnvResponse
	family    managedLaunchOwner
	argv, env []string
}

func NewCommand(agent string) Command {
	return Command{agent: agent, family: managedLaunchOwnerFor(agent)}
}

// DecodeCommand checks the local socket reply before any executable or ticket is used.
func DecodeCommand(name string, line []byte) (Command, error) {
	var resp launcherEnvResponse
	if err := json.Unmarshal(line, &resp); err != nil {
		return Command{}, err
	}
	if resp.Error != "" {
		return Command{}, errors.New("personad launch " + name + ": " + resp.Error)
	}
	c := NewCommand(cmp.Or(resp.Agent, "claude"))
	c.response = resp
	return c, nil
}

// Program resolves a local CLI or selects the agent for a managed launcher.
func (c Command) Program(name string) (agent, exe string, err error) {
	if c.response.Local {
		exe, err = LocalProgram(c.response.Program)
		if err != nil {
			return "", "", errors.New(nodekit.LocalProgramLine(name, cmp.Or(c.response.Program, "claude"), err))
		}
	}
	return c.agent, exe, nil
}

func (c Command) Catalog() (url, checkedProgram string) {
	return c.response.CodexCatalogURL, c.response.CodexCatalogCodex
}

func (c *Command) Prepare(name string, args []string, nodeDir string, cache nodeassistant.CacheSettingsPort) error {
	var err error
	c.argv, c.env, err = c.family.beforeTicket(name, &c.response, args, nodeDir, cache)
	return err
}

func (c *Command) AddSecrets(name string, secrets []string) error {
	for _, k := range EnvNames(secrets) {
		if slices.Contains(EnvNames(c.response.Env), k) {
			return errors.New("personad launch " + name + ": " + k + " is the provider's own setting, not a secret to hand over")
		}
	}
	c.env = append(modelswitch.WithoutEnv(c.env, EnvNames(secrets)), secrets...)
	return nil
}

func (c Command) Native(ctx context.Context, name, nodeDir string, args []string, exe, catalog string, guard Guard) (string, []string, []string, error) {
	argv, env, err := c.family.postTicketArgv(name, nodeDir, &c.response, args, c.argv, c.env, catalog)
	if err != nil {
		return "", nil, nil, err
	}
	env = modelswitch.WithoutEnv(env, []string{CodexBypassEnv, ManagedModelProbeEnv})
	return c.family.prepareNative(ctx, &c.response, exe, argv, env, guard)
}

func (c Command) Run(ctx context.Context, name, exe string, argv, env []string, wrap Sandbox) error {
	exe, argv, env, _, err := c.ExecWithHook(ctx, name, wrap, exe, argv, env)
	if err != nil {
		return fmt.Errorf("personad launch %s: %w", name, err)
	}
	handled, err := c.family.afterHook(ctx, exe, argv, env)
	if err != nil || handled {
		return err
	}
	return osproc.Exec(exe, argv, env)
}

// managedProbeProgram rewrites a node-based CLI to its node interpreter for a
// model probe only; every other command keeps its own interpreter and PATH.
func managedProbeProgram(exe string, argv []string) (string, []string) {
	if os.Getenv(ManagedModelProbeEnv) != "1" {
		return exe, argv
	}
	if dir, _ := launchhook.LauncherNodeDir(exe); dir != "" {
		nodeExe := filepath.Join(dir, "node")
		return nodeExe, append([]string{nodeExe, exe}, argv[1:]...)
	}
	return exe, argv
}

// Exec is what `personad launch` execs (exe, argv, env; argv[0] is the
// agent's name): in the agent sandbox when it is on (agentsandbox.go), and the
// family owner decides its own sandbox verdict and probe interpreter.
func (c Command) Exec(wrap Sandbox, exe string, argv, env []string) (string, []string, []string, sandbox.AgentStatus) {
	rest := argv[1:]
	command := append([]string{exe}, rest...)
	if probeExe, probeArgv := c.family.probeProgram(exe, argv); probeExe != exe || !slices.Equal(probeArgv, argv) {
		exe, argv = probeExe, probeArgv
		command = append([]string{exe}, argv[1:]...)
	}
	wrapped, wenv, st := wrap(c.agent, rest, command, env)
	if wrapped[0] == exe {
		return exe, argv, env, st
	}
	return wrapped[0], wrapped, wenv, st
}

// ExecWithHook runs the optional external launch-exec hook (PERSONA_LAUNCH_EXEC_HOOK) inside `personad launch`
// after launch.key authentication has completed, before falling back to launchExec when the hook is off or passes
// through. When the hook wraps the command, Persona's built-in agent sandbox is skipped to avoid nested sandboxing.
func (c Command) ExecWithHook(ctx context.Context, launcher string, wrap Sandbox, exe string, argv, env []string) (string, []string, []string, sandbox.AgentStatus, error) {
	if launchhook.Configured(env) {
		if err := readonlyreport.LaunchHookGuard(env); err != nil {
			return "", nil, nil, sandbox.AgentStatus{}, err
		}
		guarded, err := c.family.beforeHook(ctx, exe, argv, env)
		if err != nil {
			return "", nil, nil, sandbox.AgentStatus{}, err
		}
		argv = guarded
		home, _ := os.UserHomeDir()
		cwd, _ := os.Getwd()
		reqExe, reqArgv := exe, argv
		if probeExe, probeArgv := c.family.probeProgram(exe, argv); probeExe != exe || !slices.Equal(probeArgv, argv) {
			reqExe, reqArgv = probeExe, probeArgv
		}
		hookExe, hookArgv, hookEnv, wrapped, err := launchhook.Apply(ctx, "launch", c.agent, launcher, reqExe, reqArgv, env, cwd, home, identity.DataDir(home))
		if err != nil {
			return "", nil, nil, sandbox.AgentStatus{}, err
		}
		if wrapped {
			return hookExe, hookArgv, hookEnv, sandbox.AgentStatus{State: sandbox.AgentActive}, nil
		}
	}
	finalExe, finalArgv, finalEnv, st := c.Exec(wrap, exe, argv, env)
	return finalExe, finalArgv, finalEnv, st, nil
}

// managedLaunchOwner is the one family decision for a managed launch. Launch
// selects an owner once from the authenticated launcher identity and then
// runs the same ordered steps; each owner overrides only steps its CLI differs
// in. The default owner implements the generic environment replacement and
// argv assembly.
type managedLaunchOwner interface {
	beforeTicket(name string, resp *launcherEnvResponse, args []string, nodeDir string, cache nodeassistant.CacheSettingsPort) ([]string, []string, error)
	postTicketArgv(name, nodeDir string, resp *launcherEnvResponse, args, argv, env []string, catalog string) ([]string, []string, error)
	prepareNative(ctx context.Context, resp *launcherEnvResponse, exe string, argv, env []string, guard Guard) (string, []string, []string, error)

	probeProgram(exe string, argv []string) (string, []string)
	beforeHook(ctx context.Context, exe string, argv, env []string) ([]string, error)
	afterHook(ctx context.Context, exe string, argv, env []string) (bool, error)
}

// managedLaunchOwnerFor selects the owner once; the empty agent is the Claude
// compatibility default. This switch is the only family decision in the
// common launch flow.
func managedLaunchOwnerFor(agent string) managedLaunchOwner {
	switch agent {
	case "claude", "":
		return &claudeLaunchOwner{launchOwner: launchOwner{agent: "claude"}}
	case "codex":
		return &codexLaunchOwner{launchOwner: launchOwner{agent: "codex"}}
	case agy.AgentName:
		return &agyLaunchOwner{launchOwner: launchOwner{agent: agy.AgentName}}
	default:
		return &launchOwner{agent: agent}
	}
}

// launchOwner is the generic behavior for every launcher without a dedicated
// native step.
type launchOwner struct {
	agent string
}

func (o *launchOwner) beforeTicket(_ string, resp *launcherEnvResponse, _ []string, _ string, _ nodeassistant.CacheSettingsPort) ([]string, []string, error) {
	// What the launcher sets replaces the shell's: with both, the agent would read the shell's (the first).
	return nil, append(modelswitch.WithoutEnv(os.Environ(), EnvNames(resp.Env)), resp.Env...), nil
}

func (o *launchOwner) postTicketArgv(_, _ string, resp *launcherEnvResponse, args, _, env []string, catalog string) ([]string, []string, error) {
	return ManagedLaunchArgv(o.agent, args, resp.Args, resp.CodexProvider, resp.Model, resp.Env, catalog), env, nil
}

func (o *launchOwner) prepareNative(_ context.Context, _ *launcherEnvResponse, exe string, argv, env []string, guard Guard) (string, []string, []string, error) {
	return exe, argv, env, nil
}

func (o *launchOwner) probeProgram(exe string, argv []string) (string, []string) { return exe, argv }

func (o *launchOwner) beforeHook(_ context.Context, _ string, argv, _ []string) ([]string, error) {
	return argv, nil
}

func (o *launchOwner) afterHook(_ context.Context, _ string, argv, _ []string) (bool, error) {
	return false, nil
}

// claudeLaunchOwner merges the gateway settings and the Claude environment.
type claudeLaunchOwner struct {
	launchOwner
}

func (o *claudeLaunchOwner) beforeTicket(name string, resp *launcherEnvResponse, args []string, nodeDir string, cache nodeassistant.CacheSettingsPort) ([]string, []string, error) {
	if len(resp.Clear) == 0 && !resp.Local {
		resp.Clear = modelswitch.LegacyEnvClear
	}
	warn := func(msg string) { fmt.Fprintf(os.Stderr, "personad launch %s: %s\n", name, msg) }
	argv, err := resp.ClaudeArgs(args, nodeDir, warn)
	if err != nil {
		return nil, nil, fmt.Errorf("personad launch %s: %w", name, err)
	}
	if !resp.Local {
		resp.Clear = modelswitch.InheritedOutputClear(resp.Clear, resp.Env, os.Getenv) // a session Persona launched runs this one
	}
	resp.Clear, resp.Env = modelswitch.LaunchEnvFor(resp.Clear, resp.Env, os.Getenv("PERSONA_ASSISTANT") == "1")
	if resp.NoProxyMerge != nil { // the inherited bypasses still hold for what claude runs
		resp.Env = modelswitch.WithInheritedNoProxy(resp.Env, func(k string) string { return cmp.Or(resp.NoProxyMerge[k], os.Getenv(k)) })
	}
	env := append(modelswitch.WithoutEnv(os.Environ(), resp.Clear), resp.Env...)
	// A proxy the shell still names that no longer answers would hold every request (deadproxy.go, #5953). A local
	// launcher's program keeps the shell's environment as it is: its proxies, its cache and its key are its own.
	if !resp.Local {
		env = netdiag.WithoutDeadProxies(env, resp.Env, codexstart.EnvValue(resp.Env, "ANTHROPIC_BASE_URL"),
			func(msg string) { fmt.Fprintf(os.Stderr, "personad launch %s: %s\n", name, msg) })
	}
	if os.Getenv("PERSONA_ASSISTANT") == "1" && !resp.Local {
		argv, env, err = nodeassistant.ApplyCacheProxyNoProxy(cache, argv, env, resp.Clear, resp.NoProxyMerge, nodeDir, os.Getenv)
		if err != nil {
			return nil, nil, fmt.Errorf("personad launch %s: %w", name, err)
		}
	}
	if !resp.Local && !CrossManagedProfileEnv(env, name, nodeDir) {
		if err := claude.ApproveAPIKey(env); err != nil { // agentexec/claude/apikeyapproval.go: else Claude asks whether to use the key, default No
			fmt.Fprintf(os.Stderr, "personad launch %s: could not mark the API key as approved for Claude Code: %v\n", name, err)
		}
	}
	return argv, env, nil
}

func (o *claudeLaunchOwner) postTicketArgv(name, nodeDir string, resp *launcherEnvResponse, _, argv, env []string, _ string) ([]string, []string, error) {
	if resp.Config != "" && os.Getenv("PERSONA_ASSISTANT") != "1" {
		stamp := ManagedLaunchStamp(name, resp.Config, SettingsArg(argv), nodeDir)
		env = append(modelswitch.WithoutEnv(env, []string{ManagedLaunchConfigEnv}), ManagedLaunchConfigEnv+"="+stamp)
	}
	return argv, env, nil
}

func (o *claudeLaunchOwner) probeProgram(exe string, argv []string) (string, []string) {
	return managedProbeProgram(exe, argv)
}

// codexLaunchOwner owns the Codex native-process boundary and command checks.
type codexLaunchOwner struct {
	launchOwner
}

func (o *codexLaunchOwner) postTicketArgv(name, nodeDir string, resp *launcherEnvResponse, args, argv, env []string, catalog string) ([]string, []string, error) {
	var err error
	argv, env, err = o.launchOwner.postTicketArgv(name, nodeDir, resp, args, argv, env, catalog)
	if err != nil {
		return nil, nil, err
	}
	if os.Getenv(CodexBypassEnv) == "1" {
		argv = codexstart.BypassArgs(argv, codexstart.ValueFlags)
	}
	return argv, env, nil
}

func (o *codexLaunchOwner) prepareNative(ctx context.Context, resp *launcherEnvResponse, exe string, argv, env []string, guard Guard) (string, []string, []string, error) {
	// The provider wrapper is another native process boundary. Resolve npm's shim too; never let cmd.exe parse the
	// first message on this final hop.
	var err error
	exe, env, err = codexstart.StartProgram(exe, true, env)
	if err != nil {
		return "", nil, nil, fmt.Errorf("%s %w", codexstart.StartErrorPrefix, err)
	}
	home, _ := os.UserHomeDir()
	cwd, _ := os.Getwd()
	if err := guard(ctx, argv, env, cwd, home); err != nil {
		return "", nil, nil, err
	}
	if hosts := modelswitch.AdoptSourceHosts(resp.ModelSourceHosts); hosts != "" {
		env = append(modelswitch.WithoutEnv(env, []string{modelhttp.SourceHostsEnv}), hosts)
	}
	argv, env = modelswitch.CodexModelSource(argv, env, cwd, home)
	return exe, argv, env, nil
}

func (o *codexLaunchOwner) probeProgram(exe string, argv []string) (string, []string) {
	return managedProbeProgram(exe, argv)
}

func (o *codexLaunchOwner) beforeHook(ctx context.Context, exe string, argv, env []string) ([]string, error) {
	if launchhook.Configured(env) {
		return codexstart.EnsureNoSharedDaemon(ctx, exe, argv, env, launchhook.EnvVar)
	}
	return argv, nil
}

func (o *codexLaunchOwner) afterHook(_ context.Context, _ string, argv, _ []string) (bool, error) {
	if err := codexstart.CheckCommandLine(argv); err != nil {
		return false, fmt.Errorf("%s %w", codexstart.StartErrorPrefix, err)
	}
	return false, nil
}

// agyLaunchOwner adds the Antigravity source proxy and child hand-off.
type agyLaunchOwner struct {
	launchOwner
}

func (o *agyLaunchOwner) prepareNative(_ context.Context, resp *launcherEnvResponse, exe string, argv, env []string, guard Guard) (string, []string, []string, error) {
	if hosts := modelswitch.AdoptSourceHosts(resp.ModelSourceHosts); hosts != "" {
		env = append(modelswitch.WithoutEnv(env, []string{modelhttp.SourceHostsEnv}), hosts)
	}
	return exe, argv, env, nil
}

func (o *agyLaunchOwner) afterHook(_ context.Context, exe string, argv, env []string) (bool, error) {
	return sourceproxy.RunLaunchChild(exe, argv, env)
}
