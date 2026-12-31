package node

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/identity"
	"github.com/nwverse/persona/server/internal/node/agentexec"
	agyprofile "github.com/nwverse/persona/server/internal/node/agentexec/agy/profile"
	"github.com/nwverse/persona/server/internal/node/agentexec/claude"
	"github.com/nwverse/persona/server/internal/node/agentexec/claude/desktop"
	"github.com/nwverse/persona/server/internal/node/agentexec/codex"
	"github.com/nwverse/persona/server/internal/node/agentexec/codex/codexdaemon"
	"github.com/nwverse/persona/server/internal/node/agentexec/usagequota"
	"github.com/nwverse/persona/server/internal/node/machineops/launchers"
	"github.com/nwverse/persona/server/internal/prompts"
	"github.com/nwverse/persona/server/internal/proto"
)

// launcherCheckWith combines runtime availability, account state and the selected agent's check.
func (n *Node) launcherCheckWith(ctx context.Context, name string, o launcherCheckOpts) proto.LauncherCheck {
	res := n.launcherCheckRun(ctx, name, o)
	return launchers.CheckResult(ctx, res, name, o.model, n.launcherConfig().LocalLauncher(name))
}

// launcherCheckRun runs the check and reads what the CLI or its runtime said.
func (n *Node) launcherCheckRun(ctx context.Context, name string, o launcherCheckOpts) proto.LauncherCheck {
	model := o.model
	if failure := launchers.ValidateCheck(ctx, name, model, n.runtimeOf(name) != nil); failure.Error != "" {
		return failure
	}
	if isDesktopLauncher(name) { // nothing of its own to run: the app's session runs on the app's settings
		return proto.LauncherCheck{Agent: "claude", Error: desktop.DesktopCheckMsg}
	}
	if isCodexAppLauncher(name) {
		return proto.LauncherCheck{Agent: "codex", Error: codexAppCheckMsg}
	}
	plan, planErr := n.launcherResolver(name).Plan(ctx, proto.Launcher{Name: name}, launchers.Purpose(ctx))
	if planErr != nil {
		return proto.LauncherCheck{Error: planErr.Error()}
	}
	agent := string(plan.Adapter.Family)
	id, profile := strings.CutPrefix(name, agyProfilePrefix)
	if profile {
		if _, err := n.agyChannelFor(ctx, name); err != nil {
			return proto.LauncherCheck{Agent: agyAgent, Error: err.Error()}
		}
		if _, signedIn, err := readAgyProfileSignIn(n.home, id); err != nil || !signedIn {
			return proto.LauncherCheck{Agent: agyAgent, NotLoggedIn: true, Error: "not logged in"}
		}
	}
	if launchers.ModelRunPurpose(ctx) {
		invoker, _ := n.modelInvoker(agent)
		if isolated, ok := invoker.(agentexec.ModelRunChecker); ok {
			return isolated.CheckRun(ctx, name, model, prompts.RenderLauncherCheck())
		}
	}
	if argv, ok := n.codexArgv(name); ok && n.codexOnSharedDaemon(argv) {
		// codex exec runs in its own process and passes while a start, which joins the shared daemon, cannot.
		if err := codexdaemon.SocketGone(n.codexHome(), nil); err != nil {
			return proto.LauncherCheck{Agent: "codex", Error: err.Error()}
		}
	}
	// Zero-model-request login pre-check for native sign-in channels (claude, codex, agy): when local credentials are
	// absent, return NotLoggedIn immediately without spawning a CLI model request or runtime probe.
	if pre, done := n.nativeLoginPrecheck(ctx, name, o); done {
		return pre
	}
	if agent == agyAgent && n.launcherConfig().LauncherRemoteAgent(name) && !n.launcherConfig().IsAgyRemoteCLI(name, false) {
		return n.agyRemoteWrapperCheck(ctx, name)
	}
	dir, err := os.MkdirTemp("", launchers.CheckDir)
	if err != nil {
		return proto.LauncherCheck{Error: err.Error()}
	}
	defer os.RemoveAll(dir)
	prompt := prompts.RenderLauncherCheck()
	if agent == "claude" {
		// What Claude Code keeps of the run, the shell's or a runtime's (Paseo's probe agent runs it in dir too).
		defer func() { launchers.RemoveCheckProject(dir, n.projectDirs()) }()
	}
	if agent == cursorAgent {
		// Fallback -p --trust runs write to ~/.cursor/chats/<md5(cwd)> and ~/.cursor/projects/<slug>.
		defer n.launcherConfig().RemoveCursorCheckArtifacts(dir)
	}
	// A runtime's launcher, as a start in ctx's host runs it: where that host's engine runs only its own launchers, its
	// provider of the name, whatever launcher of the shell's or of Persona's has it too (#8140).
	h := n.runtimeOfIn(ctx, name)
	if h == nil && !profile && !n.usesAgyPane(ctx, name, "") {
		if m, ok := n.managed.Launcher(name); ok && m.AgentType() == agyAgent {
			h = n.runtimes.launcherRuntime(agyAgent)
		}
	}
	if h != nil {
		if result, handled := n.runtimeLauncherCheck(ctx, h, name, dir, prompt, model, o.refreshQuota); handled {
			if profile {
				result.QuotaScope = agyprofile.Scope(id)
				return result
			}
			h.mu.Lock()
			runtime := h.hello.Runtime
			h.mu.Unlock()
			result.QuotaScope = n.runtimeQuotaScope(runtime, name)
			return result
		}
	}
	if profile {
		n.modelAdapterTable()
		return n.adapters.agy.CheckRun(ctx, name, model, prompt)
	}
	if agent == cursorAgent && n.cursorACPEnabled() {
		// Default Cursor health check: run `cursor-agent acp` initialize handshake and close immediately,
		// avoiding session creation and ~/.cursor/chats residue. Falls back to `-p --trust` + cleanup when
		// the installed cursor-agent lacks the `acp` subcommand.
		if result, handled := n.launcherConfig().CursorACPHealthCheck(ctx, dir, model, n.Version); handled {
			return result
		}
	}
	if agent == "claude" {
		// The runtime may own authentication independently. This onboarding guard applies to the shell probe only.
		if ready, known := n.claudeOnboardingReady(ctx); known && !ready {
			return proto.LauncherCheck{Agent: agent, Error: claude.OnboardingNotReadyMsg}
		}
	}
	// The flag that keeps the run off the disk goes between before and after: a transcript per check, a hundred a day on
	// each computer, filled the newest offline sessions the list keeps and pushed the user's own Agents out (#2959).

	turn := launchers.AssistantCheck{}
	if o.assistantTurn && agent == "claude" {
		if turn, err = n.assistantCheckFor(ctx, name, o, dir); err != nil {
			return proto.LauncherCheck{Agent: agent, Error: err.Error()}
		}
		defer turn.Cleanup()
	}
	settings := ""
	if agent == "claude" {
		path, failure := n.launcherConfig(ctx).CheckSettings(ctx, name, dir, turn)
		if failure.Error != "" {
			return failure
		}
		settings, err = n.sourceClaudeSettings(ctx, name, dir, path, "", modelRunSource("launcher.check"))
		if err != nil {
			return proto.LauncherCheck{Agent: agent, Error: err.Error()}
		}
	}
	command := n.launcherForScript(name)
	if o.assistantTurn && agent == "claude" {
		command = n.profiles().LauncherCommand(name, turn.ProfileDir(), scriptPath)
	}
	res := n.launcherConfig().RunCheck(ctx, name, agent, o.model, dir, prompt, settings, command, turn, func(ctx context.Context, line string) *exec.Cmd {
		cmd := loginShell(ctx, line)
		killGroupOnCancel(cmd)
		return cmd
	})
	if _, managed := n.managed.Launcher(name); !managed && !res.AssistantTurn {
		for _, l := range usagequota.LauncherQuotaScopes(n.cachedLaunchers(), realPath) {
			if l.Name == name {
				res.QuotaScope = l.QuotaScope
				break
			}
		}
	}
	return res
}

