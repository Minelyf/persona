package launchers

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/node/agentexec"
	"github.com/nwverse/persona/server/internal/node/agentexec/termhost/herdr"
	"github.com/nwverse/persona/server/internal/node/agentexec/termhost/hostproc"
	"github.com/nwverse/persona/server/internal/node/machineops/launchers"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
	"github.com/nwverse/persona/server/internal/testkit/fakeexe"
)

func TestAgyWrapperModelsAndWorkAgentCommand(t *testing.T) {
	skipPOSIXOnWindows(t, "agy wrapper scripts on PATH (#! and the executable bit)")
	t.Setenv("AGY_ACCOUNT", "")
	home := launchKeyHome(t)
	t.Setenv("HOME", home)
	t.Setenv("ZDOTDIR", home)
	bin := filepath.Join(home, ".local", "bin")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	writeScript(t, filepath.Join(bin, "agy"), `#!/bin/sh
case "$AGY_ACCOUNT:$*" in
  'a:--dangerously-skip-permissions models') printf 'account-a-model\tAccount A Model\n' ;;
  'b:--sandbox --model fixed-model models') printf 'account-b-model\tAccount B Model\n' ;;
  'c:--sandbox models') printf 'account-c-model\tAccount C Model\n' ;;
  ':models') printf 'default-model\tDefault Model\n' ;;
  ':--remote-agent --project research-1 models') printf 'remote-model\tRemote Model\n' ;;
  :--remote-agent*-p*) echo 'Error: --remote-agent does not support --print yet' >&2; exit 1 ;;
  *) exit 2 ;;
esac
`, 0o755)
	writeScript(t, filepath.Join(bin, "agy-a"), `#!/bin/sh
AGY_ACCOUNT=a exec "$HOME/.local/bin/agy" --dangerously-skip-permissions "$@"
`, 0o755)
	fakeexe.WriteMode(t, filepath.Join(bin, "agy-c"), `#!/bin/sh
AGY_ACCOUNT=c exec "$HOME/.local/bin/agy" --sandbox "$@"
`, 0o755)
	writeScript(t, filepath.Join(bin, "agy-research"), `#!/bin/sh
exec "$HOME/.local/bin/agy" --remote-agent --project research-1 "$@"
`, 0o755)
	writeScript(t, filepath.Join(bin, "claude"), "#!/bin/sh\nexit 0\n", 0o755)
	for _, rc := range []string{".bashrc", ".bash_profile", ".zshrc"} {
		writeFile(t, filepath.Join(home, rc), `export PATH="$HOME/.local/bin"
alias agy-b='export AGY_ACCOUNT=b; command "$HOME/.local/bin/agy" --sandbox --model fixed-model'
`)
	}
	n := agyNode(t, home)
	ctx := t.Context()
	list, err := n.discover(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rows := byName(list)
	if rows["claude"].Name != "claude" {
		t.Fatal("an Antigravity wrapper displaced the plain Claude launcher")
	}
	n.runtime(map[string]any{"runtime": agyAgent, "agent": agyAgent, "caps": map[string]bool{"start": true},
		"launchers": []map[string]any{{"name": agyAgent, "agent": agyAgent, "models": []proto.AgentModel{{ID: "companion-model"}}}}}, nil)
	var companion proto.LauncherModels
	n.call("launchers.models", map[string]any{"name": agyAgent, "purpose": "assistant"}, &companion)
	if len(companion.Models) != 1 || companion.Models[0].ID != "companion-model" {
		t.Fatal("the companion did not provide the plain agy launcher")
	}
	for _, tc := range []struct{ name, source, model string }{
		{"agy-a", "path", "account-a-model"},
		{"agy-b", "zshrc", "account-b-model"},
		{"agy-c", "path", "account-c-model"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := rows[tc.name]
			if l.Agent != agyAgent || l.Source != tc.source || l.RuntimeFallback {
				t.Fatalf("discovered launcher = %+v", l)
			}
			if config(home).AgentKind(tc.name, "") != agyAgent || !n.offersModel(tc.name, tc.model, "") {
				t.Fatalf("%s was not recognized as an Antigravity pane launcher", tc.name)
			}
			if tc.name == "agy-b" || tc.name == "agy-c" {
				if l.EnforceReadonly || launchers.HasDiscoveredAgyWrapperEnv(tc.name) || !n.refusesPlan(t, tc.name) {
					t.Fatal("native --sandbox must not grant read-only, companion routing or plan eligibility")
				}
			}
			if err := n.workStart(tc.name); !unsupportedWorkHarness(err) {
				t.Fatalf("%s start unexpectedly routed to runtime: %v", tc.name, err)
			}
			models, err := n.models(ctx, tc.name, agyAgent, false)
			if err != nil || models.Agent != agyAgent || len(models.Models) != 1 || models.Models[0].ID != tc.model {
				t.Fatalf("launcher models = %+v, %v", models, err)
			}
			cmd := agentexec.WorkAgentCommand(config(home).LauncherCommand(tc.name), agyAgent, tc.model, "high", "acceptEdits", "", hostproc.LocalShellQuote)
			want := tc.name + " --model " + tc.model + " --effort high --mode accept-edits"
			if cmd != want {
				t.Fatalf("start command = %q, want %q", cmd, want)
			}
			const agyTestID = "11111111-2222-4333-8444-555555555555"
			argv, ok := herdr.EvalResumeArgv(launchers.AgyResumeCommand(cmd, agyTestID))
			if !ok || len(argv) != 2 || !strings.Contains(argv[1], want+" --conversation "+agyTestID) {
				t.Fatalf("resume command = %q, %v", argv, ok)
			}
		})
	}
	// The built-in remote pane launcher is listed beside them, runs in a pane even while the companion is connected,
	// asks plain agy for its models and types --remote-agent only on its start and resume lines.
	t.Run(launchers.AgyRemoteCLILauncher, func(t *testing.T) {
		l := rows[launchers.AgyRemoteCLILauncher]
		if !launchers.IsAgyRemoteCLIRow(l) || l.RuntimeFallback {
			t.Fatalf("remote launcher = %+v", l)
		}
		if config(home).AgentKind(launchers.AgyRemoteCLILauncher, "") != agyAgent || !n.offersModel(launchers.AgyRemoteCLILauncher, "default-model", "") {
			t.Fatal("the remote launcher was not recognized as an Antigravity pane launcher")
		}
		if err := n.workStart(launchers.AgyRemoteCLILauncher); !unsupportedWorkHarness(err) {
			t.Fatalf("the remote launcher start unexpectedly routed to runtime: %v", err)
		}
		models, err := n.models(ctx, launchers.AgyRemoteCLILauncher, agyAgent, false)
		if err != nil || len(models.Models) != 1 || models.Models[0].ID != "default-model" {
			t.Fatalf("remote launcher models = %+v, %v", models, err)
		}
		cmd := agentexec.WorkAgentCommand(config(home).AgyPaneCommand(launchers.AgyRemoteCLILauncher, hostproc.LocalShellQuote), agyAgent, "default-model", "", "acceptEdits", "", hostproc.LocalShellQuote)
		if want := "agy --remote-agent --model default-model --mode accept-edits"; cmd != want {
			t.Fatalf("start command = %q, want %q", cmd, want)
		}
	})
	// A wrapper that runs agy on remote agents in a project: listed with the mark, its models asked through its own
	// words, checked by that list (agy refuses -p with --remote-agent), started with its own name.
	t.Run("agy-research", func(t *testing.T) {
		l := rows["agy-research"]
		if l.Agent != agyAgent || l.Source != "path" || !l.RemoteAgent || launchers.IsAgyRemoteCLIRow(l) {
			t.Fatalf("remote wrapper = %+v", l)
		}
		models, err := n.models(ctx, "agy-research", agyAgent, false)
		if err != nil || len(models.Models) != 1 || models.Models[0].ID != "remote-model" {
			t.Fatalf("remote wrapper models = %+v, %v", models, err)
		}
		if check := n.check(ctx, "agy-research"); !check.OK || check.Agent != agyAgent {
			t.Fatalf("remote wrapper check = %+v", check)
		}
		if got := config(home).AgyPaneCommand("agy-research", hostproc.LocalShellQuote); got != "agy-research" {
			t.Fatalf("remote wrapper pane line = %q", got)
		}
	})
}

