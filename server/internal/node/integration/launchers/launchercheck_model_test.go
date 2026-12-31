package launchers

import (
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/runtimepkg"
)

func TestLauncherCheckAgyModelRunPurposeExposesIsoHomeWrapperFailure(t *testing.T) {
	skipPOSIXOnWindows(t, "agy wrappers that are POSIX scripts exiting 127 under the isolated HOME")
	// Real agy binary handles both plain `-p` checks and cold model.run `--input-format stream-json`.
	realAgyScript := `#!/bin/sh
if [ "$1" = acp ]; then
  exit 2
fi
for arg in "$@"; do
  if [ "$arg" = "--output-format" ]; then
    printf '{"event":"init","conversation_id":"c-1","init":{"model":"gemini-test"}}\n'
    printf '{"event":"result","result":{"conversation_id":"c-1","status":"SUCCESS","response":"OK"}}\n'
    exit 0
  fi
done
echo "OK"
`

	t.Run("shell_wrapper_fails_under_model_run_purpose_and_passes_when_fixed", func(t *testing.T) {
		home := fakeModelRunCLIHome(t, "agy", "agy", "exec \"$HOME/.local/lib/antigravity/agy\" \"$@\"\n")
		agyCfgDir := filepath.Join(home, ".gemini", "antigravity-cli")
		if err := os.MkdirAll(agyCfgDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(agyCfgDir, "antigravity-oauth-token"), []byte("test-token"), 0o600); err != nil {
			t.Fatal(err)
		}
		realDir := filepath.Join(home, ".local", "lib", "antigravity")
		if err := os.MkdirAll(realDir, 0o755); err != nil {
			t.Fatal(err)
		}
		realBin := filepath.Join(realDir, "agy")
		if err := os.WriteFile(realBin, []byte(realAgyScript), 0o755); err != nil {
			t.Fatal(err)
		}

		n := start(t, home)

		// Ordinary interactive check (empty purpose) keeps running under normal HOME and succeeds.
		plainRaw, err := n.raw("launchers.check", map[string]any{"name": "agy"})
		if err != nil {
			t.Fatal(err)
		}
		var plain proto.LauncherCheck
		if err := json.Unmarshal(plainRaw, &plain); err != nil || !plain.OK || plain.Answer != "OK" {
			t.Fatalf("plain interactive check should still pass: %s (err=%v)", plainRaw, err)
		}

		// Background model_run purpose exercises HOME=isoHome and surfaces the wrapper failure.
		bgRaw, err := n.raw("launchers.check", map[string]any{"name": "agy", "purpose": "model_run"})
		if err != nil {
			t.Fatal(err)
		}
		var bg proto.LauncherCheck
		if err := json.Unmarshal(bgRaw, &bg); err != nil {
			t.Fatalf("unmarshal bg check: %v (%s)", err, bgRaw)
		}
		if bg.OK || bg.Agent != agyAgent {
			t.Fatalf("expected model_run check to fail on $HOME wrapper, got %+v", bg)
		}
		for _, want := range []string{"executable not found under isolated HOME", "overrides HOME", "$0"} {
			if !strings.Contains(bg.Error, want) {
				t.Errorf("model_run check error missing %q: %s", want, bg.Error)
			}
		}

		// Fixing the wrapper to use a $0-relative path makes the model_run check pass.
		wrapperPath := filepath.Join(home, "bin", "agy")
		fixedWrapper := "#!/bin/sh\nDIR=$(CDPATH= cd -- \"$(dirname -- \"$0\")/..\" && pwd)\nexec \"$DIR/.local/lib/antigravity/agy\" \"$@\"\n"
		if err := os.WriteFile(wrapperPath, []byte(fixedWrapper), 0o755); err != nil {
			t.Fatal(err)
		}
		fixedRaw, err := n.raw("launchers.check", map[string]any{"name": "agy", "purpose": "model_run"})
		if err != nil {
			t.Fatal(err)
		}
		var fixed proto.LauncherCheck
		if err := json.Unmarshal(fixedRaw, &fixed); err != nil || !fixed.OK || fixed.Answer != "OK" || fixed.Model != "gemini-test" {
			t.Fatalf("fixed wrapper should pass model_run check: %s (err=%v)", fixedRaw, err)
		}
	})

	t.Run("builtin_companion_runtime_does_not_mask_wrapper_failure_for_model_run", func(t *testing.T) {
		home := launchKeyHome(t)
		agyCfgDir := filepath.Join(home, ".gemini", "antigravity-cli")
		if err := os.MkdirAll(agyCfgDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(agyCfgDir, "antigravity-oauth-token"), []byte("test-token"), 0o600); err != nil {
			t.Fatal(err)
		}
		wrapper := filepath.Join(mkdir(t, filepath.Join(home, "bin")), "agy")
		if err := os.WriteFile(wrapper, []byte("#!/bin/sh\nexec \"$HOME/.local/lib/antigravity/agy\" \"$@\"\n"), 0o755); err != nil {
			t.Fatal(err)
		}

		n := startCompanion(t, home, wrapper)
		// Plain check goes through the companion runtime and reports OK.
		plainRaw, err := n.raw("launchers.check", map[string]any{"name": "agy"})
		if err != nil {
			t.Fatal(err)
		}
		var plain proto.LauncherCheck
		if err := json.Unmarshal(plainRaw, &plain); err != nil || !plain.OK || plain.Answer != "runtime-ok" {
			t.Fatalf("plain check should keep using runtime probe: %s (err=%v)", plainRaw, err)
		}

		// model_run check probes via the isolated run and catches the $HOME wrapper failure.
		bgRaw, err := n.raw("launchers.check", map[string]any{"name": "agy", "purpose": "model_run"})
		if err != nil {
			t.Fatal(err)
		}
		var bg proto.LauncherCheck
		if err := json.Unmarshal(bgRaw, &bg); err != nil {
			t.Fatalf("unmarshal bg check: %v (%s)", err, bgRaw)
		}
		if bg.OK || !strings.Contains(bg.Error, "executable not found under isolated HOME") {
			t.Fatalf("expected isolated model_run failure under builtin companion, got %+v", bg)
		}
	})
}

