package launchers

import (
	"cmp"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/nwverse/persona/server/internal/modelhttp"
	"github.com/nwverse/persona/server/internal/node/agentexec/agy"
	"github.com/nwverse/persona/server/internal/node/agentexec/claude"
	"github.com/nwverse/persona/server/internal/node/agentexec/codex/codexstart"
	"github.com/nwverse/persona/server/internal/node/agentexec/modelswitch"
	"github.com/nwverse/persona/server/internal/node/agentexec/termhost/hostproc"
	mprobe "github.com/nwverse/persona/server/internal/node/machineops/probe"
	"github.com/nwverse/persona/server/internal/node/nodekit"
	"github.com/nwverse/persona/server/internal/osproc"
	"github.com/nwverse/persona/server/internal/proto"
)

// LocalLauncher says whether name is a launcher that is this computer's own CLI (proto.ManagedLauncher.Local):
// Persona adds no environment or settings of its own to it.
func (n Config) LocalLauncher(name string) bool {
	l, ok := n.managed.Launcher(name)
	return ok && l.Local
}

// GatewayManaged says whether name is a launcher Persona runs on a gateway and key of its own. A local launcher signs
// in as the computer's own does, and switching a conversation treats it as one.
func (n Config) GatewayManaged(name string) bool {
	l, ok := n.managed.Launcher(name)
	return ok && !l.Local
}

// LauncherCommand is what starts claude for a launcher name in a shell: the name itself (a ~/.zshrc function, or
// claude), or `personad launch <name>` for a managed one. Plain claude gets the machine's claude_start_dir as its
// CLAUDE_CONFIG_DIR when one is set: a computer whose claude is logged in under a profile directory, not ~/.claude,
// would otherwise answer every agent with "Not logged in" (#1459).
func (n Config) LauncherCommand(name string) string {
	return n.LauncherCommandQ(name, osproc.ShellQuote)
}

// LauncherCommandQ is LauncherCommand quoting with q (herdrresume.go quotes without apostrophes).
func (n Config) LauncherCommandQ(name string, q func(string) string) string {
	if runtime.GOOS == "windows" {
		if proto.IsExternalLauncher(name) {
			return "throw 'External launcher is unavailable on Windows'"
		}
		if _, managed := n.managed.Launcher(name); managed {
			return "& " + hostproc.PowerShellQuote(n.bin) + " launch " + hostproc.PowerShellQuote(name)
		}
		command := "& " + hostproc.PowerShellQuote(name)
		if name == "claude" {
			if dir := n.claudeStartDir.Load(); dir != nil && *dir != "" {
				command = hostproc.LocalEnvironment("CLAUDE_CONFIG_DIR", *dir, command)
			}
		}
		return command
	}
	if proto.IsExternalLauncher(name) {
		return "false" // only externalCLICommand may execute a locally registered adapter
	}
	if _, ok := n.managed.Launcher(name); ok {
		return q(n.bin) + " launch " + name
	}
	if n.IsAgyRemoteCLI(name, false) {
		// The program itself: model lists and sign-in checks ask the same agy; only a pane's start and resume line
		// add --remote-agent (agyPaneLauncherQ).
		return agy.AgentName
	}
	if name == "claude" {
		if d := n.claudeStartDir.Load(); d != nil && *d != "" {
			return "CLAUDE_CONFIG_DIR=" + ShellDirQ(*d, q) + " " + name
		}
	}
	if name == "codex" {
		if words, ok := mprobe.DefaultDiscovery.CodexArgv(name); ok && len(words) == 1 && filepath.IsAbs(words[0]) { // the ChatGPT app's codex, which the shell does not find
			return q(words[0])
		}
	}
	if filepath.IsAbs(name) {
		return q(name)
	}
	return name
}

// ShellDirQ quotes a directory for a shell command with q, keeping a leading ~/ as "$HOME"/ so it is the home of the
// shell that runs it.
func ShellDirQ(p string, q func(string) string) string {
	if p == "~" {
		return `"$HOME"`
	}
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		return `"$HOME"/` + q(rest)
	}
	return q(p)
}

