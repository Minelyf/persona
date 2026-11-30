package assistant

import (
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

// switchDecl is two Messages channels (one folding its effort into the model id), a Responses one and a Gemini one,
// each run by an alias per runtime that speaks it.
func switchDecl() execDecl {
	d := execDecl{runtimes: mergeRuntimeCaps(builtinRuntimeCaps(), nil), channels: map[string]proto.ChannelSupply{},
		machines: map[string]proto.MachineReadiness{}}
	msgs := []proto.WireProtocol{proto.ProtocolAnthropicMessages}
	d.channels["gw"] = proto.ChannelSupply{Name: "gw", Kind: proto.ChannelManaged, Endpoints: msgs,
		Models: channelModels([]proto.ProviderModel{{ID: "g-high"}, {ID: "g-xhigh"}, {ID: "opus"}}, "")}
	d.channels["gw2"] = proto.ChannelSupply{Name: "gw2", Kind: proto.ChannelManaged, Endpoints: msgs}
	d.channels["oa"] = proto.ChannelSupply{Name: "oa", Kind: proto.ChannelManaged, Endpoints: []proto.WireProtocol{proto.ProtocolOpenAIResponses}}
	d.channels["gem"] = proto.ChannelSupply{Name: "gem", Kind: proto.ChannelManaged, Endpoints: []proto.WireProtocol{proto.ProtocolGeminiNative}}
	d.aliases = []execAlias{
		{name: "gw", spec: proto.ExecutionSpec{Runtime: "claude", Channel: "gw"}},
		{name: "gw2", spec: proto.ExecutionSpec{Runtime: "claude", Channel: "gw2"}},
		{name: "oa-codex", spec: proto.ExecutionSpec{Runtime: "codex", Channel: "oa"}},
		{name: "gem-agy", spec: proto.ExecutionSpec{Runtime: "agy", Channel: "gem"}},
	}
	return d
}

func TestClassifySwitch(t *testing.T) {
	d := switchDecl()
	on := func(runtime, channel, model, effort string) conversationExecution {
		return conversationExecution{Machine: "m1", Runtime: runtime, Channel: channel, Model: model, Effort: effort}
	}
	cases := []struct {
		name          string
		before, after conversationExecution
		want          proto.SwitchLevel
	}{
		// L0: the running Claude Code process takes the model (set_model) and the effort (apply_flag_settings)
		{"model on one channel", on("claude", "gw", "opus", ""), on("claude", "gw", "g", "high"), switchLive},
		{"effort carried as the model id's suffix", on("claude", "gw", "g", "high"), on("claude", "gw", "g", "xhigh"), switchLive},
		{"effort as the runtime's own", on("claude", "gw", "opus", "low"), on("claude", "gw", "opus", "high"), switchLive},
		{"a launcher pick and its spec", conversationExecution{Machine: "m1", Launcher: "gw", Model: "opus"}, on("claude", "gw", "opus", "high"), switchLive},
		// L1: another channel of a protocol the runtime speaks, resumed on the same session
		{"channel of the same protocol", on("claude", "gw", "opus", ""), on("claude", "gw2", "opus", ""), switchResume},
		// Antigravity switches its model live but not its effort
		{"agy effort", on("agy", "gem", "x", "low"), on("agy", "gem", "x", "high"), switchResume},
		// L2: another runtime or computer, an external adapter, another permission mode, a target that does not run
		{"runtime", on("claude", "gw", "opus", ""), on("codex", "oa", "gpt", ""), switchHandoff},
		{"computer", on("claude", "gw", "opus", ""), conversationExecution{Machine: "m2", Runtime: "claude", Channel: "gw", Model: "opus"}, switchHandoff},
		{"external adapter", on("claude", "gw", "opus", ""), conversationExecution{Machine: "m1", Launcher: proto.ExternalLauncherPrefix + "0123456789abcdef0123456789abcdef"}, switchHandoff},
		{"permission mode", on("claude", "gw", "opus", ""), conversationExecution{Machine: "m1", Runtime: "claude", Channel: "gw", Model: "opus", PermissionMode: "plan"}, switchHandoff},
		{"a channel the runtime can't speak", on("claude", "gw", "opus", ""), on("claude", "oa", "opus", ""), switchHandoff},
	}
	for _, c := range cases {
		if got := d.classifySwitch(c.before, c.after); got != c.want {
			t.Errorf("%s: classifySwitch = %q, want %q", c.name, got, c.want)
		}
	}
	// a runtime that cannot resume on another channel hands the conversation off
	rc := d.runtimes["claude"]
	rc.ResumeAcrossChannel = false
	d.runtimes["claude"] = rc
	if got := d.classifySwitch(on("claude", "gw", "opus", ""), on("claude", "gw2", "opus", "")); got != switchHandoff {
		t.Fatalf("no resume across channels: %q", got)
	}
	// a runtime declared to switch nothing live restarts on the same session for a model change
	rc.LiveSwitch = nil
	d.runtimes["claude"] = rc
	if got := d.classifySwitch(on("claude", "gw", "opus", ""), on("claude", "gw", "g", "high")); got != switchResume {
		t.Fatalf("no live switch: %q", got)
	}
}

// A session row records the wire model it ran ("g-xhigh"); the kept target names it canonically ("g" at xhigh): the
// fences that guard a switch read both as one execution.
func TestNormalExecutionReadsTheWireModelCanonically(t *testing.T) {
	d := switchDecl()
	row := d.normalExecution(conversationExecution{Machine: "m1", Launcher: "gw", Model: "g-xhigh"})
	kept := d.normalExecution(conversationExecution{Machine: "m1", Runtime: "claude", Channel: "gw", Launcher: "gw", Model: "g", Effort: "xhigh"})
	if !sameConversationExecution(row, kept) {
		t.Fatalf("row %+v != kept %+v", row, kept)
	}
}

// What a running process was started with is its process revision: a change of the model list alone keeps it (the
// node restarts nothing), a change of the key or address does not.
func TestProcRevIgnoresTheModelList(t *testing.T) {
	l := storedLauncher{ManagedLauncher: proto.ManagedLauncher{Name: "gw", BaseURL: "https://gw.example.com",
		Models: []proto.ProviderModel{{ID: "a"}}}, KeySealed: "k1"}
	l.Updated = time.Unix(1, 0)
	base := l.procRev(l.KeySealed)
	more := l
	more.Models, more.Updated = []proto.ProviderModel{{ID: "a"}, {ID: "b"}}, time.Unix(2, 0)
	if more.procRev(more.KeySealed) != base || more.rev() == l.rev() {
		t.Fatal("a model list change moved the process revision, or left the entry's")
	}
	rotated := l
	rotated.KeySealed = "k2"
	moved := l
	moved.BaseURL = "https://other.example.com"
	if rotated.procRev(rotated.KeySealed) == base || moved.procRev(moved.KeySealed) == base {
		t.Fatal("a key or address change kept the process revision")
	}
}

// A live switch or a resume keeps the epoch it ran on; a handoff, and an item saved before levels, begins the next one:
// the limit fallback's return and its ownership check read the epoch a switch left this way.
func TestEpochAfterFollowsTheLevel(t *testing.T) {
	for level, want := range map[proto.SwitchLevel]int64{switchLive: 4, switchResume: 4, switchHandoff: 5, "": 5} {
		if got := (conversationSwitchItem{ExpectedEpoch: 4, Level: level}).epochAfter(); got != want {
			t.Errorf("level %q: epochAfter = %d, want %d", level, got, want)
		}
	}
	st := &conversationSwitchState{Batches: []conversationSwitchBatch{{ID: "f", Fallback: &conversationSwitchFallback{},
		Items: []conversationSwitchItem{{ExpectedEpoch: 4, Level: switchResume, Outcome: conversationSwitchSwitched}}}}}
	if !limitFallbackOwnsEpoch(st, "f", 4) || limitFallbackOwnsEpoch(st, "f", 5) {
		t.Fatal("a resumed fallback does not own the epoch it kept")
	}
}
