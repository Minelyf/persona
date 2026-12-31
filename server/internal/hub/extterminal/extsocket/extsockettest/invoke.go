package extsockettest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/nwverse/persona/server/internal/bus"
	"github.com/nwverse/persona/server/internal/devicewire"
	"github.com/nwverse/persona/server/internal/extension"
	"github.com/nwverse/persona/server/internal/extmgr"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/rpc"
)

// invokeStore is the minimal manager store the real-hub invoke test needs.
type invokeStore struct {
	mu     sync.Mutex
	rows   map[string]extension.Record
	values map[string]json.RawMessage
}

func (s *invokeStore) Extensions(context.Context) ([]extension.Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]extension.Record, 0, len(s.rows))
	for _, r := range s.rows {
		out = append(out, r)
	}
	return out, nil
}
func (s *invokeStore) PutExtension(_ context.Context, r extension.Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rows[r.ID] = r
	return nil
}
func (s *invokeStore) DeleteExtension(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.rows, id)
	return nil
}
func (s *invokeStore) ExtensionSecrets(context.Context, string) (map[string]string, error) {
	return nil, nil
}
func (s *invokeStore) PutExtensionSecret(context.Context, string, string, string) error { return nil }
func (s *invokeStore) DeleteExtensionSecret(context.Context, string, string) error      { return nil }
func (s *invokeStore) AddExtensionAudit(context.Context, string, string, string, json.RawMessage) error {
	return nil
}
func (s *invokeStore) Setting(_ context.Context, key string, out any) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, ok := s.values[key]
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(raw, out)
}
func (s *invokeStore) PutSetting(_ context.Context, key string, v any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	s.values[key] = raw
	return nil
}

// invokeRemote is an extension registered over the remote rpc+http transport, with the HTTP endpoint and its call count.
type invokeRemote struct {
	id       string
	rpcSock  string
	httpSock string
	calls    atomic.Int64

	mu       sync.Mutex
	token    string
	initCh   chan struct{}
	initOnce sync.Once
}

func startInvokeRemote(t *testing.T, id, manifest string) *invokeRemote {
	t.Helper()
	dir := filepath.Join("/tmp", fmt.Sprintf("inv-hub-%s-%d", id, time.Now().UnixNano()))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	f := &invokeRemote{id: id, initCh: make(chan struct{})}
	f.httpSock = filepath.Join(dir, "http.sock")
	f.rpcSock = filepath.Join(dir, "rpc.sock")
	httpLn, err := net.Listen("unix", f.httpSock)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /manifest", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, manifest)
	})
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) })
	mux.HandleFunc("/outbound/send", func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		_, _ = io.ReadAll(r.Body)
		_, _ = io.WriteString(w, `{"ok":true}`)
	})
	httpSrv := &http.Server{Handler: mux}
	go httpSrv.Serve(httpLn)
	t.Cleanup(func() { _ = httpSrv.Close() })
	rpcLn, err := net.Listen("unix", f.rpcSock)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			conn, err := rpcLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				peer := rpc.New(id, conn)
				peer.OnRequest = func(_ context.Context, method string, raw json.RawMessage) (any, error) {
					switch method {
					case extension.MManifest:
						var m map[string]any
						_ = json.Unmarshal([]byte(manifest), &m)
						return m, nil
					case extension.MInitialize:
						var params extension.InitializeParams
						_ = json.Unmarshal(raw, &params)
						f.mu.Lock()
						f.token = params.Hub.Token
						f.mu.Unlock()
						f.initOnce.Do(func() { close(f.initCh) })
						return extension.InitializeResult{Protocol: extension.Protocol, ID: id, Version: "1.0.0"}, nil
					default:
						return map[string]any{}, nil
					}
				}
				_ = peer.Serve(context.Background(), conn)
			}(conn)
		}
	}()
	return f
}

