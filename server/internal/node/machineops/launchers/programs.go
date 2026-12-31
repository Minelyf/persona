package launchers

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/node/agentexec/codex/codexdiscovery"
	"github.com/nwverse/persona/server/internal/node/agentexec/codex/codexstart"
	"github.com/nwverse/persona/server/internal/node/agentexec/light"
	"github.com/nwverse/persona/server/internal/node/agentexec/termhost/hostproc"
	"github.com/nwverse/persona/server/internal/node/launchhook"
	mprobe "github.com/nwverse/persona/server/internal/node/machineops/probe"
	"github.com/nwverse/persona/server/internal/shellcmd"
)

// Programs searches the installation directories shared with the runtime
// bridges. The login shell is consulted only after a miss on disk.
type Programs struct {
	cache      *launchhook.ExecutableBook
	systemDirs []string
	distroDir  string
}

func NewPrograms(systemDirs []string, distroDir string) *Programs {
	return &Programs{launchhook.NewExecutableBook(mprobe.DiscoveryListTTL, mprobe.DiscoveryRetry, 15*time.Second), systemDirs, distroDir}
}

// OnDisk finds a CLI on PATH or in the usual install locations without running shell startup files.
func (p *Programs) OnDisk(bin string) string {
	if p, err := exec.LookPath(bin); err == nil {
		return p
	}
	home := light.Home()
	var candidates []string
	if jsEnv := strings.TrimSpace(os.Getenv("PERSONA_NODEJS")); jsEnv != "" {
		candidates = append(candidates, filepath.Join(filepath.Dir(jsEnv), bin))
	}
	candidates = append(candidates, filepath.Join(home, ".local", "bin", bin))
	if runtime.GOOS == "windows" {
		candidates = append(candidates, filepath.Join(home, ".local", "bin", bin+".exe"))
		if bin == "codex" {
			if local := os.Getenv("LOCALAPPDATA"); filepath.IsAbs(local) {
				candidates = append(candidates, filepath.Join(local, "Programs", "OpenAI", "Codex", "bin", "codex.exe"))
			}
			candidates = append(candidates, codexstart.BundledAppCLI())
		}
	}
	for _, dir := range p.systemDirs {
		candidates = append(candidates, filepath.Join(dir, bin))
	}
	candidates = append(candidates,
		filepath.Join(home, ".claude", "local", bin),
		filepath.Join(home, ".volta", "bin", bin),
	)
	for _, dir := range launchhook.NvmVersionsDirs(home) {
		candidates = append(candidates, launchhook.NvmBinPaths(dir, bin)...)
	}
	for _, np := range light.CommonNodePaths(p.systemDirs, p.distroDir, light.Home(), launchhook.FnmNodePaths) {
		candidates = append(candidates, filepath.Join(filepath.Dir(np), bin))
	}
	seen := map[string]bool{}
	for _, p := range candidates {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		if st, err := os.Stat(p); err == nil && !st.IsDir() && (st.Mode().Perm()&0111 != 0 || runtime.GOOS == "windows") {
			return p
		}
	}
	return ""
}

func (p *Programs) Lookup(bin string, shell *Shell, bundled func() string) (string, error) {
	if p := p.OnDisk(bin); p != "" {
		return p, nil
	}
	lookups, invalidated := mprobe.DefaultDiscovery.Counters() // a changed or refreshed list, or an extra PATH change, looks in the login shell again
	listed := launchhook.ListedAs(lookups, invalidated)
	if path := p.cache.Find(bin, listed, time.Now(), shell.AgentPath); path != "" {
		return path, nil
	}

	if bin == "codex" {
		if p := bundled(); p != "" {
			return p, nil
		}
	}

	return "", fmt.Errorf("%s not found in PATH or the usual install locations (node service environment; add its bin directory to PATH and restart the node, or symlink into ~/.local/bin)", bin)
}

// AgentPath is where the login shell finds bin, settled when it ran the lookup to the end ("" then: no bin).
func (sh *Shell) AgentPath(ctx context.Context, bin string) (string, bool) {
	quoted := hostproc.LocalShellQuote(bin)
	out, err := sh.output(ctx, launchhook.AgentPathScript(runtime.GOOS == "windows", quoted))
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		return "", false // exited early or timed out: nothing is known
	}
	return launchhook.ParseAgentPath(string(out))
}

func (p *Programs) ProbeExecutable(agent string, bundled func() string) string {
	path := p.OnDisk(agent)
	if path == "" && agent == "codex" {
		return bundled()
	}
	return path
}

// A managed model probe can skip the user's rc file when its CLI and interpreter are already available.
func (p *Programs) Direct(agent string, bundled func() string) bool {
	if runtime.GOOS == "windows" {
		return true // keep the Windows executable and wrapper handling in Launch
	}
	exe := p.ProbeExecutable(agent, bundled)
	if exe == "" {
		return false
	}
	dir, needsNode := launchhook.LauncherNodeDir(exe)
	if dir != "" {
		return true
	}
	if !needsNode {
		// An arbitrary wrapper may depend on tools added by the user's shell.
		return codexdiscovery.IsNativeExecutable(exe)
	}
	_, err := exec.LookPath("node")
	return err == nil
}

// SecretLaunchArgv is what LaunchWithSecrets execs for argv: plain claude where the PATH (or the node) finds it; a
// launcher script by its absolute path, an executable regular file (a link to one counts); with shell, the login shell
// running `<name> "$@"` with the arguments after it, name a shell word, so neither it nor the arguments are parsed
// again (#20563).
func (p *Programs) SecretLaunchArgv(shell bool, argv []string, local *Shell, login func() (string, string)) (string, []string, error) {
	if len(argv) == 0 {
		return "", nil, errors.New("personad launch --ticket: -- needs a command")
	}
	name := argv[0]
	switch {
	case shell:
		if !shellcmd.NameRe.MatchString(name) {
			return "", nil, errors.New("personad launch --ticket --shell: not a shell function or alias name")
		}
		sh, flag := login()
		exe, err := exec.LookPath(sh)
		if err != nil {
			return "", nil, fmt.Errorf("personad launch: the login shell %s: %w", sh, err)
		}
		if runtime.GOOS == "windows" {
			return exe, hostproc.ShellCLICommand(context.Background(), sh, "& "+hostproc.PowerShellQuote(name), argv[1:], nil).Args, nil
		}
		return exe, append([]string{sh, flag, name + ` "$@"`, name}, argv[1:]...), nil
	case name == "claude":
		exe, err := exec.LookPath(name)
		if err != nil {
			if exe, err = p.Lookup(name, local, nil); err != nil {
				return "", nil, fmt.Errorf("personad launch: %w", err)
			}
		}
		return exe, argv, nil
	case filepath.IsAbs(name):
		st, err := os.Stat(name)
		if err != nil || !st.Mode().IsRegular() || st.Mode()&0o111 == 0 {
			return "", nil, errors.New("personad launch --ticket: " + name + " is not an executable file")
		}
		return name, argv, nil
	}
	return "", nil, errors.New("personad launch --ticket: only -- claude, a launcher script's path, or --shell -- <function or alias>")
}
