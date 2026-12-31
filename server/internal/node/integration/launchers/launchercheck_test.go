package launchers

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/node/agentexec/agy/agygeminidir"
	mprobe "github.com/nwverse/persona/server/internal/node/machineops/probe"
	"github.com/nwverse/persona/server/internal/osproc"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestNativeLoginPrecheckClaudeSkipsModelRequestWhenSignedOut(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "claude-model-called")
	fakeClaudeHome(t, "\nif [ \"$1\" = \"--version\" ]; then echo \"2.1.50 (Claude Code)\"; exit 0; fi\nfor arg in \"$@\"; do [ \"$arg\" = \"auth\" ] && { printf '{\"loggedIn\":false,\"authMethod\":\"none\"}\\n'; exit 1; }; done\ntouch \""+marker+"\"\nprintf '{\"type\":\"result\",\"subtype\":\"success\",\"is_error\":false,\"result\":\"ok\"}\\n'\n")
	home := os.Getenv("HOME")
	n := start(t, home)
	if res := n.check(context.Background(), "claude"); res.OK || !res.NotLoggedIn || res.Agent != "claude" {
		t.Fatalf("expected NotLoggedIn=true for signed-out native claude, got %+v", res)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("native claude precheck still invoked CLI model request (marker exists)")
	}
}

// Signed out, the codex pre-check answers without asking the model; signed in, it asks. On a model provider of the
// config's own whose key an auth command gives per request it asks too (#32720).
func TestNativeLoginPrecheckCodex(t *testing.T) {
	const ownProvider = "model_provider = \"custom\"\n\n[model_providers.custom]\nname = \"Custom\"\nbase_url = \"https://models.example/v1\"\n\n[model_providers.custom.auth]\ncommand = \"print-token\"\n"
	for _, c := range []struct {
		name, loginStatus, config string
		signedOut                 bool
	}{
		{"signed out", `echo "Not logged in" >&2; exit 1`, "", true},
		{"signed in", `echo "Logged in"; exit 0`, "", false},
		{"own provider", `echo "Not logged in" >&2; exit 1`, ownProvider, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "codex-model-called")
			home := fakeModelRunCLIHome(t, "codex", "codex", "[ \"$1 $2\" = \"login status\" ] && { "+c.loginStatus+"; }\ntouch \""+marker+"\"\necho OK\n")
			config := filepath.Join(home, ".codex", "config.toml")
			if os.MkdirAll(filepath.Dir(config), 0o700) != nil || os.WriteFile(config, []byte(c.config), 0o600) != nil {
				t.Fatal("writing config.toml")
			}
			n := start(t, home)
			res := n.check(context.Background(), "codex")
			if _, err := os.Stat(marker); res.Agent != "codex" || res.NotLoggedIn != c.signedOut || res.OK == c.signedOut || os.IsNotExist(err) != c.signedOut {
				t.Fatalf("got %+v (model asked: %v), want signed out: %v", res, err == nil, c.signedOut)
			}
		})
	}
}

func TestLauncherCheckModelOverrideReachesClaude(t *testing.T) {
	fakeClaudeHome(t, `model=""; while [ $# -gt 0 ]; do [ "$1" = --model ] && model=$2; shift; done
printf '{"type":"result","subtype":"success","is_error":false,"result":"ok","modelUsage":{"%s":{}}}\n' "$model"
`)
	home := os.Getenv("HOME")
	n := start(t, home)
	res, err := n.raw("launchers.check", map[string]any{"name": "claude", "model": "opus"})
	if err != nil {
		t.Fatal(err)
	}
	var check proto.LauncherCheck
	if err := json.Unmarshal(res, &check); err != nil || !check.OK || check.Model != "opus" {
		t.Fatalf("model override did not reach the probe: %s, error=%v", res, err)
	}
}

func TestLauncherCheckRejectsInvalidModel(t *testing.T) {
	n := start(t, launchKeyHome(t))
	res := n.check(context.Background(), "claude", "opus; touch /tmp/invalid-model")
	if res.OK || res.Error != "invalid model" {
		t.Fatalf("invalid probe model accepted: %+v", res)
	}
}