func ManagedEnv(l proto.ManagedLauncher) []string {
	switch l.AgentType() {
	case "codex":
		var env []string
		if base := l.LaunchBaseURL(); base != "" {
			env = append(env, "OPENAI_BASE_URL="+base)
		}
		if l.APIKey != "" {
			env = append(env, "OPENAI_API_KEY="+l.APIKey)
		}
		env = modelswitch.LauncherEnvWithOverrides(env, l)
		env = codexstart.WithCodexHeaders(env, l.Headers)
		if effectiveBase := codexstart.EnvValue(env, "OPENAI_BASE_URL"); modelhttp.OpenCodeGo(effectiveBase) && codexstart.EnvValue(env, codexstart.OpenCodeSessionEnv) == "" {
			session := cmp.Or(modelhttp.OpenCodeSessionHeaderValue(l.Headers), modelhttp.OpenCodeSessionID("launcher:"+cmp.Or(l.Name, effectiveBase)))
			env = append(env, codexstart.OpenCodeSessionEnv+"="+session)
		}
		return env
	case "agy":
		var env []string
		if l.BaseURL != "" {
			env = append(env, "GOOGLE_GEMINI_BASE_URL="+l.BaseURL)
		}
		if l.APIKey != "" {
			env = append(env, "GEMINI_API_KEY="+l.APIKey)
		}
		return modelswitch.LauncherEnvWithOverrides(env, l)
	}
	return modelswitch.EnvList(modelswitch.ProviderEnv(l, "", "", false))
}

// EnvNames are the names env (KEY=value entries) sets.
func EnvNames(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		out = append(out, k)
	}
	return out
}

// artifactsOff turns Claude Code's Artifact tool off for a claude a managed launcher runs. Artifacts publish to
// claude.ai, which a gateway with an API key is not. Claude Code turns the tool on by default (since 2.1.26x), and an
// interactive session then sends the Artifact skills in its system message; a gateway that cannot carry them refuses
// the first request ("400 request is not representable on this edge: Claude Code Artifacts are enabled"), so every
// Agent started in herdr through it failed on its first turn while `claude -p` went on working. The environment
// variable reaches `personad launch` (headless runs) and the settings env alike; the settings file also says
// enableArtifact: false (MergeManagedSettings): off in --settings wins over the other settings sources.
const artifactsOff = "CLAUDE_CODE_DISABLE_ARTIFACT=1"

// ManagedSettingsEnv is ManagedEnv as a settings "env" map (modelswitch.ProviderEnv). Settings env wins over the process env, so
// the user's ~/.claude/settings.json (another gateway, another token) would otherwise replace a managed launcher's.
// The reply limit Persona works out is left to the process env, which `personad launch` sets for the model the
// session runs (modelswitch.SessionOutput); one the provider's own environment sets is pinned like the rest of it.
func ManagedSettingsEnv(l proto.ManagedLauncher) map[string]string {
	return modelswitch.UnpinnedOutput(modelswitch.PinnedEnv(modelswitch.ProviderEnv(l, "", "", false)))
}

type launcherEnvResponse struct {
	// Local and Program: a launcher that is the computer's own CLI (proto.ManagedLauncher.Local) and the program it
	// runs. An older node sends neither, and is never given one.
	Local   bool   `json:"local"`
	Program string `json:"program"`
	Agent   string `json:"agent"`
	Model   string `json:"model"`
	Effort  string `json:"effort"`
	// ModelDefaultEfforts maps each declared model ID to its gateway-reported DefaultEffort; modelswitch.LaunchEffort uses the
	// one for the model the session runs when Effort is empty. Its named type lives in modelswitch so the node root
	// ratchet does not count the response DTO as root state.
	ModelDefaultEfforts modelswitch.ModelEffortDefaults `json:"model_default_efforts"`
	Env                 []string                        `json:"env"`
	Clear               []string                        `json:"clear"` // what to drop from the shell's env first (modelswitch.EnvClearFor)
	Args                []string                        `json:"args"`
	Error               string                          `json:"error"`
	Config              string                          `json:"config_fingerprint"`
	ModelDefaults       map[string]string               `json:"model_defaults"`
	// the provider's models that take no thinking level: Effort is not passed when the session runs one
	// (modelswitch.LaunchEffort); and its models' reported reply limits, for the limit of the model the session runs
	// (modelswitch.SessionOutput). An older node sends neither: Effort and Env as before.
	NoEffort  []string       `json:"no_effort"`
	MaxOutput map[string]int `json:"max_output_tokens"`
	// for a provider whose bypass list joins the inherited ones (modelswitch.MergesNoProxy): the user's settings env's lists, which
	// come before the shell's. An older node does not send it: the provider's list alone.
	NoProxyMerge map[string]string `json:"no_proxy_merge"`

	CodexProvider proto.CodexProviderOptions `json:"codex_provider,omitzero"`
	// for a Codex provider whose gateway serves Codex's model catalog (codex_catalog.go): its URL, and the codex
	// whose version the node checked. An older node sends neither: no catalog, as before.
	CodexCatalogURL   string `json:"codex_catalog_url"`
	CodexCatalogCodex string `json:"codex_catalog_codex"`
	// the node's PERSONA_MODEL_SOURCE_HOSTS, which a pane's shell need not carry (modelswitch.AdoptSourceHosts). An older node
	// does not send it: the process's own, as before.
	ModelSourceHosts string `json:"model_source_hosts"`
	// DisableOneMillionSuffix keeps bare gateway model IDs unmarked when resolving [1m] tier aliases at launch.
	DisableOneMillionSuffix bool `json:"disable_one_million_suffix"`
}

