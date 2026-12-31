//go:build !windows

package node

import "os/exec"

var desktopClaudeCLI = func() (string, error) { return agentPrograms.Lookup("claude", localShell, bundledCodexCLI) }

func desktopClaudeProgram(path string) (string, []string, error) { return path, nil, nil }

func prepareDesktopChild(cmd *exec.Cmd) {}
