package link

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAccessGatewayPairControlAndStream(t *testing.T) {
	hub := newSSHTestHub(t, "/team")
	var generation atomic.Int32
	gateway := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, secret := "fixture-id", "fixture-secret"
		switch generation.Load() {
		case 1:
			id, secret = "next-id", "next-secret"
		case 2:
			id, secret = "", ""
		}
		if r.URL.Path == "/team"+healthPath && r.Header.Get("Authorization") != "" {
			t.Error("health probe sent the device credential")
		}
		if r.Header.Get("CF-Access-Client-Id") != id || r.Header.Get("CF-Access-Client-Secret") != secret {
			http.Error(w, "missing gateway credentials", http.StatusForbidden)
			return
		}
		// The hub independently checks the pairing and device bearers on all three requests.
		hub.srv.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(gateway.Close)
	testCA(t, gateway)
	path := newConfigPath(t)
	requireNoError(t, writeIndented(path, map[string]any{"access": map[string]string{
		"origin": gateway.URL, "prefix": "CF-Access", "client_id": "fixture-id", "client_secret": "fixture-secret",
	}}))
	raw := "persona://link?" + url.Values{"url": {gateway.URL + "/team"}, "hub": {"h1"}, "machine": {"laptop"}, "token": {"jp_pair"}}.Encode()
	c, err := Pair(t.Context(), raw, "", "", path)
	requireNoError(t, err)
	requireThat(t, c.SystemTrust(), "pairing lost system trust")
	requireThat(t, hubProbe(c)(t.Context()), "gateway rejected health probe")
	logs := &diagnosticLines{}
	_, stop := runLink(t, Options{Path: path, Target: newFakeNode(t).path, PairCheck: 20 * time.Millisecond, Logf: logs.logf})
	control := receiveWithin(t, hub.links, 5*time.Second, "missing control connection")
	checkProxyStream(t, hub, control.conn)

	generation.Store(1)
	requireNoError(t, SetAccess(path, gateway.URL, "CF-Access", "next-id", "next-secret"))
	rotated := receiveWithin(t, hub.links, 5*time.Second, "rotation did not reconnect")
	checkProxyStream(t, hub, rotated.conn)
	generation.Store(2)
	requireNoError(t, ClearAccess(path))
	cleared := receiveWithin(t, hub.links, 5*time.Second, "removal did not reconnect")
	checkProxyStream(t, hub, cleared.conn)
	stop()
	for _, value := range []string{"fixture-id", "fixture-secret", "next-id", "next-secret"} {
		checkThat(t, !strings.Contains(logs.text(), value), "gateway credential in diagnostics")
	}
}

func TestAccessOriginAndRedirects(t *testing.T) {
	var visits atomic.Int32
	other := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		visits.Add(1)
		if r.Header.Get("CF-Access-Client-Id") != "" || r.Header.Get("CF-Access-Client-Secret") != "" {
			t.Error("gateway credentials reached a different port")
		}
	}))
	t.Cleanup(other.Close)
	gateway := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/public" {
			if r.Header.Get("CF-Access-Client-Id") != "" || r.Header.Get("CF-Access-Client-Secret") != "" {
				t.Error("unexpected credentials")
			}
			return
		}
		if r.Header.Get("CF-Access-Client-Id") != "fixture-id" || r.Header.Get("CF-Access-Client-Secret") != "fixture-secret" {
			t.Error("missing credentials on original request")
		}
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(gateway.Close)
	testCA(t, gateway)
	a := serviceToken{Origin: gateway.URL, Prefix: "CF-Access", ClientID: "fixture-id", ClientSecret: "fixture-secret"}
	client := hubClient(&Config{Trust: TrustSystem, Access: a}, nil, nil)
	defer client.CloseIdleConnections()
	resp, err := client.Get(gateway.URL)
	requireNoError(t, err)
	resp.Body.Close()
	requireEqual(t, resp.StatusCode, http.StatusTemporaryRedirect)
	_, err = controlSocket(t.Context(), client, gateway.URL, "device", "lan", 1)
	requireThat(t, err != nil, "control accepted redirect")
	requireEqual(t, visits.Load(), int32(0))

	resp, err = client.Get(other.URL)
	requireNoError(t, err)
	resp.Body.Close()
	requireEqual(t, visits.Load(), int32(1))
	for _, c := range []Config{{Trust: TrustSystem}, {Trust: TrustSystem, FP: pinOf(gateway), Access: a}} {
		public := hubClient(&c, nil, nil)
		defer public.CloseIdleConnections()
		resp, err := public.Get(gateway.URL + "/public")
		requireNoError(t, err)
		resp.Body.Close()
	}
}

func TestAccessOriginValidation(t *testing.T) {
	a := serviceToken{Prefix: "Example", ClientID: "synthetic", ClientSecret: "fixture", Origin: "https://Gateway.Example/"}
	requireEqual(t, a.origin(), "https://gateway.example:443")
	for _, raw := range []string{"http://gateway.example", "https://user@gateway.example", "https://gateway.example:", "https://gateway.example:65536", "https://gateway.example/path", "https://gateway.example?", "https://gateway.example#", "https:///missing", "https://[gateway.example]"} {
		a.Origin = raw
		checkThat(t, a.origin() == "", "accepted invalid origin %q", raw)
	}
}
