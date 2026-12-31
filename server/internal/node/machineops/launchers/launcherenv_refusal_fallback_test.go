package launchers

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/node/agentexec/modelswitch"
	nodeassistant "github.com/nwverse/persona/server/internal/node/assistant"
	"github.com/nwverse/persona/server/internal/proto"
)

// The settings files Persona generates carry it: an Agent's start (claude-settings, with Persona's hooks or alone), a
// start whose hooks are a plugin (the env alone), and a Persona conversation's file, which assistantCompactionSettings
// builds over the launcher's for the main conversation and every other. A provider that empties it pins it empty, over
// the user's settings.json.
func TestRefusalFallbackInGeneratedSettings(t *testing.T) {
	n := testConfig(t.TempDir(), t.TempDir())
	n.managed.SetManaged(refusalLaunchers())
	writeFile(t, filepath.Join(n.dir, "claude-settings.json"), `{"hooks":{"Stop":[]}}`)
	profile := filepath.Join(n.home, "profile")
	writeFile(t, filepath.Join(profile, "settings.json"), `{"env":{"`+refusalFallbackOff+`":"1"}}`)
	cwd := t.TempDir()
	read := func(t *testing.T, path string) map[string]any {
		t.Helper()
		s, err := ReadSettings(path, cwd, n.home)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	for _, tc := range []struct {
		launcher, want string // "-" for unset
	}{
		{"gw", "1"},
		{"emptied", ""},
		{"listed", "1"},
		{"official", "-"},
	} {
		check := func(what string, s map[string]any) {
			t.Helper()
			env, _ := s["env"].(map[string]any)
			got, set := env[refusalFallbackOff]
			if tc.want == "-" {
				if set {
					t.Errorf("%s, %s: %s=%v, want unset", tc.launcher, what, refusalFallbackOff, got)
				}
				return
			}
			if !set || got != tc.want {
				t.Errorf("%s, %s: %s=%v (set %v), want %q", tc.launcher, what, refusalFallbackOff, got, set, tc.want)
			}
		}
		agent, hooks := n.StartSettings(context.Background(), tc.launcher, "claude", cwd, "")
		if hooks != "" {
			t.Fatalf("%s: hooks came as a plugin: %s", tc.launcher, hooks)
		}
		s := read(t, agent)
		if s["hooks"] == nil {
			t.Errorf("%s: the Agent's settings lost Persona's hooks: %v", tc.launcher, s)
		}
		check("an Agent's settings", s)
		l := mustManaged(t, n, tc.launcher)
		envOnly, err := n.MergeManagedSettings(tc.launcher, l, "", profile)
		if err != nil {
			t.Fatal(err)
		}
		check("the env-only settings", read(t, envOnly))
		for _, main := range []bool{true, false} {
			settings, _ := n.StartSettings(context.Background(), tc.launcher, "assistant", cwd, "", profile)
			var entries []string
			for k, v := range modelswitch.ProviderEnv(l, "m1", "", main) {
				entries = append(entries, k+"="+v)
			}
			c := nodeassistant.NewCompactionSettings("", entries, false, "", "", "", false, profile, "", true)
			path, err := nodeassistant.BuildCompactionSettings(conversationFiles{home: n.home}, "11111111-2222-3333-4444-555555555555", cwd, settings, c)
			if err != nil {
				t.Fatal(err)
			}
			check("a Persona conversation's settings (main "+map[bool]string{true: "yes", false: "no"}[main]+")", read(t, path))
		}
	}
}

// Scope the assistant builder to a local conversation without extra settings or memory.
type conversationFiles struct {
	nodeassistant.CompactionSettingsDeps
	home string
}

func (d conversationFiles) LoadSettings(path, cwd string) (nodeassistant.SettingsDoc, error) {
	settings, err := ReadSettings(path, cwd, d.home)
	return &conversationDoc{s: settings}, err
}
func (conversationFiles) MergeOwnSettings(_ nodeassistant.SettingsDoc, own, _ string) error {
	if own != "" {
		return fmt.Errorf("unexpected own settings %q", own)
	}
	return nil
}
func (conversationFiles) InboxOrigin() string                         { return "inbox" }
func (conversationFiles) Visitor(string) bool                         { return false }
func (conversationFiles) LocalMemoryOff(string) bool                  { return false }
func (conversationFiles) ConversationMemoryDir(string, string) string { return "" }
func (d conversationFiles) Write(id string, data []byte) (string, error) {
	path := filepath.Join(d.home, id+".json")
	return path, os.WriteFile(path, data, 0600)
}

type conversationDoc struct {
	nodeassistant.SettingsDoc
	s map[string]any
}

func (d *conversationDoc) UserSetup(string, string) {}
func (d *conversationDoc) EnsureEnv() {
	env, _ := d.s["env"].(map[string]any)
	if env == nil {
		env = map[string]any{}
		d.s["env"] = env
	}
}

func (d *conversationDoc) SetEnv(key, value string) {
	env, _ := d.s["env"].(map[string]any)
	if env == nil {
		env = map[string]any{}
		d.s["env"] = env
	}
	env[key] = value
}

func (d *conversationDoc) DisablePlugins(names []string) {
	plugins, _ := d.s["enabledPlugins"].(map[string]any)
	if plugins == nil {
		plugins = map[string]any{}
	}
	for _, name := range names {
		plugins[name] = false
	}
	d.s["enabledPlugins"] = plugins
}

func (d *conversationDoc) SetSkillOverrides(names []string) {
	overrides, _ := d.s["skillOverrides"].(map[string]any)
	if overrides == nil {
		overrides = map[string]any{}
	}
	for _, name := range names {
		overrides[name] = "off"
	}
	d.s["skillOverrides"] = overrides
}

func (d *conversationDoc) Delete(key string) { delete(d.s, key) }

func (d *conversationDoc) SetString(key, value string) { d.s[key] = value }

func (d *conversationDoc) Marshal() ([]byte, error) { return json.Marshal(d.s) }

// refusalFallbackOff is the variable that keeps Claude Code from moving a refused reply to a fallback model of its own.
const refusalFallbackOff = "CLAUDE_CODE_DISABLE_REFUSAL_FALLBACK"

// envEntries is every value env (KEY=value entries) gives k, in order: more than one would leave it to the reader.
func envEntries(env []string, k string) []string {
	var out []string
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, k+"="); ok {
			out = append(out, v)
		}
	}
	return out
}

