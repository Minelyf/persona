package launchers

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

func TestAssistantLauncherDiscoveryAndCheckUseShellOnPaseoHost(t *testing.T) {
	home := fakeCLIHome(t)
	n := start(t, home)
	if err := n.useEngine(proto.EnginePaseo); err != nil {
		t.Fatal(err)
	}
	hello := sameKindPaseoHello()
	hello["caps"].(map[string]any)["check"] = true
	hello["launchers"] = []map[string]any{{"name": "mine", "agent": "claude", "models": []map[string]any{{"id": "provider-model"}}}}
	n.runtime(hello, func(method string, _ json.RawMessage) (any, error) {
		return proto.LauncherCheck{OK: true, Model: "provider-model", Answer: "provider answer"}, nil
	})

	for _, purpose := range []string{"", "assistant", ""} {
		raw, err := n.raw("launchers.models", map[string]any{"name": "mine", "purpose": purpose})
		if err != nil {
			t.Fatal(err)
		}
		var got proto.LauncherModels
		if err := json.Unmarshal(raw, &got); err != nil || len(got.Models) != 1 {
			t.Fatalf("%s: %s (%v)", purpose, raw, err)
		}
		if purpose == "assistant" {
			if got.Models[0].Resolved != "model-of-mine" {
				t.Fatalf("assistant got another process's models: %s", raw)
			}
		} else if got.Models[0].ID != "provider-model" {
			t.Fatalf("Agents lost their provider's models: %s", raw)
		}
	}
	for path, data := range map[string]string{
		".claude.json": `{"hasCompletedOnboarding":true}`,
		"bin/claude":   "#!/bin/sh\nprintf '%s\\n' '{\"type\":\"result\",\"result\":\"shell answer\",\"is_error\":false}'\n",
	} {
		if err := os.WriteFile(filepath.Join(home, path), []byte(data), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, purpose := range []string{"", "assistant"} {
		raw, err := n.raw("launchers.check", map[string]any{"name": "mine", "purpose": purpose})
		var got proto.LauncherCheck
		if err != nil || json.Unmarshal(raw, &got) != nil || !got.OK {
			t.Fatalf("%s: %s (%v)", purpose, raw, err)
		}
		want := "provider answer"
		if purpose == "assistant" {
			want = "shell answer"
		}
		if got.Answer != want {
			t.Fatalf("%s check answered from %q, want %q", purpose, got.Answer, want)
		}
	}
}

func TestAssistantModelForwardingCheckDoesNotUseSameNamedEngineProvider(t *testing.T) {
	home := fakeCLIHome(t)
	n := start(t, home)
	if err := n.useEngine(proto.EnginePaseo); err != nil {
		t.Fatal(err)
	}
	hello := sameKindPaseoHello()
	hello["launchers"] = []map[string]any{{"name": "fixed", "agent": "claude", "models": []map[string]any{{"id": "provider-model"}}}}
	n.runtime(hello, nil)
	for _, purpose := range []string{"", "assistant", ""} {
		_, err := n.raw("launchers.model.check", map[string]any{"name": "fixed", "model": "other-model", "purpose": purpose})
		if (err != nil) != (purpose == "assistant") {
			t.Fatalf("purpose %q: fixed shell model forwarding error=%v", purpose, err)
		}
	}
}

func (n *fixture) useEngine(name string) error {
	_, err := n.raw("engine.use", map[string]string{"engine": name})
	return err
}
func sameKindPaseoHello() map[string]any {
	return map[string]any{"runtime": "paseo", "name": "Paseo", "version": "test", "caps": map[string]any{"start": true, "send": true, "interrupt": true, "rename": true, "close": true, "modes": true, "resume": true, "readonly": true, "same_kind": true}}
}
func (n *fixture) runtime(hello any, answer func(string, json.RawMessage) (any, error)) {
	n.t.Helper()
	conn, err := net.DialTimeout("unix", filepath.Join(n.home, "runtime.sock"), 5*time.Second)
	if err != nil {
		n.t.Fatal(err)
	}
	n.t.Cleanup(func() { _ = conn.Close() })
	peer := rpc.New("fixture", conn)
	peer.OnRequest = func(_ context.Context, method string, params json.RawMessage) (any, error) {
		if answer != nil {
			return answer(method, params)
		}
		return map[string]any{}, nil
	}
	go func() { _ = peer.Serve(n.t.Context(), conn) }()
	ctx, cancel := context.WithTimeout(n.t.Context(), 10*time.Second)
	defer cancel()
	if err := peer.Call(ctx, "runtime.hello", hello, nil); err != nil {
		n.t.Fatal(err)
	}
}
