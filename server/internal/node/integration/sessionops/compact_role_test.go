package sessionops_test

import (
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/node/agentexec/modelswitch"
	nodeassistant "github.com/nwverse/persona/server/internal/node/assistant"
	"github.com/nwverse/persona/server/internal/node/sessionexec/record"
	"github.com/nwverse/persona/server/internal/node/sessionexec/record/recordtest"
	"github.com/nwverse/persona/server/internal/proto"
)

func windowLauncher() proto.ManagedLauncher {
	return proto.ManagedLauncher{Name: "gw", Model: "big", Models: []proto.ProviderModel{{ID: "big", ContextWindow: 1000000}}}
}

func windowNode(t *testing.T) *recoveryCLI {
	t.Helper()
	quietSkills(t)
	unsetWindows(t)
	return startRecoveryCLI(t, recordtest.Row{}, recoveryReply, windowLauncher())
}

func compactEnv(env []string, key string) string {
	for _, pair := range env {
		if v, ok := strings.CutPrefix(pair, key+"="); ok {
			return v
		}
	}
	return ""
}

func idleAt(p *nodeassistant.Process) int { start, _, _ := p.Stands(); return start.CompactIdleAt }

func compactSend(t *testing.T, n *recoveryCLI, main bool) func(string, map[string]any) string {
	t.Helper()
	return func(method string, p map[string]any) string {
		t.Helper()
		p["origin_known"], p["text"], p["is_main"], p["model_fingerprint"] = true, "hello", main, "fp"
		got := n.call(method, p)
		if method == "assistant.send" {
			return startAssistantReplyOf(t, got).SessionID
		}
		if got.code != "" || got.message != "" {
			t.Fatalf("%s: %+v", method, got)
		}
		return p["session_id"].(string)
	}
}

func savedWindow(t *testing.T, n *recoveryCLI, id string) *record.Store {
	t.Helper()
	row, ok := n.row(id)
	if !ok {
		t.Fatal("no saved conversation")
	}
	return recordtest.New(map[string]recordtest.Row{id: row})
}

// Recover the omitted options through the same role selection as a local
// start. The wire always sends explicit options, including a zero cap.
func continueWithSavedWindow(t *testing.T, f *recoveryCLI, id string) {
	t.Helper()
	st, _ := savedWindow(t, f, id).Get(id)
	main, leader, window := nodeassistant.WindowForStart(st, modelswitch.Execution{}, false)
	if window != 400000 || main != st.IsMain() || leader != st.IsLeader() {
		t.Fatalf("local start lost the saved role or window (%v %v %d)", main, leader, window)
	}
	compactSend(t, f, main)("session.send", map[string]any{"launcher": "gw", "session_id": id, "main_compact_window": window, "is_leader": leader})
}

func TestAssistantMainCompactWindowStart(t *testing.T) {
	f := windowNode(t)
	send := compactSend(t, f, true)
	id := send("assistant.send", map[string]any{"launcher": "gw", "cwd": startAssistantDir(), "main_compact_window": 400000})
	first := f.proc(id)
	if env := first.Command().Env; compactEnv(env, "CLAUDE_CODE_AUTO_COMPACT_WINDOW") != "400000" || compactEnv(env, "CLAUDE_CODE_MAX_CONTEXT_TOKENS") != "1000000" || idleAt(first) != 300_000 {
		t.Fatalf("main start: %v, idle %d", env, idleAt(first))
	}
	if st, _ := f.row(id); !st.IsMain || st.MainCompactWindow != 400_000 {
		t.Fatalf("recorded %+v", st)
	}
	f.idle(id)
	continueWithSavedWindow(t, f, id)
	if f.proc(id) != first {
		t.Fatal("a send with no options restarted the main conversation without its window")
	}
	f.idle(id)
	send("session.send", map[string]any{"session_id": id, "launcher": "gw", "main_compact_window": 0})
	if p := f.proc(id); p == first || idleAt(p) != 750_000 {
		t.Fatalf("window 0: same process %v, idle %d", p == first, idleAt(p))
	}
	if st, _ := f.row(id); st.MainCompactWindow != 0 {
		t.Fatalf("recorded window %d", st.MainCompactWindow)
	}
}

func TestAssistantMainCompactWindowRPC(t *testing.T) {
	f := windowNode(t)
	send := compactSend(t, f, true)
	id := send("assistant.send", map[string]any{"launcher": "gw", "cwd": startAssistantDir(), "main_compact_window": 400000})
	first := f.proc(id)
	if env := first.Command().Env; compactEnv(env, "CLAUDE_CODE_AUTO_COMPACT_WINDOW") != "400000" || idleAt(first) != 300_000 {
		t.Fatalf("assistant.send: %v, idle %d", env, idleAt(first))
	}
	f.idle(id)
	send("session.send", map[string]any{"session_id": id, "launcher": "gw", "main_compact_window": 400_000})
	if f.proc(id) != first {
		t.Fatal("session.send with the same window restarted the main conversation")
	}
	f.idle(id)
	send("session.send", map[string]any{"session_id": id, "launcher": "gw"})
	if p := f.proc(id); p == first || idleAt(p) != 750_000 {
		t.Fatalf("session.send without a window: same process %v, idle %d", p == first, idleAt(p))
	}

	shell := send("assistant.send", map[string]any{"launcher": "claude", "cwd": startAssistantDir()})
	f.idle(shell)
	plain := f.proc(shell)
	send("session.send", map[string]any{"session_id": shell, "launcher": "claude", "main_compact_window": 400_000})
	capped := f.proc(shell)
	if capped == plain || compactEnv(capped.Command().Env, "CLAUDE_CODE_AUTO_COMPACT_WINDOW") != "400000" || idleAt(capped) != 300_000 {
		t.Fatalf("plain claude with window: same=%v env=%v idle=%d", capped == plain, capped.Command().Env, idleAt(capped))
	}
	if st, _ := f.row(shell); !st.IsMain || st.MainCompactWindow != 400_000 {
		t.Fatalf("recorded %+v", st)
	}
	f.idle(shell)
	send("session.send", map[string]any{"session_id": shell, "launcher": "claude", "main_compact_window": 400_000})
	if f.proc(shell) != capped {
		t.Fatal("session.send with the same window restarted a plain claude main conversation")
	}
}