// agyRuntimeGOOS selects the sign-in source shared with the Antigravity profile view.
var agyRuntimeGOOS = runtime.GOOS

// nativeLoginPrecheck checks local sign-in state for native channels (claude, codex, agy) without sending any model
// request. It only short-circuits when local credentials are definitely absent; unknown/ambiguous states fail open to
// the normal check.
func (n *Node) nativeLoginPrecheck(ctx context.Context, name string, o launcherCheckOpts) (proto.LauncherCheck, bool) {
	if !n.launcherConfig().CheckNativeLogin(name, o.assistantTurn) {
		return proto.LauncherCheck{}, false
	}
	return agentexec.NativeLoginPrecheck(ctx, name, agentexec.NativeLoginOps{
		ClaudeStatus: func(ctx context.Context) (proto.ClaudeAuthStatus, error) {
			return n.claudeAuthStatus(ctx, "claude")
		},
		CodexLogin: func(ctx context.Context) (proto.OwnServiceState, bool, bool) {
			// `codex login status` knows only OpenAI sign-ins: a provider of the
			// config's own without requires_openai_auth supplies its own
			// credentials, so the status is not authoritative (#32720). A
			// config that cannot be read fails open too. Return before spawning
			// codex so the check never runs a command whose result it discards.
			if !n.launcherConfig().CodexLoginAuthoritative(n.codexHome()) {
				return proto.OwnServiceState{Agent: "codex"}, false, false
			}
			st, missing := codex.LoginStatusDetail(ctx, proto.OwnServiceState{Agent: "codex"}, runtime.GOOS, runLoginShellScript)
			return st, missing, true
		},
		AgyAbsent: func() bool {
			return n.agyNativeNotLoggedIn(ctx)
		},
		CursorAbsent: n.launcherConfig().CursorNativeNotLoggedIn,
	})
}