// waitToken waits for the initialize callback (no polling) and returns the token the manager issued.
func (f *invokeRemote) waitToken(t *testing.T) string {
	t.Helper()
	f.waitInit(t)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.token == "" {
		t.Fatalf("%s initialized without a hub token", f.id)
	}
	return f.token
}

// waitInit waits for the initialize callback; an extension without hub access is issued no token.
func (f *invokeRemote) waitInit(t *testing.T) {
	t.Helper()
	select {
	case <-f.initCh:
	case <-time.After(20 * time.Second):
		t.Fatalf("%s was not initialized", f.id)
	}
}

// InvokeStart builds the real manager against the hub bus and returns its request handler.
type InvokeStart = func(busURL, token string) func(context.Context, string, json.RawMessage) (any, error)

// InvokeBus is the hub-side wiring for a real manager on the bus: the root test package mounts the hub's bus routes,
// issues the bus token, runs start and drives the manager's hello; it returns the owner token.
type InvokeBus[H any] func(t *testing.T, h H, server *httptest.Server, id string, start InvokeStart) string

// UseInvoke binds the real-hub invoke scenario to the root hub fixtures.
func UseInvoke[H any](newHub func(*testing.T) H, newServer func(*testing.T, H) *httptest.Server, connect InvokeBus[H]) {
	invokeScenario = func(t *testing.T) { realHubInvokeHTTP(t, newHub, newServer, connect) }
}

// InvokeHTTP runs the real Hub → manager → extension invoke scenario.
func InvokeHTTP(t *testing.T) {
	t.Helper()
	if invokeScenario == nil {
		t.Fatal("UseInvoke was not called")
	}
	invokeScenario(t)
}

var invokeScenario func(*testing.T)

