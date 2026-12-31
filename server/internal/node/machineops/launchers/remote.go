package launchers

import (
	"context"
	"slices"
	"time"

	"github.com/nwverse/persona/server/internal/node/agentexec/agy"
	mprobe "github.com/nwverse/persona/server/internal/node/machineops/probe"
	"github.com/nwverse/persona/server/internal/node/runtimeextras"
	"github.com/nwverse/persona/server/internal/node/sessionexec/assistant"
	"github.com/nwverse/persona/server/internal/proto"
)

const (
	// AgyRemoteCLILauncher runs the interactive Antigravity CLI with `--remote-agent` in a herdr pane: the
	// conversations run in a hosted remote project (agy's own default; a wrapper or alias names another with --project).
	// It is not the ACP companion's `agy-remote` launcher (integrations/antigravity/lib/remote-agent.js), which stays
	// fail-closed until `agy acp` takes --remote-agent; the two never share a name, a process or a config directory.
	AgyRemoteCLILauncher    = "agy-remote-cli"
	AgyRemoteCLIDisplayName = "Antigravity CLI (remote)"
	AgyRemoteAgentFlag      = "--remote-agent"
)

func IsAgyRemoteCLIRow(l proto.Launcher) bool {
	return runtimeextras.IsAgyRemoteCLIRow(l, AgyRemoteCLILauncher, agy.AgentName, AgyRemoteCLIDisplayName)
}

// IsAgyRemoteCLI: name runs as the built-in remote row. Never for a managed or external launcher of that name, nor
// when the listed row of that name is the user's own. Before the first listing (a herdr resume right after the node
// started) a pane line (discover) reads the list first, so a user's own launcher of that name keeps its words; when
// the list cannot be read, the name is the built-in row's, the only one Persona lists by default.
func (n Config) IsAgyRemoteCLI(name string, discover bool) bool {
	if name != AgyRemoteCLILauncher || proto.IsExternalLauncher(name) {
		return false
	}
	if _, ok := n.managed.Launcher(name); ok {
		return false
	}
	list := mprobe.DefaultDiscovery.List()
	if list == nil {
		if !discover {
			return false
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		read, err := n.shell.List(ctx)
		if err != nil {
			return true
		}
		list = read
	}
	return slices.ContainsFunc(list, IsAgyRemoteCLIRow)
}

// LauncherRemoteAgent: the listed launcher name runs agy on remote agents (proto.Launcher.RemoteAgent). A launcher
// managed in Persona is listed by the hub, not this discovery, and is never one, whatever a row of its name says.
func (n Config) LauncherRemoteAgent(name string) bool {
	if _, ok := n.managed.Launcher(name); ok {
		return false
	}
	return slices.ContainsFunc(mprobe.DefaultDiscovery.List(), func(l proto.Launcher) bool { return l.Name == name && l.RemoteAgent })
}

// AgyPaneCommand is what an agy pane's start and herdr resume line begins with: `agy --remote-agent` for the
// built-in remote row, else the launcher's own command (launcherCommandQ). The row is no command of its own, so model
// lists and sign-in checks run plain agy for it (launcherCommandQ); agy 1.5.22 lists the same models either way.
func (n Config) AgyPaneCommand(name string, q func(string) string) string {
	if n.IsAgyRemoteCLI(name, true) {
		return agy.AgentName + " " + AgyRemoteAgentFlag
	}
	return n.LauncherCommandQ(name, q)
}

// AgyResumeCommand passes the linked native conversation to the CLI only for a verified id.
func AgyResumeCommand(cmd, id string) string {
	if assistant.UUIDPattern.MatchString(id) {
		return cmd + " --conversation " + id
	}
	return cmd
}
