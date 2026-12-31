package syncsucc

import (
	"context"

	"github.com/nwverse/persona/server/internal/capabilitywire"
	"github.com/nwverse/persona/server/internal/connector"
	"github.com/nwverse/persona/server/internal/connector/proc"
	"github.com/nwverse/persona/server/internal/connectorwire"
	"github.com/nwverse/persona/server/internal/extension"
	"github.com/nwverse/persona/server/internal/extension/host"
)

// programs is the Runtime over the manager's registry and processes.
type programs struct {
	store           any
	registry        func() *extension.Registry
	program         func(extensionID string) (*host.Proc, []*proc.Conn, func())
	start           func(ctx context.Context, extensionID string)
	removeConnector func(connectorID string)
	token           func(ctx context.Context) error
}

// NewPrograms is the Runtime over a manager's store, registry and processes. The functions are asked at every use, because
// the manager makes its connectors before it has its extensions. program is the extension's process, its connectors and
// what stops it, all nil while it has none. start starts or restarts it the normal way, and token exchanges a fresh token
// through the chosen token source.
func NewPrograms(store any, registry func() *extension.Registry, program func(extensionID string) (*host.Proc, []*proc.Conn, func()),
	start func(ctx context.Context, extensionID string), removeConnector func(connectorID string), token func(ctx context.Context) error) Runtime {
	return &programs{store: store, registry: registry, program: program, start: start, removeConnector: removeConnector, token: token}
}

func (p *programs) Record(_ context.Context, id string) (extension.Record, bool) {
	reg := p.registry()
	if reg == nil {
		return extension.Record{}, false
	}
	installed := reg.SnapshotExact(id)
	if installed == nil {
		return extension.Record{}, false
	}
	return installed.Record, true
}

func (p *programs) Proc(id string) *host.Proc {
	running, _, _ := p.program(id)
	return running
}

func (p *programs) Apply(ctx context.Context, id string) error {
	p.start(ctx, id)
	return nil
}

// StopRuntime removes the extension's connectors and stops its process, as the manager does when it is switched off.
func (p *programs) StopRuntime(_ context.Context, id string) error {
	_, conns, stop := p.program(id)
	for _, c := range conns {
		p.removeConnector(c.ID())
	}
	if stop != nil {
		stop()
	}
	return nil
}

func (p *programs) Backend() Backend {
	b, _ := p.store.(Backend)
	return b
}

func (p *programs) VerifyToken(ctx context.Context) error { return p.token(ctx) }

// inboxSuccessor is the verified extension that may collect a hub connector's Inbox.
type inboxSuccessor struct {
	*WireSuccessor
	feeds *Feeds
	id    string
}

func (s inboxSuccessor) Source() (connector.Connector, <-chan struct{}) { return s.feeds.Get(s.id) }

// InboxSuccessor is the extension that may collect for the hub connector id, nil when the build declares none.
func (r Rule) InboxSuccessor(id string, rt Runtime, feeds *Feeds) connectorwire.InboxSuccessor {
	for _, d := range r.decls {
		if d.Point == "connectors" && id != "" && string(d.Feeds) == id {
			return inboxSuccessor{WireSuccessor: NewWire(rt, string(d.ExtensionID), capabilitywire.ErrNoSuccessor), feeds: feeds, id: string(d.ContributionID)}
		}
	}
	return nil
}
