package nodeslots

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/nwverse/persona/server/internal/extension"
	"github.com/nwverse/persona/server/internal/extension/host"
	"github.com/nwverse/persona/server/internal/proto"
)

// Route binds observations and pending actions to one installation on a computer.
// The zero value keeps the built-in program's unversioned call.
type Route struct {
	id        proto.PluginNodeExtensionID
	version   string
	revision  int64
	installed time.Time
	outdated  bool
}

// Builtin preserves the legacy status-only surface on peers predating program discovery.
func Builtin(advertised bool) Route { return Route{outdated: !advertised} }

// SameProvider allows a built-in status to survive a reconnect to a legacy peer.
// Its discovery metadata still determines whether a call is possible.
func (r Route) SameProvider(other Route) bool {
	return r == other || r.id == "" && other.id == ""
}

func (r Route) Ready() bool { return !r.outdated }

// Claims reports whether the exact owner package declares its own contribution.
// Check the full declaration so switching the item off cannot select a fallback.
func Claims(p *extension.Extension, point string) bool {
	return p != nil && p.Full != nil && p.Full.ID == p.Record.ID && slices.Contains(p.Full.Items(point), p.Record.ID)
}

// Bind requires a selected, verified local node program and the running revision
// acknowledged by this computer. A hub program or HTTP route could issue actions
// outside the host's approval flow. Older nodes without slot revisions cannot bind.
func Bind(p *extension.Extension, point string, st proto.PluginNodeState, leased bool) (Route, bool) {
	if !Claims(p, point) {
		return Route{}, false
	}
	n := p.Manifest.NodeProgram()
	if !leased || !p.Record.Enabled || p.Problem != "" || p.Record.Remote != nil || p.Record.Source != extension.SourceInstalled ||
		!n.SpeaksRPC() || n.HTTP || p.Manifest.Runtime != nil || n.KeepRunning == extension.KeepAlways ||
		p.Manifest.ID != p.Record.ID || p.Manifest.Version != p.Record.Version || !slices.Contains(p.Manifest.Items(point), p.Record.ID) ||
		st.ID.String() != p.Record.ID || st.Version != p.Record.Version || st.State != host.StateRunning ||
		st.Revision == 0 || st.Revision != Stamp(p.Record.UpdatedAt) {
		return Route{}, false
	}
	return Route{id: st.ID, version: st.Version, revision: st.Revision, installed: p.Record.InstalledAt}, true
}

// Call uses the existing short method names and pins a package call to its release.
func (r Route) Call(ctx context.Context, send func(context.Context, string, any, any) error, builtin, method string, params, out any) error {
	if !r.Ready() {
		return ErrMoved
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	if r.id == "" {
		r.id = proto.PluginNodeExtensionID(builtin)
	}
	return send(ctx, "plugin.node.call", proto.PluginNodeCall{ID: r.id, Version: r.version, Revision: r.revision, Method: method, Params: proto.PluginNodeCallParams(raw)}, out)
}
