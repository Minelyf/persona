package assistant

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/node/agentexec"
	"github.com/nwverse/persona/server/internal/node/agentexec/modelswitch"
	mprobe "github.com/nwverse/persona/server/internal/node/machineops/probe"
	"github.com/nwverse/persona/server/internal/node/sessionexec/assistant"
	"github.com/nwverse/persona/server/internal/node/sessionexec/record/recordtest"
	"github.com/nwverse/persona/server/internal/proto"
)

func windowLaunch(t *testing.T, launchers []proto.ManagedLauncher, name, cwd string, e modelswitch.Execution) assistant.CompactPolicy {
	t.Helper()
	l := NewCompactLauncher(t.TempDir(), "", "").ForAgent("claude", nil)
	for _, m := range launchers {
		if m.Name == name {
			l = l.Managed(m)
			if m.Agent != "" {
				l = l.ForAgent(m.Agent, nil)
			}
		}
	}
	switch name {
	case "codex":
		l = l.ForAgent("codex", nil)
	case "testbig":
		l = l.Probed(mprobe.Probe{Env: map[string]string{"CLAUDE_CODE_AUTO_COMPACT_WINDOW": "1000000", "CLAUDE_CODE_MAX_CONTEXT_TOKENS": "1000000"}}, nil)
	}
	launch := CompactionPolicy(l, name, cwd, "", e, func(string, string, string) (map[string]any, error) { return nil, os.ErrNotExist })
	policy, _, _ := launch.StartProfile()
	return policy
}

// reportsWindow has a turn of p end with Claude Code reporting window for the model.
func reportsWindow(p *Process, window int) {
	p.ResultRead(agentexec.TurnResult{}, nil, map[string]assistant.ModelUsage{"m": {ContextWindow: window}})
}

// The manager's window caps managed launches and unmanaged native Claude launches (#7314), including when the launcher
// declares none. The idle threshold follows the smaller window even when Claude reports 1M. A zero manager window
// leaves the launcher's policy in effect, and unmanaged Codex keeps its own compaction behaviour.
func TestAssistantMainCompactWindow(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("CLAUDE_CODE_AUTO_COMPACT_WINDOW", "")
	t.Setenv("CLAUDE_CODE_MAX_CONTEXT_TOKENS", "")
	big := []proto.ProviderModel{{ID: "big", ContextWindow: 1_000_000}}
	launchers := []proto.ManagedLauncher{
		{Name: "gw1m", Model: "big", Models: big},
		{Name: "gw200", Model: "big", Models: big, CompactWindow: 200_000},
		{Name: "gwbare", Model: "m"},
		{Name: "codex1m", Agent: "codex", Model: "big", Models: big},
	}
	cwd := t.TempDir()
	for _, tt := range []struct {
		name, launcher  string
		main            bool
		limit           int
		env             string
		codex, idle, at int // at: the window the idle threshold follows once Claude Code reports 1M
	}{
		{"main, managed 1M", "gw1m", true, 400_000, "CLAUDE_CODE_AUTO_COMPACT_WINDOW=400000 CLAUDE_CODE_MAX_CONTEXT_TOKENS=1000000", 400_000, 300_000, 300_000},
		{"main, managed 1M, window 0", "gw1m", true, 0, "CLAUDE_CODE_AUTO_COMPACT_WINDOW=1000000 CLAUDE_CODE_MAX_CONTEXT_TOKENS=1000000", 1_000_000, 750_000, 750_000},
		{"another conversation", "gw1m", false, 0, "CLAUDE_CODE_AUTO_COMPACT_WINDOW=1000000 CLAUDE_CODE_MAX_CONTEXT_TOKENS=1000000", 1_000_000, 750_000, 750_000},
		{"declared window below it", "gw200", true, 400_000, "CLAUDE_CODE_AUTO_COMPACT_WINDOW=200000 CLAUDE_CODE_MAX_CONTEXT_TOKENS=1000000", 200_000, 150_000, 150_000},
		{"nothing declared", "gwbare", true, 400_000, "CLAUDE_CODE_AUTO_COMPACT_WINDOW=400000", 400_000, 300_000, 300_000},
		{"nothing declared, window 0", "gwbare", true, 0, "", 0, 150_000, 750_000},
		{"main, managed Codex with a 1M model", "codex1m", true, 400_000, "CLAUDE_CODE_AUTO_COMPACT_WINDOW=400000 CLAUDE_CODE_MAX_CONTEXT_TOKENS=1000000", 400_000, 300_000, 300_000},
		{"another Codex conversation", "codex1m", false, 0, "CLAUDE_CODE_MAX_CONTEXT_TOKENS=1000000", 0, 750_000, 750_000},
		{"shell launcher declaring 1M", "testbig", true, 400_000, "CLAUDE_CODE_AUTO_COMPACT_WINDOW=400000", 0, 300_000, 300_000},
		{"shell launcher declaring 1M, window 0", "testbig", true, 0, "", 0, 750_000, 750_000},
		{"unmanaged Codex launcher", "codex", true, 400_000, "", 0, 150_000, 750_000},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := windowLaunch(t, launchers, tt.launcher, cwd, modelswitch.Execution{IsMain: tt.main, MainCompactWindow: tt.limit})
			if got := strings.Join(c.Env(), " "); got != tt.env || c.CodexLimit() != tt.codex || c.IdleThreshold() != tt.idle {
				t.Fatalf("policy %+v: env %q codex %d idle %d, want %q %d %d", c, got, c.CodexLimit(), c.IdleThreshold(), tt.env, tt.codex, tt.idle)
			}
			p := newProcess(agentexec.ProcessStart{CompactIdleAt: c.IdleThreshold(), DeclaredWindow: c.DeclaredWindow()})
			reportsWindow(p, 1_000_000) // what Claude Code reports for a 1M model at the end of a turn
			at := p.compactIdleAt
			if at != tt.at {
				t.Fatalf("idle threshold after the reported window: %d, want %d", at, tt.at)
			}
		})
	}
}