func (n *Node) agyNativeNotLoggedIn(ctx context.Context) bool {
	if _, managed := n.managed.Catalog(agyAgent); managed {
		return false
	}
	n.ensureLaunchersLoaded(ctx)
	return n.launcherConfig().AgyNativeNotLoggedIn(agyRuntimeGOOS)
}

func (n *Node) agyRemoteWrapperCheck(ctx context.Context, name string) proto.LauncherCheck {
	start := time.Now()
	res, err := n.launcherModels(ctx, name, agyAgent, true)
	return launchers.RemoteCheck(start, res, err)
}

// launcherCheckOpts is what launchers.check asks for besides the launcher.
type launcherCheckOpts struct {
	refreshQuota bool   // Explicit user quota query; never set by automatic health probes.
	model        string // --model; "" the launcher's default
	// assistantTurn: shaped as an assistant turn of conversation; effort and configDir count only with it.
	assistantTurn bool
	effort        string
	conversation  string // the assistant conversation whose profile the check runs in
	configDir     string // the profile when the conversation has none recorded: the main chat's for new conversations
}

// assistantCheckFor is the assistant-turn shape of a check of launcher with o's model in dir.
func (n *Node) assistantCheckFor(ctx context.Context, launcher string, o launcherCheckOpts, dir string) (launchers.AssistantCheck, error) {
	selected, err := n.checkProfile(ctx, launcher, o.conversation, o.configDir)
	if err != nil {
		return launchers.AssistantCheck{}, err
	}
	configDir, configPath := n.profiles().ConfigDir(launcher, selected), n.profiles().ConfigPath(selected)
	// Its personad mcp names the check's directory, no conversation of the assistant's: the node answers its tool
	// list as an Agent's, which loads every Persona tool, while Claude Code still defers its own built-ins.
	id := filepath.Base(dir)
	flags, _ := n.claudeAssistantMCPFlags(id, dir, "", n.assistantOrigin(id) == originInbox, n.preparedMCPMounts(dir), false)
	check, err := launchers.NewAssistantCheck(o.effort, configDir, configPath, flags)
	if err != nil {
		return launchers.AssistantCheck{}, err
	}
	return check.WithToolSearch(launcher, o.model, n.profiles().ProcessEnv(os.Environ(), configDir), func(name, model string) (string, bool) {
		policy := n.assistantCompactionPolicy(name, dir, "", modelExecution{Model: model, ConfigDir: selected})
		search := n.assistantToolSearch(name, model, policy)
		return search.env, search.forceOff
	}), nil
}

// checkProfile is the profile an assistant-turn check of launcher runs in, as assistantProfileSelection would choose it
// but only read: the conversation's recorded profile (its running process's), else the one asked for, else the
// launcher's own, else Persona's for the launcher. Nothing is created or saved.
func (n *Node) checkProfile(ctx context.Context, launcher, conversation, asked string) (string, error) {
	if n.sessionScope != nil {
		return n.sessionScope.claude, nil
	}
	own, err := n.profiles().Launcher(ctx, launcher)
	if err != nil {
		return "", err
	}
	selected := ""
	if conversation != "" {
		if st, ok := n.state.Get(conversation); ok {
			selected = st.ConfigDir()
		}
		if selected == "" {
			if ref, ok := n.Assistants().Current(conversation); ok {
				if idn, _ := n.Assistants().Read(ref); idn.ConfigDir != "" {
					selected = idn.ConfigDir
				}
			}
		}
	}
	if selected == "" {
		selected = asked
	}
	if selected == "legacy" {
		var err error
		selected, err = n.profiles().Legacy(ctx, launcher)
		if err != nil {
			return "", err
		}
	}
	if selected == "" {
		selected = own
	}
	if selected == "" {
		root := n.dir
		if root == "" {
			root = identity.DataDir(n.home)
		}
		selected = filepath.Join(root, "profiles", launcher)
	}
	if selected == "default" {
		return selected, nil
	}
	return filepath.Clean(proto.ExpandHome(selected, n.home)), nil
}
