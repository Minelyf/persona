package saved

import (
	"context"
	"net/http"

	"github.com/nwverse/persona/server/internal/assistant/kernel/seam"
	"github.com/nwverse/persona/server/internal/domainkit/defect"
	"github.com/nwverse/persona/server/internal/proto"
)

// Module is saved as a module of the assistant's kernel (kernel/seam): it holds what saved takes from the assistant,
// given once through NewModule, and registers saved's routes through its Kernel. Host stays saved's own adapter,
// built here from those dependencies and the Kernel's services. The zero Module has no store; only NewModule makes
// one.
type Module struct {
	prompts   func() PromptStore
	revisions func() RevisionedSettings
	events    func() seam.Broadcaster
	original  func(context.Context, StarSource) (proto.Item, error)
}

// WithOriginals lets the book check a former address against the node that owns the original.
func (m Module) WithOriginals(call func(context.Context, string, string, any, any) error) Module {
	m.original = func(ctx context.Context, source StarSource) (proto.Item, error) {
		var item proto.Item
		err := call(ctx, source.Machine, "session.item", map[string]any{
			"session_id": source.Session, "item_id": source.Item,
		}, &item)
		return item, err
	}
	return m
}

// NewModule takes live ports so replacing the store or hub also affects registered routes.
// A nil provider is a defect. A provider may return nil while its service is unavailable.
func NewModule(prompts func() PromptStore, revisions func() RevisionedSettings, events func() seam.Broadcaster) Module {
	if prompts == nil {
		defect.Raise("saved.NewModule", "the prompt store is nil")
	}
	if revisions == nil {
		defect.Raise("saved.NewModule", "the revision store is nil")
	}
	if events == nil {
		defect.Raise("saved.NewModule", "the events are nil")
	}
	return Module{prompts: prompts, revisions: revisions, events: events}
}

// Name is saved's name in the kernel.
func (Module) Name() seam.ModuleName { return seam.NewModuleName("saved") }

// Register adds saved's routes through k. A zero Module is a defect.
func (m Module) Register(k seam.Kernel) {
	if m.prompts == nil {
		defect.Raise("saved.Module.Register", "a Module comes from NewModule")
	}
	Register(Host{
		Prompts:   m.prompts,
		Revisions: m.revisions,
		original:  m.original,
		Event:     k.WithBroadcaster(m.events).Publish,
		Handle:    func(pattern string, fn http.HandlerFunc) { k.Route(seam.NewRoute(pattern, fn)) },
		Full:      k.Full,
		BodyErr:   k.BodyError,
	})
}