func (resp *launcherEnvResponse) ClaudeArgs(args []string, nodeDir string, warn func(string)) ([]string, error) {
	launcherArgs := nodekit.LauncherArgsBesidePromptFile(runtime.GOOS, nodeDir, resp.Args, args)
	if resp.Local {
		return resp.localClaudeArgv(args, launcherArgs), nil // no --settings of Persona's, as a shell launcher gets none
	}
	// Translate gateway tiers before assembling the command, then use the arguments Claude will actually see.
	args = modelswitch.GatewayModelArgsFor(args, resp.Env, resp.DisableOneMillionSuffix, warn)
	launcherArgs = modelswitch.GatewayModelArgsFor(launcherArgs, resp.Env, resp.DisableOneMillionSuffix, warn)
	argv := claude.ManagedArgv(args, launcherArgs, "", "")
	argv, env, err := managedClaudeLaunchOverrideFor(argv, resp.Env, resp.Model, resp.ModelDefaults, resp.DisableOneMillionSuffix, nodeDir)
	if err != nil {
		return nil, err
	}
	model := modelswitch.SessionModelFor(argv[1:], nil, env, resp.DisableOneMillionSuffix)
	resp.Clear = modelswitch.WithProviderToolSearch(resp.Clear, env)
	resp.Env, resp.Clear = modelswitch.SessionOutput(env, resp.Clear, resp.MaxOutput, model)
	effort := modelswitch.LaunchEffort(resp.Effort, resp.ModelDefaultEfforts, resp.NoEffort, model)
	return claudePowerShellArgs(context.Background(), nodeDir, claude.EffortArgs(argv, len(argv)-len(args), effort))
}

// localClaudeArgv is the command line of a local launcher: its program, the registered arguments, the registered
// model when neither they nor the caller name one, and the caller's arguments as given. No tier alias is rewritten
// and no setting is touched: the program answers for its own gateway and models.
func (resp *launcherEnvResponse) localClaudeArgv(args, launcherArgs []string) []string {
	argv := claude.ManagedArgv(args, launcherArgs, "", "")
	argv[0] = cmp.Or(resp.Program, "claude")
	own := len(argv) - len(args) // where the caller's arguments start
	if resp.Model != "" && modelswitch.ModelArg(argv[1:]) == "" {
		argv = slices.Insert(argv, own, "--model", resp.Model)
		own += 2
	}
	// A local launcher may carry its own model list and defaults (checkLocal does not reject Models): resolve the
	// level for the model this start actually names, exactly as the managed path does. No tier alias is rewritten.
	model := modelswitch.ModelArg(argv[1:])
	if model == "" {
		model = resp.Model
	}
	effort := modelswitch.LaunchEffort(resp.Effort, resp.ModelDefaultEfforts, resp.NoEffort, model)
	return claude.EffortArgs(argv, own, effort)
}

// LocalProgram is the file a local launcher runs: its program's name on this process's PATH, or the path given (a "~/"
// one in this computer's home). Only a file: a shell function or alias of the same name is never run, so a function
// that calls the launcher cannot recurse.
func LocalProgram(program string) (string, error) {
	if rest, ok := strings.CutPrefix(program, "~/"); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		program = filepath.Join(home, rest)
	}
	return exec.LookPath(cmp.Or(program, "claude"))
}

// CrossManagedProfileEnv reports whether CLAUDE_CONFIG_DIR points to another launcher's private Persona profile
// (<nodeDir>/profiles/<other> with other != launcher), so Launch must not mutate that profile's .claude.json.
func CrossManagedProfileEnv(env []string, launcher, nodeDir string) bool {
	dir := strings.TrimSpace(codexstart.EnvValue(env, "CLAUDE_CONFIG_DIR"))
	if dir == "" || nodeDir == "" || launcher == "" {
		return false
	}
	profilesRoot := filepath.Join(nodeDir, "profiles")
	cleanDir := filepath.Clean(dir)
	owner := filepath.Base(cleanDir)
	return owner != launcher && sameScopePath(cleanDir, filepath.Join(profilesRoot, owner))
}