func TestAssistantLeadCompactWindowRPC(t *testing.T) {
	f := windowNode(t)
	send := compactSend(t, f, false)
	id := send("assistant.send", map[string]any{"launcher": "gw", "cwd": startAssistantDir(), "main_compact_window": 400000})
	first := f.proc(id)
	if first == nil {
		t.Fatal("the leader conversation did not start")
	}
	if env := first.Command().Env; compactEnv(env, "CLAUDE_CODE_AUTO_COMPACT_WINDOW") != "400000" || compactEnv(env, "CLAUDE_CODE_MAX_CONTEXT_TOKENS") != "1000000" || idleAt(first) != 300_000 {
		t.Fatalf("a leader conversation's start: AUTO %q MAX %q, idle %d", compactEnv(env, "CLAUDE_CODE_AUTO_COMPACT_WINDOW"),
			compactEnv(env, "CLAUDE_CODE_MAX_CONTEXT_TOKENS"), idleAt(first))
	}
	if st, _ := f.row(id); st.IsMain || st.MainCompactWindow != 400_000 {
		t.Fatalf("recorded IsMain %v, window %d", st.IsMain, st.MainCompactWindow)
	}
	if got := f.node.Assistants().CompactThreshold(savedWindow(t, f, id), id, 0, 1_000_000); got != 400_000 {
		t.Fatalf("the context meter's auto-compact threshold: %d, want 400000", got)
	}
	f.idle(id)
	send("session.send", map[string]any{"session_id": id, "launcher": "gw", "main_compact_window": 400_000})
	if f.proc(id) != first {
		t.Fatal("session.send with the same window restarted the leader conversation")
	}
	f.idle(id)
	continueWithSavedWindow(t, f, id)
	if f.proc(id) != first {
		t.Fatal("a send with no options restarted the leader conversation without its window")
	}
	f.idle(id)
	send("session.send", map[string]any{"session_id": id, "launcher": "gw"})
	if p := f.proc(id); p == first || idleAt(p) != 750_000 {
		t.Fatalf("session.send without a window: same process %v, idle %d", p == first, idleAt(p))
	}
	if st, _ := f.row(id); st.MainCompactWindow != 0 {
		t.Fatalf("recorded window %d after a message without one", st.MainCompactWindow)
	}
}

func TestAssistantMainCompactWindowWarmSpare(t *testing.T) {
	for _, launcher := range []string{"gw", "claude"} {
		t.Run(launcher, func(t *testing.T) {
			f := windowNode(t)
			params := map[string]any{"launcher": launcher, "cwd": f.prepares(".persona/assistant", []string{}), "is_main": true, "main_compact_window": 400000, "origin_known": true}
			f.must("assistant.warm", params)
			spare := f.node.Assistants().Spare()
			if spare == nil {
				t.Fatal("missing warm process")
			}
			_, _, e := spare.Stands()
			if !e.IsMain || e.MainCompactWindow != 400000 {
				t.Fatalf("spare %+v, want window 400000", e)
			}
			// A bypass request must start cold even when the window matches.
			params["permission_mode"], params["permission_mode_explicit"] = proto.ModeDefault, true
			params["text"] = "adopt the warmed process"
			params["config_dir"] = e.ConfigDir
			id := startAssistantReplyOf(t, f.call("assistant.send", params)).SessionID
			if f.proc(id) != spare {
				t.Fatal("the main conversation's start did not adopt the spare warmed for it")
			}
		})
	}
}

func TestAssistantGuestTakesNoCompactWindow(t *testing.T) {
	g := newGuests(t, nil)
	unsetWindows(t)
	t.Setenv(managedRuns, "claude")
	g.must("launchers.managed", map[string]any{"launchers": []proto.ManagedLauncher{windowLauncher()}})
	id, _ := g.begins(map[string]any{"launcher": "gw", "cwd": g.prepared(".persona/guest", ""), "guest": map[string]any{"tools": []string{"lark_agent_reply"}}, "main_compact_window": 400000, "origin_known": true})
	p := g.node.Assistants().Session(id)
	if p == nil {
		t.Fatal("the guest did not start")
	}
	if env := p.Command().Env; compactEnv(env, "CLAUDE_CODE_AUTO_COMPACT_WINDOW") != "1000000" || idleAt(p) != 750_000 {
		t.Fatalf("a guest started with a window: AUTO %q, idle %d; want the launcher's 1000000 and 750000",
			compactEnv(env, "CLAUDE_CODE_AUTO_COMPACT_WINDOW"), idleAt(p))
	}
	if st, _ := recoveryRecord(g.testNode, id); st.Guest == nil || st.MainCompactWindow != 0 {
		t.Fatalf("recorded guest %v, window %d; want a guest with no window", st.Guest != nil, st.MainCompactWindow)
	}
}
