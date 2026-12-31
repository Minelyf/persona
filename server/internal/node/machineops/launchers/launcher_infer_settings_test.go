package launchers

import (
	"cmp"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/localpath"
	"github.com/nwverse/persona/server/internal/node/agentexec/claude"
	"github.com/nwverse/persona/server/internal/node/machineops"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestInferLauncherFromWrapperSettings(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	profileDir := filepath.Join(home, ".claude", "profiles")
	if err := os.MkdirAll(profileDir, 0o755); err != nil {
		t.Fatal(err)
	}
	customProfile := filepath.Join(profileDir, "custom.json")
	sharedProfile := filepath.Join(profileDir, "shared.json")
	for _, p := range []string{customProfile, sharedProfile} {
		if err := os.WriteFile(p, []byte(`{"env":{"ANTHROPIC_BASE_URL":"https://api.example.com"}}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	symlinkProfile := filepath.Join(home, "custom-link.json")
	if err := os.Symlink(customProfile, symlinkProfile); err != nil {
		t.Fatal(err)
	}

	var cached []proto.Launcher
	var settings map[string]string
	setCache := func(list []proto.Launcher, paths map[string]string) { cached, settings = list, paths }
	setCache(
		[]proto.Launcher{
			{Name: "claude-custom", Source: "path"},
			{Name: "claude-shared-a", Source: "path"},
			{Name: "claude-shared-b", Source: "path"},
			{Name: "claude-env", BaseURL: "https://env.example.com", Model: "example-model", Source: "zshrc"},
		},
		map[string]string{
			"claude-custom":   "$HOME/.claude/profiles/custom.json",
			"claude-shared-a": sharedProfile,
			"claude-shared-b": sharedProfile,
		},
	)

	fixture := func(pid int, sid, cwd string, pe claude.ProcEnv) inferredSession {
		t.Helper()
		sessDir := filepath.Join(home, ".claude", "sessions")
		if err := os.MkdirAll(sessDir, 0o755); err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(map[string]any{"sessionId": sid, "cwd": cwd})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(sessDir, "4242.json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
		h := &sessionFiles{home: home, pid: pid, env: pe}
		return inferredSession{testConfig(home, ""), machineops.NewClaudeDirs(h, h, h, h, h), cached, settings}
	}

	t.Run("unique --settings space form resolves wrapper launcher without env hints", func(t *testing.T) {
		sid := "11111111-1111-4111-8111-111111111111"
		argv := []string{"claude", "--setting-sources", "project,local", "--settings", customProfile}
		n := fixture(4242, sid, home, claude.ProcEnv{Cmd: true, Settings: claude.SettingsFlag(argv)})
		if got := n.inferLauncher(sid); got != "claude-custom" {
			t.Fatalf("inferLauncher = %q, want claude-custom", got)
		}
		if launcher, known := n.ownLauncher(sid); launcher != "claude-custom" || !known {
			t.Fatalf("ownLauncher = (%q, %v), want (claude-custom, true)", launcher, known)
		}
	})

	t.Run("unique --settings= form resolves wrapper launcher", func(t *testing.T) {
		sid := "22222222-2222-4222-8222-222222222222"
		argv := []string{"claude", "--settings=" + customProfile}
		n := fixture(4242, sid, home, claude.ProcEnv{Cmd: true, Settings: claude.SettingsFlag(argv)})
		if got := n.inferLauncher(sid); got != "claude-custom" {
			t.Fatalf("inferLauncher = %q, want claude-custom", got)
		}
	})

	t.Run("relative --settings path resolved against session cwd matches", func(t *testing.T) {
		sid := "33333333-3333-4333-8333-333333333333"
		argv := []string{"claude", "--settings", "profiles/custom.json"}
		n := fixture(4242, sid, filepath.Join(home, ".claude"), claude.ProcEnv{Cmd: true, Settings: claude.SettingsFlag(argv)})
		if got := n.inferLauncher(sid); got != "claude-custom" {
			t.Fatalf("inferLauncher = %q, want claude-custom", got)
		}
	})

	t.Run("symlinked --settings path matches canonical pathSettings", func(t *testing.T) {
		sid := "44444444-4444-4444-8444-444444444444"
		argv := []string{"claude", "--settings", symlinkProfile}
		n := fixture(4242, sid, home, claude.ProcEnv{Cmd: true, Settings: claude.SettingsFlag(argv)})
		if got := n.inferLauncher(sid); got != "claude-custom" {
			t.Fatalf("inferLauncher = %q, want claude-custom", got)
		}
	})

	t.Run("shared --settings profile across two launchers stays ambiguous and unknown", func(t *testing.T) {
		sid := "55555555-5555-4555-8555-555555555555"
		argv := []string{"claude", "--settings", sharedProfile}
		n := fixture(4242, sid, home, claude.ProcEnv{Cmd: true, Settings: claude.SettingsFlag(argv)})
		if got := n.inferLauncher(sid); got != "" {
			t.Fatalf("inferLauncher = %q, want empty for ambiguous shared profile", got)
		}
		if launcher, known := n.ownLauncher(sid); launcher != "claude" || known {
			t.Fatalf("ownLauncher = (%q, %v), want (claude, false)", launcher, known)
		}
	})

	t.Run("native default claude without --settings stays unknown and env inference still works", func(t *testing.T) {
		sidDefault := "66666666-6666-4666-8666-666666666666"
		n := fixture(4242, sidDefault, home, claude.ProcEnv{Cmd: true})
		if got := n.inferLauncher(sidDefault); got != "" {
			t.Fatalf("native default inferLauncher = %q, want empty", got)
		}

		sidEnv := "77777777-7777-4777-8777-777777777777"
		nEnv := fixture(4242, sidEnv, home, claude.ProcEnv{Cmd: true, BaseURL: "https://env.example.com", Model: "example-model"})
		if got := nEnv.inferLauncher(sidEnv); got != "claude-env" {
			t.Fatalf("env inferLauncher = %q, want claude-env", got)
		}
	})
}

type inferredSession struct {
	config   Config
	dirs     *machineops.ClaudeDirs
	cached   []proto.Launcher
	settings map[string]string
}

func (s inferredSession) inferLauncher(id string) string {
	env, ok := s.dirs.SessionEnv(id)
	if !ok {
		return ""
	}
	return s.config.Infer(env, s.cached, s.settings)
}
func (s inferredSession) ownLauncher(id string) (string, bool) {
	name := s.inferLauncher(id)
	return cmp.Or(name, "claude"), name != ""
}

type sessionFiles struct {
	home string
	pid  int
	env  claude.ProcEnv
}

func (h *sessionFiles) Scan(bool) (map[int]claude.ProcEnv, bool) {
	return map[int]claude.ProcEnv{h.pid: h.env}, true
}
func (h *sessionFiles) Environ(int) (string, error) { return "", os.ErrNotExist }
func (h *sessionFiles) ParseSessionIdentity(path string, _ os.FileInfo) (string, string, bool) {
	b, err := os.ReadFile(path)
	var r struct{ SessionID, Cwd string }
	if err != nil || json.Unmarshal(b, &r) != nil {
		return "", "", false
	}
	return r.SessionID, r.Cwd, true
}
func (h *sessionFiles) Home() string                          { return h.home }
func (h *sessionFiles) DataDir() string                       { return filepath.Join(h.home, "node") }
func (h *sessionFiles) SessionScopeClaudeDir() (string, bool) { return "", false }
func (h *sessionFiles) StartDir() string                      { return "" }
func (h *sessionFiles) SessionConfigDirs() []string           { return nil }
func (h *sessionFiles) ResolveDir(dir string, _ time.Time) (string, error) {
	real, ok := localpath.ProbeDirectory(dir)
	if !ok {
		return "", os.ErrNotExist
	}
	return real, nil
}
func (h *sessionFiles) DirBudget() time.Duration { return time.Second }
func (h *sessionFiles) OtherPersonaProfiles() func(string) bool {
	return func(string) bool { return false }
}
func (h *sessionFiles) SessionDirNames(dir string) ([]string, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, true
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names, true
}
func (h *sessionFiles) ResolveSettingsPath(path, cwd string) string {
	return CanonicalSettingsPath(claude.ResolveProcSettingsPath(path, cwd), h.home)
}
func (h *sessionFiles) MissingKnownDirs([]string) []string { return nil }
func (h *sessionFiles) RecordFoundDirs([]string)           {}
func (h *sessionFiles) ReportClaudeDirs([]string)          {}
func (h *sessionFiles) SaveBlockedAgentDirs([]string)      {}
func (h *sessionFiles) InvalidateOfflineCache()            {}
