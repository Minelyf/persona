package launchers

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/osproc"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestClaudeExecutableFallsBackToInstallLocations(t *testing.T) {
	programs := isolatedPrograms(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	want := filepath.Join(home, ".local", "bin", "claude")
	if err := os.MkdirAll(filepath.Dir(want), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(want, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := programs.Lookup("claude", testShell, nil)
	if err != nil || got != want {
		t.Fatalf("got %q %v, want %q", got, err, want)
	}
}

// hideMachineAgents isolates the system and configured NVM/fnm directories that agentExecutable and commonNodePaths
// search. With a temporary PATH and HOME, the test finds only the agents it sets up (#5449, #6257).
func isolatedPrograms(t *testing.T) *Programs {
	t.Helper()
	t.Setenv("NVM_DIR", "")
	t.Setenv("FNM_DIR", "")
	t.Setenv("XDG_DATA_HOME", "")
	return NewPrograms([]string{t.TempDir()}, t.TempDir())
}

func TestClaudeExecutableFallsBackToNVMAndActionableError(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	// Not the machine's own claude, or "missing" would find it (#5449, #6257).
	programs := isolatedPrograms(t)

	// 1. Missing claude returns actionable message noting service environment and remediation
	_, err := programs.Lookup("claude", testShell, nil)
	if err == nil {
		t.Fatal("expected error when claude is missing")
	}
	msg := err.Error()
	if !strings.Contains(msg, "not found in PATH or the usual install locations") {
		t.Fatalf("error missing base phrase: %q", msg)
	}
	if !strings.Contains(msg, "node service environment") {
		t.Fatalf("error missing service environment notice: %q", msg)
	}
	if !strings.Contains(msg, "symlink into ~/.local/bin") {
		t.Fatalf("error missing symlink advice: %q", msg)
	}

	// 2. Claude installed under an nvm version is found
	nvmClaude := filepath.Join(home, ".nvm", "versions", "node", "v22.1.0", "bin", "claude")
	if err := os.MkdirAll(filepath.Dir(nvmClaude), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nvmClaude, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := programs.Lookup("claude", testShell, nil)
	if err != nil || got != nvmClaude {
		t.Fatalf("got %q %v, want %q", got, err, nvmClaude)
	}

	// NVM can be installed elsewhere when a service inherits NVM_DIR.
	custom := filepath.Join(home, "custom NVM")
	t.Setenv("NVM_DIR", custom)
	customClaude := writeExecutable(t, filepath.Join(custom, "versions", "node", "v22.1.0", "bin", "claude"), "#!/bin/sh\n")
	if got, err := programs.Lookup("claude", testShell, nil); err != nil || got != customClaude {
		t.Fatalf("got %q %v, want %q", got, err, customClaude)
	}
}

func TestAgentExecutableKeepsSuccessfulShellLookupWithOpenChildOutput(t *testing.T) {
	home := zshHome(t)
	const name = "persona-test-agent-from-rc"
	path := writeExecutable(t, filepath.Join(home, "custom agent", name), "#!/bin/sh\n")
	other := writeExecutable(t, filepath.Join(home, "other agent"), "#!/bin/sh\n")
	exitBanner := osproc.ShellQuote("printf '%s\\n' " + osproc.ShellQuote(other))
	writeFile(t, filepath.Join(home, ".zshrc"), "export PATH="+osproc.ShellQuote(filepath.Dir(path))+":\"$PATH\"\n/bin/sleep 7 &!\ntrap "+exitBanner+" EXIT\n")
	start := time.Now()
	if got, err := isolatedPrograms(t).Lookup(name, testShell, nil); err != nil || got != path {
		t.Fatalf("got %q %v, want %q", got, err, path)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("lookup waited %s for a child that held stdout open", took)
	}
}

func TestAgentExecutableRejectsShellStartupPathWithoutLookup(t *testing.T) {
	home := zshHome(t)
	const name = "persona-test-agent-missing-from-rc"
	other := writeExecutable(t, filepath.Join(home, "other agent"), "#!/bin/sh\n")
	writeFile(t, filepath.Join(home, ".zshrc"), "printf '%s\\n' "+osproc.ShellQuote(other)+"\n/bin/sleep 7 &!\nexit 0\n")
	if got, err := isolatedPrograms(t).Lookup(name, testShell, nil); got != "" || err == nil || !strings.Contains(err.Error(), "not found in PATH") {
		t.Fatalf("shell exited before the lookup: got %q, error %v", got, err)
	}
}

// Plain claude starts in the machine's claude_start_dir (node.configure) when one is set: a computer logged in under
// a profile directory, not ~/.claude, answers "Not logged in" otherwise (#1459). Other launchers keep their own, a
// call that says nothing of it leaves it, and "" clears it.
func TestPlainClaudeStartsInTheConfiguredDir(t *testing.T) {
	n := testConfig(t.TempDir(), t.TempDir())
	n.bin = "/opt/personad"
	n.managed.SetManaged([]proto.ManagedLauncher{{Name: "jv_strong", BaseURL: "http://gw.example.com"}})
	if got := n.LauncherCommand("claude"); got != "claude" {
		t.Fatalf("unset: %q", got)
	}
	for _, c := range []struct{ dir, want string }{
		{"~/.config/claude-code/profiles/work", `CLAUDE_CONFIG_DIR="$HOME"/.config/claude-code/profiles/work claude`},
		{"/Users/me/My Claude", `CLAUDE_CONFIG_DIR='/Users/me/My Claude' claude`},
		{"~", `CLAUDE_CONFIG_DIR="$HOME" claude`},
	} {
		n.ApplyStartDirectory(&c.dir, nil)
		if got := n.LauncherCommand("claude"); got != c.want {
			t.Errorf("%s: %q, want %q", c.dir, got, c.want)
		}
	}
	if got := n.LauncherCommand("cc_kiro"); got != "cc_kiro" {
		t.Errorf("a ~/.zshrc launcher keeps its own: %q", got)
	}
	if got := n.LauncherCommand("jv_strong"); got != "/opt/personad launch jv_strong" {
		t.Errorf("a managed launcher keeps its own: %q", got)
	}
	n.ApplyStartDirectory(nil, nil)
	if got := n.LauncherCommand("claude"); got != `CLAUDE_CONFIG_DIR="$HOME" claude` {
		t.Errorf("a call without it changed it: %q", got)
	}
	n.ApplyStartDirectory(new(string), nil)
	if got := n.LauncherCommand("claude"); got != "claude" {
		t.Errorf("cleared: %q", got)
	}
}
