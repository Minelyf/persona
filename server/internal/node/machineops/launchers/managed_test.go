package launchers

import (
	"encoding/json"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/node/agentexec/claude"
	"github.com/nwverse/persona/server/internal/node/agentexec/modelswitch"
	"github.com/nwverse/persona/server/internal/osproc"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/secretref"
)

func TestManagedLauncherRunsThroughPersonad(t *testing.T) {
	n := testConfig("", "")
	n.bin = "/opt/persona bin/personad"
	if got := n.LauncherCommand("cc_kiro"); got != "cc_kiro" {
		t.Fatalf("a ~/.zshrc launcher is its own name: %q", got)
	}
	n.managed.SetManaged([]proto.ManagedLauncher{{Name: "jv_strong", BaseURL: "http://gw.example.com", Model: "m1", APIKey: "k"}})
	if got := n.LauncherCommand("jv_strong"); got != "'/opt/persona bin/personad' launch jv_strong" {
		t.Fatalf("a managed one runs as personad launch: %q", got)
	}
	env := n.testEnv("jv_strong")["env"].([]string)
	// ANTHROPIC_AUTH_TOKEN is there and empty: Claude Code would otherwise take one from ~/.claude/settings.json and
	// send it as a second credential.
	for _, want := range []string{"ANTHROPIC_BASE_URL=http://gw.example.com", "ANTHROPIC_API_KEY=k", "ANTHROPIC_AUTH_TOKEN=",
		"ANTHROPIC_MODEL=m1", "ANTHROPIC_DEFAULT_OPUS_MODEL=m1", "ANTHROPIC_SMALL_FAST_MODEL=m1"} {
		if !slices.Contains(env, want) {
			t.Errorf("env lacks %s: %v", want, env)
		}
	}
	if e := n.testEnv("nope"); e["error"] == nil {
		t.Fatal("an unknown name is an error")
	}
}

func TestManagedLauncherBearerAuth(t *testing.T) {
	n := testConfig("", "")
	n.bin = "personad"
	n.managed.SetManaged([]proto.ManagedLauncher{{Name: "gw", BaseURL: "http://gw.example.com", Model: "m1", APIKey: "k", Auth: "bearer"}})
	env := n.testEnv("gw")["env"].([]string)
	if !slices.Contains(env, "ANTHROPIC_AUTH_TOKEN=k") || !slices.Contains(env, "ANTHROPIC_API_KEY=") {
		t.Fatalf("a bearer launcher's key goes in ANTHROPIC_AUTH_TOKEN, and ANTHROPIC_API_KEY is empty: %v", env)
	}
	if err := claude.ApproveAPIKey(append(env, "CLAUDE_CONFIG_DIR="+t.TempDir())); err != nil {
		t.Fatalf("no API key, nothing to approve: %v", err)
	}
	// The --settings env (launcher_settings.go) carries the same: the key, and the other variable empty, so the user's
	// settings.json cannot fill it in.
	for _, l := range []proto.ManagedLauncher{
		{BaseURL: "http://gw.example.com", APIKey: "k", Auth: "bearer"},
		{BaseURL: "http://gw.example.com", APIKey: "k"},
	} {
		got := ManagedSettingsEnv(l)
		key, other := "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN"
		if l.BearerAuth() {
			key, other = other, key
		}
		if v, ok := got[other]; got[key] != "k" || !ok || v != "" {
			t.Errorf("auth %q: settings env %v", l.Auth, got)
		}
	}
}

// Without a key (none stored, or the hub could not open it) no credential variable is set, not even an empty one:
// Claude keeps what its settings or sign-in give it.
func TestManagedLauncherWithoutKeySetsNoCredential(t *testing.T) {
	for _, auth := range []string{"", "bearer"} {
		env := ManagedEnv(proto.ManagedLauncher{Name: "gw", BaseURL: "http://gw.example.com", Model: "m1", Auth: auth})
		for _, kv := range env {
			if strings.HasPrefix(kv, "ANTHROPIC_API_KEY=") || strings.HasPrefix(kv, "ANTHROPIC_AUTH_TOKEN=") {
				t.Errorf("auth %q: %s set without a key: %v", auth, kv, env)
			}
		}
		if _, ok := ManagedSettingsEnv(proto.ManagedLauncher{BaseURL: "http://gw.example.com", Auth: auth})["ANTHROPIC_AUTH_TOKEN"]; ok {
			t.Errorf("auth %q: the --settings env blanks a credential without a key", auth)
		}
	}
}

func TestRedactSecrets(t *testing.T) {
	def := strings.Join([]string{
		`export ANTHROPIC_API_KEY="sk-live-123"`,
		`export ANTHROPIC_AUTH_TOKEN=abc`,
		`export ANTHROPIC_API_KEY="$(<"$key_file")"`,
		`export ANTHROPIC_MODEL="m1"`,
	}, "\n")
	got := secretref.MaskFreeText(def)
	if strings.Contains(got, "sk-live-123") || strings.Contains(got, "=abc") {
		t.Fatalf("a literal secret shows: %s", got)
	}
	if !strings.Contains(got, `$(<"$key_file")`) || !strings.Contains(got, `ANTHROPIC_MODEL="m1"`) {
		t.Fatalf("where a key comes from and other settings stay: %s", got)
	}
}

