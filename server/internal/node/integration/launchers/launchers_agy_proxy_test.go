package launchers

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/nwverse/persona/server/internal/node/agentexec/agy/panebind"
	"github.com/nwverse/persona/server/internal/node/machineops/launchers"
	mprobe "github.com/nwverse/persona/server/internal/node/machineops/probe"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestBareAgyProxyFunctionRoutesAssistantToConnectedCompanion(t *testing.T) {
	proxyFunc := `agy () {
  HTTPS_PROXY=http://127.0.0.1:7890 HTTP_PROXY=http://127.0.0.1:7890 ALL_PROXY=socks5://127.0.0.1:7890 NO_PROXY=localhost,127.0.0.1 command agy "$@"
}`
	parts := []string{"", "", "", "", "", "", "", "/opt/agent/bin/agy", agyAgent, t.TempDir(), "", proxyFunc}
	ls, _, _, _, agyEnvs := launchers.NewShell(nil, launchers.ProbeTimeout).MergeWithAgyEnv(launchers.ListBegin + strings.Join(parts, "\x1d") + launchers.ListEnd)
	if _, ok := agyEnvs[agyAgent]; !ok {
		t.Fatalf("expected agy proxy env in agyEnvs=%+v", agyEnvs)
	}

	n := start(t, launchKeyHome(t))
	_, err := mprobe.DefaultDiscovery.Refresh(t.Context(), true, func(context.Context) (mprobe.DiscoveryScan, error) {
		return mprobe.NewDiscoveryScan(ls, nil, nil).WithAgy("", agyEnvs), nil
	}, launchers.RCStamp, nil)
	mustNoErr(t, err)
	// Without a connected companion, bare agy stays terminal-only.
	if byName(n.list(false))[agyAgent].Assistant {
		t.Fatal("bare agy proxy wrapper must not resolve an assistant runtime while companion is disconnected")
	}

	hello := assistantRuntimeHello()
	hello["runtime"], hello["agent"], hello["launcher"] = agyAgent, agyAgent, agyAgent
	hello["caps"].(map[string]any)["models"] = true
	hello["caps"].(map[string]any)["supervision_policy"] = true
	hello["launchers"] = []map[string]any{{
		"name":   agyAgent,
		"agent":  agyAgent,
		"model":  "agy-default-model",
		"models": []map[string]any{{"id": "agy-default-model"}},
	}}
	var mu sync.Mutex
	calls := map[string][]json.RawMessage{}
	gotCalls := func(method string) []json.RawMessage {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(calls[method])
	}
	n.runtime(hello, func(method string, raw json.RawMessage) (any, error) {
		mu.Lock()
		calls[method] = append(calls[method], raw)
		mu.Unlock()
		switch method {
		case "launchers.models":
			return map[string]any{"agent": agyAgent, "models": []map[string]any{{"id": "agy-proxy-model"}}}, nil
		case "session.start":
			return map[string]any{"session": map[string]any{"session_id": "agy-proxy-chat", "cwd": n.home, "status": "idle"}}, nil
		default:
			return map[string]any{"ok": true}, nil
		}
	})

	raw, err := n.raw("launchers.list", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	var listed struct{ Launchers []proto.Launcher }
	if err := json.Unmarshal(raw, &listed); err != nil {
		t.Fatal(err)
	}
	got := byName(listed.Launchers)[agyAgent]
	if got.Source != "zshrc" || got.RuntimeFallback {
		t.Fatalf("agy = %+v, want Source=zshrc RuntimeFallback=false (terminal starts stay on shell function)", got)
	}
	if !got.Assistant || !got.SupervisionPolicy || !proto.LauncherSupervisionPolicy(got) {
		t.Fatalf("agy = %+v, want Assistant=true and SupervisionPolicy=true while capable companion is connected", got)
	}
	if got.BuiltinCompanion {
		t.Fatalf("agy = %+v, want BuiltinCompanion=false on shell wrapper", got)
	}
	if got.Model != "agy-default-model" {
		t.Fatalf("agy.Model = %q, want companion default model carried over", got.Model)
	}
	// Terminal Agent starts keep using the shell function; Assistant routes to the connected companion.
	if got.Source != "zshrc" || got.RuntimeFallback {
		t.Fatal("runtimeOf(agy) != nil; terminal starts must stay on the shell wrapper")
	}
	if !got.Assistant {
		t.Fatal("assistantRuntime(agy) = nil, want connected agy companion")
	}
	env, _ := launchers.DiscoveredAgyWrapperEnv(agyAgent)
	ch := panebind.NewChannelSpec(agyAgent, "", env)
	if err != nil || ch == nil || ch.ID != agyAgent || ch.AuthMode != "oauth" ||
		ch.Env["HTTPS_PROXY"] != "http://127.0.0.1:7890" || ch.Env["NO_PROXY"] != "localhost,127.0.0.1,::1" {
		t.Fatalf("agyChannelForRuntime(agy) = (%+v, %v)", ch, err)
	}

	// Assistant model discovery & send deliver the validated proxy channel spec to the companion.
	modelsRaw, err := n.raw("launchers.models", map[string]any{"name": agyAgent, "purpose": "assistant"})
	if err != nil || !strings.Contains(string(modelsRaw), `"id":"agy-proxy-model"`) {
		t.Fatalf("launchers.models(agy) = %s, %v", modelsRaw, err)
	}
	var modelsCalls []map[string]any
	for _, raw := range gotCalls("launchers.models") {
		var params map[string]any
		_ = json.Unmarshal(raw, &params)
		modelsCalls = append(modelsCalls, params)
	}
	if len(modelsCalls) != 1 || modelsCalls[0]["launcher"] != agyAgent {
		t.Fatalf("companion launchers.models calls = %+v", modelsCalls)
	}
	if _, err := n.raw("assistant.send", map[string]any{
		"launcher": agyAgent,
		"cwd":      filepath.Join(n.home, ".persona", "assistant"),
		"text":     "hello via proxy wrapper",
		"model":    "agy-proxy-model",
	}); err != nil {
		t.Fatal(err)
	}
	if len(gotCalls("session.start")) != 1 || len(gotCalls("session.send")) != 1 {
		t.Fatalf("expected runtime session.start + session.send, got start=%d send=%d", len(gotCalls("session.start")), len(gotCalls("session.send")))
	}
	var start map[string]any
	_ = json.Unmarshal(gotCalls("session.start")[0], &start)
	startCh, _ := start["channel"].(map[string]any)
	startEnv, _ := startCh["env"].(map[string]any)
	if start["assistant"] != true || startCh["id"] != agyAgent || startEnv["HTTPS_PROXY"] != "http://127.0.0.1:7890" {
		t.Fatalf("session.start params = %+v", start)
	}
}
func assistantRuntimeHello() map[string]any {
	return map[string]any{"runtime": "dsh", "name": "DSH", "launcher": "dsh",
		"caps": map[string]any{"start": true, "send": true, "interrupt": true, "assistant": true}}
}

const agyAgent = "agy"

func (n *fixture) list(refresh bool) []proto.Launcher {
	n.t.Helper()
	var result struct{ Launchers []proto.Launcher }
	n.call("launchers.list", map[string]bool{"refresh": refresh}, &result)
	return result.Launchers
}
