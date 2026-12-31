package assembly

import (
	"context"
	"slices"

	"github.com/nwverse/persona/server/internal/assistant/kernel/seam"
	"github.com/nwverse/persona/server/internal/domainkit/defect"
)

// DomainEntries collects unbound methods during package initialization. The zero value is empty.
// Each service binds the same methods to its own registry, in declaration order.
type DomainEntries[S any] struct {
	routes []domainRoutes[S]
	loops  []domainLoop[S]
}

type domainRoutes[S any] struct {
	name   seam.ModuleName
	routes func(S)
}

type domainLoop[S any] struct {
	name seam.LoopName
	run  func(S, context.Context)
}

// Routes reserves a module name at the call site, before any service exists.
func (d *DomainEntries[S]) Routes(name seam.ModuleName, routes func(S)) {
	const op = "assistant.registerRoutes"
	switch {
	case name == seam.ModuleName{}:
		defect.Raise(op, "a ModuleName comes from seam.NewModuleName")
	case routes == nil:
		defect.Raise(op, "the route function is nil")
	case slices.ContainsFunc(d.routes, func(r domainRoutes[S]) bool { return r.name == name }):
		defect.Raise(op, "the module name is registered twice")
	}
	d.routes = append(d.routes, domainRoutes[S]{name, routes})
}

// Loop reserves a loop name independently of the route module names.
func (d *DomainEntries[S]) Loop(name seam.LoopName, run func(S, context.Context)) {
	const op = "assistant.registerLoop"
	switch {
	case name == seam.LoopName{}:
		defect.Raise(op, "a LoopName comes from seam.NewLoopName")
	case run == nil:
		defect.Raise(op, "the loop function is nil")
	case slices.ContainsFunc(d.loops, func(l domainLoop[S]) bool { return l.name == name }):
		defect.Raise(op, "the loop name is registered twice")
	}
	d.loops = append(d.loops, domainLoop[S]{name, run})
}

// Register uses the registry's duplicate checks for collisions with other modules.
// Only the caller binds the receiver. Loops stay dormant until Registry.StartLoops.
func (d DomainEntries[S]) Register(reg *seam.Registry, through func(seam.Kernel, func(S)), run func(context.Context, func(S, context.Context))) {
	for _, r := range d.routes {
		reg.Register(domainModule{r.name, func(k seam.Kernel) { through(k, r.routes) }})
	}
	if len(d.loops) != 0 {
		reg.Register(domainModule{seam.NewModuleName("assistant-loops"), func(k seam.Kernel) {
			for _, l := range d.loops {
				k.Loop(l.name, func(ctx context.Context) { run(ctx, l.run) })
			}
		}})
	}
}

type domainModule struct {
	name     seam.ModuleName
	register func(seam.Kernel)
}

func (m domainModule) Name() seam.ModuleName  { return m.name }
func (m domainModule) Register(k seam.Kernel) { m.register(k) }
