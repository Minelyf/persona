package launchers

import (
	"bufio"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/herdr"
	"github.com/nwverse/persona/server/internal/node/agentexec/termhost/hostproc"
	"github.com/nwverse/persona/server/internal/node/sessionexec"
	"github.com/nwverse/persona/server/internal/osproc"
	"github.com/nwverse/persona/server/internal/proto"
)

func agentOf(kind, session, status, pane, tab, ws, cwd, title string) map[string]any {
	a := map[string]any{"agent": kind, "agent_status": status, "pane_id": pane, "tab_id": tab, "workspace_id": ws,
		"cwd": cwd, "terminal_title_stripped": title, "terminal_title": title}
	if session != "" {
		a["agent_session"] = map[string]any{"kind": "id", "value": session}
	}
	return a
}

func claudeAgent(session, status, pane, tab, ws, cwd, title string) map[string]any {
	return agentOf("claude", session, status, pane, tab, ws, cwd, title)
}

func snapshot(workspaces, tabs, agents, panes []any) map[string]any {
	nonNil := func(v []any) []any {
		if v == nil {
			return []any{}
		}
		return v
	}
	return map[string]any{"snapshot": map[string]any{"workspaces": nonNil(workspaces), "tabs": nonNil(tabs),
		"agents": nonNil(agents), "panes": nonNil(panes)}}
}

func call(method string, params map[string]any) string {
	if params == nil {
		params = map[string]any{}
	}
	// Round-trip so numbers and slices print the way the recorder's decoded params do.
	b, _ := json.Marshal(params)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return herdrCall{Method: method, Params: m}.String()
}

func (f *fakeHerdr) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.log = nil
}

// trace is the recorded calls in canonical form; with methods, only those.
func (f *fakeHerdr) trace(methods ...string) []string {
	var out []string
	for _, c := range f.calls() {
		if len(methods) == 0 || slices.Contains(methods, c.Method) {
			out = append(out, c.String())
		}
	}
	return out
}

// calls returns every recorded call so far.
func (f *fakeHerdr) calls() []herdrCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.log)
}

// after runs fn after every call (outside the fake's lock, so fn may call setScreen).
func (f *fakeHerdr) after(fn func(c herdrCall)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hooks = append(f.hooks, fn)
}

// setScreens gives pane a plain and a colored (format ansi) screen.
func (f *fakeHerdr) setScreens(pane, plain, ansi string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.screen[pane], f.ansi[pane] = plain, ansi
}

// setScreen is what pane.read of pane returns from now on (when pane.read has no handler).
func (f *fakeHerdr) setScreen(pane, text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.screen[pane] = text
}

// reply answers method with a fixed result.
func (f *fakeHerdr) reply(method string, result any) {
	f.handle(method, func(map[string]any) any { return result })
}

// handle answers method with fn (a herdrFail result is sent as a herdr error).
func (f *fakeHerdr) handle(method string, fn func(p map[string]any) any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.on[method] = fn
}

func str(v any) string { s, _ := v.(string); return s }

func (f *fakeHerdr) serveConn(c net.Conn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	line, err := bufio.NewReader(c).ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return
	}
	var req struct {
		ID     string         `json:"id"`
		Method string         `json:"method"`
		Params map[string]any `json:"params"`
	}
	_ = json.Unmarshal(line, &req)
	if req.Params == nil {
		req.Params = map[string]any{}
	}
	call := herdrCall{Method: req.Method, Params: req.Params}
	if req.Method == "pane.send_input" {
		if cmd, ok := startFileCommand(str(req.Params["text"])); ok {
			call.Typed = str(req.Params["text"])
			call.Params["text"] = cmd
		}
	}
	f.mu.Lock()
	h := f.on[req.Method]
	var result any = map[string]any{}
	if h == nil && req.Method == "pane.read" {
		pane := str(req.Params["pane_id"])
		text, ok := f.ansi[pane]
		if !ok || req.Params["format"] != "ansi" {
			text = f.screen[pane]
		}
		result = map[string]any{"read": map[string]any{"text": text}}
	}
	if req.Method != "ping" { // the server's version (herdr.Client.ServerVersion): a read, not something the node did
		f.log = append(f.log, call)
	}
	hooks := slices.Clone(f.hooks)

	f.mu.Unlock()
	if h != nil {
		result = h(req.Params)
	}
	// Hooks run after the answer is chosen: a send_keys that changes the screen shows on the next read.
	for _, hook := range hooks {
		hook(call)
	}
	resp := map[string]any{"id": req.ID}
	if e, ok := result.(herdrFail); ok {
		resp["error"] = map[string]any{"code": e.Code, "message": e.Message}
	} else {
		resp["result"] = result
	}
	b, _ := json.Marshal(resp)
	b = append(b, '\n')
	_, _ = c.Write(b)
}

