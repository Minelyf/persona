package assistant

import (
	"context"
	"time"

	"github.com/nwverse/persona/server/internal/agentref/agentrefadapt"
	"github.com/nwverse/persona/server/internal/assistant/kernel/assembly"
	"github.com/nwverse/persona/server/internal/assistant/kernel/seam"
	"github.com/nwverse/persona/server/internal/domainkit/defect"
	kitoutcome "github.com/nwverse/persona/server/internal/domainkit/outcome" // the package's tests declare an outcome	"github.com/nwverse/persona/server/internal/assistant/task/turns"
)

// Domains add unbound methods from init. New binds them before the other modules register.
var domainEntries assembly.DomainEntries[*Service]

func registerRoutes(name seam.ModuleName, routes func(*Service)) {
	domainEntries.Routes(name, routes)
}

func registerLoop(name seam.LoopName, loop func(*Service, context.Context)) {
	domainEntries.Loop(name, loop)
}

// routesThrough directs Service.handle to the registering module's kernel for the duration of routes.
func (s *Service) routesThrough(k seam.Kernel, routes func()) {
	if s.routing != nil {
		defect.Raise("assistant.routesThrough", "a module's routes are being registered already")
	}
	s.routing = &k
	defer func() { s.routing = nil }()
	routes()
}

// Run the settled hooks after the same delay as afterSettle. Invalid hub input names no session.
func (s *Service) turnSettledHooks(ctx context.Context, r SessionRef) {
	agent, f := kitoutcome.Unpack(agentrefadapt.FromWire(r))
	if f != nil {
		s.logf("assistant: turn ended with machine %q and session %q, which name no session: no settled-turn hook runs",
			r.MachineID, r.SessionID)
		return
	}
	time.AfterFunc(s.settleDelay(ctx), func() { s.kernel.TurnSettled(ctx, agent) })
}