// Register through the resident bridge so the instance and executable are
// the ones the node supervised. An externally registered runtime cannot
// stand in for the built-in companion on the model.run path.
func startCompanion(t *testing.T, home, wrapper string) *fixture {
	t.Helper()
	bin := filepath.Dir(wrapper)
	for _, program := range []string{"node", "zsh"} {
		path, err := exec.LookPath(program)
		if err != nil {
			t.Fatal(err)
		}
		mustNoErr(t, os.Symlink(path, filepath.Join(bin, program)))
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	root := filepath.Join(home, "packages")
	dir := filepath.Join(root, "persona-antigravity-runtime", "antigravity")
	writeFile(t, filepath.Join(dir, "package.json"), `{"type":"module","version":"0.1.0"}`)
	writeFile(t, filepath.Join(dir, "companion.mjs"), `import { createConnection } from "node:net"
import { createInterface } from "node:readline"
const arg = key => process.argv[process.argv.indexOf("--" + key) + 1]
const socket = createConnection(arg("socket"))
const send = obj => socket.write(JSON.stringify(obj) + "\n")
socket.on("connect", () => send({ id:"hello", method:"runtime.hello", params:{
  runtime:"agy", agent:"agy", launcher:"agy", instance:arg("instance"), caps:{ start:true, check:true }
}}))
createInterface({input:socket}).on("line", line => {
  const {id,method,result} = JSON.parse(line)
  if (id === "hello" && result) createConnection(process.env.TEST_LAUNCHER_COMPANION).end()
  if (id && method) send({id,result:method === "launchers.check" ? {ok:true,agent:"agy",answer:"runtime-ok"} : {}})
})
socket.on("close",()=>process.exit(0))
`)
	t.Setenv(runtimepkg.OverrideEnv, root)
	signal := filepath.Join(home, "ready.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: signal, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	t.Setenv("TEST_LAUNCHER_COMPANION", signal)
	n := start(t, home)
	n.call("node.info", struct{}{}, nil)
	arrange(t, []proto.Launcher{{Name: "agy", Agent: "agy", RuntimeFallback: true}}, nil, nil)
	mustNoErr(t, listener.SetDeadline(time.Now().Add(20*time.Second)))
	conn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	return n
}
