package extwire

// The Skydive co-pilot control-plane routes an extension's token may call. State is read-only and needs
// agents.read; mode changes, emergency stop and ControlBatch execution need agents.control. The owner reset route is
// deliberately absent: it requires full credentials so an extension token can never clear the preemption or
// emergency stop latch. Full device credentials always open every route for the web and desktop clients.
func init() {
	addRouteScopes(map[string]string{
		"GET /api/v1/skydive/state":                 ScopeAgentsRead,
		"POST /api/v1/skydive/mode":                 ScopeAgentsControl,
		"POST /api/v1/skydive/emergency-stop":       ScopeAgentsControl,
		"POST /api/v1/machines/{mid}/skydive/batch": ScopeAgentsControl,
	})
}
