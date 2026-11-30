package extwire

// Extension scopes for Execution Pools, Device Topology, and Core Peer Entity Links:
// extensions with start-defaults / machines / agents scopes can inspect pools and topology, resolve a pool, and read
// or attach peer entity links without needing full hub credentials. Pool/topology mutations stay full-credentials only.
func init() {
	addRouteScopes(map[string]string{
		"GET /api/v1/execution/pools":            ScopeAssistantStartDefaults,
		"GET /api/v1/execution/pools/{id}":       ScopeAssistantStartDefaults,
		"GET /api/v1/execution/topology":         ScopeMachinesRead,
		"POST /api/v1/execution/pools/resolve":   ScopeAgentsControl,
		"GET /api/v1/entities/resources":         ScopeAgentsRead,
		"PUT /api/v1/entities/resources/{id}":    ScopeAgentsControl,
		"DELETE /api/v1/entities/resources/{id}": ScopeAgentsControl,
		"GET /api/v1/entities/links":             ScopeAgentsRead,
		"PUT /api/v1/entities/links/{id}":        ScopeAgentsControl,
		"DELETE /api/v1/entities/links/{id}":     ScopeAgentsControl,
	})
}
