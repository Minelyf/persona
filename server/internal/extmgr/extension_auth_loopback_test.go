package extmgr

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/extension"
	"github.com/nwverse/persona/server/internal/extension/host"
	pserve "github.com/nwverse/persona/server/internal/extension/serve"
	"github.com/nwverse/persona/server/internal/extwire"
)

func startLoopbackAuthExtension(t *testing.T, id string, flows []string, handler pserve.Handler) (*Manager, *host.Proc) {
	t.Helper()
	h, _ := extensionTestHub(t)
	sock := filepath.Join(shortTempDir(t), "lb-auth.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	serveCtx, stopServe := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func(c net.Conn) {
				defer wg.Done()
				defer c.Close()
				_ = pserve.Serve(serveCtx, c, c, pserve.Program{
					ID:         id,
					Version:    "1.0.0",
					Namespaces: map[string]pserve.Handler{"auth": handler},
				})
			}(conn)
		}
	}()
	t.Cleanup(func() {
		stopServe()
		_ = ln.Close()
		wg.Wait()
	})

	devDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(devDir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(devDir, "bin", "noop"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	authSpec := map[string]any{"title": "OAuth Sign-In", "description": "Sign in via browser"}
	if len(flows) > 0 {
		authSpec["flows"] = flows
	}
	platform := runtime.GOOS + "-" + runtime.GOARCH
	manifestJSON, err := json.Marshal(map[string]any{
		"manifest_version": extension.ManifestVersion,
		"id":               id,
		"name":             "Loopback Auth Test",
		"version":          "1.0.0",
		"engines":          map[string]any{"plugin_protocol": extension.Protocol},
		"runtime":          map[string]any{"command": map[string]string{platform: "bin/noop"}},
		"contributes": map[string]any{
			"ui": []map[string]any{{"id": "home", "title": "Home", "placement": "extension_page"}},
		},
		"auth": authSpec,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(devDir, extension.ManifestFile), manifestJSON, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := h.extensions.reg.AddDev(devDir, nil, nil); err != nil {
		t.Fatal(err)
	}
	proc := host.Start(serveCtx, host.Spec{
		ID:        id,
		Name:      "Loopback Auth Test",
		RPC:       true,
		RPCSocket: sock,
		Startup:   true,
		Init: func(context.Context) (extension.InitializeParams, error) {
			return extension.InitializeParams{Protocol: extension.Protocol}, nil
		},
	})
	t.Cleanup(func() { proc.Stop() })
	wctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := proc.Wait(wctx); err != nil {
		t.Fatalf("proc.Wait: %v", err)
	}
	h.extensions.mu.Lock()
	old := h.extensions.byID[id]
	h.extensions.byID[id] = &hubExtension{id: id, proc: proc}
	h.extensions.mu.Unlock()
	if old != nil && old.proc != nil {
		old.proc.Stop()
	}
	return h, proc
}

func doAuthReq(t *testing.T, mux http.Handler, method, path, token, body string, headers map[string]string) (int, map[string]any) {
	t.Helper()
	var rBody *bytes.Reader
	if body != "" {
		rBody = bytes.NewReader([]byte(body))
	} else {
		rBody = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, rBody)
	req.RemoteAddr = "127.0.0.1:41234"
	req.Host = "192.0.2.1:7777"
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		switch k {
		case "Host":
			req.Host = v
		case "RemoteAddr":
			req.RemoteAddr = v
		default:
			req.Header.Set(k, v)
		}
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	var out map[string]any
	if rec.Body.Len() > 0 {
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
	}
	return rec.Code, out
}

func TestExtensionAuthStepCallbackValidation(t *testing.T) {
	var lastCB atomic.Value
	h, _ := startLoopbackAuthExtension(t, "example-cb", []string{"loopback_oauth", "steps"}, func(_ context.Context, method string, params json.RawMessage) (any, error) {
		switch method {
		case "status":
			return wire.AuthStatus{State: wire.AuthStateSignedOut}, nil
		case "step":
			var p wire.AuthStepParams
			_ = json.Unmarshal(params, &p)
			lastCB.Store(p.CallbackURL)
			if p.CallbackURL != "" {
				return wire.AuthPrompt{
					Step:  "oauth",
					Kind:  wire.AuthPromptKindLoopbackOauth,
					URL:   "https://accounts.example.com/authorize",
					State: "csrf-state-xyz",
				}, nil
			}
			return wire.AuthPrompt{
				Step:   "manual",
				URL:    "https://accounts.example.com/authorize",
				Fields: []wire.AuthField{{Name: "code", Label: "Code"}},
			}, nil
		default:
			return nil, pserve.UnknownMethod("auth." + method)
		}
	})
	mux := h.routes()
	master := h.cfg.Token

	// GET auth exposes declared flows.
	code, authView := doAuthReq(t, mux, http.MethodGet, "/api/v1/extensions/example-cb/-/auth", master, "", nil)
	if code != http.StatusOK || fmt.Sprint(authView["flows"]) != "[loopback_oauth steps]" {
		t.Fatalf("GET auth = %d %v", code, authView)
	}

	// Valid loopback callback URLs pass through and return loopback_oauth prompt + state.
	for _, cb := range []string{
		"http://127.0.0.1:43210/callback",
		"http://localhost:43211/cb",
		"http://[::1]:43212/callback",
	} {
		code, out := doAuthReq(t, mux, http.MethodPost, "/api/v1/extensions/example-cb/-/auth/step", master,
			fmt.Sprintf(`{"step":"","callback_url":%q}`, cb), nil)
		if code != http.StatusOK || out["kind"] != "loopback_oauth" || out["state"] != "csrf-state-xyz" || lastCB.Load() != cb {
			t.Fatalf("valid callback %q: code=%d out=%v lastCB=%v", cb, code, out, lastCB.Load())
		}
	}

	// Invalid callback URLs are rejected before calling the extension.
	for _, bad := range []string{
		"https://127.0.0.1:8080/callback",
		"http://example.com:8080/callback",
		"http://" + netip.AddrFrom4([4]byte{10, 0, 0, 1}).String() + ":8080/callback",
		"http://" + netip.AddrFrom4([4]byte{192, 168, 1, 5}).String() + ":8080/callback",
		"http://user@127.0.0.1:8080/callback",
		"http://127.0.0.1:8080/callback#frag",
		"http://127.0.0.1:8080\\callback",
		"http://127.0.0.1:8080/callback\n",
		"http://127.0.0.1/callback",
	} {
		code, out := doAuthReq(t, mux, http.MethodPost, "/api/v1/extensions/example-cb/-/auth/step", master,
			fmt.Sprintf(`{"step":"","callback_url":%q}`, bad), nil)
		if code != http.StatusBadRequest || out["code"] != "invalid_callback_url" {
			t.Fatalf("invalid callback %q: code=%d out=%v", bad, code, out)
		}
	}

	// Empty callback_url falls back to standard fields step.
	code, out := doAuthReq(t, mux, http.MethodPost, "/api/v1/extensions/example-cb/-/auth/step", master, `{"step":""}`, nil)
	if code != http.StatusOK || out["step"] != "manual" || lastCB.Load() != "" {
		t.Fatalf("fallback step: code=%d out=%v lastCB=%v", code, out, lastCB.Load())
	}
}

func TestExtensionAuthHubLoopbackLifecycle(t *testing.T) {
	var signedIn atomic.Bool
	var exchanges atomic.Int32
	var receivedCB atomic.Value
	h, _ := startLoopbackAuthExtension(t, "example-lb", []string{"loopback_oauth", "steps"}, func(_ context.Context, method string, params json.RawMessage) (any, error) {
		switch method {
		case "status":
			if signedIn.Load() {
				return wire.AuthStatus{State: wire.AuthStateSignedIn, Account: "user@example.com"}, nil
			}
			return wire.AuthStatus{State: wire.AuthStateSignedOut}, nil
		case "step":
			var p wire.AuthStepParams
			_ = json.Unmarshal(params, &p)
			if p.Step == "" {
				receivedCB.Store(p.CallbackURL)
				return wire.AuthPrompt{
					Step:  "oauth",
					Kind:  wire.AuthPromptKindLoopbackOauth,
					URL:   "https://accounts.example.com/authorize?state=expected-state-1",
					State: "expected-state-1",
				}, nil
			}
			exchanges.Add(1)
			if p.Values["code"] == "good-code" && p.Values["state"] == "expected-state-1" {
				signedIn.Store(true)
				return wire.AuthPrompt{Done: true, Account: "user@example.com"}, nil
			}
			return wire.AuthPrompt{Step: "oauth", Error: "bad code"}, nil
		default:
			return nil, pserve.UnknownMethod("auth." + method)
		}
	})
	mux := h.routes()
	master := h.cfg.Token

	// Remote request without X-Persona-Loopback-Origin is rejected with 403 loopback_only.
	code, out := doAuthReq(t, mux, http.MethodPost, "/api/v1/extensions/example-lb/-/auth/loopback", master, `{}`, nil)
	if code != http.StatusForbidden || out["code"] != "loopback_only" {
		t.Fatalf("remote loopback start: %d %v", code, out)
	}

	// Same-machine request with loopback origin creates a one-time session.
	code, out = doAuthReq(t, mux, http.MethodPost, "/api/v1/extensions/example-lb/-/auth/loopback", master, `{}`,
		map[string]string{"Host": "127.0.0.1:7777", "RemoteAddr": "127.0.0.1:41234"})
	if code != http.StatusOK {
		t.Fatalf("loopback start: %d %v", code, out)
	}
	tok, _ := out["session_token"].(string)
	cbURL, _ := out["callback_url"].(string)
	if !extwire.ValidLoopbackToken(tok) || cbURL != "http://127.0.0.1:7777"+extwire.LoopbackCallbackPrefix+tok || receivedCB.Load() != cbURL {
		t.Fatalf("unexpected start payload: tok=%q cb=%q got=%v", tok, cbURL, receivedCB.Load())
	}

	// Poll before callback returns pending.
	code, poll := doAuthReq(t, mux, http.MethodGet, "/api/v1/extensions/example-lb/-/auth/loopback/"+tok, master, "", nil)
	if code != http.StatusOK || poll["outcome"] != string(extwire.LoopbackOutcomePending) {
		t.Fatalf("poll pending: %d %v", code, poll)
	}

	// Wrong state is rejected without consuming the session or calling auth.step.
	res, err := h.completeLoopbackAuthCallback(context.Background(), extwire.LoopbackAuthCallbackParams{
		Token: tok, Code: "good-code", State: "wrong-state",
	})
	if err != nil || res.Outcome != extwire.LoopbackOutcomeStateMismatch || exchanges.Load() != 0 {
		t.Fatalf("state mismatch: res=%+v err=%v exchanges=%d", res, err, exchanges.Load())
	}

	// Valid callback completes auth.step, broadcasts extension_auth, and cannot be replayed.
	res, err = h.completeLoopbackAuthCallback(context.Background(), extwire.LoopbackAuthCallbackParams{
		Token: tok, Code: "good-code", State: "expected-state-1",
	})
	if err != nil || res.Outcome != extwire.LoopbackOutcomeCompleted || exchanges.Load() != 1 {
		t.Fatalf("valid callback: res=%+v err=%v exchanges=%d", res, err, exchanges.Load())
	}
	replay, err := h.completeLoopbackAuthCallback(context.Background(), extwire.LoopbackAuthCallbackParams{
		Token: tok, Code: "good-code", State: "expected-state-1",
	})
	if err != nil || replay.Outcome != extwire.LoopbackOutcomeInvalidOrExpired || exchanges.Load() != 1 {
		t.Fatalf("replay must be rejected: res=%+v err=%v exchanges=%d", replay, err, exchanges.Load())
	}

	// Broadcast received signed_in state.
	waitLong(t, "extension_auth signed_in broadcast", func() bool {
		return strings.Contains(fmt.Sprint(hubOf(h).broadcastsOf("extension_auth")), "state:signed_in")
	})

	// Poll reads terminal completion once and cleans up.
	code, poll = doAuthReq(t, mux, http.MethodGet, "/api/v1/extensions/example-lb/-/auth/loopback/"+tok, master, "", nil)
	if code != http.StatusOK || poll["outcome"] != string(extwire.LoopbackOutcomeCompleted) || poll["account"] != "user@example.com" {
		t.Fatalf("poll completed: %d %v", code, poll)
	}
	code, poll = doAuthReq(t, mux, http.MethodGet, "/api/v1/extensions/example-lb/-/auth/loopback/"+tok, master, "", nil)
	if code != http.StatusOK || poll["outcome"] != string(extwire.LoopbackOutcomeInvalidOrExpired) {
		t.Fatalf("poll after read should expire: %d %v", code, poll)
	}

	// OAuth error callback marks oauth_error without exchanging code.
	code, out = doAuthReq(t, mux, http.MethodPost, "/api/v1/extensions/example-lb/-/auth/loopback", master, `{}`,
		map[string]string{"Host": "localhost:7777", "RemoteAddr": "127.0.0.1:41235"})
	if code != http.StatusOK {
		t.Fatalf("second start: %d %v", code, out)
	}
	tok2 := out["session_token"].(string)
	res, err = h.completeLoopbackAuthCallback(context.Background(), extwire.LoopbackAuthCallbackParams{
		Token: tok2, State: "expected-state-1", ErrorReason: "access_denied",
	})
	if err != nil || res.Outcome != extwire.LoopbackOutcomeOAuthError || exchanges.Load() != 1 {
		t.Fatalf("oauth error: res=%+v err=%v exchanges=%d", res, err, exchanges.Load())
	}

	// Explicit DELETE cancels a pending token immediately.
	code, out = doAuthReq(t, mux, http.MethodPost, "/api/v1/extensions/example-lb/-/auth/loopback", master, `{}`,
		map[string]string{"Host": "[::1]:7777", "RemoteAddr": "[::1]:41236"})
	tok3 := out["session_token"].(string)
	code, _ = doAuthReq(t, mux, http.MethodDelete, "/api/v1/extensions/example-lb/-/auth/loopback/"+tok3, master, "", nil)
	if code != http.StatusNoContent {
		t.Fatalf("delete status = %d, want 204", code)
	}
	res, _ = h.completeLoopbackAuthCallback(context.Background(), extwire.LoopbackAuthCallbackParams{
		Token: tok3, Code: "good-code", State: "expected-state-1",
	})
	if res.Outcome != extwire.LoopbackOutcomeInvalidOrExpired {
		t.Fatalf("cancelled token callback: %+v", res)
	}

	// Expired session is automatically reclaimed without timers or sleeps.
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	h.extensions.loopback.now = func() time.Time { return now }
	code, out = doAuthReq(t, mux, http.MethodPost, "/api/v1/extensions/example-lb/-/auth/loopback", master, `{}`,
		map[string]string{"Host": "127.0.0.1:7777", "RemoteAddr": "127.0.0.1:41234"})
	tok4 := out["session_token"].(string)
	now = now.Add(loopbackAuthDefaultTTL + time.Second)
	res, _ = h.completeLoopbackAuthCallback(context.Background(), extwire.LoopbackAuthCallbackParams{
		Token: tok4, Code: "good-code", State: "expected-state-1",
	})
	if res.Outcome != extwire.LoopbackOutcomeInvalidOrExpired {
		t.Fatalf("expired token callback: %+v", res)
	}
}

func TestExtensionAuthHubLoopbackRefusesLegacyExtension(t *testing.T) {
	h, _ := startLoopbackAuthExtension(t, "example-legacy", nil, func(_ context.Context, method string, _ json.RawMessage) (any, error) {
		if method == "status" {
			return wire.AuthStatus{State: wire.AuthStateSignedOut}, nil
		}
		return nil, pserve.UnknownMethod("auth." + method)
	})
	mux := h.routes()
	code, out := doAuthReq(t, mux, http.MethodPost, "/api/v1/extensions/example-legacy/-/auth/loopback", h.cfg.Token, `{}`,
		map[string]string{"Host": "127.0.0.1:7777", "RemoteAddr": "127.0.0.1:41234"})
	if code != http.StatusConflict || out["code"] != "loopback_unsupported" {
		t.Fatalf("legacy extension loopback start = %d %v, want 409 loopback_unsupported", code, out)
	}
}
