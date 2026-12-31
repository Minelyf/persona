package launchers

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/node/agentexec/cursor"
	"github.com/nwverse/persona/server/internal/testkit/fakeexe"
)

func installFakeCursorCheckCLI(t *testing.T, body string) (home, binDir string) {
	t.Helper()
	home = launchKeyHome(t)
	binDir = filepath.Join(home, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n" + body + "\n"
	for _, name := range []string{"cursor-agent", "cursor"} {
		fakeexe.Write(t, filepath.Join(binDir, name), script) // <name>.exe on Windows (#32726)
	}
	t.Setenv("HOME", home)
	t.Setenv("ZDOTDIR", home)
	t.Setenv("CURSOR_API_KEY", "")
	t.Setenv("CURSOR_CONFIG_DIR", "")
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return home, binDir
}

func TestCursorLauncherCheckLoginPrecheckAndACPHandshake(t *testing.T) {
	t.Run("signed out short-circuits via status without running acp or -p", func(t *testing.T) {
		marker := filepath.Join(t.TempDir(), "should-not-run")
		home, _ := installFakeCursorCheckCLI(t, `
if [ "$1" = "status" ]; then
  echo "Not logged in. Run 'cursor-agent login' to authenticate."
  exit 1
fi
touch "`+marker+`"
exit 0
`)
		n := start(t, home)
		res := n.check(context.Background(), "cursor")
		if res.OK || !res.NotLoggedIn || res.Agent != "cursor" {
			t.Fatalf("signed-out cursor check = %+v, want OK=false NotLoggedIn=true Agent=cursor", res)
		}
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Fatalf("signed-out precheck still invoked cursor-agent beyond status")
		}
	})

	t.Run("signed in runs ACP initialize handshake with zero session or chats residue", func(t *testing.T) {
		pMarker := filepath.Join(t.TempDir(), "p-called")
		traceFile := filepath.Join(t.TempDir(), "acp-trace.jsonl")
		home, _ := installFakeCursorCheckCLI(t, `
if [ "$1" = "status" ]; then
  echo "Logged in as dev@example.com"
  exit 0
fi
touch "`+pMarker+`"
echo "should-not-use-p"
`)
		useFakeCursorACP(t, filepath.Join(home, ".cursor"), traceFile)

		n := start(t, home)

		res := n.check(context.Background(), "cursor")
		if !res.OK || res.NotLoggedIn || res.Agent != "cursor" {
			t.Fatalf("signed-in cursor ACP check = %+v, want OK=true Agent=cursor", res)
		}
		if _, err := os.Stat(pMarker); !os.IsNotExist(err) {
			t.Fatalf("ACP health check unexpectedly fell back to -p")
		}
		// Verify zero ~/.cursor/chats or ~/.cursor/acp-sessions were created.
		for _, sub := range []string{filepath.Join(home, ".cursor", "chats"), filepath.Join(home, ".cursor", "acp-sessions")} {
			if _, err := os.Stat(sub); !os.IsNotExist(err) {
				t.Fatalf("ACP initialize health check left unexpected residue at %s", sub)
			}
		}
		// Verify only initialize was called (never session/new or session/prompt).
		trace := readCursorACPTrace(t, traceFile)
		sawInit := false
		for _, entry := range trace {
			ev, _ := entry["event"].(string)
			if ev == "initialize" {
				sawInit = true
			}
			if ev == "session/new" || ev == "session/load" || ev == "session/prompt" {
				t.Fatalf("ACP health check unexpectedly called %s", ev)
			}
		}
		if !sawInit {
			t.Fatalf("expected initialize handshake in ACP trace, got %v", trace)
		}
	})

	t.Run("ambiguous status output fails open to ACP handshake", func(t *testing.T) {
		traceFile := filepath.Join(t.TempDir(), "acp-trace.jsonl")
		home, _ := installFakeCursorCheckCLI(t, `
if [ "$1" = "status" ]; then
  echo "cursor-agent 0.99.0"
  exit 0
fi
exit 1
`)
		useFakeCursorACP(t, filepath.Join(home, ".cursor"), traceFile)

		n := start(t, home)

		res := n.check(context.Background(), "cursor")
		if !res.OK || res.NotLoggedIn || res.Agent != "cursor" {
			t.Fatalf("ambiguous status cursor check = %+v, want fail-open OK=true", res)
		}
	})

	t.Run("old cursor-agent without acp subcommand falls back to -p --trust and cleans up residue", func(t *testing.T) {
		argsFile := filepath.Join(t.TempDir(), "p-args.txt")
		cwdFile := filepath.Join(t.TempDir(), "p-cwd.txt")
		home, _ := installFakeCursorCheckCLI(t, `
if [ "$1" = "status" ]; then
  echo "Logged in as dev@example.com"
  exit 0
fi
if [ "$1" = "acp" ]; then
  echo "error: unknown command 'acp'" >&2
  exit 1
fi
printf '%s\n' "$*" > "`+argsFile+`"
pwd > "`+cwdFile+`"
CWD=$(pwd)
HASH=$(printf '%s' "$CWD" | md5sum | awk '{print $1}')
mkdir -p "$HOME/.cursor/chats/$HASH/fake-session"
touch "$HOME/.cursor/chats/$HASH/fake-session/store.db"
SLUG=$(printf '%s' "$CWD" | sed 's/[^A-Za-z0-9]/-/g')
mkdir -p "$HOME/.cursor/projects/$SLUG/agent-transcripts"
touch "$HOME/.cursor/projects/$SLUG/agent-transcripts/fake.jsonl"
echo "OK"
`)
		n := start(t, home)
		res := n.check(context.Background(), "cursor")
		if !res.OK || res.NotLoggedIn || res.Agent != "cursor" {
			t.Fatalf("fallback -p cursor check = %+v, want OK=true", res)
		}
		gotArgs, err := os.ReadFile(argsFile)
		if err != nil {
			t.Fatalf("fallback -p was not invoked: %v", err)
		}
		if !strings.Contains(string(gotArgs), "--trust") || !strings.Contains(string(gotArgs), "-p") {
			t.Fatalf("fallback args = %q, want both -p and --trust", string(gotArgs))
		}
		rawCwd, err := os.ReadFile(cwdFile)
		if err != nil {
			t.Fatalf("read cwd file: %v", err)
		}
		cwd := strings.TrimSpace(string(rawCwd))
		sum := md5.Sum([]byte(cwd))
		chatDir := filepath.Join(home, ".cursor", "chats", hex.EncodeToString(sum[:]))
		if _, err := os.Stat(chatDir); !os.IsNotExist(err) {
			t.Fatalf("fallback cleanup did not remove %s", chatDir)
		}
		slug := regexp.MustCompile("[^A-Za-z0-9]").ReplaceAllString(cwd, "-")
		projDir := filepath.Join(home, ".cursor", "projects", slug)
		if _, err := os.Stat(projDir); !os.IsNotExist(err) {
			t.Fatalf("fallback cleanup did not remove %s", projDir)
		}
	})
}
func readCursorACPTrace(t *testing.T, path string) []map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) == nil {
			out = append(out, m)
		}
	}
	return out
}

// Only initialize is expected. Record every request so additional session
// methods remain observable even if they do not wait for a response.
func useFakeCursorACP(t *testing.T, home, trace string) {
	t.Helper()
	t.Cleanup(cursor.SetACPCommandForTest(func(ctx context.Context, model string) (*exec.Cmd, error) {
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestCursorLauncherCheckLoginPrecheckAndACPHandshake$")
		cmd.Env = append(os.Environ(), "CURSOR_CHECK_TRACE="+trace, "PERSONA_CURSOR_HOME="+home)
		return cmd, nil
	}))
}
func serveCursorCheck(trace string) error {
	file, err := os.Create(trace)
	if err != nil {
		return err
	}
	defer file.Close()
	input, output, log := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout), json.NewEncoder(file)
	for {
		var msg struct {
			Method string
			ID     json.RawMessage
		}
		if err := input.Decode(&msg); err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		if err := log.Encode(map[string]string{"event": msg.Method}); err != nil {
			return err
		}
		if msg.ID != nil {
			if err := output.Encode(map[string]any{"id": msg.ID, "jsonrpc": "2.0", "result": map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]bool{}}}); err != nil {
				return err
			}
		}
	}
}
