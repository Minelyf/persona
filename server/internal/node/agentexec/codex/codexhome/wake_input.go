package codexhome

import (
	"context"
	"errors"
)

// WakeInputBusyError is the transient reply when a terminal write slot is still held by an input
// delivery. The node and hub classify it as non-terminal and retry the wake barrier.
const WakeInputBusyError = "another message is being typed; wake delivery was not confirmed"

// WakeInputPorts are the node capabilities CheckTerminalWakeInput needs. The node owns Codex
// ownership, pane resolution and the generic pane readiness check; this package owns the bounded
// wait on the per-session write queue (#51883).
type WakeInputPorts struct {
	pane       func(id string) string
	enterWrite func(ctx context.Context, id string) (func(), error)
	checkReady func(ctx context.Context, pane string) error
}

// NewWakeInputPorts builds the terminal wake-input ports.
func NewWakeInputPorts(
	pane func(id string) string,
	enterWrite func(ctx context.Context, id string) (func(), error),
	checkReady func(ctx context.Context, pane string) error,
) WakeInputPorts {
	return WakeInputPorts{pane: pane, enterWrite: enterWrite, checkReady: checkReady}
}

// CheckTerminalWakeInput waits for an active prompt or wake-text typing send to release the
// session's write slot before checking the pane. It never types into the terminal itself. A write
// wait that fails (the RPC deadline expired while a writer stayed stuck) returns the transient busy
// error, so the hub keeps its fail-closed retry and terminal-alert path.
func CheckTerminalWakeInput(ctx context.Context, id string, p WakeInputPorts) error {
	pane := p.pane(id)
	if pane == "" {
		return nil // engine/screenless sessions use their own send path
	}
	unlock, err := p.enterWrite(ctx, id)
	if err != nil {
		return errors.New(WakeInputBusyError)
	}
	defer unlock()
	return p.checkReady(ctx, pane)
}
