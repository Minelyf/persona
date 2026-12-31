package launchers

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/nwverse/persona/server/internal/node/agentexec/modelswitch"
	"github.com/nwverse/persona/server/internal/proto"
)

func gatewayFixture(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	// A resident node also probes listening ports with GET /. Count only
	// requests to the catalog, including those with a malformed query.
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Query().Get("limit") != "1000" {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, `{"data":[`+
			`{"id":"claude-opus-4-8","display_name":"Claude Opus 4.8"},`+
			`{"id":"anthropic-compat/glm-5.3"},`+
			`{"id":"glm-5.3"},`+
			`{"id":"gemini-4-neon-high","display_name":"Gemini 4 Neon (high)"},`+
			`{"id":"gemini-4-neon-xhigh"},`+
			`{"id":"text-embedding-3-large"},`+
			`{"id":"tts-1"},`+
			`{"id":"whisper-1"},`+
			`{"id":"dall-e-3"},`+
			`{"id":"gpt-image-1"},`+
			`{"id":"omni-moderation-latest"},`+
			`{"id":"bge-reranker-v2-m3"},`+
			`{"id":"claude-opus-5-5"},`+
			`{"id":"vendor/claude-x","description":"a vendor's Claude"}]}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, &calls
}

func TestLauncherModelsCarriesOnlyExactGatewayEvidence(t *testing.T) {
	home := fakeCLIHome(t)
	n := start(t, home)
	n.bin = filepath.Join(home, "bin", "personad")
	t.Setenv("TEST_LAUNCH_SCRIPT", n.bin)
	writeFile(t, n.bin, `#!/bin/sh
read request
echo '{"type":"control_response","response":{"subtype":"success","request_id":"persona-models","response":{"models":[{"value":"relay/model-x-1m","resolvedModel":"claude-opus-5-5"},{"value":"relay/window","resolvedModel":"claude-opus-4-8[1m]"}]}}}'
`)
	if err := os.Chmod(n.bin, 0o700); err != nil {
		t.Fatal(err)
	}
	gateway, calls := gatewayFixture(t)
	for _, tc := range []struct {
		name, key string
		exact     bool
	}{
		{name: "with-key", key: "test-key", exact: true},
		{name: "no-key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n.setManaged([]proto.ManagedLauncher{{Name: tc.name, BaseURL: gateway.URL, APIKey: tc.key, Env: modelswitch.GatewayDiscoveryVar + "=1"}})
			before := calls.Load()
			for range 2 { // the second read reuses this launcher's catalog
				got, err := n.models(t.Context(), tc.name, "claude", false)
				if err != nil {
					t.Fatal(err)
				}
				want := []string{"relay/model-x-1m", "relay/window"}
				if tc.exact {
					want = append(want, "anthropic-compat/glm-5.3", "glm-5.3", "gemini-4-neon-high", "gemini-4-neon-xhigh", "vendor/claude-x")
				}
				if !slices.Equal(modelIDs(got.Models), want) {
					t.Fatalf("model ids = %v, want %v", modelIDs(got.Models), want)
				}
				wire, err := json.Marshal(got)
				if err != nil {
					t.Fatal(err)
				}
				t.Logf("launchers.models %s", wire)
				var response struct {
					Models []struct {
						ID              string
						ResolvedOffered *bool `json:"resolved_offered"`
					}
				}
				if err := json.Unmarshal(wire, &response); err != nil {
					t.Fatal(err)
				}
				for _, row := range response.Models {
					wantMark := tc.exact && row.ID == "relay/model-x-1m"
					if mark := row.ResolvedOffered; (mark != nil) != wantMark || mark != nil && !*mark {
						t.Fatalf("gateway evidence for %s: %s", row.ID, wire)
					}
				}
			}
			wantCalls := 0
			if tc.exact {
				wantCalls = 1
			}
			if int(calls.Load()-before) != wantCalls {
				t.Fatalf("gateway GETs = %d, want %d", int(calls.Load()-before), wantCalls)
			}
		})
	}
}

// Anthropic's own API is not a gateway: Claude Code asks it for no list, and neither does the node.
