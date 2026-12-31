package node

import (
	"context"
	"time"

	"github.com/nwverse/persona/server/internal/node/machineops/launchers"
	"github.com/nwverse/persona/server/internal/node/sessionexec/switchflow"
	"github.com/nwverse/persona/server/internal/proto"
)

const managedRestartWait = 2 * time.Minute

func (n *Node) managedLauncherProcess(id string) (pid int, start string) {
	pid, start = n.agentProcessIn(id, nil)
	if pid > 0 && start == "" { // older session files do not record a platform-specific process start
		start = procStartMark(pid)
	}
	return pid, start
}

type managedRestartKey struct{}

// refreshManagedLauncher runs under the session's input lock. It carries no pending switch and cannot consume one.
func (n *Node) refreshManagedLauncher(ctx context.Context, id, pane string) (bool, error) {
	if n.switching().UnderWay(id) {
		return false, nil
	}
	st, had := n.state.Get(id)
	if st.Launcher() != "" {
		if _, ok := n.managed.Catalog(st.Launcher()); !ok {
			return false, nil
		}
	}
	pid, start := n.managedLauncherProcess(id)
	if pid <= 0 || start == "" {
		return false, nil
	}
	env := launchers.ProcessEnv(pid)
	if env == nil {
		return false, nil
	}
	revision := launchers.ReadRevision(env)
	if !revision.Stamped() {
		// A record's launcher alone does not name the process: a bare Claude can resume that conversation too.
		if run, ok := n.claudeDirsOwner().SessionRun(id); !ok || run.RunPID() != pid || run.RunStart() != start || !mcpConfigsHold(run.RunMCPConfig(), n.agentMCPConfig()) {
			return false, nil
		}
	}
	l, ok := revision.Candidate(&n.managed, st.Launcher())
	if !ok {
		return false, nil
	}
	name := l.Name
	pctx, cancel := context.WithTimeout(ctx, switchflow.ProbeWait)
	defer cancel()
	if l.Withheld {
		if n.switchBusy(pctx, id) != "" {
			return false, nil
		}
		var err error
		l, err = n.managed.Ready(pctx, name, n)
		if err != nil {
			return false, refusal(notDelivered, err.Error(), nil)
		}
	}
	config, changed := revision.Change(l, name)
	if !changed {
		return false, nil
	}
	if n.switchBusy(pctx, id) != "" {
		return false, nil
	}

	defer n.books().Switches().Mark(id)()
	flow := n.switching()
	site, err := flow.Site(pctx, id, false, switchflow.SwitchUnsupported)
	if err != nil {
		return false, err
	}
	a := site.Agent()
	cwd := n.switchCwd(id, a)
	if cwd == "" {
		return false, refusal(notDelivered, "Cannot find the conversation's folder to resume it with updated provider settings.", nil)
	}
	execution := n.ranExecution(id, st.LaunchRestore())
	if _, _, err := n.checkSwitchLauncher(pctx, id, name, execution.Model); err != nil {
		return false, switchflow.AsSwitchError(err, switchflow.SwitchUnsupported)
	}
	if err := n.refreshHosts(pctx, site.Host()); err != nil {
		return false, refusal(notDelivered, "Cannot verify that the terminal is idle to apply updated provider settings.", nil)
	}
	current, live := n.agent(id)
	if !live || current.PaneID != pane || a.PaneID != pane {
		return false, refusal(notDelivered, "The conversation moved before the updated provider settings could be applied.", nil)
	}
	if current.AgentStatus != proto.StatusIdle && current.AgentStatus != proto.StatusDone || n.switchActivity(id) != "" {
		return false, nil
	}
	if p, s := n.managedLauncherProcess(id); p != pid || s != start {
		return false, refusal(notDelivered, "The Claude process changed before the updated provider settings could be applied. Send the message again.", nil)
	}
	if err := n.checkPaneFor(pctx, pane, "claude", sendOpts{readBox: true}); err != nil {
		return false, err
	}
	if err := pctx.Err(); err != nil {
		return false, refusal(notDelivered, err.Error(), nil)
	}
	// A revision arriving during preparation will be checked on the next send if the process remains the same.
	if !launchers.Current(&n.managed, name, config) {
		return false, refusal(notDelivered, "The provider settings changed again. Send the message again to use the latest settings.", nil)
	}
	r := n.resumeWith(id, sendOpts{})
	row := proto.Session{SessionID: id, Cwd: cwd, Launcher: name, Agent: "claude", Status: proto.StatusIdle,
		Starting: true, StartedByPersona: had, UpdatedAt: time.Now().UTC(), WorkspaceID: a.WorkspaceID}
	row.SetPendingChanges(n.switching().Pending(id), nil)
	release, ok := flow.Occupy(id, row)
	if !ok {
		return false, switchflow.SwitchUnderWay()
	}
	defer release()
	// Like an explicit switch, finish the process replacement once the quit starts. The message still obeys ctx.
	wctx, stop := context.WithTimeout(context.WithoutCancel(ctx), managedRestartWait)
	defer stop()
	terminal := flow.Terminal(id, id, site, claudeCLI{plainCLI{n}}.StillOpen)
	if err := terminal.Leave(wctx, "on "+name+" as before", nil); err != nil {
		return false, err
	}
	sctx, stopStart := terminal.Starting(wctx, cwd)
	defer stopStart()
	if r.taskID != "" {
		sctx, _ = withTaskSpace(sctx, r.taskID, r.workspaceID, r.workspaceLabel)
	}
	sctx = context.WithValue(sctx, managedRestartKey{}, true)
	if _, err := n.start(sctx, cwd, name, "", id, a.WorkspaceID, r.mode, r.effort, "", "", "claude", execution); err != nil {
		return false, refusal(notDelivered, "Claude Code could not resume with the updated provider settings. Check its terminal or use Resume on its terminal page.", nil)
	}
	n.logf("session %s: resumed on launcher %s with updated settings", id, name)
	if err := ctx.Err(); err != nil {
		return false, refusal(notDelivered, err.Error(), nil)
	}
	return true, nil
}
