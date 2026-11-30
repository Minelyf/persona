package assistantwire

import "github.com/nwverse/persona/server/internal/proto"

// Entity Graph routes and Execution Pool / Link bus RPCs (docs/assistant/execution-pools.md):
// Peer ResourceEntity nodes and arbitrary EntityLinks live in Core, allowing Sessions, Resources, and extension-owned
// entities to link freely while staying decoupled from higher-level project/kanban semantics.

const (
	// MethodExecutionPoolResolve resolves a pool request on behalf of POST /api/v1/sessions {pool}.
	MethodExecutionPoolResolve = "execution.pool_resolve"
	// MethodEntitySessionLinks attaches initial links requested by POST /api/v1/sessions {links}.
	MethodEntitySessionLinks = "entities.session_links"
)

// ExecutionPoolResolveParams is the bus request for MethodExecutionPoolResolve.
type ExecutionPoolResolveParams struct {
	Request proto.ExecutionPoolResolveRequest `json:"request"`
	Lang    string                            `json:"lang,omitempty"`
}

// EntitySessionLinksParams is the bus request for MethodEntitySessionLinks.
type EntitySessionLinksParams struct {
	Session proto.EntityRef         `json:"session"`
	Links   []proto.EntityLinkInput `json:"links"`
}

var entityRoutes = []string{
	"GET /api/v1/entities/resources",
	"PUT /api/v1/entities/resources/{id}",
	"DELETE /api/v1/entities/resources/{id}",
	"GET /api/v1/entities/links",
	"PUT /api/v1/entities/links/{id}",
	"DELETE /api/v1/entities/links/{id}",
}

func init() { Routes = append(Routes, entityRoutes...) }