func TestLauncherEnvEffort(t *testing.T) {
	n := testConfig("", "")
	models := []proto.ProviderModel{
		{ID: "m1", DefaultEffort: "medium"},
	}
	n.managed.SetManaged([]proto.ManagedLauncher{
		{Name: "p-default", Kind: "api", Model: "m1", Models: models},
		{Name: "p-override", Kind: "api", Model: "m1", Models: models, Effort: "high"},
		{Name: "p-pinned", Kind: "api", Model: "m1", Models: models, Env: "CLAUDE_CODE_EFFORT_LEVEL=xhigh"},
	})
	// The default model's effort is sent as per-model defaults and reaches the session model through launchEffort.
	e1 := n.testEnv("p-default")
	if e1["effort"] != nil {
		t.Fatalf("p-default effort: %v, want no launcher-wide effort", e1["effort"])
	}
	defs, _ := e1["model_default_efforts"].(modelswitch.ModelEffortDefaults)
	if defs["m1"] != "medium" {
		t.Fatalf("p-default model_default_efforts: %v, want m1=medium", e1["model_default_efforts"])
	}
	if got := modelswitch.LaunchEffort("", defs, nil, "m1"); got != "medium" {
		t.Fatalf("p-default launchEffort: %q, want medium", got)
	}
	for _, kv := range e1["env"].([]string) {
		if strings.HasPrefix(kv, "CLAUDE_CODE_EFFORT_LEVEL=") {
			t.Fatalf("p-default has unexpected CLAUDE_CODE_EFFORT_LEVEL in env: %s", kv)
		}
	}

	// Provider configured effort wins over model default effort
	e2 := n.testEnv("p-override")
	if e2["effort"] != "high" {
		t.Fatalf("p-override effort: %v, want high", e2["effort"])
	}
	for _, kv := range e2["env"].([]string) {
		if strings.HasPrefix(kv, "CLAUDE_CODE_EFFORT_LEVEL=") {
			t.Fatalf("p-override has unexpected CLAUDE_CODE_EFFORT_LEVEL in env: %s", kv)
		}
	}

	// Explicit env pin in provider stays in environment
	e3 := n.testEnv("p-pinned")
	foundPin := false
	for _, kv := range e3["env"].([]string) {
		if kv == "CLAUDE_CODE_EFFORT_LEVEL=xhigh" {
			foundPin = true
			break
		}
	}
	if !foundPin {
		t.Fatalf("p-pinned missing CLAUDE_CODE_EFFORT_LEVEL=xhigh in env: %v", e3["env"])
	}
}

func TestManagedClaudeLaunchKeepsPromptFile(t *testing.T) {
	path := `C:\Users\First Last\.persona\task-instructions\prompt.txt`
	if runtime.GOOS == "windows" {
		if _, err := osproc.PersonaPowerShell(); err != nil {
			t.Skip(err)
		}
	}
	resp := launcherEnvResponse{Args: []string{"--append-system-prompt", "launcher prompt"}, Effort: "high"}
	caller := []string{"-p", "--append-system-prompt-file", path}
	got, err := resp.ClaudeArgs(caller, t.TempDir(), func(msg string) { t.Log(msg) })
	want := append([]string{"claude", "--append-system-prompt", "launcher prompt", "--effort", "high"}, caller...)
	if err != nil || len(got) < len(want) || !slices.Equal(got[:len(want)], want) {
		t.Fatalf("managed launch = %q, %v, want prefix %q", got, err, want)
	}
}

func TestLaunchArgsCodexBeforePromptSeparator(t *testing.T) {
	got := launchArgv("codex", nil, []string{"--"}, "", "gpt-x", nil, "")
	if want := []string{"codex", "-m", "gpt-x", "--"}; !slices.Equal(got, want) {
		t.Fatalf("managed separator: got %v, want %v", got, want)
	}
	got = launchArgv("codex", nil, []string{"--", "--model", "prompt-word"}, "", "gpt-x", nil, "")
	if want := []string{"codex", "-m", "gpt-x", "--", "--model", "prompt-word"}; !slices.Equal(got, want) {
		t.Fatalf("prompt model text: got %v, want %v", got, want)
	}
	got = launchArgv("codex", []string{"-c", `mcp_servers.persona_reports.command="/bin/p"`, "--", "Inspect"}, []string{"--"}, "", "gpt-x", nil, "")
	if want := []string{"codex", "-m", "gpt-x", "-c", `mcp_servers.persona_reports.command="/bin/p"`, "--", "Inspect"}; !slices.Equal(got, want) {
		t.Fatalf("caller flags before managed separator: got %v, want %v", got, want)
	}
}

func TestCodexProviderLauncherResponse(t *testing.T) {
	n := testConfig("", "")
	l := proto.ManagedLauncher{Name: "gateway", Agent: "codex", BaseURL: "https://gateway.example/v1",
		CodexProvider: proto.CodexProviderOptions{SupportsWebsockets: proto.BoolFalse, RemoteCompaction: proto.CodexCompactionUnsupported}}
	n.managed.SetManaged([]proto.ManagedLauncher{l})
	raw, err := json.Marshal(n.testEnv(l.Name))
	if err != nil {
		t.Fatal(err)
	}
	var resp launcherEnvResponse
	if err := json.Unmarshal(raw, &resp); err != nil || resp.CodexProvider != l.CodexProvider {
		t.Fatalf("provider options lost on local socket: %v", err)
	}
	owner := codexLaunchOwner{launchOwner{agent: "codex"}}
	argv, _, err := owner.postTicketArgv(l.Name, "", &resp, nil, nil, nil, "")
	flags := strings.Join(argv, " ")
	if err != nil || !strings.Contains(flags, "supports_websockets=false") || !strings.Contains(flags, `capabilities={remote_compaction="unsupported"}`) {
		t.Fatalf("launch = %q: %v", argv, err)
	}
}

func launchArgv(agent string, args, respArgs []string, _, model string, env []string, catalog string) []string {
	return ManagedLaunchArgv(agent, args, respArgs, proto.CodexProviderOptions{}, model, env, catalog)
}
