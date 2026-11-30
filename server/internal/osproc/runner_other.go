//go:build !linux && !windows

package osproc

import "os/exec"

// RunnerCommand prepares a runner in a new session, independent of its launcher.
func RunnerCommand(binary string, args []string, id string) *exec.Cmd {
	cmd := exec.Command(binary, args...)
	cmd.SysProcAttr = DetachedAttr()
	return cmd
}
