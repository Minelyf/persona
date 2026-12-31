package nodeslots_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/extension"
	"github.com/nwverse/persona/server/internal/extmgr/nodeslots"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestNodeProviderBinding(t *testing.T) {
	const point = "iphone"
	at := time.Unix(100, 0)
	manifest := &extension.Manifest{ID: "controls", Version: "1.0.0", Node: &extension.NodeRuntime{Machines: "computers"},
		Contributes: map[string]json.RawMessage{point: json.RawMessage(`[{"id":"controls"}]`)}}
	p := extension.Extension{Full: manifest, Manifest: manifest, Record: extension.Record{ID: manifest.ID, Version: manifest.Version,
		Source: extension.SourceInstalled, Enabled: true, UpdatedAt: at, InstalledAt: at}}
	state := proto.PluginNodeState{ID: "controls", Version: manifest.Version, State: "running", Revision: nodeslots.Stamp(at)}
	if _, ok := nodeslots.Bind(&p, point, state, true); !ok {
		t.Fatal("live provider refused")
	}
	if _, ok := nodeslots.Bind(&p, point, state, false); ok {
		t.Fatal("expired lease accepted")
	}
	for name, change := range map[string]func(*proto.PluginNodeState){
		"other package":  func(s *proto.PluginNodeState) { s.ID = "other" },
		"old release":    func(s *proto.PluginNodeState) { s.Version = "0.9.0" },
		"no revision":    func(s *proto.PluginNodeState) { s.Revision = 0 },
		"prior settings": func(s *proto.PluginNodeState) { s.Revision-- },
		"stopped":        func(s *proto.PluginNodeState) { s.State = "stopped" },
	} {
		st := state
		change(&st)
		if _, ok := nodeslots.Bind(&p, point, st, true); ok {
			t.Errorf("accepted %s", name)
		}
	}
	for name, change := range map[string]func(*extension.Manifest){
		"hub runtime":           func(m *extension.Manifest) { m.Runtime = &extension.Runtime{} },
		"HTTP":                  func(m *extension.Manifest) { m.Node.HTTP = true },
		"no RPC":                func(m *extension.Manifest) { m.Node.RPC = "none" },
		"no lease":              func(m *extension.Manifest) { m.Node.KeepRunning = extension.KeepAlways },
		"no program":            func(m *extension.Manifest) { m.Node = nil },
		"disabled contribution": func(m *extension.Manifest) { m.Contributes = nil },
	} {
		m, n := *manifest, *manifest.Node
		m.Node = &n
		change(&m)
		p.Manifest = &m
		if !nodeslots.Claims(&p, point) {
			t.Fatalf("%s silently fell back to the built-in", name)
		}
		if _, ok := nodeslots.Bind(&p, point, state, true); ok {
			t.Errorf("accepted %s", name)
		}
	}
}
