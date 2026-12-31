package launchers

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/node"
	"github.com/nwverse/persona/server/internal/node/agentexec"
	"github.com/nwverse/persona/server/internal/node/machineops"
	"github.com/nwverse/persona/server/internal/node/machineops/launchers"
	mprobe "github.com/nwverse/persona/server/internal/node/machineops/probe"
	"github.com/nwverse/persona/server/internal/nodeclient"
	"github.com/nwverse/persona/server/internal/noderunner"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
	"github.com/nwverse/persona/server/internal/testkit/fakeexe"
)

var discoveryOffset atomic.Int64

func TestMain(m *testing.M) {
	mprobe.DefaultDiscovery = mprobe.NewDiscovery(func() time.Time { return time.Now().Add(time.Duration(discoveryOffset.Load())) })
	if len(os.Args) > 1 && os.Args[1] == "runner" {
		if err := noderunner.Command(context.Background(), os.Args[2:], "test"); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	if os.Getenv("NODE_TEST_TASK_TERMINAL_IDLE") == "1" {
		_, _ = io.Copy(io.Discard, os.Stdin)
		return
	}
	if trace := os.Getenv("CURSOR_CHECK_TRACE"); trace != "" {
		if err := serveCursorCheck(trace); err != nil {
			panic(err)
		}
		return
	}
	if len(os.Args) > 2 && os.Args[1] == "launch" && os.Getenv("NODE_TEST_LAUNCH") == "1" {
		if script := os.Getenv("TEST_LAUNCH_SCRIPT"); script != "" {
			cmd := exec.Command(script, os.Args[1:]...)
			cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
			if err := cmd.Run(); err != nil {
				panic(err)
			}
			return
		}
		if err := node.Launch(context.Background(), os.Args[2], os.Args[3:], ""); err != nil {
			panic(err)
		}
		return
	}
	os.Exit(m.Run())
}

func launchKeyHome(t *testing.T) string {
	t.Helper()
	base := ""
	if runtime.GOOS != "windows" {
		base = "/tmp"
	}
	home, err := os.MkdirTemp(base, "launch-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	t.Setenv("USERPROFILE", home)
	t.Setenv("PERSONA_HOME", filepath.Join(home, ".persona"))
	t.Setenv("ZDOTDIR", home)
	if runtime.GOOS != "windows" {
		t.Setenv("SHELL", "/bin/zsh")
	}
	if err := os.MkdirAll(filepath.Dir(nodeclient.SocketPath()), 0700); err != nil {
		t.Fatal(err)
	}
	return home
}

func config(home string) launchers.Config {
	return launchers.NewConfig(home, nodeclient.DataDir(), os.Args[0], nodeclient.ClaudeDir(home), machineops.NewManagedLaunchers(), new(atomic.Pointer[string]), nil, nil)
}

type fixture struct {
	t              *testing.T
	hub            *rpc.Peer
	home, dir, bin string
	pull           atomic.Pointer[pullHub]
}

func start(t *testing.T, home string) *fixture { return startWithSessions(t, home, nil) }
func startWithSessions(t *testing.T, home string, sessions map[string]any) *fixture {
	t.Helper()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir := filepath.Join(home, ".persona")
	t.Setenv("PERSONA_HOME", dir)
	t.Setenv("HERDR_SOCKET_PATH", filepath.Join(home, "herdr.sock"))
	t.Setenv("NODE_TEST_LAUNCH", "1")
	originalPath := os.Getenv("PATH")
	t.Setenv("PATH", originalPath)
	cfg := node.LocalConfig{DataDir: dir, AttachPath: filepath.Join(home, "attach.sock"), HookPath: nodeclient.SocketPath(), RuntimePath: filepath.Join(home, "runtime.sock")}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	transport, err := node.OpenResidentTransport(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	registry := &agentexec.Registry{}
	if err := agentexec.RegisterBuiltins(registry); err != nil {
		t.Fatal(err)
	}
	rh := node.NewRuntimeHost("test", dir, cfg.RuntimePath)
	rh.SetDriverRegistry(registry)
	if os.Getenv("TEST_LAUNCHER_COMPANION") != "" {
		node.AdoptOrReclaimRunners(ctx, "test", t.Logf)
		rh.EnableAutoCompanions()
	}
	n, err := node.New("test")
	if err != nil {
		t.Fatal(err)
	}
	n.SetDriverRegistry(registry)
	manager, client := net.Pipe()
	connections := make(chan net.Conn, 1)
	connections <- client
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = node.AttachWithTransport(ctx, func() (*node.Node, error) { return n, nil }, connections, rh, transport)
	}()
	hub := rpc.New("hub", manager)
	f := &fixture{t: t, hub: hub, home: home, dir: dir, bin: os.Args[0]}
	hub.OnRequest = func(_ context.Context, method string, params json.RawMessage) (any, error) {
		if h := f.pull.Load(); method == "launchers.pull" && h != nil {
			var req struct{ Name string }
			if err := json.Unmarshal(params, &req); err != nil {
				return nil, err
			}
			h.requests.Add(1)
			return h.answer(req.Name)
		}
		if method == "assistant.lark" {
			return proto.AssistantLark{MCPServers: []proto.AssistantMCPServer{{ID: "ext", Command: "sh"}}}, nil
		}
		if method == "state.load" {
			return map[string]any{"sessions": sessions, "stop_loss": proto.StopLossSnapshot{Revision: 1}}, nil
		}
		return map[string]any{}, nil
	}
	go func() { _ = hub.Serve(ctx, manager) }()
	t.Cleanup(func() {
		cancel()
		_ = manager.Close()
		_ = client.Close()
		transport.Close()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("launcher node did not stop")
		}
	})

	f.call("node.configure", map[string]any{"machine_id": "fixture", "manager_id": "manager", "engines": []string{}, "herdr_autostart": false}, nil)
	t.Setenv("PATH", originalPath)
	f.call("launchers.list", map[string]any{"cache_only": true}, nil)
	return f
}

func (f *fixture) call(method string, in, out any) {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := f.hub.Call(ctx, method, in, out); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) setManaged(list []proto.ManagedLauncher) {
	f.t.Helper()
	f.call("launchers.managed", map[string]any{"launchers": list}, nil)
}

func (f *fixture) models(ctx context.Context, name, agent string, refresh bool) (proto.LauncherModels, error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	var result proto.LauncherModels
	err := f.hub.Call(ctx, "launchers.models", map[string]any{"name": name, "agent_type": agent, "refresh": refresh, "configured": true}, &result)
	return result, err
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeExecutable(t *testing.T, path, body string) string {
	t.Helper()
	if strings.HasPrefix(body, "#!") {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		return fakeexe.Write(t, path, body)
	}
	writeFile(t, path, body)
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func readSettings(t *testing.T, path string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func skipPOSIXOnWindows(t testing.TB, what string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skipf("%s: macOS and Linux only, a Windows node runs PowerShell (#32726)", what)
	}
}

func (f *fixture) request(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	var response json.RawMessage
	err := f.hub.Call(ctx, method, params, &response)
	return response, err
}

func (f *fixture) ready(ctx context.Context) error {
	return f.hub.Call(ctx, "launchers.list", map[string]bool{"cache_only": true}, nil)
}

func arrange(t *testing.T, list []proto.Launcher, settings map[string]string, codex map[string][]string) {
	t.Helper()
	_, err := mprobe.DefaultDiscovery.Refresh(t.Context(), true, func(context.Context) (mprobe.DiscoveryScan, error) {
		return mprobe.NewDiscoveryScan(list, settings, nil).WithCodex(codex, nil), nil
	}, launchers.RCStamp, nil)
	if err != nil {
		t.Fatal(err)
	}
}

func modelsOf(ctx context.Context, n *fixture, name, agent string) ([]proto.AgentModel, error) {
	res, err := n.models(ctx, name, agent, true)
	return res.Models, err
}
func modelIDs(models []proto.AgentModel) []string {
	var out []string
	for _, m := range models {
		out = append(out, m.ID)
	}
	return out
}

func byName(list []proto.Launcher) map[string]proto.Launcher {
	m := map[string]proto.Launcher{}
	for _, l := range list {
		m[l.Name] = l
	}
	return m
}
