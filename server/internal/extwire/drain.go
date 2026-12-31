package extwire

import (
	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/wireids"
)

// Owner lifecycle controls use the same action and result as the extension process protocol.
type ExtensionDrainRequest struct {
	Action       wire.DrainAction      `json:"action,omitempty"`
	TimeoutMS    int                   `json:"timeout_ms,omitempty"`
	ExtensionIDs []wireids.ExtensionID `json:"extension_ids,omitempty"`
	Reason       string                `json:"reason,omitempty"`
}

// DrainErrorMessage is the error text returned when draining an extension process fails.
type DrainErrorMessage string

type ExtensionDrainItem struct {
	ID        wireids.ExtensionID `json:"id"`
	Supported bool                `json:"supported"`
	Result    wire.DrainResult    `json:"result"`
	Error     DrainErrorMessage   `json:"error,omitempty"`
	TimedOut  bool                `json:"timed_out,omitempty"`
}

type ExtensionDrainReport struct {
	AllSafe    bool                 `json:"all_safe"`
	Drained    bool                 `json:"drained"`
	TimedOut   bool                 `json:"timed_out"`
	Extensions []ExtensionDrainItem `json:"extensions"`
}
