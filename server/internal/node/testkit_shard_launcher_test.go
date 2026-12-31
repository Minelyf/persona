package node

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/node/machineops/launchers"
	mprobe "github.com/nwverse/persona/server/internal/node/machineops/probe"
	"github.com/nwverse/persona/server/internal/node/workspace"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
	"github.com/nwverse/persona/server/internal/testkit/fakeexe"
)

// Universal launcher helpers for every node compile shard. Mechanically split from the former
// monolithic testkit_node_shard_test.go (Refs #33387); helpers only, no Test/Benchmark/Fuzz/Example.

// probedLaunchers answers the launcher probe for these names (agent by name) for the test's length.
func probedLaunchers(t *testing.T, agents map[string]string) {
	t.Helper()
	for name, agent := range agents {
		mprobe.DefaultLauncherCache.ForTestSet(name, time.Now(), &proto.LauncherDetail{Agent: agent})
	}
	t.Cleanup(func() {
		for name := range agents {
			mprobe.DefaultLauncherCache.ForTestSet(name, time.Time{}, nil)
		}
	})
}

// withLauncherSettings is the launcher list's --settings for the test, put back after it.
func withLauncherSettings(t *testing.T, settings map[string]string) {
	t.Helper()
	useTestDiscovery(t)
	tkSetDiscoverySettings(settings)
	tkSetDiscoveryLoaded(true)
}

func byName(list []proto.Launcher) map[string]proto.Launcher {
	m := map[string]proto.Launcher{}
	for _, l := range list {
		m[l.Name] = l
	}
	return m
}

// asNode runs script the way the node does (loginShell: `zsh -ic`), with defs as the ~/.zshrc it sources first
// (aliases only expand in a script parsed after they were defined), in a minimal environment: nothing of the test
// runner's leaks into the output, nor what is installed on this machine.
func asNode(t *testing.T, defs, script string) string {
	t.Helper()
	dir := t.TempDir()
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("no zsh")
	}
	if err := os.WriteFile(filepath.Join(dir, ".zshrc"), []byte(defs), 0o600); err != nil {
		t.Fatal(err)
	}
	script = strings.ReplaceAll(script, fixedBins, "")
	cmd := exec.CommandContext(context.Background(), zsh, "-ic", script)
	cmd.Env = []string{"HOME=" + dir, "ZDOTDIR=" + dir, "PATH=/usr/bin:/bin", "USER=tester", "TERM=dumb"}
	out, err := cmd.Output()
	if err != nil && len(out) == 0 {
		t.Fatalf("zsh: %v", err)
	}
	return string(out)
}

func saveAndRestoreNodeLauncherState(t *testing.T) {
	t.Helper()
	origPath := os.Getenv("PATH")
	workspace.NodePath.Reset(origPath)

	useTestDiscovery(t)
	oldShell := localShell
	localShell = launchers.NewShell(launcherShellOutput, launchers.ProbeTimeout)
	t.Cleanup(func() {
		localShell = oldShell
		_ = os.Setenv("PATH", origPath)
		workspace.NodePath = &workspace.ToolPath{}
	})
}

// emptyLauncherCache starts the test with no launcher list read yet; the cache comes back after it.
func emptyLauncherCache(t *testing.T) {
	t.Helper()
	saveAndRestoreNodeLauncherState(t)
	tkSetDiscoveryLoaded(false)
	tkSetDiscoveryList(nil)
}

func confirmedMissingFlag(err error) bool {
	var re *rpc.Error
	if !errors.As(err, &re) || re.Code != codeNotFound || len(re.Data) == 0 {
		return false
	}
	var data struct {
		ConfirmedMissing bool `json:"confirmed_missing"`
	}
	return json.Unmarshal(re.Data, &data) == nil && data.ConfirmedMissing
}

// knownProbes keeps a start from running a login shell to look at launchers it does not know (codexFunctionLauncher).
func knownProbes(t *testing.T, names ...string) {
	t.Helper()
	for _, name := range names {
		mprobe.DefaultLauncherCache.ForTestSet(name, time.Now(), &proto.LauncherDetail{Agent: "claude"})
	}
	t.Cleanup(func() {
		for _, name := range names {
			mprobe.DefaultLauncherCache.ForTestSet(name, time.Time{}, nil)
		}
	})
}

// withLoginShellConfigDir makes the login shell answer dir as its $CLAUDE_CONFIG_DIR ("" for none; ok false: the
// shell did not answer), without running one.
func withLoginShellConfigDir(t *testing.T, dir string, ok bool) {
	t.Helper()
	old := loginShellConfigDir
	loginShellConfigDir = func(context.Context) (string, bool) { return dir, ok }
	t.Cleanup(func() { loginShellConfigDir = old })
}

func writeScript(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	fakeexe.WriteMode(t, path, body, mode)
}

// withScripts is the launcher list's wrapper scripts for the test, put back after it.
func withScripts(t *testing.T, scripts map[string]string) {
	t.Helper()
	useTestDiscovery(t)
	tkSetDiscoveryScripts(scripts)
	tkSetDiscoveryLoaded(true)
}

// setManagedEntries replaces the managed catalog from a map keyed by launcher name.
func setManagedEntries(n *Node, e map[string]proto.ManagedLauncher) {
	list := make([]proto.ManagedLauncher, 0, len(e))
	for _, v := range e {
		list = append(list, v)
	}
	n.setManaged(list)
}

// hideMachineAgents isolates system, NVM and fnm directories so only the fixture CLIs are found.
func hideMachineAgents(t *testing.T) {
	t.Helper()
	t.Setenv("NVM_DIR", "")
	t.Setenv("FNM_DIR", "")
	t.Setenv("XDG_DATA_HOME", "")
	oldPrograms := agentPrograms
	systemDirs, distroDir := agentSystemDirs, distroNodeDir
	agentSystemDirs, distroNodeDir = []string{t.TempDir()}, t.TempDir()
	agentPrograms = launchers.NewPrograms(agentSystemDirs, distroNodeDir)
	t.Cleanup(func() { agentPrograms = oldPrograms; agentSystemDirs, distroNodeDir = systemDirs, distroDir })
}
