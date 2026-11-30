package osproc

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// RunnerCommand prepares a runner outside the supervisor's Job and console.
// The enclosing Job must allow explicit breakaway; a failure to break away is
// returned by Start rather than silently retaining the supervisor's lifetime.
func RunnerCommand(binary string, args []string, id string) *exec.Cmd {
	cmd := exec.Command(binary, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_BREAKAWAY_FROM_JOB | windows.DETACHED_PROCESS | windows.CREATE_NO_WINDOW}
	return cmd
}
