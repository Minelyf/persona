package launchers

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/nwverse/persona/server/internal/osproc"
	"github.com/nwverse/persona/server/internal/proto"
)

// The node's launcher repair runs only its fixed update, and says so for a launcher or an action it does not cover.
func TestLauncherRepair(t *testing.T) {
	repairHome(t, "echo Successfully updated")
	n := testConfig(os.Getenv("HOME"), t.TempDir())
	if r, err := n.Resolver(nil, "", n.Probe).Repair(context.Background(), "claude", "rm -rf /", repairShell); err != nil || !r.Unsupported || r.OK {
		t.Fatalf("unknown action: %+v %v", r, err)
	}
	if r, err := n.Resolver(nil, "", n.Probe).Repair(context.Background(), "claude", RepairUpgrade, repairShell); err != nil || !r.OK || r.Output != "Successfully updated" {
		t.Fatalf("update: %+v %v", r, err)
	}

	// A failed update keeps its own last line; the descriptor denies repair for other families.
	repairHome(t, "echo no network >&2; exit 3")
	if r, err := n.Resolver(nil, "", n.Probe).Repair(context.Background(), "claude", RepairUpgrade, repairShell); err != nil || r.OK || r.Output != "no network" {
		t.Fatalf("failed update: %+v %v", r, err)
	}
	if r, err := n.Resolver(nil, "", n.Probe).Repair(context.Background(), "codex", RepairUpgrade, repairShell); err != nil || !r.Unsupported || r.OK {
		t.Fatalf("codex repair must be unsupported: %+v %v", r, err)
	}
	// Intentional behavior correction: a managed Codex launcher used to run
	// `claude update` because the managed row skipped family detection; repair
	// now follows the selected family and answers unsupported.
	n.managed.SetManaged([]proto.ManagedLauncher{{Name: "managed-codex", Agent: "codex", BaseURL: "https://gw.example", Model: "m"}})
	if r, err := n.Resolver(nil, "", n.Probe).Repair(context.Background(), "managed-codex", RepairUpgrade, repairShell); err != nil || !r.Unsupported || r.OK {
		t.Fatalf("managed codex repair must be unsupported: %+v %v", r, err)
	}
}

// What the user's shell startup prints is not the repair's output: Ubuntu's sudo hint from the rc file (a hub machine
// with a fresh HOME, #3689) still leaves just the update's own line.
func TestLauncherRepairDropsRCNoise(t *testing.T) {
	home := repairHome(t, "echo Successfully updated")
	// What the user's shell startup prints is not the repair's output: Ubuntu's sudo hint from the rc file (a hub machine
	// with a fresh HOME, #3689) still leaves just the update's own line.
	hint := "cat <<'EOF'\nTo run a command as administrator (user \"root\"), use \"sudo <command>\".\nSee \"man sudo_root\" for details.\n\nEOF\n"
	for _, rc := range []string{".bashrc", ".zshrc"} {
		if err := os.WriteFile(filepath.Join(home, rc), []byte(hint), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	n := testConfig(os.Getenv("HOME"), t.TempDir())
	if r, err := n.Resolver(nil, "", n.Probe).Repair(context.Background(), "claude", RepairUpgrade, repairShell); err != nil || !r.OK || r.Output != "Successfully updated" {
		t.Fatalf("update: %+v %v", r, err)
	}
}

// Without a terminal an interactive bash warns about job control; those lines are dropped, the command's own stay.

func repairShell(ctx context.Context, script string) *exec.Cmd {
	return exec.CommandContext(ctx, "zsh", "-ic", script)
}
func repairHome(t *testing.T, script string) string {
	t.Helper()
	home := zshHome(t)
	bin := mkdir(t, filepath.Join(home, "bin"))
	writeExecutable(t, filepath.Join(bin, "claude"), "#!/bin/sh\n"+script)
	writeFile(t, filepath.Join(home, ".zshrc"), "export PATH="+osproc.ShellQuote(bin)+":$PATH\n")
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	useTestDiscovery(t)
	tkSetDiscoveryList([]proto.Launcher{{Name: "claude", Agent: "claude", Source: "zshrc"}})
	tkSetDiscoveryLoaded(true)
	return home
}
