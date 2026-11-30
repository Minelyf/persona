//go:build !windows

package osproc

import (
	"os"
	"testing"

	"golang.org/x/sys/unix"
)

func TestRunnerNewSession(t *testing.T) {
	if os.Getenv("PERSONA_TEST_RUNNER_SESSION") == "1" {
		sid, err := unix.Getsid(0)
		if err != nil || sid != os.Getpid() {
			os.Exit(3)
		}
		os.Exit(0)
	}
	// Force the Linux fallback, which is also the macOS launch path.
	t.Setenv("PATH", t.TempDir())
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := RunnerCommand(binary, []string{"-test.run=^TestRunnerNewSession$"}, "session")
	cmd.Env = append(os.Environ(), "PERSONA_TEST_RUNNER_SESSION=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("session child: %v: %s", err, out)
	}
}
