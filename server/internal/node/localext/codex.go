package localext

import (
	"context"
	"io"
	"os"
	"os/exec"
	"runtime"
	"time"

	"github.com/nwverse/persona/server/internal/assistantskills"
	"github.com/nwverse/persona/server/internal/node/agentexec/codex/codexstart"
	"github.com/nwverse/persona/server/internal/node/agentexec/termhost/hostproc"
	"github.com/nwverse/persona/server/internal/osproc"
)

// HasLiveCodex reports whether the running process owns this launch environment.
func (f facts) HasLiveCodex(launcher, cwd string) bool {
	return f.CodexLive && f.CodexLauncher == launcher && f.CodexCwd == cwd && f.CodexCaller != nil
}

// codexCatalog queries the selected live Codex process or probes the launcher
// app-server.
func codexCatalog(ctx context.Context, in request, f facts) ([]assistantskills.Entry, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var out CodexSkillList
	cwd := f.RealCwd
	if cwd == "" {
		cwd = in.Cwd
	}
	params := map[string]any{"cwds": []string{cwd}, "forceReload": true}
	if f.HasLiveCodex(in.Launcher, in.Cwd) {
		if err := f.CodexCaller.Call(ctx, "skills/list", params, &out); err != nil {
			return nil, false, err
		}
	} else if err := probeCodexSkills(ctx, f, cwd, params, &out); err != nil {
		return nil, false, err
	}
	return CodexSkillEntries(cwd, f.Home, out)
}

// probeCodexSkills initializes the selected launcher's app-server without
// opening a thread or running a model. It preserves wrapper CODEX_HOME/config/
// profile flags instead of guessing roots from the node's HOME.
func probeCodexSkills(ctx context.Context, f facts, cwd string, params map[string]any, out *CodexSkillList) error {
	if f.ShellError != nil {
		return f.ShellError
	}
	shell := f.Shell
	command := f.LauncherCommand
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = hostproc.ShellCLICommand(ctx, shell, command+" app-server", nil, func(string) string { return f.ShellFlag })
	} else {
		cmd = exec.CommandContext(ctx, shell, f.ShellFlag, codexShell(command), "persona")
	}
	cmd.Dir, cmd.Env = cwd, os.Environ()
	cmd.SysProcAttr = osproc.SessionGroupAttr()
	cmd.Cancel = func() error { return osproc.StopGroup(cmd.Process.Pid, true) }
	cmd.WaitDelay = time.Second
	cmd.Stderr = io.Discard // a shell environment can contain private configuration; never publish its diagnostics
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	defer func() {
		stdin.Close()
		_ = osproc.StopGroup(cmd.Process.Pid, true)
		_ = cmd.Wait()
	}()
	return QueryCodexSkills(stdin, stdout, cwd, params, out)
}

func codexShell(launcher string) string { return codexstart.CodexShell(launcher, "app-server") }
