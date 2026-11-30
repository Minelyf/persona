package nodeproto

// SessionRoutes: the node attaches `routes` to any session row reachable through more than one Persona-side route
// (connected runtimes, Codex app-server instances, or terminal hosts) and lists those multi-route sessions in the
// computer's Doctor (#12604). A row with a single route omits `routes`, so single-route lists stay byte-identical.
const SessionRoutes = "session_routes_v1"

// SessionRouteLeases: both the node (Announced) and the devices manager (ManagerFeatures) support manager-chosen
// session write leases (#12604). The manager selects one holder route per multi-route session and names it on
// session-scoped writes (`route: {kind, id}`), and the node dispatches to that route instead of turning ambiguous
// multi-instance sessions view-only. Without this capability on either side, local routing rules stay unchanged.
const SessionRouteLeases = "session_route_leases_v1"

// SessionRouteFencing: both the node (Announced) and the devices manager (ManagerFeatures) support process-scoped
// route lease epoch fencing (#12604). The manager announces its process-start prefix on node.info (`route_epoch_prefix`),
// attaches `route_epoch` to leased session writes, pushes `session.route_fence` when a lease epoch advances or ends,
// and re-routes at most once when the node refuses a stale epoch with `stale_route` and `delivered: "none"`.
const SessionRouteFencing = "session_route_fencing_v1"

// EventRouteFence is the one-way manager-to-node notification sent when a leased session's fence epoch advances or
// closes on a node announcing SessionRouteFencing (#12604).
const EventRouteFence = "session.route_fence"

func init() { Announced = append(Announced, SessionRoutes, SessionRouteLeases, SessionRouteFencing) }
