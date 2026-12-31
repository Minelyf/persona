package launchers

import (
	"context"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

func TestManagedClaudeLaunchUsesOverrideInSettingsAndChildEnvironment(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX Claude executable")
	}
	home := launchKeyHome(t)

	launcher := proto.ManagedLauncher{Name: "test-launcher", BaseURL: "https://gateway.example.com",
		Model: "provider/default-model", APIKey: "fixture-auth", Auth: "bearer", TimeoutMS: 65000,
		Env: "EXAMPLE_SETTING=preserve-me"}
	shared, err := config(home).MergeManagedSettings(launcher.Name, launcher, "")
	if err != nil {
		t.Fatal(err)
	}
	withArgs := launcher
	withArgs.Name = "test-launcher-with-args"
	withArgs.Args = []string{"--settings", shared, "--model=provider/launcher-arg"}
	n := start(t, home)
	n.setManaged([]proto.ManagedLauncher{launcher, withArgs})
	claude := filepath.Join(home, "bin", "claude")
	writeExecutable(t, claude, `#!/bin/sh
test "$ANTHROPIC_AUTH_TOKEN" = fixture-auth || exit 1
test "$ANTHROPIC_BASE_URL" = https://gateway.example.com || exit 2
test "$API_TIMEOUT_MS" = 65000 && test "$EXAMPLE_SETTING" = preserve-me || exit 3
printf '%s\n' "$ANTHROPIC_MODEL" "$CLAUDE_CODE_SUBAGENT_MODEL"
while [ "$#" -gt 0 ]; do
  case "$1" in
    --settings) shift; settings=$1 ;;
    --settings=*) settings=${1#--settings=} ;;
  esac
  shift
done
printf '%s\n' "$settings"
`)
	t.Setenv("PATH", filepath.Dir(claude))
	t.Setenv("NODE_TEST_LAUNCH", "1")
	t.Setenv("ANTHROPIC_MODEL", "inherited-model")
	t.Setenv("CLAUDE_CODE_SUBAGENT_MODEL", "inherited-subagent")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := n.ready(ctx); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		launcher string
		args     []string
		want     string
	}{
		{launcher.Name, []string{"--settings", shared}, launcher.Model},
		{launcher.Name, []string{"--settings", shared, "--model", "provider/override"}, "provider/override"},
		{withArgs.Name, nil, "provider/launcher-arg"},
		{withArgs.Name, []string{"-m", "provider/override"}, "provider/override"},
	} {
		args := append([]string{"launch", tc.launcher}, tc.args...)
		want, wantSubagent := tc.want, "inherit"
		if want == launcher.Model {
			wantSubagent = launcher.Model // the shared settings, which no start rewrote
		}
		out, err := exec.CommandContext(ctx, n.bin, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("managed launch failed: %v\n%s", err, out)
		}
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		if len(lines) != 3 {
			t.Fatalf("unexpected child output: %q", out)
		}
		if lines[0] != want || lines[1] != wantSubagent {
			t.Errorf("child models = %q, want %q and %q", lines[:2], want, wantSubagent)
		}
		if (lines[2] == shared) != (want == launcher.Model) {
			t.Error("only an override should need its own settings file")
		}
		env := readSettings(t, lines[2])["env"].(map[string]any)
		if env["ANTHROPIC_MODEL"] != want || env["CLAUDE_CODE_SUBAGENT_MODEL"] != wantSubagent {
			t.Errorf("settings models do not match %q and %q", want, wantSubagent)
		}
		if env["ANTHROPIC_AUTH_TOKEN"] != launcher.APIKey || env["ANTHROPIC_BASE_URL"] != launcher.BaseURL ||
			env["API_TIMEOUT_MS"] != "65000" || env["EXAMPLE_SETTING"] != "preserve-me" {
			t.Error("settings lost launcher's connection settings or custom environment")
		}
	}
}
