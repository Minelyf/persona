package launchers

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/node/machineops"
	mprobe "github.com/nwverse/persona/server/internal/node/machineops/probe"
	"github.com/nwverse/persona/server/internal/node/workspace"
	"github.com/nwverse/persona/server/internal/nodeclient"
	"github.com/nwverse/persona/server/internal/osproc"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/testkit/fakeexe"
)

// discoveryFixture is what the discovery owner of the test binary holds. The arranged scan reaches the owner through the
// real Refresh, and its clock only moves forward (tkAgeDiscovery), so a list expires the way it does in production.
type discoveryFixture struct {
	arrangedDiscovery
	owner *mprobe.Discovery
	inUse bool

	mu     sync.Mutex
	offset time.Duration
	zero   bool
}

type arrangedDiscovery struct {
	loaded                           bool // false: the list is there, but no read has completed
	list                             []proto.Launcher
	settings, scripts                map[string]string
	codex                            map[string][]string
	codexAliases                     map[string]bool
	codexBin, codexScript, shellPath string
	agyBin                           string
	agyEnvs                          map[string]map[string]string
}

func (a arrangedDiscovery) scan(context.Context) (mprobe.DiscoveryScan, error) {
	return mprobe.NewDiscoveryScan(a.list, a.settings, a.scripts).WithCodex(a.codex, a.codexAliases).
		WithCodexPaths(a.codexBin, a.codexScript, a.shellPath).WithAgy(a.agyBin, a.agyEnvs), nil
}

// testDiscovery stays the same owner for every test: goroutines a test leaves behind still read mprobe.DefaultDiscovery.
var testDiscovery = func() *discoveryFixture {
	f := &discoveryFixture{}
	f.owner = mprobe.NewDiscovery(f.now)
	mprobe.DefaultDiscovery = f.owner
	return f
}()

// useTestDiscovery lets the test arrange the discovery, starting from what an enclosing fixture arranged, and puts that
// back after it.
func useTestDiscovery(t *testing.T) {
	t.Helper()
	f := testDiscovery
	arranged, inUse := f.arrangedDiscovery, f.inUse
	f.inUse = true
	f.publish()
	t.Cleanup(func() {
		f.arrangedDiscovery, f.inUse = arranged, inUse
		f.publish()
	})
}

func (f *discoveryFixture) now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.zero {
		return time.Time{}
	}
	return time.Now().Add(f.offset)
}

func (f *discoveryFixture) setZero(zero bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.zero = zero
}

func (f *discoveryFixture) publish() {
	f.setZero(!f.loaded)
	defer f.setZero(false)
	_, _ = f.owner.Refresh(context.Background(), true, f.scan, RCStamp, nil)
}

func arrangeDiscovery(change func(f *arrangedDiscovery)) {
	if !testDiscovery.inUse {
		panic("call useTestDiscovery(t) before arranging the discovery")
	}
	change(&testDiscovery.arrangedDiscovery)
	testDiscovery.publish()
}

func tkSetDiscoveryLoaded(loaded bool) {
	arrangeDiscovery(func(f *arrangedDiscovery) { f.loaded = loaded })
}

func tkSetDiscoveryList(list []proto.Launcher) {
	arrangeDiscovery(func(f *arrangedDiscovery) { f.list = list })
}

func tkSetDiscoverySettings(settings map[string]string) {
	arrangeDiscovery(func(f *arrangedDiscovery) { f.settings = settings })
}

func tkSetDiscoveryScripts(scripts map[string]string) {
	arrangeDiscovery(func(f *arrangedDiscovery) { f.scripts = scripts })
}

// tkAgeDiscovery lets d go by since the last read.
func tkAgeDiscovery(d time.Duration) {
	testDiscovery.mu.Lock()
	defer testDiscovery.mu.Unlock()
	testDiscovery.offset += d
}

func tkInvalidated() uint64 {
	_, invalidated := mprobe.DefaultDiscovery.Counters()
	return invalidated
}

var testShell = NewShell(runTestShell, ProbeTimeout)

func runTestShell(ctx context.Context, script string, env ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "zsh", "-ic", script)
	cmd.Env = append(cmd.Environ(), env...)
	return osproc.NewOneShot(cmd).Output()
}

func saveAndRestoreNodeLauncherState(t *testing.T) {
	t.Helper()
	oldPath, oldShell := os.Getenv("PATH"), testShell
	workspace.NodePath.Reset(oldPath)
	useTestDiscovery(t)
	testShell = NewShell(runTestShell, ProbeTimeout)
	t.Cleanup(func() {
		testShell = oldShell
		_ = os.Setenv("PATH", oldPath)
		workspace.NodePath = &workspace.ToolPath{}
	})
}

