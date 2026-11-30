package extmgr

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/nwverse/persona/server/internal/extension"
)

func TestExtensionDetailSetupMetadata(t *testing.T) {
	h := extensionSettingsHub(t)
	m, err := extension.Parse([]byte(`{
		"manifest_version":1,"id":"example-setup","name":"Example Setup","version":"1.0.0",
		"contributes":{"prompts":[{"id":"p","kind":"quick","title":"Example","text":"Hello"}]},
		"configuration":{"type":"object","properties":{
			"accounts":{"type":"array","maxItems":2,"x-secret":{"name":"account_key","title":"Account key","section":"channel"},
				"items":{"type":"object","properties":{"name":{"type":"string"}}}}
		}},
		"secrets":[{"name":"api_key","title":"API key","section":"connection"},{"name":"legacy_key","title":"Legacy key"}],
		"setup_guide":{"title":"Connect your account","summary":"Create and save a key.","steps":[
			{"title":"Open settings","description":"Create a key.","url":"https://example.com/settings","link_label":"Account settings"},
			{"title":"Save the key"}
		]}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := h.extensions.reg.AddBuiltin(m, t.TempDir(), true); err != nil {
		t.Fatal(err)
	}
	if err := h.extensions.reg.SetConfig(t.Context(), m.ID, json.RawMessage(`{"accounts":[{"name":"Example account"}]}`), "test"); err != nil {
		t.Fatal(err)
	}
	var guide map[string]any
	if err := json.Unmarshal([]byte(`{"title":"Connect your account","summary":"Create and save a key.","steps":[
		{"title":"Open settings","description":"Create a key.","url":"https://example.com/settings","link_label":"Account settings"},
		{"title":"Save the key"}
	]}`), &guide); err != nil {
		t.Fatal(err)
	}
	mux := h.routes()
	for _, tc := range []struct {
		path       string
		entryLists bool
	}{
		{"/api/v1/extensions/example-setup/-/", false},
		{"/api/v1/extensions/example-setup/-/?entry_lists=1", true},
		{"/api/v1/plugins/example-setup/-/", false},
	} {
		t.Run(tc.path, func(t *testing.T) {
			code, out := call(t, mux, "GET", tc.path, h.cfg.Token, "")
			if code != 200 || !reflect.DeepEqual(out["setup_guide"], guide) {
				t.Fatalf("detail status = %d, setup_guide = %#v", code, out["setup_guide"])
			}
			secrets, ok := out["secrets"].([]any)
			want := 2
			if tc.entryLists {
				want++
			}
			if !ok || len(secrets) != want {
				t.Fatalf("secrets = %#v, want %d rows", out["secrets"], want)
			}
			if first := secrets[0].(map[string]any); first["name"] != "api_key" || first["section"] != "connection" || first["set"] != false {
				t.Fatalf("unexpected fixed secret: %#v", first)
			}
			if second := secrets[1].(map[string]any); second["name"] != "legacy_key" {
				t.Fatalf("unexpected second secret: %#v", second)
			} else if _, hasSection := second["section"]; hasSection {
				t.Fatalf("legacy secret has section: %#v", second)
			}
			if tc.entryLists {
				entry := secrets[2].(map[string]any)
				if entry["list"] != "accounts" || entry["section"] != "channel" {
					t.Fatalf("unexpected entry secret: %#v", entry)
				}
			}
		})
	}
	code, out := call(t, mux, "GET", "/api/v1/extensions/example-bare/-/", h.cfg.Token, "")
	if _, hasGuide := out["setup_guide"]; code != 200 || hasGuide {
		t.Fatalf("legacy detail status = %d, body = %#v", code, out)
	}
	code, out = call(t, mux, "GET", "/api/v1/extensions", h.cfg.Token, "")
	if code != 200 {
		t.Fatalf("extension list status = %d", code)
	}
	for _, row := range out["extensions"].([]any) {
		if _, hasGuide := row.(map[string]any)["setup_guide"]; hasGuide {
			t.Fatalf("extension summary includes a setup guide: %#v", row)
		}
	}
}
