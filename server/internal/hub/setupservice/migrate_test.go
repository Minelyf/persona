package setupservice

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/compat"
	"github.com/nwverse/persona/server/internal/i18n"
)

type fakeRun struct {
	calls []string
	fail  map[string]string
}

func (f *fakeRun) run(_ context.Context, _ []string, name string, args ...string) ([]byte, error) {
	line := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, line)
	if msg, ok := f.fail[line]; ok {
		return []byte(msg), errors.New("exit 1")
	}
	return nil, nil
}

func newMigrationEnv(t *testing.T, goos string, runner *fakeRun) (SetupServiceEnv, string) {
	t.Helper()
	home := t.TempDir()
	root := filepath.Join(home, ".persona")
	bin := filepath.Join(root, "bin", "personad")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	env := SetupServiceEnv{
		Home: home, Root: root, GOOS: goos, UID: 501, User: "tester", Lang: i18n.En,
		Run:           runner.run,
		LookPath:      func(string) (string, error) { return "", errors.New("not found") },
		Exe:           func() (string, error) { return bin, nil },
		Getenv:        os.Getenv,
		SetHubRestart: func(func(context.Context) error) {},
		UserSystemd:   func(context.Context) bool { return true },
		HubJSON:       func() string { return filepath.Join(root, "hub.json") },
		HubAnswers:    func(context.Context) bool { return false },
		Report:        func(string, bool, string, string) {},
		ErrText:       func(err error) string { return err.Error() },
		Fail:          func(step, detail, _ string) error { return errors.New(step + ": " + detail) },
		WriteFailed:   func(path string, err error) string { return path + ": " + err.Error() },
		Sep:           func() string { return "; " },
	}
	return env, bin
}