func TestExternalAgyRuntimeLauncherBypassesHerdrPane(t *testing.T) {
	home := launchKeyHome(t)
	ctx := t.Context()
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeexe.Write(t, filepath.Join(bin, "agy"), `#!/bin/sh
if [ "$1" = "models" ]; then
  printf 'cli-model\tCLI Model\n'
  exit 0
fi
exit 0
`) // agy.exe on Windows (#32726)
	for _, rc := range []string{".bashrc", ".bash_profile", ".zshrc"} {
		writeFile(t, filepath.Join(home, rc), "export PATH=\"$HOME/.local/bin\"\n")
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", strings.Join([]string{bin, "/usr/bin", "/bin"}, string(os.PathListSeparator))) // agy.exe on Windows
	n := agyNode(t, home)
	if _, err := n.discover(ctx); err != nil {
		t.Fatal(err)
	}

	// Register the builtin agy companion alongside an external desktop runtime advertising its own launcher name.
	n.runtime(map[string]any{
		"runtime": agyAgent,
		"name":    "Antigravity",
		"agent":   agyAgent,
		"caps":    map[string]any{"start": true},
		"launchers": []map[string]any{{
			"name":   agyAgent,
			"agent":  agyAgent,
			"models": []map[string]any{{"id": "builtin-model", "name": "Builtin Model"}},
		}},
	}, nil)

	n.runtime(map[string]any{
		"runtime": "external-agy-desktop",
		"name":    "External Desktop",
		"agent":   agyAgent,
		"caps":    map[string]any{"start": true},
		"launchers": []map[string]any{{
			"name":   "antigravity",
			"agent":  agyAgent,
			"models": []map[string]any{{"id": "desktop-model", "name": "Desktop Model"}},
		}},
	}, func(method string, params json.RawMessage) (any, error) {
		if method == "session.start" {
			return map[string]any{
				"session": proto.Session{
					SessionID: "desktop-agy-1234",
					Cwd:       home,
					Agent:     agyAgent,
					Launcher:  "antigravity",
					Model:     "desktop-model",
					Status:    proto.StatusWorking,
				},
			}, nil
		}
		return map[string]any{"ok": true}, nil
	})

	// Default behavior for the builtin agy CLI and Persona-managed agy launchers stays on herdr panes.
	if !n.offersModel(agyAgent, "cli-model", "") {
		t.Fatal("plain agy with discovered CLI should still use a herdr pane by default")
	}
	n.call("launchers.catalog", map[string]any{"launchers": []proto.ManagedLauncher{{Name: "managed-agy", Agent: agyAgent, Model: "cli-model"}}}, nil)
	if !n.offersModel("managed-agy", "cli-model", "") {
		t.Fatal("managed agy launcher with discovered CLI should still use a herdr pane by default")
	}

	// An external runtime's own launcher must bypass usesAgyPane when host is omitted so bare starts and
	// model discovery reach that runtime instead of failing in a herdr pane with command not found.
	if !n.offersModel("antigravity", "desktop-model", "") {
		t.Fatal("external runtime launcher 'antigravity' must not be routed to a herdr pane when host is omitted")
	}
	if n.offersModel("antigravity", "desktop-model", proto.EngineHerdr) {
		t.Fatal("explicit host=herdr must still force a herdr pane")
	}

	var sess struct{ Session proto.Session }
	raw, err := n.raw("session.start", map[string]any{"cwd": home, "launcher": "antigravity", "agent_type": agyAgent, "prompt": "hello"})
	if err := json.Unmarshal(raw, &sess); err != nil {
		t.Fatal(err)
	}
	if err != nil || sess.Session.SessionID != "desktop-agy-1234" {
		t.Fatalf("session.start(antigravity) = %s, %v, want external runtime session", raw, err)
	}
	models, err := n.models(ctx, "antigravity", agyAgent, false)
	if err != nil || models.Agent != agyAgent || len(models.Models) != 1 || models.Models[0].ID != "desktop-model" {
		t.Fatalf("launcherModels(antigravity) = (%+v, %v), want desktop-model from external runtime", models, err)
	}

	// If a matching shell/PATH launcher of the same name actually exists, it still takes precedence. PATH launchers are
	// scripts found by #! and the executable bit, which Windows has neither of (#32726).
	if runtime.GOOS == "windows" {
		return
	}
	writeScript(t, filepath.Join(bin, "antigravity"), `#!/bin/sh
exec "$HOME/.local/bin/agy" "$@"
`, 0o755)
	if _, err := n.discover(ctx); err != nil {
		t.Fatal(err)
	}
	if !n.offersModel("antigravity", "cli-model", "") {
		t.Fatal("matching shell/PATH launcher of the same name should still use a herdr pane")
	}
}

func agyNode(t *testing.T, home string) *fixture {
	newFakeHerdr(t, home)
	n := start(t, home)
	n.call("node.configure", map[string]any{"machine_id": "fixture", "manager_id": "manager", "engines": []string{"herdr"}, "herdr_autostart": false}, nil)
	return n
}
func writeScript(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	mustNoErr(t, os.MkdirAll(filepath.Dir(path), 0755))
	fakeexe.WriteMode(t, path, body, mode)
}
func (n *fixture) discover(ctx context.Context) ([]proto.Launcher, error) {
	var result struct{ Launchers []proto.Launcher }
	err := n.hub.Call(ctx, "launchers.list", map[string]bool{"refresh": true}, &result)
	return result.Launchers, err
}

// A start-capable runtime accepts a work start for its registered launcher.
// The terminal path rejects agy at WorkStartSupported, before reading a model catalog.
func (n *fixture) workStart(name string) error {
	return n.hub.Call(n.t.Context(), "session.start.options", map[string]string{"name": name}, nil)
}
func unsupportedWorkHarness(err error) bool {
	var e *rpc.Error
	return errors.As(err, &e) && e.Code == "work_launcher_unavailable" && strings.Contains(e.Message, "This harness cannot start")
}
func (n *fixture) refusesPlan(t *testing.T, name string) bool {
	_, err := n.raw("session.start", map[string]any{"cwd": n.home, "launcher": name, "agent_type": agyAgent, "permission_mode": "plan", "prompt": "hello"})
	code, _ := refusalOf(t, err)
	return code == "readonly_unsupported"
}

// A pane asks the local executable for its model. The companion advertises a different model.
func (n *fixture) offersModel(name, model, host string) bool {
	var out proto.LauncherModels
	err := n.hub.Call(n.t.Context(), "launchers.models", map[string]any{"name": name, "host": host, "configured": true, "agent_type": agyAgent, "refresh": true}, &out)
	return err == nil && out.Agent == agyAgent && len(out.Models) == 1 && out.Models[0].ID == model
}
