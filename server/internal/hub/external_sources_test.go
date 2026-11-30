package hub

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/extwire"
)

func TestExternalSourceRoutesRequireFullCredentials(t *testing.T) {
	registered := routePatterns(t)
	for _, pattern := range []string{
		assistantwire.ExternalBindingsListRoute, assistantwire.ExternalBindingsCreateRoute,
		assistantwire.ExternalBindingsUpdateRoute, assistantwire.ExternalBindingsDeleteRoute,
		assistantwire.ExternalBindingsLookupRoute, assistantwire.ExternalBindingsSummaryRoute,
		assistantwire.ExternalPoliciesReadRoute, assistantwire.ExternalPoliciesBatchReadRoute,
		assistantwire.ExternalPoliciesWriteRoute, assistantwire.ExternalPolicyEffectiveRoute,
	} {
		if !slices.Contains(registered, pattern) {
			t.Errorf("%s is not relayed", pattern)
		}
		if scope := extwire.RouteScopes[pattern]; scope != "" {
			t.Errorf("%s grants extension scope %q", pattern, scope)
		}
		method, path, _ := strings.Cut(pattern, " ")
		for _, role := range []string{roleAnswer, roleLink, rolePeer, roleLinkPair, rolePeerPair} {
			if allowed(principal{Role: role}, method, strings.ReplaceAll(path, "{id}", "fixture")) {
				t.Errorf("%s can call %s", role, pattern)
			}
		}
	}
}

func TestExternalSourcePolicyRelaysToManager(t *testing.T) {
	h, srv, _ := newBusHub(t)
	got := make(chan assistantwire.HTTPRequest, 1)
	helloAssistant(t, h, srv, func(_ context.Context, method string, params json.RawMessage) (any, error) {
		if method == assistantwire.MethodTools {
			return struct {
				Tools []string `json:"tools"`
			}{Tools: []string{}}, nil
		}
		var r assistantwire.HTTPRequest
		if method != assistantwire.MethodHTTP || json.Unmarshal(params, &r) != nil {
			return nil, errors.New("unexpected route dispatch")
		}
		got <- r
		return assistantwire.HTTPResponse{Status: http.StatusOK, Body: []byte(`{"policy":{}}`)}, nil
	})
	query := url.Values{"external_ref": {`{"provider":"lark"}`}}.Encode()
	for _, tc := range []struct{ method, path, query, body string }{
		{http.MethodPut, assistantwire.ExternalPoliciesPath, query, `{"mode":"off"}`},
		{http.MethodPost, assistantwire.ExternalPoliciesPath + "/batch", "", `{"external_refs":[{"provider":"lark"}]}`},
	} {
		t.Run(tc.method, func(t *testing.T) {
			req, err := http.NewRequestWithContext(t.Context(), tc.method, srv.URL+tc.path, strings.NewReader(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			req.URL.RawQuery = tc.query
			req.Header.Set("Authorization", "Bearer "+h.cfg.Token)
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			if res.StatusCode != http.StatusOK {
				t.Fatalf("policy request: %d", res.StatusCode)
			}
			select {
			case r := <-got:
				if r.Method != tc.method || r.Path != tc.path || r.Query != tc.query || string(r.Body) != tc.body ||
					!slices.Equal(r.Header[assistantwire.RoleHeader], []string{roleFull}) {
					t.Fatalf("unexpected request relayed to the manager: %+v", r)
				}
			default:
				t.Fatal("no request reached the manager")
			}
		})
	}
}