func testConfig(home, dir string) Config {
	return NewConfig(home, dir, "personad", nodeclient.ClaudeDir(home), machineops.NewManagedLaunchers(), new(atomic.Pointer[string]), nil, testShell)
}

func (n Config) testEnv(name string) map[string]any {
	l, _ := n.managed.Launcher(name)
	return n.Environment(l, name)
}

const fixedBins = ":/opt/homebrew/bin:/usr/local/bin"

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func hookCommands(t *testing.T, s map[string]any, event string) []string {
	t.Helper()
	hooks, _ := s["hooks"].(map[string]any)
	list, _ := hooks[event].([]any)
	var out []string
	for _, m := range list {
		for _, h := range m.(map[string]any)["hooks"].([]any) {
			out = append(out, h.(map[string]any)["command"].(string))
		}
	}
	return out
}

func permIs(fi os.FileInfo, want os.FileMode) bool {
	return !osproc.PosixFileMode || fi.Mode().Perm() == want
}

func readSettings(t *testing.T, path string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func mkdir(t *testing.T, p string) string {
	t.Helper()
	if err := os.MkdirAll(p, 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

func withLauncherSettings(t *testing.T, settings map[string]string) {
	t.Helper()
	useTestDiscovery(t)
	tkSetDiscoverySettings(settings)
	tkSetDiscoveryLoaded(true)
}

func asNode(t *testing.T, defs, script string) string {
	t.Helper()
	return asNodeIn(t, t.TempDir(), defs, script)
}

func asNodeIn(t *testing.T, dir, defs, script string) string {
	t.Helper()
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("no zsh")
	}
	if err := os.WriteFile(filepath.Join(dir, ".zshrc"), []byte(defs), 0o600); err != nil {
		t.Fatal(err)
	}
	script = strings.ReplaceAll(script, fixedBins, "")
	cmd := exec.CommandContext(context.Background(), zsh, "-ic", script)
	cmd.Env = []string{"HOME=" + dir, "ZDOTDIR=" + dir, "PATH=" + fixturePath(t), "USER=tester", "TERM=dumb"}
	out, err := cmd.Output()
	if err != nil && len(out) == 0 {
		t.Fatalf("zsh: %v", err)
	}
	return string(out)
}

func asBash(t *testing.T, defs, script string) string {
	t.Helper()
	return asBashIn(t, t.TempDir(), defs, script)
}

func asBashIn(t *testing.T, dir, defs, script string) string {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	if err := os.WriteFile(filepath.Join(dir, ".bashrc"), []byte(defs), 0o600); err != nil {
		t.Fatal(err)
	}
	script = strings.ReplaceAll(script, fixedBins, "")
	cmd := exec.CommandContext(context.Background(), bash, "-ic", script)
	cmd.Env = []string{"HOME=" + dir, "PATH=" + fixturePath(t), "USER=tester", "TERM=dumb"}
	out, err := cmd.Output()
	if err != nil && len(out) == 0 {
		t.Fatalf("bash: %v", err)
	}
	return string(out)
}

func skipPOSIXOnWindows(t testing.TB, what string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skipf("%s: macOS and Linux only, a Windows node runs PowerShell (#32726)", what)
	}
}

func byName(list []proto.Launcher) map[string]proto.Launcher {
	m := map[string]proto.Launcher{}
	for _, l := range list {
		m[l.Name] = l
	}
	return m
}

func withoutInstalledWorkAgents(list []proto.Launcher) []proto.Launcher {
	out := make([]proto.Launcher, 0, len(list))
	for _, l := range list {
		if l.Name == "pi" || l.Name == "cursor" || l.Name == "agy" || l.Name == AgyRemoteCLILauncher {
			continue
		}
		out = append(out, l)
	}
	return out
}

func listFrom(t *testing.T, defs string) []proto.Launcher {
	t.Helper()
	list, _, _, _ := testShell.Merge(asNode(t, defs, ListScript))
	return withoutInstalledWorkAgents(list)
}

func zshHome(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("zsh"); err != nil || runtime.GOOS == "windows" {
		t.Skip("uses zsh on Unix")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ZDOTDIR", home)
	t.Setenv("SHELL", "/bin/zsh")
	return home
}

func writeExecutable(t *testing.T, path, body string) string {
	t.Helper()
	if strings.HasPrefix(body, "#!") {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		return fakeexe.Write(t, path, body)
	}
	writeFile(t, path, body)
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// Keep system-wide CLI installs out of the shell. The fixtures only need
// basic utilities in addition to the programs installed under their HOME.
func fixturePath(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"cat", "env", "sed", "tr", "dirname", "readlink", "head", "grep", "awk"} {
		if err := os.Symlink("/usr/bin/"+name, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}