func TestLauncherCheckAgyShellReportsAnsweringModel(t *testing.T) {
	home := fakeModelRunCLIHome(t, "agy-work", "agy", `
case " $* " in
  *" --model gemini-4-neon-high "*) ;;
  *) exit 1 ;;
esac
case " $* " in
  *" --output-format stream-json "*)
    printf '{"event":"init","init":{"model":"%s"}}\n' "$ANSWERING_MODEL"
    echo '{"event":"result","result":{"status":"SUCCESS","response":"OK"}}' ;;
  *) echo OK ;;
esac
`)
	n := start(t, home)
	for _, answering := range []string{"gemini-4-neon-high", "gemini-4-neon-low", ""} {
		t.Setenv("ANSWERING_MODEL", answering)
		check := n.check(t.Context(), "agy-work", "gemini-4-neon-high")
		if !check.OK || check.Model != answering || check.Answer != "OK" {
			t.Fatalf("shell probe for High with answering model %q: %+v", answering, check)
		}
	}
}

func fakeModelRunCLIHome(t *testing.T, bin, agent, script string) string {
	t.Helper()
	if _, err := exec.LookPath("zsh"); err != nil {
		t.Skip("no zsh")
	}
	home := launchKeyHome(t)
	binDir := mkdir(t, filepath.Join(home, "bin"))
	exe := filepath.Join(binDir, bin)
	target := exe
	if bin == "codex" {
		isolateModelRunCodexEnv(t)
		script = modelRunCodexCatalogFixture + script
		target = filepath.Join(mkdir(t, filepath.Join(home, "node_modules", "@openai", "codex", "bin")), "codex.js")
	}
	mustNoErr(t, os.WriteFile(target, []byte("#!/bin/sh\n"+script), 0o755))
	if target != exe {
		mustNoErr(t, os.Symlink(target, exe))
	}
	writeFile(t, filepath.Join(home, ".zshrc"), "export PATH="+osproc.ShellQuote(binDir)+":$PATH\n")
	t.Setenv("HOME", home)
	t.Setenv("SHELL", "/bin/zsh")
	t.Setenv("PATH", binDir+":"+os.Getenv("PATH"))
	agygeminidir.ForgetAll() // fixtures reuse launcher names
	t.Cleanup(agygeminidir.ForgetAll)

	arrange(t, []proto.Launcher{{Name: bin, Source: "zshrc", Agent: agent}}, nil, nil)
	mprobe.DefaultLauncherCache.ForTestSet(bin, time.Now(), &proto.LauncherDetail{Agent: agent})
	t.Cleanup(func() { mprobe.DefaultLauncherCache.ForTestSet(bin, time.Time{}, nil) })
	return home
}

func isolateModelRunCodexEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{"CODEX_HOME", "OPENAI_API_KEY", "CODEX_API_KEY", "OPENAI_BASE_URL"} {
		t.Setenv(key, "")
	}
}

func mkdir(t *testing.T, p string) string {
	t.Helper()
	if err := os.MkdirAll(p, 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

func mustNoErr(t *testing.T, err error) {
	if err != nil {
		t.Fatal(err)
	}
}

const modelRunCodexCatalogFixture = `if [ "$*" = "debug models --bundled" ]; then
  test -z "${OPENAI_API_KEY-}${CODEX_API_KEY-}" && test ! -e "$CODEX_HOME/auth.json" || exit 3
  printf '%s\n' '{"models":[{"slug":"gpt-6.1-terra","shell_type":"shell_command","apply_patch_tool_type":"freeform","experimental_supported_tools":["clock"]}]}'
  exit 0
fi
`

func fakeClaudeHome(t *testing.T, script string) {
	t.Helper()
	home := fakeModelRunCLIHome(t, "claude", "claude", script)
	writeFile(t, filepath.Join(home, ".claude.json"), `{"hasCompletedOnboarding":true}`)
}
func (n *fixture) raw(method string, params any) (json.RawMessage, error) {
	raw, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	return n.request(n.t.Context(), method, raw)
}
func (n *fixture) check(ctx context.Context, name string, models ...string) proto.LauncherCheck {
	n.t.Helper()
	request := map[string]string{"name": name}
	if len(models) > 0 {
		request["model"] = models[0]
	}
	var res proto.LauncherCheck
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := n.hub.Call(ctx, "launchers.check", request, &res); err != nil {
		n.t.Fatal(err)
	}
	return res
}
