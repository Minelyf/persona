package proto

import "time"

// AgentCLIInstallStatus is the lifecycle state of an agent CLI installation on a node.
// Unknown values keep their raw string on JSON round-trips and report Valid() == false.
type AgentCLIInstallStatus string

const (
	// MethodAgentCLIInstall starts (or joins) an allowlisted background installation
	// for one supported agent CLI on a node.
	MethodAgentCLIInstall = "machine.agent_cli.install"
	// MethodAgentCLIStatus reports the current installation status of allowlisted
	// agent CLIs on a node.
	MethodAgentCLIStatus = "machine.agent_cli.status"

	AgentCLIStateIdle       AgentCLIInstallStatus = "idle"
	AgentCLIStateInstalling AgentCLIInstallStatus = "installing"
	AgentCLIStateInstalled  AgentCLIInstallStatus = "installed"
	AgentCLIStateFailed     AgentCLIInstallStatus = "failed"
)

// Valid reports whether s is a known AgentCLIInstallStatus.
func (s AgentCLIInstallStatus) Valid() bool {
	switch s {
	case AgentCLIStateIdle, AgentCLIStateInstalling, AgentCLIStateInstalled, AgentCLIStateFailed:
		return true
	default:
		return false
	}
}

// AgentCLIInstallError holds the sanitized non-secret error message of a failed CLI install.
type AgentCLIInstallError string

// AgentCLIInstallParams requests installing one allowlisted agent CLI on a node.
type AgentCLIInstallParams struct {
	CLI string `json:"cli"`
}

// AgentCLIStatusParams optionally filters a status query to one allowlisted CLI.
type AgentCLIStatusParams struct {
	CLI string `json:"cli,omitempty"`
}

// AgentCLIInstallState describes the current or last install attempt for one allowlisted CLI.
type AgentCLIInstallState struct {
	CLI        string                `json:"cli"`
	State      AgentCLIInstallStatus `json:"state"` // "idle" | "installing" | "installed" | "failed"
	Step       string                `json:"step,omitempty"`
	Version    string                `json:"version,omitempty"`
	Path       string                `json:"path,omitempty"`
	Error      AgentCLIInstallError  `json:"error,omitempty"`
	Output     string                `json:"output,omitempty"`
	Method     string                `json:"method,omitempty"`
	StartedAt  time.Time             `json:"started_at,omitzero"`
	FinishedAt time.Time             `json:"finished_at,omitzero"`
}

// AgentCLIStatusReport lists install states for supported agent CLIs on a node.
type AgentCLIStatusReport struct {
	Supported []string               `json:"supported"`
	CLIs      []AgentCLIInstallState `json:"clis"`
}