func newFakeHerdr(t *testing.T, dir string) *fakeHerdr {
	t.Helper()
	// Not under t.TempDir(): unix socket paths are limited to 108 bytes (104 on macOS), and tests bind the node's
	// runtime socket next to this one (#32723).

	f := &fakeHerdr{sock: filepath.Join(dir, "herdr.sock"), on: map[string]func(map[string]any) any{},
		screen: map[string]string{}, ansi: map[string]string{}}
	ln, err := herdr.Listen(f.sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			f.serveConn(c)
		}
	}()
	return f
}

// herdrFail makes a handler answer with a herdr error instead of a result.
type herdrFail struct{ Code, Message string }

// startFileCommand reads the command behind a POSIX source line.
// The fake reads the file before the node can remove it, so hooks see the command the pane would run.
func startFileCommand(text string) (string, bool) {
	_, file, ok := strings.Cut(text, " ")
	if !ok || !strings.HasPrefix(text, ". ") && !strings.HasPrefix(text, "source ") {
		return "", false
	}
	file, _, _ = strings.Cut(file, " && true ")
	file = strings.TrimSuffix(strings.TrimPrefix(file, "'"), "'")
	if !strings.HasPrefix(filepath.Base(file), "agent-start-") {
		return "", false
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return "", false
	}
	_, cmd, _ := strings.Cut(strings.TrimSuffix(string(b), "\n"), "\n") // after its rm of itself
	return cmd, true
}

// String is the canonical form tests compare: the method and its params as JSON with sorted keys.
func (c herdrCall) String() string {
	b, _ := json.Marshal(c.Params)
	return c.Method + " " + string(b)
}

// herdrCall is one recorded request.
type herdrCall struct {
	Method string
	Params map[string]any
	Typed  string // a scripted start's original input line; Params has the command from the start file
}

// fakeHerdr is a scriptable herdr API socket for node tests. It answers one JSON line per connection (like herdr),
// records every call in order, answers each method from a handler (default: an empty result), serves pane.read from
// a per-pane screen that hooks can change after given calls, and can return herdr errors.
//
// The recorder is what the characterization tests pin: the exact herdr calls (method + params) the node makes.
type fakeHerdr struct {
	sock   string
	mu     sync.Mutex
	log    []herdrCall
	on     map[string]func(p map[string]any) any
	screen map[string]string // pane id -> what pane.read returns
	ansi   map[string]string // pane id -> what pane.read with format ansi returns (else screen)
	hooks  []func(c herdrCall)
	// replyLimit simulates herdr's partial socket write; zero sends complete replies.
	replyLimit int
}

func drove(f *fakeHerdr) []string {
	return f.trace("pane.send_keys", "pane.send_input", "pane.send_text", "agent.prompt")
}

func comesUpWhen(f *fakeHerdr, pane string, up func(typed string) bool) {
	var mu sync.Mutex
	ok := false
	f.after(func(c herdrCall) {
		if c.Method == "pane.send_input" && str(c.Params["pane_id"]) == pane {
			mu.Lock()
			ok = up(str(c.Params["text"]))
			mu.Unlock()
		}
	})
	f.handle("agent.get", func(map[string]any) any {
		mu.Lock()
		defer mu.Unlock()
		if !ok {
			return map[string]any{"agent": nil}
		}
		return map[string]any{"agent": map[string]any{"agent": "claude", "agent_status": proto.StatusIdle, "pane_id": pane,
			"tab_id": "w1:t1", "workspace_id": "w1"}}
	})
}

func typedStarts(f *fakeHerdr, pane string) []string {
	var out []string
	for _, c := range f.calls() {
		if c.Method == "pane.send_input" && str(c.Params["pane_id"]) == pane {
			out = append(out, str(c.Params["text"]))
		}
	}
	return out
}

func quitsOn(f *fakeHerdr, pane, session string, still []any, gone map[string]any, processExited ...func()) {
	var mu sync.Mutex
	presses := 0
	f.after(func(c herdrCall) {
		if c.Method != "pane.send_keys" || str(c.Params["pane_id"]) != pane {
			return
		}
		mu.Lock()
		presses++
		n := presses
		mu.Unlock()
		if n == 2 {
			for _, exit := range processExited {
				exit()
			}
			f.reply("session.snapshot", snapshot(nil, nil, still, []any{gone}))
		}
	})
}

func shellPane(pane, tab, ws, cwd, session string) map[string]any {
	p := map[string]any{"pane_id": pane, "tab_id": tab, "workspace_id": ws, "cwd": cwd}
	if session != "" {
		p["tokens"] = map[string]any{"persona_tab": session}
	}
	return p
}

func screenFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "screen", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func finishedTurn(cwd string) []string {
	return []string{`{"type":"user","cwd":"` + cwd + `","message":{"role":"user","content":"hi"},"uuid":"u1"}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"hello"}]},"uuid":"a1","parentUuid":"u1"}`,
		`{"type":"system","subtype":"turn_duration","uuid":"d1","parentUuid":"a1","durationMs":1000}`}
}

func writeTranscript(t *testing.T, home, cwd, id string, mtime time.Time, lines ...string) string {
	t.Helper()
	dir := filepath.Join(home, ".claude", "projects", regexp.MustCompile("[^A-Za-z0-9]").ReplaceAllString(cwd, "-"))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, id+".jsonl")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	return p
}

func idleTerminalTestProcess(t *testing.T, env ...string) (int, func()) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "--resume", sidA, "--mcp-config", filepath.Join(os.Getenv("PERSONA_HOME"), "mcp.json"))
	cmd.Args[0] = "claude"
	cmd.Env = append(os.Environ(), "NODE_TEST_TASK_TERMINAL_IDLE=1")
	cmd.Env = append(cmd.Env, env...)
	cmd.SysProcAttr = osproc.SessionGroupAttr()
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		input.Close()
		t.Fatal(err)
	}
	stop := sync.OnceFunc(func() {
		if err := input.Close(); err != nil {
			t.Error(err)
		}
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(stop)
	hostproc.InvalidateProcSnapshot()
	return cmd.Process.Pid, stop
}

const sidA = "0d000000-0000-4000-8000-00000000000a"
const notDelivered = "not_delivered"
const deliveredNone = sessionexec.DeliveredNone

type pullHub struct {
	requests atomic.Int32
	answer   func(string) (any, error)
}

func (h *pullHub) count() int { return int(h.requests.Load()) }

func switchNode(t *testing.T, status string, transcript func(string) []string, existing ...string) (*fixture, *fakeHerdr, string, string) {
	t.Helper()
	var home string
	if len(existing) > 0 {
		home = existing[0]
	} else {
		home = launchKeyHome(t)
	}
	cwd := filepath.Join(home, "proj")
	if err := os.Mkdir(cwd, 0700); err != nil {
		t.Fatal(err)
	}
	if transcript == nil {
		transcript = finishedTurn
	}
	writeTranscript(t, home, cwd, sidA, time.Now().Add(-time.Hour), transcript(cwd)...)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("PATH", filepath.Join(home, "bin")+":/usr/bin:/bin")
	writeExecutable(t, filepath.Join(home, "bin", "claude"), "#!/bin/sh\nprintf '%s\\n' \"ANTHROPIC_AUTH_TOKEN=$ANTHROPIC_AUTH_TOKEN\" \"LAUNCHER_FIXTURE=$LAUNCHER_FIXTURE\" \"NO_PROXY=$NO_PROXY\"\n")
	writeFile(t, filepath.Join(home, ".claude.json"), `{"hasCompletedOnboarding":true}`)
	f := newFakeHerdr(t, home)
	f.reply("session.snapshot", snapshot(nil, nil, []any{claudeAgent(sidA, status, "w1:p1", "w1:t1", "w1", cwd, "")}, nil))
	f.reply("pane.process_info", map[string]any{"process_info": map[string]any{"foreground_processes": []any{map[string]any{"pid": 1, "name": "zsh", "argv0": "-zsh"}}}})
	f.setScreens("w1:p1", screenFixture(t, "claude-2.1.312-empty-162.txt"), screenFixture(t, "claude-2.1.312-empty-162.ansi"))
	n := startWithSessions(t, home, map[string]any{sidA: map[string]any{"launcher": "work", "cwd": cwd, "started_at": time.Now().Add(-2 * time.Hour).UTC()}})
	n.setManaged([]proto.ManagedLauncher{{Name: "work", BaseURL: "https://gateway.example.com", Model: "glm-5"}})
	n.call("node.configure", map[string]any{"machine_id": "fixture", "manager_id": "manager", "engines": []string{"herdr"}, "herdr_autostart": false}, nil)
	if err := n.refresh(); err != nil {
		t.Fatal(err)
	}
	f.reset()
	return n, f, home, cwd
}
func (n *fixture) refresh() error { _, err := n.raw("sessions.list", struct{}{}); return err }
func (n *fixture) live(id string) (proto.Session, bool) {
	for _, s := range n.sessions() {
		if s.SessionID == id && s.PaneID != "" {
			return s, true
		}
	}
	return proto.Session{}, false
}
func readLaunchEnv(t *testing.T, n *fixture, name string) []string {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), n.bin, "launch", name).Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(string(out), "\n")
}
