package node

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/nwverse/persona/server/internal/extension/sandbox"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/identity"
	"github.com/nwverse/persona/server/internal/node/agentexec/codex/codexmodel"
	"github.com/nwverse/persona/server/internal/node/agentexec/modelswitch"
	"github.com/nwverse/persona/server/internal/node/launchhook"
	"github.com/nwverse/persona/server/internal/node/machineops/launchers"
	"github.com/nwverse/persona/server/internal/node/secgate"
	"github.com/nwverse/persona/server/internal/node/secgate/readonlyreport"
	"github.com/nwverse/persona/server/internal/node/secgate/secrets"
	"github.com/nwverse/persona/server/internal/nodeclient"
	"github.com/nwverse/persona/server/internal/osproc"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

// Launchers kept by the hub ("Settings › Model", docs/integrations/launchers.md): the manager names the ones in this
// computer's scope on connect and on every change (launchers.catalog), the secrets of each withheld; they come when the
// node needs them (launchers.pull) and stay in this process's memory. A manager from before the catalog sends them all
// with their secrets (launchers.managed). A managed launcher runs as `personad launch <name> …`, which asks this node
// over the local socket for its settings and execs claude with them: the key is never written to a file, typed into a
// terminal or put on a command line.

// setManaged is launchers.managed (an older manager): every entry with its secrets.
func (n *Node) setManaged(list []proto.ManagedLauncher) {
	n.managed.SetManaged(list)
	forgetOfflineScan() // cached transcript rows include the launcher's context window
	n.ensureCursorHooksAsync()
}

// setCatalog is launchers.catalog: the providers in this computer's scope. A pushed one (delivery push) is fetched right
// away, one after another in the background.
func (n *Node) setCatalog(list []proto.ManagedLauncher) {
	prefetch := n.managed.SetCatalog(list)
	forgetOfflineScan()
	n.ensureCursorHooksAsync()
	n.launcherConfig().Prefetch(prefetch, n)
}

// Peer is the current connection's peer for the managed-launcher pull owner.
func (n *Node) Peer() *rpc.Peer { return n.peer }

// agentSystemDirs are the system-wide install directories agentExecutable and commonNodePaths look in (Homebrew,
// /usr/local). A test that must not find the machine's own install points them elsewhere, as it does PATH and HOME.
var agentSystemDirs = []string{"/opt/homebrew/bin", "/usr/local/bin"}

// distroNodeDir is where a Linux distribution's package manager puts node, and so where `npm install -g` with that
// node puts claude. commonNodePaths looks there after agentSystemDirs; a test points it elsewhere with them (#6257).
var distroNodeDir = "/usr/bin"

var agentPrograms = launchers.NewPrograms(agentSystemDirs, distroNodeDir)

// Launch is `personad launch [--ticket <ticket>] <name> [claude args…]`: the managed launcher's settings from the
// local node, a hand-off's values with a ticket (secgate/secrets), then claude.
func Launch(ctx context.Context, name string, args []string, ticket string) error {
	line, err := nodeclient.Dial(ctx, launcherEnvRequest(name))
	if err != nil {
		return fmt.Errorf("personad launch %s: %w", name, err)
	}
	command, err := launchers.DecodeCommand(name, line)
	if err != nil {
		return err
	}
	agent, exe, err := command.Program(name)
	if err != nil {
		return err
	}
	if exe == "" && os.Getenv(launchers.ManagedModelProbeEnv) == "1" {
		// Prefer the probe's on-disk CLI before agentExecutable would look in the user's shell.
		exe = agentPrograms.ProbeExecutable(agent, bundledCodexCLI)
	}
	if exe == "" && os.Getenv("PERSONA_HERDR_NATIVE") == "1" {
		exe = herdrCoreNativeExecutable(agent)
		if exe == "" {
			return fmt.Errorf("personad launch: %s native executable not found", agent)
		}
	}
	if exe == "" {
		exe, err = agentPrograms.Lookup(agent, localShell, bundledCodexCLI)
		if err != nil {
			return fmt.Errorf("personad launch: %w", err)
		}
	}
	nodeDir := nodeclient.DataDir()

	if err := command.Prepare(name, args, nodeDir, w122CacheSettingsPort{}); err != nil {
		return err
	}
	if ticket != "" {
		handed, err := secrets.FetchEnv(ctx, ticket, shownLaunchKey())
		if err != nil {
			return errors.New("personad launch " + name + ": " + err.Error())
		}
		if err := command.AddSecrets(name, handed); err != nil {
			return err
		}
	}
	catalog, checkedProgram := command.Catalog()
	// The node checked another codex than this one (another PATH): this one is asked, within the version probe timeout. That
	// is after the node answered (not part of LaunchNodeWait), and a fresh process has no version kept.
	if catalog != "" && !sameFile(exe, checkedProgram) && !codexmodel.ReadsCatalog(codexVersionAt(context.Background(), exe)) {
		catalog = ""
	}
	exe, argv, env, err := command.Native(ctx, name, nodeDir, args, exe, catalog, guardCodexWritableSymlinks)
	if err != nil {
		return err
	}
	return command.Run(ctx, name, exe, argv, secgate.WithOpGuardEnv(env, nodeDir), sandboxLauncher)
}