func realHubInvokeHTTP[H any](t *testing.T, newHub func(*testing.T) H,
	newServer func(*testing.T, H) *httptest.Server, connect InvokeBus[H]) {
	t.Helper()
	h := newHub(t)
	srv := newServer(t, h)
	store := &invokeStore{rows: map[string]extension.Record{}, values: map[string]json.RawMessage{}}
	master := connect(t, h, srv, "assistant", func(busURL, token string) func(context.Context, string, json.RawMessage) (any, error) {
		m := extmgr.New(extmgr.Options{
			ManagerID: "assistant", Dir: t.TempDir(), Config: &extmgr.Config{}, Store: store,
			DialRelay: func(ctx context.Context, query string) (*websocket.Conn, error) {
				return bus.DialAt(ctx, busURL, token, http.DefaultClient, devicewire.RelayPath, query)
			},
			Lang: func() i18n.Lang { return i18n.En },
		})
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- m.Run(ctx) }()
		t.Cleanup(func() { cancel(); <-done })
		select {
		case <-m.Started():
		case <-time.After(20 * time.Second):
			t.Fatal("manager did not start")
		}
		return func(ctx context.Context, method string, params json.RawMessage) (any, error) {
			out, handled, err := m.Request(ctx, method, params)
			if !handled {
				return nil, nil
			}
			return out, err
		}
	})

	owner := startInvokeRemote(t, "point-owner", `{
      "manifest_version": 1, "id": "point-owner", "name": "Owner", "version": "1.0.0",
      "engines": {"extension_protocol": 1},
      "runtime": {"command": {"linux-amd64": "bin/x"}, "http": true},
      "activation_events": ["on_startup"],
      "contributes": {"api": [{"id": "ownerapi", "prefix": "ownerapi"}]},
      "exports": {"extension_points": [{"id": "sender", "version": 2, "invoke_http": true}]}
    }`)
	sender := startInvokeRemote(t, "sender", `{
      "manifest_version": 1, "id": "sender", "name": "Sender", "version": "1.0.0",
      "engines": {"extension_protocol": 1},
      "runtime": {"command": {"linux-amd64": "bin/x"}, "http": true},
      "activation_events": ["on_startup"],
      "contributes": {"point-owner.sender": [{"id": "d", "invoke_path": "/outbound/send"}]}
    }`)
	caller := startInvokeRemote(t, "caller", `{
      "manifest_version": 1, "id": "caller", "name": "Caller", "version": "1.0.0",
      "engines": {"extension_protocol": 1},
      "runtime": {"command": {"linux-amd64": "bin/x"}, "http": true},
      "activation_events": ["on_startup"],
      "permissions": {"hub": ["extensions.call:sender"]},
      "contributes": {"point-owner.sender": [{"id": "c", "invoke_path": "/caller"}]}
    }`)
	for _, f := range []*invokeRemote{owner, sender, caller} {
		installInvokeRemote(t, srv.URL, master, f)
	}
	ownerTok := owner.waitToken(t)
	callerTok := caller.waitToken(t)
	sender.waitInit(t)
	path := "/api/v1/extensions/sender/outbound/send"

	code, out := invokeCall(t, srv.URL, ownerTok, http.MethodPost, path, `{}`)
	if code != http.StatusOK || out["ok"] != true {
		t.Fatalf("owner invoke: %d %v", code, out)
	}
	if sender.calls.Load() != 1 {
		t.Fatalf("sender calls = %d, want 1", sender.calls.Load())
	}

	// The empty-scope token opens neither a normal Hub API nor a manager control route.
	for _, p := range []string{"/api/v1/kb-search", "/api/v1/extensions/sender/-/drain"} {
		if code, _ := invokeCall(t, srv.URL, ownerTok, http.MethodGet, p, ""); code != http.StatusForbidden {
			t.Fatalf("owner token on %s = %d, want 403", p, code)
		}
	}

	// Another extension with the static call grant and the owner's master token are closed, with zero deliveries.
	for _, tok := range []string{callerTok, master} {
		before := sender.calls.Load()
		code, out = invokeCall(t, srv.URL, tok, http.MethodPost, path, `{}`)
		if code != http.StatusForbidden || out["code"] != "permission_denied" {
			t.Fatalf("other caller: %d %v", code, out)
		}
		if sender.calls.Load() != before {
			t.Fatal("registrant received a rejected call")
		}
	}
	if sender.calls.Load() != 1 {
		t.Fatalf("sender calls after refusals = %d, want exactly 1", sender.calls.Load())
	}

	// An unregistered ordinary path is an attempt with an empty grant: the hub authorizes the relay, but the manager
	// refuses before forwarding, so the registrant's program receives nothing.
	before := sender.calls.Load()
	code, out = invokeCall(t, srv.URL, ownerTok, http.MethodPost, "/api/v1/extensions/sender/not-registered", `{}`)
	if code != http.StatusConflict || out["code"] != "extension_not_called" {
		t.Fatalf("unregistered path: %d %v", code, out)
	}
	if sender.calls.Load() != before {
		t.Fatal("registrant received an unregistered call")
	}
}

func installInvokeRemote(t *testing.T, baseURL, master string, f *invokeRemote) {
	t.Helper()
	source := fmt.Sprintf("remote:rpc=%s,http=%s", f.rpcSock, f.httpSock)
	code, pv := invokeCall(t, baseURL, master, http.MethodPost, "/api/v1/extensions/-/preview",
		fmt.Sprintf(`{"source":%q}`, source))
	if code != http.StatusOK {
		t.Fatalf("preview %d: %v", code, pv)
	}
	code, out := invokeCall(t, baseURL, master, http.MethodPost, "/api/v1/extensions/-/install",
		fmt.Sprintf(`{"preview_id":%q,"permissions_digest":%q}`, pv["preview_id"], pv["permissions_digest"]))
	if code != http.StatusOK {
		t.Fatalf("install %d: %v", code, out)
	}
}

func invokeCall(t *testing.T, baseURL, token, method, path, body string) (int, map[string]any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, baseURL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Persona-Client-Protocol", "2")
	req.Header.Set("X-Persona-Min-Hub-Protocol", "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, out
}