func TestMigrateLegacySystemdHubPreservesDropinsAndCreatesAliases(t *testing.T) {
	runner := &fakeRun{}
	env, bin := newMigrationEnv(t, "linux", runner)
	unitDir := UnitDir(env)
	if err := os.MkdirAll(unitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	svcPath := filepath.Join(unitDir, compat.HubService+".service")
	sockPath := filepath.Join(unitDir, compat.HubSocket)
	service := "[Unit]\nAfter=" + compat.HubSocket + "\n[Service]\nExecStart=" + filepath.Join(env.Root, "bin", compat.DaemonBinary) + " hub\nEnvironmentFile=%h/.config/private/hub.env\n"
	if err := os.WriteFile(svcPath, []byte(service), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sockPath, []byte("[Socket]\nListenStream=18662\nService="+compat.HubService+".service\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(svcPath+".d", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(svcPath+".d", "80-egress-proxy.conf"),
		[]byte("[Unit]\nAfter="+compat.HubSocket+"\n[Service]\nEnvironment=HTTP_PROXY=http://127.0.0.1:8080\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := SystemdService(context.Background(), env, SetupServiceConfig{Listen: ":18662"}, bin); err != nil {
		t.Fatal(err)
	}
	newSvc := filepath.Join(unitDir, "personad.service")
	newSock := filepath.Join(unitDir, "personad.socket")
	dropin, err := os.ReadFile(filepath.Join(newSvc+".d", "80-egress-proxy.conf"))
	if err != nil || !strings.Contains(string(dropin), "HTTP_PROXY=http://127.0.0.1:8080") || !strings.Contains(string(dropin), "After=personad.socket") {
		t.Fatalf("custom drop-in not migrated cleanly: %v\n%s", err, string(dropin))
	}
	compatText, err := os.ReadFile(filepath.Join(newSvc+".d", CompatDropin))
	if err != nil || !strings.Contains(string(compatText), bin) {
		t.Fatalf("compat drop-in missing canonical binary: %v\n%s", err, string(compatText))
	}
	for _, pair := range [][2]string{{svcPath, newSvc}, {sockPath, newSock}} {
		linfo, err := os.Lstat(pair[0])
		if err != nil || linfo.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("%s is not a symlink alias: %v", pair[0], err)
		}
		a, _ := os.Stat(pair[0])
		b, _ := os.Stat(pair[1])
		if !os.SameFile(a, b) {
			t.Fatalf("%s does not alias %s", pair[0], pair[1])
		}
	}
	calls := strings.Join(runner.calls, "\n")
	if !strings.Contains(calls, "disable --now "+compat.HubSocket+" "+compat.HubService+".service") ||
		!strings.Contains(calls, "start personad.socket") || !strings.Contains(calls, "start personad.service") {
		t.Fatalf("unexpected systemctl calls:\n%s", calls)
	}
}

func TestMigrateLegacySystemdHubRollsBackOnStartFailure(t *testing.T) {
	runner := &fakeRun{fail: map[string]string{
		"systemctl --user start personad.service": "boom",
	}}
	env, bin := newMigrationEnv(t, "linux", runner)
	unitDir := UnitDir(env)
	if err := os.MkdirAll(unitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	svcPath := filepath.Join(unitDir, compat.HubService+".service")
	sockPath := filepath.Join(unitDir, compat.HubSocket)
	original := "[Service]\nExecStart=" + filepath.Join(env.Root, "bin", compat.DaemonBinary) + " hub\n"
	if err := os.WriteFile(svcPath, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sockPath, []byte("[Socket]\nListenStream=18660\nService="+compat.HubService+".service\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := SystemdService(context.Background(), env, SetupServiceConfig{Listen: ":18660"}, bin); err == nil {
		t.Fatal("expected migration failure")
	}
	if _, err := os.Stat(filepath.Join(unitDir, "personad.service")); !os.IsNotExist(err) {
		t.Fatal("canonical service left behind after rollback")
	}
	if b, err := os.ReadFile(svcPath); err != nil || string(b) != original {
		t.Fatalf("legacy service damaged after rollback: %v %q", err, string(b))
	}
	if !strings.Contains(strings.Join(runner.calls, "\n"), "start "+compat.HubService+".service") {
		t.Fatalf("legacy service not restarted on rollback:\n%s", strings.Join(runner.calls, "\n"))
	}
}

func TestMigrateLegacyLaunchdHubPreservesProgramAndEnv(t *testing.T) {
	runner := &fakeRun{}
	env, bin := newMigrationEnv(t, "darwin", runner)
	oldPlist := filepath.Join(env.Home, "Library", "LaunchAgents", compat.HubLabel+".plist")
	if err := os.MkdirAll(filepath.Dir(oldPlist), 0o755); err != nil {
		t.Fatal(err)
	}
	_, legacyHome := compat.EnvNames("PERSONA_HOME")
	raw := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
  <key>Label</key><string>` + compat.HubLabel + `</string>
  <key>ProgramArguments</key><array><string>` + bin + `</string><string>hub</string></array>
  <key>EnvironmentVariables</key>
  <dict>
    <key>` + legacyHome + `</key><string>` + env.Root + `</string>
    <key>CUSTOM_ENV</key><string>keep</string>
  </dict>
</dict></plist>`
	if err := os.WriteFile(oldPlist, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := LaunchdService(context.Background(), env, SetupServiceConfig{Listen: ":18660"}, bin); err != nil {
		t.Fatal(err)
	}
	newPlist := PlistPath(env)
	b, err := os.ReadFile(newPlist)
	if err != nil {
		t.Fatalf("canonical plist missing: %v", err)
	}
	if !strings.Contains(string(b), "<string>com.persona.hub</string>") ||
		!strings.Contains(string(b), "<key>PERSONA_HOME</key>") ||
		!strings.Contains(string(b), "<key>CUSTOM_ENV</key><string>keep</string>") ||
		!strings.Contains(string(b), "<string>"+bin+"</string>") {
		t.Fatalf("migrated plist unexpected:\n%s", string(b))
	}
	if _, err := os.Stat(oldPlist); !os.IsNotExist(err) {
		t.Fatal("legacy plist not removed after migration")
	}
	calls := strings.Join(runner.calls, "\n")
	if !strings.Contains(calls, "launchctl bootout gui/501/"+compat.HubLabel) || !strings.Contains(calls, "launchctl bootstrap gui/501 "+newPlist) {
		t.Fatalf("unexpected launchctl calls:\n%s", calls)
	}
}
