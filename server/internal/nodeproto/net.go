package nodeproto

// Tunnels between computers (#18406, docs/protocol/protocol.md "Tunnels between computers (net.*)"): a TCP connection
// from one of the user's computers to a loopback port of another, carried as a stream (internal/streams) on each
// node's connection with its manager. The manager bridges the two streams in memory, rewriting their ids; the hub
// carries none of it. These are the names, the messages and the limits both sides keep to.
//
// A tunnel reaches only 127.0.0.1 or ::1 on the target (its dialer takes a port, never a host) and only a port the
// target listed itself (its net-expose.json, which is empty until its owner adds one). A computer waiting to be
// confirmed and an offline one can neither open a tunnel nor be reached by one: the manager decides that from the
// hub's configuration, never from what a node says of itself. A computer's trust label (personal or work) is not a
// tunnel gate (#18462): the exposed loopback ports are the boundary.

// NetTunnel is the node capability (node.info, Announced) and the manager feature (NodeInfoQuery.ManagerFeatures)
// for tunnels: a node with it answers net.accept and net.exposed and takes the net.* socket kinds; a manager with it
// answers net.dial, net.list and net.audit and bridges the streams. Neither side sends a net.* message to a peer that
// did not announce it.
const NetTunnel = "net_tunnel_v1"

// The methods and the event. net.exposed is both a request (manager → node, asked after each connection) and an event
// (node → manager, sent when the list changes); both carry NetExposed.
const (
	MethodNetDial    = "net.dial"    // node → manager: NetDial → NetDialReply
	MethodNetAccept  = "net.accept"  // manager → node: NetAccept → NetAcceptReply
	MethodNetList    = "net.list"    // node → manager: NetListQuery → NetList
	MethodNetAudit   = "net.audit"   // node → manager: NetAuditQuery → NetAudit
	MethodNetExposed = "net.exposed" // manager → node: {} → NetExposed; and the node's event NetExposed
)

// NetStreamPrefix starts every tunnel stream's id. The manager never forwards an event of such a stream to the hub:
// it relays it to the other end of its tunnel, or answers an unknown one itself. The initiating node names its stream
// NetInitiatorPrefix + <a token of its process> + "-" + <a sequence number>; the manager names the target's
// NetTargetPrefix + <a token of its process> + "-" + <a sequence number>. The tokens keep an id from being used twice
// between the same two Muxes (streams.Mux remembers ids it heard closed).
const (
	NetStreamPrefix    = "net-"
	NetInitiatorPrefix = NetStreamPrefix + "n"
	NetTargetPrefix    = NetStreamPrefix + "m"
)

// NetStreamID names a tunnel's stream on one node's connection with its manager: NetInitiatorPrefix… on the
// asking node, NetTargetPrefix… on the target.
type NetStreamID string

// NetTunnelID names one tunnel, and its audit row (db.NetTunnelAudit.ID).
type NetTunnelID string

// NetMachineID is a computer's id as the manager knows it (hub.json's machines[].id, the same value as
// wireids.MachineID; this contract imports nothing).
type NetMachineID string

// NetStreamVersion is the only stream version a tunnel uses: directional EOF (devicewire.PortStreamHalfCloseV1),
// so `ssh` and an HTTP client that half-close their side get the rest of the answer. Both ends run
// streams.Mux.StartHalfClose; the target reports the finished stream with a full stream.close, which retires the tunnel.
const NetStreamVersion = 1

// NetVia is what asked for a tunnel, for the audit: one of the three commands of `persona-node net`.
type NetVia string

const (
	NetViaSSHProxy NetVia = "ssh-proxy"
	NetViaForward  NetVia = "forward"
	NetViaSOCKS    NetVia = "socks"
)

// NetVias are the values NetDial.Via may take.
var NetVias = []NetVia{NetViaSSHProxy, NetViaForward, NetViaSOCKS}

// Valid: v is one of NetVias.
func (v NetVia) Valid() bool { return oneOf(v, NetVias) }

// Limits. A tunnel counts on both of its computers. These streams are not counted against the hub's forwarded-port
// streams of a computer, so tunnels never take room from the apps' previews or the remote screen.
const (
	NetMaxTunnelsPerComputer = 16
	NetMaxTunnels            = 64
	// NetDialWaitSeconds bounds the initiating node's wait for net.dial's answer; NetAcceptWaitSeconds the manager's
	// wait for net.accept's; NetLoopbackDialSeconds the target's own dial of its loopback port.
	NetDialWaitSeconds     = 20
	NetAcceptWaitSeconds   = 10
	NetLoopbackDialSeconds = 5
	// NetAuditMostRows bounds a net.audit answer; NetAuditDefaultRows is the answer to a limit of 0 or out of range.
	NetAuditMostRows    = 500
	NetAuditDefaultRows = 100
)