func ManagedLaunchArgv(agent string, args, respArgs []string, options proto.CodexProviderOptions, respModel string, respEnv []string, codexCatalog string) []string {
	return codexstart.BuildManagedLaunchArgv(agent, args, respArgs, options, respModel, respEnv, codexCatalog, func() string {
		if provider := AgyLauncherProvider(respEnv); provider != "" {
			return AgyProviderSettings(provider)
		}
		return ""
	})
}

// AgyGeminiProvider is agy's modelProvider for its Gemini API key route (`GEMINI_API_KEY`, and for a self-hosted
// gateway `GOOGLE_GEMINI_BASE_URL`).
const AgyGeminiProvider = "gemini"

// AgyLauncherProvider is the model provider an agy launcher's environment implies: gemini when it carries a Gemini API
// key or a Gemini base URL, "" (agy's own Google sign-in) otherwise. The provider is a property of the launcher's
// channel and travels with each process it starts (an agy `--settings` value or a worker's own isolated settings.json);
// it is never read from or written to the machine's agy settings.json.
func AgyLauncherProvider(env []string) string {
	if strings.TrimSpace(codexstart.EnvValue(env, "GEMINI_API_KEY")) != "" || strings.TrimSpace(codexstart.EnvValue(env, "GOOGLE_GEMINI_BASE_URL")) != "" {
		return AgyGeminiProvider
	}
	return ""
}

// AgyProviderSettings is the agy `--settings` JSON that selects provider.
func AgyProviderSettings(provider string) string {
	b, _ := json.Marshal(map[string]string{"modelProvider": provider})
	return string(b)
}

// Environment constructs the local socket reply from a resolved catalog entry.
// Secret pulls and the optional Codex catalog run on the connection.
func (n Config) Environment(l proto.ManagedLauncher, name string) map[string]any {
	if l.Name == "" { // removed from the catalog while its settings were being fetched
		return map[string]any{"error": "no managed launcher " + name + " on this computer"}
	}
	if strings.TrimSpace(l.Headers) != "" && !l.CustomHeadersSupported() {
		return map[string]any{"error": "custom_headers_unsupported: this runtime cannot send provider headers on the selected model path; clear them in Settings › Model Providers"}
	}
	env := ManagedEnv(l)
	out := map[string]any{"env": env, "clear": modelswitch.EnvClearFor(l), "args": l.Args, "agent": l.AgentType(), "model": l.Model}
	if l.Local {
		out["local"], out["program"] = true, l.ProgramName()
	}
	if l.AgentType() == "claude" {
		out["config_fingerprint"] = ManagedClaudeFingerprint(l)
		if !l.Local {
			out["model_defaults"] = ManagedClaudeModelDefaults(l, env)
		}
		if l.DisableOneMillionSuffix {
			out["disable_one_million_suffix"] = true
		}
	}
	// The launcher's own effort is the default for every session model; an empty one follows the session model's
	// DefaultEffort (model_default_efforts, modelswitch.LaunchEffort). Either can be withheld for a no_effort model.
	modelEfforts := modelswitch.ModelEffortDefaultsFor(l)
	if l.Effort != "" {
		out["effort"] = l.Effort
	}
	if len(modelEfforts) > 0 {
		out["model_default_efforts"] = modelEfforts
	}
	if (l.Effort != "" || len(modelEfforts) > 0) && len(modelswitch.NoEffortModels(l)) > 0 { // the models it is not passed for (modelswitch.LaunchEffort)
		out["no_effort"] = modelswitch.NoEffortModels(l)
	}
	if limits := modelswitch.OutputLimits(l); limits != nil && l.AgentType() == "claude" { // the session model's limit (modelswitch.SessionOutput)
		out["max_output_tokens"] = limits
	}
	if l.AgentType() == "codex" && l.CodexProvider != (proto.CodexProviderOptions{}) {
		out["codex_provider"] = l.CodexProvider
	}
	if modelswitch.MergesNoProxy(l) {
		out["no_proxy_merge"] = n.UserNoProxy(l)
	}
	if hosts := strings.TrimSpace(os.Getenv(modelhttp.SourceHostsEnv)); hosts != "" && (l.AgentType() == "codex" || l.AgentType() == agy.AgentName) {
		out["model_source_hosts"] = hosts // a pane's shell need not carry the node's allowlist (modelswitch.AdoptSourceHosts)
	}
	return out
}
