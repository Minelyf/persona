package assistantwire

import (
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

// TodosConfig is manager.json's "todos" section (Hello.Todos): optional switches controlling todo session binding,
// multi-agent reuse, and external decision callbacks. Every switch defaults to false so existing behavior and iOS
// clients stay unchanged when omitted.
type TodosConfig struct {
	SoftBinding          proto.OptionalBool    `json:"soft_binding,omitzero"`
	AllowMultiAgentReuse proto.OptionalBool    `json:"allow_multi_agent_reuse,omitzero"`
	DecisionBridge       *DecisionBridgeConfig `json:"decision_bridge,omitempty"`
}

// DecisionBridgeConfig configures optional non-blocking HTTP callbacks for resolved interactions and todo decisions.
// Disabled by default.
type DecisionBridgeConfig struct {
	Enabled           proto.OptionalBool `json:"enabled,omitzero"`
	Endpoint          string             `json:"endpoint,omitempty"`   // HTTP callback URL, e.g. http://127.0.0.1:8790/api/cockpit/decision/approve
	TokenFile         string             `json:"token_file,omitempty"` // path to a 0600 regular file carrying the X-Lead-Token value
	TimeoutMS         int                `json:"timeout_ms,omitempty"` // request timeout in milliseconds (default 5000)
	SyncApprovals     proto.OptionalBool `json:"sync_approvals,omitzero"`
	SyncTodoDecisions proto.OptionalBool `json:"sync_todo_decisions,omitzero"`
}

// DefaultDecisionBridgeTimeout is the default timeout for decision bridge HTTP callbacks.
const DefaultDecisionBridgeTimeout = 5 * time.Second

// SoftBindingOn reports whether soft binding is enabled (default false).
func (c *TodosConfig) SoftBindingOn() bool {
	return c != nil && c.SoftBinding == proto.BoolTrue
}

// AllowMultiAgentReuseOn reports whether a todo with active agents may be reused for concurrent tasks (default false).
func (c *TodosConfig) AllowMultiAgentReuseOn() bool {
	return c != nil && c.AllowMultiAgentReuse == proto.BoolTrue
}

// Clone returns a deep copy of c (nil when c is nil).
func (c *TodosConfig) Clone() *TodosConfig {
	if c == nil {
		return nil
	}
	out := &TodosConfig{
		SoftBinding:          c.SoftBinding,
		AllowMultiAgentReuse: c.AllowMultiAgentReuse,
	}
	if c.DecisionBridge != nil {
		out.DecisionBridge = c.DecisionBridge.Clone()
	}
	return out
}

// On reports whether the decision bridge is enabled (default false).
func (c *DecisionBridgeConfig) On() bool {
	return c != nil && c.Enabled == proto.BoolTrue
}

// SyncApprovalsOn reports whether interaction resolutions should be forwarded (default false).
func (c *DecisionBridgeConfig) SyncApprovalsOn() bool {
	return c.On() && c.SyncApprovals == proto.BoolTrue
}

// SyncTodoDecisionsOn reports whether todo decision writes should be forwarded (default false).
func (c *DecisionBridgeConfig) SyncTodoDecisionsOn() bool {
	return c.On() && c.SyncTodoDecisions == proto.BoolTrue
}

// Timeout returns the configured HTTP timeout, defaulting to DefaultDecisionBridgeTimeout.
func (c *DecisionBridgeConfig) Timeout() time.Duration {
	if c == nil || c.TimeoutMS <= 0 {
		return DefaultDecisionBridgeTimeout
	}
	return time.Duration(c.TimeoutMS) * time.Millisecond
}

// Clone returns a deep copy of c (nil when c is nil).
func (c *DecisionBridgeConfig) Clone() *DecisionBridgeConfig {
	if c == nil {
		return nil
	}
	return &DecisionBridgeConfig{
		Enabled:           c.Enabled,
		Endpoint:          c.Endpoint,
		TokenFile:         c.TokenFile,
		TimeoutMS:         c.TimeoutMS,
		SyncApprovals:     c.SyncApprovals,
		SyncTodoDecisions: c.SyncTodoDecisions,
	}
}
