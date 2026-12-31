package runtime

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/rpc"
)

// A runtime's launcher is a launcher too, though no shell lists it.
func TestLauncherModelsKnowsRuntimeLaunchers(t *testing.T) {
	n := startDynamicNode(t)
	conn := dialRuntimeSocket(t, n.socket)
	defer conn.Close()
	rt := rpc.New("test", conn)
	rt.OnRequest = func(context.Context, string, json.RawMessage) (any, error) { return map[string]any{}, nil }
	go func() { _ = rt.Serve(n.ctx, conn) }()
	ctx, cancel := context.WithTimeout(n.ctx, 10*time.Second)
	defer cancel()
	registerRuntime(t, rt.Call(ctx, "runtime.hello", map[string]any{"runtime": "fixture-models", "agent": "reviewer", "launcher": "fixture-models", "caps": map[string]bool{"start": true}}, nil))
	var name string
	for _, l := range listLaunchers(t, ctx, n.hub) {
		if l.Name == "fixture-models" {
			name = l.Name
		}
	}
	if name == "" {
		t.Fatal("no runtime launcher")
	}
	params, _ := json.Marshal(map[string]any{"name": name})
	if err := n.hub.Call(ctx, "launchers.models", params, nil); err != nil && strings.Contains(err.Error(), "unknown launcher") {
		t.Fatalf("%s refused: %v", name, err)
	}
}

func registerRuntime(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