// The window is part of what a process runs: one started with another window is not reused. 0 leaves the
// fingerprint as it was before the window existed.
func TestAssistantMainCompactWindowFingerprint(t *testing.T) {
	managed := proto.ManagedLauncher{Name: "gw1m", Model: "big", Models: []proto.ProviderModel{{ID: "big", ContextWindow: 1000000}}}
	fingerprint := func(e modelswitch.Execution) string {
		return modelswitch.FingerprintBytes(modelswitch.FingerprintFields(e, true), e.Model, managed, true)
	}
	capped := fingerprint(modelswitch.Execution{IsMain: true, MainCompactWindow: 400_000})
	other := fingerprint(modelswitch.Execution{IsMain: true, MainCompactWindow: 300_000})
	uncapped := fingerprint(modelswitch.Execution{IsMain: true})
	if capped == uncapped || capped == other {
		t.Fatal("the fingerprint does not follow the window")
	}
	if raw, _ := json.Marshal(modelswitch.Execution{IsMain: true}); strings.Contains(string(raw), "MainCompactWindow") {
		t.Fatalf("0 changes the fingerprint of a process from before: %s", raw)
	}
}

// A leader conversation (a direction's lead, #15318) is held to the window the manager sends with it as the main
// conversation is, though it is not the main conversation: Claude's compact window and Codex's limit on a managed
// launcher that declares a larger one, with the idle /compact at 75% of it. A conversation the manager sends no window
// with keeps what the launcher declares.
func TestAssistantLeadCompactWindowPolicy(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	big := []proto.ProviderModel{{ID: "big", ContextWindow: 1_000_000}}
	launchers := []proto.ManagedLauncher{
		{Name: "gw1m", Model: "big", Models: big},
		{Name: "codex1m", Agent: "codex", Model: "big", Models: big},
	}
	cwd := t.TempDir()
	for _, tt := range []struct {
		name, launcher string
		limit          int
		env            string
		codex, idle    int
	}{
		{"leader conversation", "gw1m", 400_000, "CLAUDE_CODE_AUTO_COMPACT_WINDOW=400000 CLAUDE_CODE_MAX_CONTEXT_TOKENS=1000000", 400_000, 300_000},
		{"leader Codex conversation", "codex1m", 400_000, "CLAUDE_CODE_AUTO_COMPACT_WINDOW=400000 CLAUDE_CODE_MAX_CONTEXT_TOKENS=1000000", 400_000, 300_000},
		{"no window sent", "gw1m", 0, "CLAUDE_CODE_AUTO_COMPACT_WINDOW=1000000 CLAUDE_CODE_MAX_CONTEXT_TOKENS=1000000", 1_000_000, 750_000},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := windowLaunch(t, launchers, tt.launcher, cwd, modelswitch.Execution{MainCompactWindow: tt.limit})
			if got := strings.Join(c.Env(), " "); got != tt.env || c.CodexLimit() != tt.codex || c.IdleThreshold() != tt.idle {
				t.Fatalf("policy %+v: env %q codex %d idle %d, want %q %d %d", c, got, c.CodexLimit(), c.IdleThreshold(), tt.env, tt.codex, tt.idle)
			}
		})
	}
}

// While no process runs, the context meter's auto-compact threshold is the window the conversation last ran with,
// a leader conversation's as the main conversation's.
func TestAssistantLeadCompactWindowThresholdWithoutProcess(t *testing.T) {
	var o Owner
	rows := recordtest.New(nil)
	const id = "11111111-2222-4333-8444-555555555555"
	recordtest.Put(rows, id, recordtest.Row{Launcher: "claude", MainCompactWindow: 400_000})
	if got := o.CompactThreshold(rows, id, 0, 1_000_000); got != 400_000 {
		t.Fatalf("threshold %d, want 400000", got)
	}
	recordtest.Put(rows, id, recordtest.Row{Launcher: "claude"})
	if got := o.CompactThreshold(rows, id, 0, 1_000_000); got != 0 {
		t.Fatalf("threshold %d with no window, want 0 (not known)", got)
	}
}