// NetCode says why a net.* request was refused or a tunnel ended: an rpc.Error's Code, and the audit row's code. A
// tunnel cut while it ran takes the code of why: NetCodePending, NetCodeOffline, NetCodeNotExposed, or one of the
// NetCut* codes.
type NetCode string

const (
	NetCodeWork           NetCode = "net_work"            // no longer produced (#18462); an older manager may still send it
	NetCodePending        NetCode = "net_pending"         // either computer waits to be confirmed, or the hub has not said which do
	NetCodeOffline        NetCode = "net_offline"         // the target is not connected now
	NetCodeUnknownMachine NetCode = "net_unknown_machine" // this manager has no such computer
	NetCodeSameComputer   NetCode = "net_same_computer"   // the target is the asking computer itself
	NetCodeNotExposed     NetCode = "net_not_exposed"     // the target does not list the port in its net-expose.json
	NetCodePortClosed     NetCode = "net_port_closed"     // nothing listens on the port on the target's loopback
	NetCodeLimit          NetCode = "net_limit"           // NetMaxTunnelsPerComputer or NetMaxTunnels reached
	NetCodeOutdated       NetCode = "net_outdated"        // a node or the manager does not announce NetTunnel
	NetCodeBadRequest     NetCode = "net_bad_request"     // the request itself is malformed
	NetCodeFailed         NetCode = "net_failed"          // anything else (the target's answer timed out, an error on the way)

	NetCutRemoved           NetCode = "net_removed"            // a computer was removed from the hub's configuration
	NetCutCredentialRevoked NetCode = "net_credential_revoked" // the credential of a computer's live link was revoked
	NetCutManagerRestart    NetCode = "net_manager_restart"    // the manager stopped while the tunnel ran
)

// NetState is an audit row's state (db.NetTunnelAudit.State, the net_tunnel_audit_state_check constraint).
type NetState string

const (
	NetStateOpen    NetState = "open"    // accepted and running
	NetStateDone    NetState = "done"    // ended by its two ends
	NetStateRefused NetState = "refused" // never opened
	NetStateCut     NetState = "cut"     // ended by the manager (policy, revocation, an end going offline, a restart)
	NetStateFailed  NetState = "failed"  // ended by an error or an abort from an end
)

// NetStates are the values the audit's state may take.
var NetStates = []NetState{NetStateOpen, NetStateDone, NetStateRefused, NetStateCut, NetStateFailed}

// Valid: s is one of NetStates.
func (s NetState) Valid() bool { return oneOf(s, NetStates) }

// NetFailure is why a request was refused or a tunnel ended other than by its two ends: a NetCode and one sentence for
// a person (in English, as the manager wrote it).
type NetFailure struct {
	Code    NetCode `json:"code"`
	Message string  `json:"message"`
}

// NetDial asks the manager for a tunnel from the asking computer to Port on Machine's loopback. ID names the stream
// the asking node opened on its Mux (streams.Mux.Open) before asking; it starts with NetInitiatorPrefix. Via is one of
// NetVias. StreamVersion must be NetStreamVersion.
type NetDial struct {
	ID            NetStreamID  `json:"id"`
	Machine       NetMachineID `json:"machine"`
	Port          int          `json:"port"`
	Via           NetVia       `json:"via"`
	StreamVersion int          `json:"stream_version"`
}

// NetDialReply: the tunnel is open. Tunnel is its audit row's id; StreamVersion is NetStreamVersion. The asking node
// starts its stream (StartHalfClose) only now.
type NetDialReply struct {
	Tunnel        NetTunnelID `json:"tunnel"`
	StreamVersion int         `json:"stream_version"`
}

// NetAccept asks the target node to dial Port on its own loopback for tunnel Tunnel and to carry it as stream ID
// (NetTargetPrefix…). From is the asking computer's id, for the node's log. The node checks its net-expose.json again,
// dials 127.0.0.1 then ::1, opens ID and starts it with StartHalfClose (reporting the finished stream) before it
// answers. There is no host field: nothing but the target's loopback can be named.
type NetAccept struct {
	ID            NetStreamID  `json:"id"`
	Port          int          `json:"port"`
	From          NetMachineID `json:"from"`
	Tunnel        NetTunnelID  `json:"tunnel"`
	StreamVersion int          `json:"stream_version"`
}

// NetAcceptReply: the stream is open and started; StreamVersion is NetStreamVersion.
type NetAcceptReply struct {
	StreamVersion int `json:"stream_version"`
}

