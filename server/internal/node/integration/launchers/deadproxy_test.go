package launchers

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/node/codexapptest"
	"github.com/nwverse/persona/server/internal/osproc"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/testkit/fakeexe"
)

const printProxyEnv = `printf '%s|%s|%s|%s\n' "${HTTPS_PROXY-unset}" "${https_proxy-unset}" "${NO_PROXY-unset}" "${no_proxy-unset}"`
const inheritedProxyEnv = "export HTTPS_PROXY=old https_proxy=old NO_PROXY=old no_proxy=old\n"

func TestManagedLauncherCheckProxyEnv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires POSIX launch scripts")
	}
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("requires zsh")
	}
	for _, agent := range []string{"codex", "agy"} {
		t.Run(agent, func(t *testing.T) {
			home := launchKeyHome(t)
			t.Setenv("SHELL", zsh)
			t.Setenv("ZDOTDIR", home)
			t.Setenv("PATH", home+":/usr/bin:/bin")
			writeFile(t, filepath.Join(home, ".zshrc"), "export PATH="+osproc.ShellQuote(home+":/usr/bin:/bin")+"\n"+inheritedProxyEnv)
			self, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			personad := filepath.Join(home, "personad")
			if err := os.WriteFile(personad, []byte("#!/bin/sh\nunset TEST_LAUNCH_SCRIPT\nNODE_TEST_LAUNCH=1 exec "+osproc.ShellQuote(self)+" \"$@\"\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(home, agent), []byte("#!/bin/sh\n"+printProxyEnv+"\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			const proxy = "http://proxy.example:3128"
			t.Setenv("TEST_LAUNCH_SCRIPT", personad)
			n := start(t, home)
			_, err = n.raw("launchers.catalog", map[string]any{"launchers": []proto.ManagedLauncher{{Name: "managed-proxy", Agent: agent, Proxy: proxy}}})
			if err != nil {
				t.Fatal(err)
			}
			got := checkRun(t, n, map[string]any{"name": "managed-proxy"})
			if want := proxy + "|" + proxy + "||"; !got.OK || got.Answer != want {
				t.Fatalf("check result = %+v, want proxy environment %q", got, want)
			}
		})
	}
}

func TestManagedCodexAssistantProxyEnv(t *testing.T) {
	home := proxyCodexHome(t)
	bin := filepath.Join(home, "bin")
	for _, rc := range []string{".zshrc", ".bashrc"} {
		writeFile(t, filepath.Join(home, rc), "export PATH="+osproc.ShellQuote(bin+":/usr/bin:/bin")+"\n"+inheritedProxyEnv)
	}
	program := filepath.Join(bin, "codex")
	script, err := os.ReadFile(program)
	if err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(home, "proxy-env")
	t.Setenv("PROXY_RECORD", record)
	writeFile(t, program, "#!/bin/sh\n"+printProxyEnv+` > "$PROXY_RECORD"`+"\n"+strings.TrimPrefix(string(script), "#!/bin/sh\n"))
	n := start(t, home)
	const proxy = "http://override.example:8080"
	n.call("launchers.catalog", map[string]any{"launchers": []proto.ManagedLauncher{{Name: "managed-proxy", Agent: "codex", Proxy: "http://proxy.example:3128", Env: "HTTPS_PROXY=" + proxy}}}, nil)
	_, err = n.raw("assistant.send", map[string]any{"launcher": "managed-proxy", "agent_type": "codex", "cwd": t.TempDir(), "text": ""})
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(record)
	if want := proxy + "|" + proxy + "||\n"; err != nil || string(got) != want {
		t.Fatalf("Codex proxy environment = %q, %v, want %q", got, err, want)
	}
}

func proxyCodexHome(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the launcher is a POSIX shell script")
	}
	home := launchKeyHome(t)
	bin := filepath.Join(home, "bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("CODEX_HOME", "")
	t.Setenv("PERSONA_FAKE_CODEX_THREAD", "019a1930-7e92-7073-9bb8-d2ad3126f329")
	t.Setenv("PERSONA_FAKE_CODEX_ADDRESS", filepath.Join(home, "address"))
	t.Setenv("PERSONA_NODE_E2E_ALLOW_TEMP_CODEX_HOMES", "1")
	t.Setenv("PERSONA_FAKE_CODEX_LOOKUP_HOME", "")
	script := "#!/bin/sh\nexec " + osproc.ShellQuote(os.Args[0]) + " -test.run='^TestProxyCodexAppServer$'\n"
	fakeexe.WriteMode(t, filepath.Join(bin, "codex"), script, 0700)
	return home
}

func TestProxyCodexAppServer(t *testing.T) {
	if os.Getenv("PERSONA_FAKE_CODEX_THREAD") == "" {
		return
	}
	codexapptest.Serve[struct{}](t, nil, nil, nil)
	os.Exit(0)
}
