//go:build !windows

package launchers

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	mprobe "github.com/nwverse/persona/server/internal/node/machineops/probe"
	"github.com/nwverse/persona/server/internal/osproc"
	"github.com/nwverse/persona/server/internal/proto"
	"golang.org/x/sys/unix"
)

// isolatedZshHome creates a temporary HOME/ZDOTDIR with only zsh and extraBins symlinked on PATH.
func isolatedZshHome(t *testing.T, extraBins ...string) (home, rc string) {
	t.Helper()
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("no zsh")
	}
	home = t.TempDir()
	bin := filepath.Join(home, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(zsh, filepath.Join(bin, "zsh")); err != nil {
		t.Fatal(err)
	}
	for _, name := range extraBins {
		p, err := exec.LookPath(name)
		if err != nil {
			t.Skip("no " + name)
		}
		if err := os.Symlink(p, filepath.Join(bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("ZDOTDIR", home)
	t.Setenv("SHELL", zsh)
	t.Setenv("PATH", bin)
	return home, filepath.Join(home, ".zshrc")
}

// A startup file can leave a worker running in the shell's own process group (Powerlevel10k's gitstatus does, #42682).
// Every read-only one-shot command starts in a session of its own, never the node's, and leaves nobody in it.
func TestReadOnlyCommandsLeaveNothingRunning(t *testing.T) {
	home := zshHome(t)
	emptyLauncherCache(t)
	n := testConfig(home, t.TempDir())
	started, bin := filepath.Join(home, "started"), t.TempDir()
	leave := "sleep 300 >/dev/null 2>&1 &\necho $! $(cut -d' ' -f5,6 /proc/$$/stat 2>/dev/null || ps -o pgid= -o sess= -p $$) >> " + osproc.ShellQuote(started) + "\n"
	writeFile(t, filepath.Join(home, ".zshrc"), leave+"mine() { claude; }\n")
	if err := os.WriteFile(filepath.Join(bin, "cursor-agent"), []byte("#!/bin/sh\n"+leave), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("CURSOR_API_KEY", "")
	ownSession, _ := unix.Getsid(0)
	for name, run := range map[string]func(context.Context){
		"launcher definition": func(ctx context.Context) { _, _ = n.Definition(ctx, "mine") },
		"shell environment": func(ctx context.Context) {
			_, _ = mprobe.ShellEnvProbe(ctx, func(ctx context.Context, script string) (string, error) {
				out, err := runTestShell(ctx, script)
				return string(out), err
			})
		},
		"launcher probe": func(ctx context.Context) { _, _ = n.Probe(ctx, "mine") },
		"launcher list":  func(ctx context.Context) { _, _ = testShell.Scan(ctx) },
		"cursor sign-in": func(ctx context.Context) { n.CursorNativeNotLoggedIn(ctx) },
	} {
		t.Run(name, func(t *testing.T) {
			_ = os.Remove(started)
			run(t.Context())
			b, _ := os.ReadFile(started)
			for line := range strings.SplitSeq(strings.TrimSpace(string(b)), "\n") {
				var worker, group, session int
				if _, err := fmt.Sscan(line, &worker, &group, &session); err != nil {
					t.Fatalf("started %q: %v", b, err)
				}
				if group == syscall.Getpgrp() || (runtime.GOOS == "linux" && session == ownSession) {
					t.Errorf("ran in the node's own group %d, session %d", group, session)
				}
				if osproc.Alive(worker) {
					_ = osproc.Kill(worker)
					t.Errorf("left process %d of group %d running", worker, group)
				}
			}
		})
	}
}

func killPidFileAtCleanup(t *testing.T, pidFile string) {
	t.Cleanup(func() {
		if b, err := os.ReadFile(pidFile); err == nil {
			if pid, _ := strconv.Atoi(strings.TrimSpace(string(b))); pid > 0 {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	})
}

// A ~/.zshrc that leaves something running in the background, holding the shell's output open (#10952): the launcher
// list comes back once the shell is done, not when that child is (the hub gives up on the computer after 30 s, and
// every ask after it waited behind this one), and it is cached for the next ask within the minute.
func TestLaunchersDoNotWaitForWhatTheRcFileLeavesRunning(t *testing.T) {
	emptyLauncherCache(t)
	home := zshHome(t)
	pidFile := filepath.Join(home, "pid")
	if err := os.WriteFile(filepath.Join(home, ".zshrc"), []byte("sleep 300 &\necho $! > "+pidFile+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	killPidFileAtCleanup(t, pidFile)

	type answer struct {
		list []proto.Launcher
		err  error
	}
	ask := func() (answer, time.Duration) {
		t.Helper()
		began := time.Now()
		done := make(chan answer, 1)
		go func() {
			ls, err := testShell.List(context.Background())
			done <- answer{ls, err}
		}()
		select {
		case a := <-done:
			return a, time.Since(began)
		case <-time.After(15 * time.Second):
			t.Fatal("the launcher list still waits for the rc file's background child after 15 s")
			return answer{}, 0
		}
	}
	a, took := ask()
	t.Logf("first ask: %d launchers in %v (error %v)", len(a.list), took, a.err)
	if a.err != nil || len(a.list) == 0 {
		t.Fatalf("launchers %v, error %v; want the list (nothing at all: plain claude)", a.list, a.err)
	}
	if took > 10*time.Second {
		t.Errorf("first ask took %v, want within ~3 s of the shell finishing", took)
	}
	if again, took := ask(); took > time.Second || len(again.list) != len(a.list) {
		t.Errorf("second ask: %d launchers in %v, want the cached %d at once", len(again.list), took, len(a.list))
	}
}

func TestLaunchersRefreshReplacesTheCachedList(t *testing.T) {
	emptyLauncherCache(t)
	_, rc := isolatedZshHome(t)
	if err := os.WriteFile(rc, []byte("alias custom-a='claude'\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	first, err := testShell.List(context.Background())
	if err != nil || byName(first)["custom-a"].Name != "custom-a" {
		t.Fatalf("initial discovery: %v, %v", first, err)
	}
	if err := os.WriteFile(rc, []byte("alias custom-b='claude'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cached, err := testShell.List(context.Background())
	if err != nil || !slices.Equal(cached, first) {
		t.Fatalf("ordinary read did not use the cache: %v, %v", cached, err)
	}
	refreshed, err := testShell.List(context.Background(), true)
	if names := byName(refreshed); err != nil || names["custom-b"].Name != "custom-b" || names["custom-a"].Name != "" {
		t.Fatalf("refresh did not replace discovery: %v, %v", refreshed, err)
	}
	cached, err = testShell.List(context.Background())
	if err != nil || !slices.Equal(cached, refreshed) {
		t.Fatalf("refreshed list was not cached: %v, %v", cached, err)
	}
}

func TestLaunchersRejectUnframedDiscovery(t *testing.T) {
	for _, exit := range []string{"0", "7"} {
		t.Run("exit-"+exit, func(t *testing.T) {
			saveAndRestoreNodeLauncherState(t)
			_, rc := isolatedZshHome(t)
			// Exiting from the rc file prevents launcherScript from printing even its begin marker.
			if err := os.WriteFile(rc, []byte("print -r -- unframed\nexit "+exit+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			tkSetDiscoveryLoaded(true)
			tkSetDiscoveryList([]proto.Launcher{{Name: "custom-a"}})

			got, err := testShell.List(context.Background(), true)
			if err == nil || got != nil {
				t.Fatalf("unframed discovery was published: %v, %v", got, err)
			}
			cached := mprobe.DefaultDiscovery.List()
			if len(cached) != 1 || cached[0].Name != "custom-a" {
				t.Fatalf("failed discovery replaced the cache: %v", cached)
			}
		})
	}
}

func TestLaunchersCanceledQueuedRefreshDoesNotStartAnotherShell(t *testing.T) {
	emptyLauncherCache(t)
	home, rcPath := isolatedZshHome(t, "sleep")
	started, release := filepath.Join(home, "discovery-started"), filepath.Join(home, "discovery-release")
	starts := filepath.Join(home, "discovery-starts")
	rc := "print -r -- started > \"$HOME/discovery-started\"\nprint -r -- start >> \"$HOME/discovery-starts\"\n" +
		"while [[ ! -f \"$HOME/discovery-release\" ]]; do sleep 0.02; done\nprint -r -- done > \"$HOME/discovery-done\"\nexit 7\n"
	if err := os.WriteFile(rcPath, []byte(rc), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.WriteFile(release, []byte("release\n"), 0o600)
		if _, err := os.Stat(started); err != nil {
			return
		}
		// Wait for the shell before HOME is removed so it does not spin until timeout.
		waitFor(t, "the first discovery's shell to end", func() bool { _, err := os.Stat(filepath.Join(home, "discovery-done")); return err == nil })
	})

	firstDone := make(chan error, 1)
	firstCtx, cancelFirst := context.WithCancel(context.Background())
	defer cancelFirst()
	go func() {
		_, err := testShell.List(firstCtx, true)
		firstDone <- err
	}()
	waitFor(t, "the first discovery to start", func() bool {
		if _, err := os.Stat(started); err == nil {
			return true
		} else if !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return false
	})
	cancelFirst() // this discovery still finishes, but fails without publishing a generation
	secondCtx, cancelSecond := context.WithCancel(context.Background())
	queued := make(chan struct{})

	secondDone := make(chan error, 1)
	go func() {
		_, err := mprobe.DefaultDiscovery.Refresh(secondCtx, true, testShell.Discover, RCStamp, func() { close(queued) })
		secondDone <- err
	}()
	select {
	case <-queued:
	case <-time.After(5 * time.Second):
		t.Fatal("the second refresh did not queue for discovery")
	}
	cancelSecond()
	if err := <-firstDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled first discovery err = %v, want context.Canceled", err)
	}
	select {
	case err := <-secondDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled queued refresh started another discovery: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("canceled queued refresh did not return")
	}
	if err := os.WriteFile(release, []byte("release\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := os.ReadFile(starts)
	if err != nil || string(out) != "start\n" {
		t.Fatalf("shell starts = %q, %v; want only the first discovery", out, err)
	}
}
