package local

import (
	"context"
	"errors"
	"fmt"

	"github.com/nwverse/persona/server/internal/host"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/rpc"
)

// CodeNoTerminal is returned when a preview server has nowhere to run because
// the computer has no terminal engine.
const CodeNoTerminal = "preview_no_terminal"

// ErrNoTerminal is the host-level sentinel for a missing terminal launcher.
var ErrNoTerminal = errors.New("no terminal launcher")

// TerminalHost supplies the node's runtime/workspace and terminal-host facts
// needed to place a preview entry. The node remains the composition root;
// the preview owner owns selection and the stable RPC refusal.
type TerminalHost interface {
	IsRuntimeWorkspace(workspace string) bool
	LaunchSpaceHolding(ctx context.Context, cwd string) (kind, workspace string)
	LaunchSpace(ctx context.Context, kind, cwd, name string) (host.Launcher, *host.Created, error)
	Hosts() []host.Host
	SpaceOf(kind, workspace string) (host.Space, bool)
	TabLabel(ctx context.Context, name string, launcher host.Launcher, workspace string) string
	RefreshHost(ctx context.Context, h host.Host)
}

// OpenTerminal selects a host and opens the terminal for a validated launch entry.
func OpenTerminal(ctx context.Context, h TerminalHost, kind, workspace, cwd, name string) (host.Launcher, *host.Created, error) {
	if h.IsRuntimeWorkspace(workspace) {
		// A runtime's workspace (a Paseo session's workspace_id) has no terminal: the server runs in the terminal
		// engine's workspace that holds its folder, else in a new workspace there.
		if kind, workspace = h.LaunchSpaceHolding(ctx, cwd); workspace == "" {
			launch, created, err := h.LaunchSpace(ctx, "", cwd, name)
			switch {
			case errors.Is(err, ErrNoTerminal):
				return nil, nil, &rpc.Error{
					Code:    CodeNoTerminal,
					Message: i18n.T(i18n.Default, "rpc-errors."+CodeNoTerminal),
				}
			case err != nil:
				return nil, nil, fmt.Errorf("could not open a terminal tab: %w", err)
			}
			return launch, created, nil
		}
	}
	var launch host.Launcher
	for _, candidate := range h.Hosts() {
		if l, ok := candidate.(host.Launcher); ok && (kind == "" || candidate.Kind() == kind) {
			if _, has := h.SpaceOf(candidate.Kind(), workspace); has {
				launch = l
				break
			}
		}
	}
	if launch == nil {
		return nil, nil, fmt.Errorf("workspace %s is not on a host that can open tabs", workspace)
	}
	created, err := launch.CreateSlot(ctx, workspace, cwd, h.TabLabel(ctx, name, launch, workspace))
	if err != nil {
		return nil, nil, fmt.Errorf("could not open a terminal tab: %w", err)
	}
	return launch, created, nil
}

// RefreshHost refreshes the host after a preview tab is started.
func RefreshHost(ctx context.Context, h TerminalHost, launch host.Launcher) {
	h.RefreshHost(ctx, launch.(host.Host))
}
