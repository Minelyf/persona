package launchers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/modelhttp"
	"github.com/nwverse/persona/server/internal/node/agentexec/codex/codexmodel"
	"github.com/nwverse/persona/server/internal/node/agentexec/codex/codexstart"
	light "github.com/nwverse/persona/server/internal/node/agentexec/light"
	"github.com/nwverse/persona/server/internal/node/agentexec/modelswitch"
	"github.com/nwverse/persona/server/internal/proto"
)

type nodeRoundTrip func(*http.Request) (*http.Response, error)

func (f nodeRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCodexManagedEnvAndLaunchArgsStripLegacyResponsesSuffix(t *testing.T) {
	legacy := proto.ManagedLauncher{
		Name:    "legacy-codex",
		Agent:   "codex",
		BaseURL: "https://gw.example/v1/responses",
		APIKey:  "sk-codex",
		Model:   "gpt-5.4",
	}
	env := ManagedEnv(legacy)
	wantEnv := []string{"OPENAI_BASE_URL=https://gw.example/v1", "OPENAI_API_KEY=sk-codex"}
	if !slices.Equal(env, wantEnv) {
		t.Fatalf("managedEnv = %v, want %v", env, wantEnv)
	}

	argv := launchArgv("codex", []string{"exec", "hi"}, nil, "", "gpt-5.4", env, "")
	wantArgv := []string{
		"codex",
		"-c", `model_provider="persona-launcher"`,
		"-c", `model_providers.persona-launcher={name="Persona launcher",base_url="https://gw.example/v1",wire_api="responses",env_key="OPENAI_API_KEY"}`,
		"-m", "gpt-5.4",
		"exec", "hi",
	}
	if !slices.Equal(argv, wantArgv) {
		t.Fatalf("launchArgv = %v, want %v", argv, wantArgv)
	}

	catIn, ok := CodexCatalogInputOf(legacy)
	if !ok || catIn.base != "https://gw.example/v1" {
		t.Fatalf("CodexCatalogInputOf = %+v, %v", catIn, ok)
	}

	piProv, ok := light.ProviderOf(legacy)
	if !ok || piProv.BaseURL != "https://gw.example/v1" {
		t.Fatalf("light.ProviderOf = %+v, %v", piProv, ok)
	}
}

func TestCodexOpenCodeGoSessionHeaderInLaunchCatalogAndPi(t *testing.T) {
	oc := proto.ManagedLauncher{
		Name:    "opencode-codex",
		Agent:   "codex",
		BaseURL: "https://opencode.ai/inference/go/openai/v1/responses",
		APIKey:  "sk-codex",
		Model:   "gpt-5.4",
	}
	wantSession := modelhttp.OpenCodeSessionID("launcher:opencode-codex")
	env := ManagedEnv(oc)
	wantEnv := []string{
		"OPENAI_BASE_URL=https://opencode.ai/inference/go/openai/v1",
		"OPENAI_API_KEY=sk-codex",
		codexstart.OpenCodeSessionEnv + "=" + wantSession,
	}
	if !slices.Equal(env, wantEnv) {
		t.Fatalf("managedEnv = %v, want %v", env, wantEnv)
	}
	if !slices.Contains(modelswitch.EnvClearFor(oc), codexstart.OpenCodeSessionEnv) {
		t.Fatalf("envClearFor missing %s: %v", codexstart.OpenCodeSessionEnv, modelswitch.EnvClearFor(oc))
	}

	argv := launchArgv("codex", []string{"exec", "hi"}, nil, "", "gpt-5.4", env, "")
	wantArgv := []string{
		"codex",
		"-c", `model_provider="persona-launcher"`,
		"-c", `model_providers.persona-launcher={name="Persona launcher",base_url="https://opencode.ai/inference/go/openai/v1",wire_api="responses",env_key="OPENAI_API_KEY",env_http_headers={"x-opencode-session"="PERSONA_OPENCODE_SESSION"}}`,
		"-m", "gpt-5.4",
		"exec", "hi",
	}
	if !slices.Equal(argv, wantArgv) {
		t.Fatalf("launchArgv = %v, want %v", argv, wantArgv)
	}

	// Explicit x-opencode-session in custom Headers overrides the derived ID.
	withHdr := oc
	withHdr.Headers = "X-OpenCode-Session: ses-explicit"
	if got := codexstart.EnvValue(ManagedEnv(withHdr), codexstart.OpenCodeSessionEnv); got != "ses-explicit" {
		t.Fatalf("explicit header session = %q, want ses-explicit", got)
	}

	// Catalog probe attaches the same per-provider x-opencode-session header.
	catIn, ok := CodexCatalogInputOf(oc)
	if !ok {
		t.Fatal("CodexCatalogInputOf failed")
	}
	oldTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = oldTransport })
	var mu sync.Mutex
	var gotHeaders []string
	http.DefaultTransport = nodeRoundTrip(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		gotHeaders = append(gotHeaders, r.URL.Path+"="+r.Header.Get(modelhttp.OpenCodeSessionHeader))
		mu.Unlock()
		if r.Header.Get(modelhttp.OpenCodeSessionHeader) == "" {
			return &http.Response{StatusCode: http.StatusBadRequest, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"type":"error"}`)), Request: r}, nil
		}
		if strings.HasSuffix(r.URL.Path, "/models") {
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(codexCatalogBody)), Request: r}, nil
		}
		return &http.Response{StatusCode: http.StatusNotFound, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`)), Request: r}, nil
	})
	catalogURL, sure := catIn.Probe(context.Background(), codexmodel.CatalogProbeConfig{Paths: []string{"/models", "/codex/models"}, Timeout: 5 * time.Second, MaxBytes: 32 << 20, SessionEnv: codexstart.OpenCodeSessionEnv, NewClient: GatewayClient}, "0.169.0")
	if catalogURL != "https://opencode.ai/inference/go/openai/v1/models" || !sure {
		t.Fatalf("probeCodexCatalog = (%q, %v)", catalogURL, sure)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, entry := range gotHeaders {
		if !strings.HasSuffix(entry, "="+wantSession) {
			t.Fatalf("catalog probe header mismatch: %v", gotHeaders)
		}
	}

	// pi provider registration also carries x-opencode-session on OpenCode Go Codex and Claude entries.
	piProv, ok := light.ProviderOf(oc)
	if !ok || piProv.Headers[modelhttp.OpenCodeSessionHeader] != wantSession {
		t.Fatalf("light.ProviderOf = %+v, %v", piProv, ok)
	}
}

func catalogJSON(entries ...map[string]any) string {
	b, _ := json.Marshal(map[string]any{"models": entries})
	return string(b)
}

func catalogEntry(slug, visibility string, levels ...string) map[string]any {
	ls := []map[string]any{}
	for _, l := range levels {
		ls = append(ls, map[string]any{"effort": l, "description": l})
	}
	return map[string]any{"slug": slug, "display_name": slug, "description": "From example-gateway", "visibility": visibility,
		"supported_reasoning_levels": ls, "shell_type": "shell_command", "supported_in_api": true, "priority": 1,
		"support_verbosity": false, "truncation_policy": map[string]any{"mode": "tokens", "limit": 10000},
		"experimental_supported_tools": []string{}, "context_window": 1000000}
}

// codexCatalogBody is a Codex model catalog as a gateway serves it: a listed model with levels, one that takes none,
// and a hidden one.
var codexCatalogBody = catalogJSON(catalogEntry("example-big", "list", "low", "high"), catalogEntry("example-plain", "list"),
	catalogEntry("example-hidden", "hide", "low"))
