package localext

import (
	"context"

	"github.com/nwverse/persona/server/internal/assistantskills"
)

// facts is the plain, root-read input for a skill catalog/session resolution.
// The root reads these values from the session, runtime, profile, process,
// pane and prepare owners and fills the struct; localext makes every skill
// decision from these values and never receives the node itself.
type facts struct {
	// Machine is this computer's id.
	Machine string

	// Identity facts for the target session and fallback cwd.
	Guest            bool
	AssistantSession bool
	RuntimeAssistant bool
	RuntimeSessionID bool
	Launcher         string
	HasLauncher      bool

	// Runtime descriptors for the requested launcher and session owner.
	AssistantRuntime runtimeView
	RuntimeOf        runtimeView
	OwnerRuntime     runtimeView
	ManagedAgent     string
	ManagedFound     bool

	// Agent family the launcher runs (claude/codex/...), resolved by the root.
	AgentFamily string
	AgentError  error

	// Claude profile and settings facts.
	Home              string
	ProfileDir        string // resolved profile directory (assistantConfigDir)
	SelectedConfigDir string // normalized pane profile used in the skill ID, including "default"
	OwnSettings       string // launcher --settings argument, "" when none
	ManagedPaths      managedSettingsPaths
	Fingerprint       string
	UserOverrides     map[string]any

	// Codex source facts.
	CodexLive       bool
	CodexLauncher   string
	CodexCwd        string
	CodexCaller     CodexCaller
	LauncherCommand string
	Shell           string
	ShellError      error
	ShellFlag       string
	RealCwd         string

	// Prepare facts.
	PreparedDirectory bool
	Selection         assistantskills.Selection

	// Session/pane facts for ordinary (non-assistant) sessions.
	ThreadCwd        string
	ThreadHome       string
	ThreadGen        string
	ThreadCaller     CodexCaller
	ThreadOK         bool
	PaneLive         bool
	PaneAgent        string
	PaneCwd          string
	PaneID           string
	PaneKind         string
	PaneKindOK       bool
	PendingSwitch    bool
	InferredLauncher string
}

// CodexCaller is the single on-demand remote RPC seam: an app-server connection
// answering skills/list. The node supplies the live Codex connection.
type CodexCaller interface {
	Call(ctx context.Context, method string, params any, out any) error
}

// runtimeView is the plain descriptor of a connected runtime.
type runtimeView struct {
	Serial    int // connection identity, even when two runtimes advertise the same ID
	ID        string
	Agent     string
	Assistant bool
	Found     bool
}

// managedSettingsPaths are the administrator Claude policy locations.
type managedSettingsPaths struct {
	MacFiles, MacDirs, LinuxFiles, LinuxDirs []string
}

// NewRuntimeView builds a runtime descriptor.
func NewRuntimeView(id, agent string, assistant, found bool) runtimeView {
	return runtimeView{ID: id, Agent: agent, Assistant: assistant, Found: found}
}

// NewManagedSettingsPaths builds the administrator policy path set.
func NewManagedSettingsPaths(macFiles, macDirs, linuxFiles, linuxDirs []string) managedSettingsPaths {
	return managedSettingsPaths{MacFiles: macFiles, MacDirs: macDirs, LinuxFiles: linuxFiles, LinuxDirs: linuxDirs}
}

// SkillFacts and SkillRuntime name the values filled by the node.
type SkillFacts = facts
type SkillRuntime = runtimeView
