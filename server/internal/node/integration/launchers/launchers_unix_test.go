//go:build !windows

package launchers

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/node/agentexec/claude/desktop"
	"github.com/nwverse/persona/server/internal/node/machineops/launchers"
	mprobe "github.com/nwverse/persona/server/internal/node/machineops/probe"
	"github.com/nwverse/persona/server/internal/osproc"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestLaunchersListShellDiscoveryErrorWithRuntimeOnlyWhenForced(t *testing.T) {
	home := launchKeyHome(t)
	n := start(t, home)
	n.runtime(dshHello(), nil)
	t.Setenv("HOME", home)
	t.Setenv("SHELL", "bash")
	t.Setenv("PATH", home) // neither zsh nor bash can be found, so shell discovery fails immediately
	arrange(t, nil, nil, nil)
	mprobe.DefaultDiscovery.Invalidate()
	for _, cacheOnly := range []bool{false, true} {
		if _, err := n.raw("launchers.list", map[string]any{"refresh": true, "cache_only": cacheOnly}); err == nil {
			t.Fatalf("cache_only=%v: forced shell discovery should report its failure", cacheOnly)
		}
		raw, err := n.raw("launchers.list", map[string]any{"cache_only": cacheOnly})
		if err != nil {
			t.Fatalf("cache_only=%v: picker lost its independently usable runtime: %v", cacheOnly, err)
		}
		var listed struct {
			Launchers []proto.Launcher `json:"launchers"`
			Partial   bool             `json:"partial"`
		}
		if err := json.Unmarshal(raw, &listed); err != nil {
			t.Fatal(err)
		}
		if _, ok := byName(listed.Launchers)["dsh"]; !ok || !listed.Partial {
			t.Fatalf("cache_only=%v: got partial=%v, want dsh with partial=true: %s", cacheOnly, listed.Partial, raw)
		}
	}
}

func dshHello() map[string]any {
	return map[string]any{"runtime": "dsh", "name": "DSH", "version": "test", "launcher": "dsh", "launcher_model": "DeepSeek",
		"caps": map[string]any{"start": true, "send": true, "interrupt": true, "rename": true}}
}