// NetExposed is a computer's list of exposed loopback ports, ascending, each once; empty when it exposes none.
type NetExposed struct {
	Ports []int `json:"ports"`
}

// NetListQuery asks for the computers the asking one can open tunnels to.
type NetListQuery struct{}

// NetList: Self is the asking computer's id; Computers are the other confirmed computers of this manager, online or
// not, by id (ones waiting to be confirmed are left out). A pending computer asking gets a refusal (NetCodePending)
// instead.
type NetList struct {
	Self      NetMachineID  `json:"self"`
	Computers []NetComputer `json:"computers"`
}

// NetComputer is one computer in a NetList. Ports are its last reported NetExposed, empty while it is offline.
type NetComputer struct {
	ID     NetMachineID `json:"id"`
	Name   string       `json:"name"`
	Online bool         `json:"online"`
	Ports  []int        `json:"ports"`
}

// NetAuditQuery asks for the audit rows where the asking computer is either end, newest first, at most Limit (1 to
// NetAuditMostRows; another value is NetAuditDefaultRows).
type NetAuditQuery struct {
	Limit int `json:"limit,omitempty"`
}

// NetAudit is the answer to NetAuditQuery, and of GET /api/v1/net/audit.
type NetAudit struct {
	Rows []NetAuditRow `json:"rows"`
}

// NetAuditRow is one tunnel or one refused request (the manager's net_tunnel_audit table). BytesOut went from
// FromMachine to ToMachine, BytesIn back. EndedAt is absent while State is NetStateOpen; Failure says why a refused,
// cut or failed one ended (absent for open and done).
type NetAuditRow struct {
	ID          NetTunnelID  `json:"id"`
	StartedAt   string       `json:"started_at"` // RFC 3339
	EndedAt     string       `json:"ended_at,omitempty"`
	FromMachine NetMachineID `json:"from_machine"`
	ToMachine   NetMachineID `json:"to_machine"`
	Port        int          `json:"port"`
	Via         NetVia       `json:"via,omitempty"`
	BytesOut    int64        `json:"bytes_out"`
	BytesIn     int64        `json:"bytes_in"`
	State       NetState     `json:"state"`
	Failure     *NetFailure  `json:"failure,omitempty"`
}

// The `persona-node net` commands reach their resident node through its socket (node.sock, mode 0600) with one JSON
// line, NetSockRequest. Every kind is answered with one line, NetSockReply. After an OK answer to SockNetDial the
// socket carries the tunnel's bytes both ways; the command ends its own direction with CloseWrite and the node does the
// same with the target's. SockNetExpose tells the node its net-expose.json changed: it reads it again, reports it to
// the manager (net.exposed) and ends its live tunnels to ports no longer listed.
// NetSockKind is a net command's request kind on node.sock.
type NetSockKind string

const (
	SockNetDial   NetSockKind = "net.dial"
	SockNetList   NetSockKind = "net.list"
	SockNetAudit  NetSockKind = "net.audit"
	SockNetExpose NetSockKind = "net.expose"
)

// NetSockKinds are the values NetSockRequest.Kind may take.
var NetSockKinds = []NetSockKind{SockNetDial, SockNetList, SockNetAudit, SockNetExpose}

// Valid: k is one of NetSockKinds.
func (k NetSockKind) Valid() bool { return oneOf(k, NetSockKinds) }

// NetSockRequest is a net command's request line. Machine, Port and Via are SockNetDial's; Limit is SockNetAudit's.
type NetSockRequest struct {
	Kind    NetSockKind  `json:"kind"`
	Machine NetMachineID `json:"machine,omitempty"`
	Port    int          `json:"port,omitempty"`
	Via     NetVia       `json:"via,omitempty"`
	Limit   int          `json:"limit,omitempty"`
}

// NetSockReply is the node's answer line. OK false comes with Error (the manager's code and message unchanged, or
// NetCodeOutdated when the node's manager does not announce NetTunnel). List answers SockNetList, Audit SockNetAudit,
// Exposed SockNetExpose (the list as the node read it).
type NetSockReply struct {
	OK      bool        `json:"ok"`
	Error   *NetFailure `json:"error,omitempty"`
	List    *NetList    `json:"list,omitempty"`
	Audit   *NetAudit   `json:"audit,omitempty"`
	Exposed *NetExposed `json:"exposed,omitempty"`
}

// oneOf: v is in set (the contract imports nothing, not even slices).
func oneOf[T comparable](v T, set []T) bool {
	for _, x := range set {
		if x == v {
			return true
		}
	}
	return false
}
