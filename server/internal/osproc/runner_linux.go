package osproc

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// RunnerCommand prepares a runner outside the node's service lifetime. A user
// scope escapes the node's cgroup; without a user manager, a new session is the
// best available fallback. The caller owns starting and waiting for the command.
func RunnerCommand(binary string, args []string, id string) *exec.Cmd {
	if run, err := exec.LookPath("systemd-run"); err == nil && runnerUserManagerAvailable() {
		argv := []string{"--user", "--scope", "--unit=" + runnerUnit(id), "--", binary}
		cmd := exec.Command(run, append(argv, args...)...)
		cmd.SysProcAttr = DetachedAttr()
		return cmd
	}
	cmd := exec.Command(binary, args...)
	cmd.SysProcAttr = DetachedAttr()
	return cmd
}

func runnerUserManagerAvailable() bool {
	// Looking up systemd-run alone does not prove a user bus/manager exists (for
	// example, on WSL or in containers). Bound the bus probe on broken setups.
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "systemctl", "--user", "show-environment").Run() == nil
}

func runnerUnit(id string) string {
	safe := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			return r
		}
		return '-'
	}, id)
	if len(safe) > 160 {
		safe = safe[:160]
	}
	// Keep distinct IDs distinct even when sanitizing or truncating loses bytes.
	sum := sha256.Sum256([]byte(id))
	return fmt.Sprintf("persona-runner-%s-%x", safe, sum[:8])
}