func TestLaunchersQueuedRefreshUsesDiscoveryCompletedWhileWaiting(t *testing.T) {
	home := launchKeyHome(t)
	rc := filepath.Join(home, ".zshrc")
	n, sh := discoveryNode(t, home)
	if err := os.WriteFile(rc, []byte("alias custom-a='claude'\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := sh.List(context.Background()); err != nil {
		t.Fatal(err)
	}
	discoveryOffset.Add(int64(mprobe.DiscoveryListTTL + time.Minute))
	ready, release := filepath.Join(home, "discovery-started"), filepath.Join(home, "discovery-release")
	gated := "alias custom-b='claude'\nprint -r -- started > \"$HOME/discovery-started\"\n" +
		"while [[ ! -f \"$HOME/discovery-release\" ]]; do sleep 0.02; done\n"
	if err := os.WriteFile(rc, []byte(gated), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.WriteFile(release, []byte("release\n"), 0o600) })
	type answer struct {
		list []proto.Launcher
		err  error
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	firstDone := make(chan answer, 1)
	go func() {
		list, err := sh.List(ctx, true)
		firstDone <- answer{list: list, err: err}
	}()
	if err := waitForScan(t.Context(), ready); err != nil {
		t.Fatal(err)
	}
	// A cache-only request must avoid desktop executable discovery as well as launcher discovery.
	desktopDir := t.TempDir()
	t.Cleanup(desktop.OverrideDirsForTest(func(string) []string { return []string{desktopDir} }))
	if err := os.MkdirAll(filepath.Join(desktopDir, "claude-code-sessions"), 0o700); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PERSONA_NODEJS", "")
	snapshotDone := make(chan answer, 1)
	go func() {
		raw, err := n.raw("launchers.list", map[string]bool{"cache_only": true})
		var listed struct {
			Launchers []proto.Launcher `json:"launchers"`
		}
		if err == nil {
			err = json.Unmarshal(raw, &listed)
		}
		snapshotDone <- answer{list: listed.Launchers, err: err}
	}()
	select {
	case got := <-snapshotDone:
		names := byName(got.list)
		if got.err != nil || names["custom-a"].Name != "custom-a" || names["claude-desktop"].Name != "" {
			t.Errorf("snapshot during refresh = %v, %v; want the previous shell launchers", got.list, got.err)
		}
	case <-time.After(time.Second):
		t.Error("snapshot waited for the unfinished discovery")
	}
	cancel() // The RPC caller may give up; node discovery deliberately finishes and publishes its result.
	if err := os.WriteFile(rc, []byte("alias custom-c='claude'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	secondDone := make(chan answer, 1)
	queued := make(chan struct{})

	go func() {
		list, err := mprobe.DefaultDiscovery.Refresh(context.Background(), true, sh.Discover, launchers.RCStamp, func() { close(queued) })
		secondDone <- answer{list: list, err: err}
	}()
	// Keep the first shell blocked until the queued refresh has recorded the old generation and joined the shared scan.
	select {
	case <-queued:
	case <-time.After(5 * time.Second):
		t.Fatal("the second refresh did not queue for discovery")
	}
	if err := os.WriteFile(release, []byte("release\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-firstDone:
		if !errors.Is(got.err, context.Canceled) {
			t.Fatalf("canceled first discovery = %v, %v; want context.Canceled", got.list, got.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("canceled first discovery did not return")
	}
	// The queued forced refresh arrived after custom-c was written and scan #1 had already started,
	// so it must run a new discovery after scan #1 finishes and observe custom-c.
	select {
	case got := <-secondDone:
		if names := byName(got.list); got.err != nil || names["custom-c"].Name != "custom-c" || names["custom-b"].Name != "" {
			t.Fatalf("queued refresh = %v, %v; want custom-c from a scan started after refresh arrived", got.list, got.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("queued refresh did not finish")
	}
}

// A read of the login shell that ends before the script runs (a slow rc file cut off by the cap, an rc file that exits)
// prints only what the rc files print on the way. That is no launcher list: an ordinary read keeps the last one instead
// of plain claude alone for a minute (#11580); with no list yet, the read is an error. Forced recovery reads are covered
// separately above and must return the error even when an older list exists.
func TestLaunchersKeepTheLastListWhenTheShellEndsBeforeListing(t *testing.T) {
	home := launchKeyHome(t)
	n, sh := discoveryNode(t, home)
	rc := filepath.Join(home, ".zshrc")
	write := func(defs string) {
		t.Helper()
		if err := os.WriteFile(rc, []byte(defs), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	ctx := context.Background()
	ending := "echo 'Welcome back'\nexit 1\n"

	for _, defs := range []string{ending, "_claude_launchers() { echo 'Starting discovery'; exit 0; }\n"} {
		write(defs)
		if ls, err := sh.List(ctx); err == nil {
			t.Fatalf("no list yet and the shell ended before completing the list: launchers %v, want an error", ls)
		}
	}

	write("_claude_launchers() { printf '%-26s%-40s%s\\n' mycc - demo-model; }\n")
	ls, err := sh.List(ctx)
	if err != nil || !slices.ContainsFunc(ls, func(l proto.Launcher) bool { return l.Name == "mycc" }) {
		t.Fatalf("launchers %v, error %v; want mycc", ls, err)
	}

	sh.Invalidate()
	write(ending)
	ls, err = sh.List(ctx)
	if err != nil || !slices.ContainsFunc(ls, func(l proto.Launcher) bool { return l.Name == "mycc" }) {
		t.Fatalf("after a read that ended before listing: launchers %v, error %v; want the last list with mycc", ls, err)
	}
	if _, err := n.raw("launchers.probe", map[string]string{"name": "mycc"}); err != nil {
		t.Error("mycc is unknown after a read that ended before listing; want it still known")
	}

	write("alias recovered='claude --model new-model'\n")
	if got := (listedLaunchers{Launchers: n.list(false)}).names(); !slices.Contains(got, "mycc/") || slices.Contains(got, "recovered/zshrc") {
		t.Fatalf("ordinary launcher list after fallback = %v, want cached mycc", got)
	}
	raw, err := n.raw("launchers.list", map[string]bool{"refresh": true})
	if err != nil {
		t.Fatal(err)
	}
	var refreshed listedLaunchers
	if err := json.Unmarshal(raw, &refreshed); err != nil {
		t.Fatal(err)
	}
	if got := refreshed.names(); !slices.Contains(got, "recovered/zshrc") || slices.Contains(got, "mycc/") || strings.Contains(string(raw), `"partial"`) {
		t.Fatalf("refreshed launcher list = %v (%s), want recovered without mycc or partial", got, raw)
	}
}

type listedLaunchers struct {
	Launchers []proto.Launcher `json:"launchers"`
}

func (l listedLaunchers) names() []string {
	var names []string
	for _, item := range l.Launchers {
		names = append(names, item.Name+"/"+item.Source)
	}
	return names
}

// The shell scanner and the public list RPC share one cache. Only the scanner needs
// a controlled login shell so the test can observe when a second refresh joins.
func discoveryNode(t *testing.T, home string) (*fixture, *launchers.Shell) {
	t.Helper()
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("no zsh")
	}
	t.Setenv("SHELL", zsh)
	t.Setenv("PATH", "/usr/bin:/bin")
	n := start(t, home)
	arrange(t, nil, nil, nil)
	sh := launchers.NewShell(func(ctx context.Context, script string, env ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, zsh, "-ic", script)
		cmd.Env = append(cmd.Environ(), env...)
		return osproc.NewOneShot(cmd).Output()
	}, launchers.ProbeTimeout)
	sh.Invalidate()
	return n, sh
}

func waitForScan(ctx context.Context, ready string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ticks := time.NewTicker(20 * time.Millisecond)
	defer ticks.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticks.C:
			if _, err := os.Stat(ready); !os.IsNotExist(err) {
				return err
			}
		}
	}
}