// refusalLaunchers are the providers the start-path tests below run: "gw" lacks the fallback models, "emptied" lacks
// them too but empties the variable in its own environment, "listed" serves them all and "official" is Anthropic's API.
func refusalLaunchers() []proto.ManagedLauncher {
	lackingList := []proto.ProviderModel{{ID: "m1"}}
	servingList := []proto.ProviderModel{{ID: "m1"}, {ID: "claude-opus-4-8"}, {ID: "claude-opus-5"}, {ID: "claude-sonnet-5"}}
	return []proto.ManagedLauncher{
		{Name: "gw", Kind: "api", BaseURL: "https://gw.example.com", APIKey: "sk-test-1", Model: "m1", Models: lackingList},
		{Name: "emptied", Kind: "api", BaseURL: "https://gw.example.com", APIKey: "sk-test-1", Model: "m1", Models: lackingList, Env: refusalFallbackOff + "="},
		{Name: "listed", Kind: "api", BaseURL: "https://gw.example.com", APIKey: "sk-test-1", Model: "m1", Models: servingList},
		{Name: "official", Kind: "api", BaseURL: "https://api.anthropic.com", APIKey: "sk-test-1", Model: "m1", Models: lackingList},
	}
}

// What `personad launch` gets for a provider (launcher.env) and does with it: for one whose list lacks a fallback model
// the variable reaches the claude it execs, a Persona conversation's too (PERSONA_ASSISTANT=1), after the shell's, and
// its settings env, which Claude Code applies over the process environment. An empty value from the launcher's own
// environment replaces the shell's, so claude sees it empty, once. A provider that sets none (one that lists every
// fallback model, Anthropic's API) leaves the shell's alone.
func TestRefusalFallbackReachesPersonadLaunch(t *testing.T) {
	n := testConfig(t.TempDir(), t.TempDir())
	n.managed.SetManaged(refusalLaunchers())
	shell := []string{"PATH=/usr/bin", refusalFallbackOff + "=0"}
	for _, tc := range []struct {
		launcher, want string // want "-": what the shell gave stays
		replaced       bool   // the shell's value is dropped, not only followed
	}{
		{"gw", "1", false},
		{"emptied", "", true},
		{"listed", "1", false},
		{"official", "-", false},
	} {
		resp := n.testEnv(tc.launcher)
		if e, _ := resp["error"].(string); e != "" {
			t.Fatalf("%s: %s", tc.launcher, e)
		}
		env, _ := resp["env"].([]string)
		clear, _ := resp["clear"].([]string)
		if tc.want == "-" {
			if got := envEntries(env, refusalFallbackOff); len(got) != 0 {
				t.Errorf("%s: launch env sets %s=%q", tc.launcher, refusalFallbackOff, got)
			}
			c, e := modelswitch.LaunchEnvFor(clear, env, false)
			if got := envEntries(append(modelswitch.WithoutEnv(shell, c), e...), refusalFallbackOff); len(got) != 1 || got[0] != "0" {
				t.Errorf("%s: the shell's %s became %q", tc.launcher, refusalFallbackOff, got)
			}
			if _, set := ManagedSettingsEnv(mustManaged(t, n, tc.launcher))[refusalFallbackOff]; set {
				t.Errorf("%s: settings env sets %s", tc.launcher, refusalFallbackOff)
			}
			continue
		}
		for _, assistant := range []bool{false, true} {
			c, e := modelswitch.LaunchEnvFor(clear, env, assistant)
			final := append(modelswitch.WithoutEnv(shell, c), e...) // as Launch builds it
			got := envEntries(final, refusalFallbackOff)
			if len(got) == 0 || got[len(got)-1] != tc.want || tc.replaced && len(got) != 1 {
				t.Errorf("%s (assistant %v): claude gets %s=%q, want %q last (only: %v)", tc.launcher, assistant, refusalFallbackOff, got, tc.want, tc.replaced)
			}
		}
		if got, set := ManagedSettingsEnv(mustManaged(t, n, tc.launcher))[refusalFallbackOff]; !set || got != tc.want {
			t.Errorf("%s: settings env %s=%q (set %v), want %q", tc.launcher, refusalFallbackOff, got, set, tc.want)
		}
	}
}

func mustManaged(t *testing.T, n Config, name string) proto.ManagedLauncher {
	t.Helper()
	l, ok := n.managed.Launcher(name)
	if !ok {
		t.Fatalf("no managed launcher %s", name)
	}
	return l
}