// LaunchWithSecrets is `personad launch --ticket <ticket> [--shell] -- <command> [args…]` (secrets.Start.Command): the
// command with a hand-off's values in its environment (secgate/secrets), the rest of the environment as the shell gave it.
// The command is plain claude, a launcher script by its absolute path, or with shell a function or alias of the login
// shell, which personad starts the way the launchers are listed (loginShellProgram, shellFlag) to run it
// (secretLaunchArgv). The values are fetched only once the command is known to be one of these.
func LaunchWithSecrets(ctx context.Context, ticket string, shell bool, argv []string) error {
	var exe string
	var err error
	if os.Getenv("PERSONA_HERDR_NATIVE") == "1" && len(argv) > 0 {
		argv, err = herdrCoreFallbackArgv(herdrCoreNativeExecutable(argv[0]), argv)
		if err == nil {
			exe = argv[0]
		}
	} else {
		exe, argv, err = agentPrograms.SecretLaunchArgv(shell, argv, localShell, func() (string, string) { sh := loginShellProgram(); return sh, shellFlag(sh) })
	}
	if err != nil {
		return err
	}
	handed, err := secrets.FetchEnv(ctx, ticket, shownLaunchKey())
	if err != nil {
		return errors.New("personad launch " + argv[0] + ": " + err.Error())
	}
	env := append(modelswitch.WithoutEnv(os.Environ(), launchers.EnvNames(handed)), handed...)
	env = secgate.WithOpGuardEnv(env, nodeclient.DataDir())
	if launchhook.Configured(env) {
		if err := readonlyreport.LaunchHookGuard(env); err != nil {
			return err
		}
		home, _ := os.UserHomeDir()
		cwd, _ := os.Getwd()
		agent := ""
		if len(argv) > 0 {
			agent = filepath.Base(argv[0])
		}
		hookExe, hookArgv, hookEnv, wrapped, hookErr := launchhook.Apply(ctx, "launch-with-secrets", agent, "", exe, argv, env, cwd, home, identity.DataDir(home))
		if hookErr != nil {
			return fmt.Errorf("personad launch: %w", hookErr)
		}
		if wrapped {
			exe, argv, env = hookExe, hookArgv, hookEnv
		}
	}
	return osproc.Exec(exe, argv, env)
}

// launcherEnv answers `personad launch` on the local socket: a withheld provider's secrets are fetched first.
func (n *Node) launcherEnv(name string) map[string]any {
	l, out := n.launcherConfig().ForLaunch(name, n)
	if out["error"] == nil {
		if catalog, codex := n.codexCatalogFor(l); catalog != "" {
			out["codex_catalog_url"], out["codex_catalog_codex"] = catalog, codex
		}
	}
	return out
}

// sandboxLauncher checks the original CLI arguments even when the probe runs
// through a paired interpreter. The sandbox wraps the final command.
func sandboxLauncher(agent string, rest, command, env []string) ([]string, []string, sandbox.AgentStatus) {
	home, _ := os.UserHomeDir()
	cwd, _ := os.Getwd()
	inner := func() *sandbox.StatusReason {
		switch agent {
		case "claude", "":
			return claudeInnerReason(rest, env, cwd, home, nil)
		case "codex":
			return codexInnerReason(append([]string{"codex"}, rest...), env, cwd, home)
		default:
			return sandbox.NewStatusReason("node-doctor.sandbox_unmanaged_agent", i18n.Args{"agent": agent})
		}
	}
	logf := func(format string, a ...any) { fmt.Fprintf(os.Stderr, "personad launch: "+format+"\n", a...) }
	return wrapAgent("launch "+agent, home, identity.DataDir(home), cwd, settingsArgs(rest), inner, command, env, logf)
}
