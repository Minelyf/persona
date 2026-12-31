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

func TestMigrateLegacySystemdHubPreservesDropinsAndRewritesSiblingDeps(t *testing.T) {
	runner := &fakeRun{}
	env, bin := newMigrationEnv(t, "linux", runner)
	unitDir := UnitDir(env)
	if err := os.MkdirAll(unitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	svcPath := filepath.Join(unitDir, compat.HubService+".service")
	sockPath := filepath.Join(unitDir, compat.HubSocket)
	sibling := filepath.Join(unitDir, "persona-helper.service")
	_, legacyHome := compat.EnvNames("PERSONA_HOME")
	_, legacyEdge := compat.EnvNames("PERSONA_HUB_EDGE")
	service := "[Unit]\nAfter=" + compat.HubSocket + "\n[Service]\nExecStart=" + filepath.Join(env.Root, "bin", compat.DaemonBinary) + " hub\nEnvironment=\"" + legacyHome + "=" + env.Root + "\"\nEnvironment=\"" + legacyEdge + "=0\"\nEnvironment=CUSTOM_USER_VAR=keep\nEnvironmentFile=%h/.config/private/hub.env\n"
	if err := os.WriteFile(svcPath, []byte(service), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sockPath, []byte("[Socket]\nListenStream=18662\nService="+compat.HubService+".service\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sibling, []byte("[Unit]\nAfter="+compat.HubService+".service my-"+compat.HubService+".service\nWants="+compat.HubSocket+"\n[Service]\nExecStart=/usr/bin/true\n"), 0o600); err != nil {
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
	if _, err := os.Stat(newSock); err != nil {
		t.Fatalf("canonical socket missing: %v", err)
	}
	svcText, err := os.ReadFile(newSvc)
	if err != nil {
		t.Fatalf("canonical service missing: %v", err)
	}
	if strings.Contains(string(svcText), legacyHome) || strings.Contains(string(svcText), legacyEdge) ||
		strings.Contains(string(svcText), "/bin/"+compat.DaemonBinary) ||
		!strings.Contains(string(svcText), "PERSONA_HOME="+env.Root) ||
		!strings.Contains(string(svcText), "PERSONA_HUB_EDGE=0") ||
		!strings.Contains(string(svcText), "/bin/personad") ||
		!strings.Contains(string(svcText), "CUSTOM_USER_VAR=keep") ||
		!strings.Contains(string(svcText), "EnvironmentFile=%h/.config/private/hub.env") {
		t.Fatalf("migrated service unit not scrubbed cleanly:\n%s", string(svcText))
	}
	if info, err := os.Lstat(newSvc); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("migrated service file mode = %v (%v), want 0600", info.Mode().Perm(), err)
	}
	dropin, err := os.ReadFile(filepath.Join(newSvc+".d", "80-egress-proxy.conf"))
	if err != nil || !strings.Contains(string(dropin), "HTTP_PROXY=http://127.0.0.1:8080") || !strings.Contains(string(dropin), "After=personad.socket") {
		t.Fatalf("custom drop-in not migrated cleanly: %v\n%s", err, string(dropin))
	}
	compatText, err := os.ReadFile(filepath.Join(newSvc+".d", CompatDropin))
	if err != nil || !strings.Contains(string(compatText), bin) {
		t.Fatalf("compat drop-in missing canonical binary: %v\n%s", err, string(compatText))
	}
	// No legacy symlinks left behind (old lexists-based tools see only canonical units).
	for _, old := range []string{svcPath, sockPath, svcPath + ".d"} {
		if _, err := os.Lstat(old); !os.IsNotExist(err) {
			t.Fatalf("legacy path %s still exists after migration: %v", old, err)
		}
	}
	// Sibling unit dependency directives are updated cleanly without touching partial matches or file mode.
	if b, err := os.ReadFile(sibling); err != nil ||
		!strings.Contains(string(b), "After=personad.service my-"+compat.HubService+".service") ||
		!strings.Contains(string(b), "Wants=personad.socket") {
		t.Fatalf("sibling unit dependency not updated cleanly: %v\n%s", err, string(b))
	}
	if info, err := os.Lstat(sibling); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("sibling unit mode = %v (%v), want 0600", info.Mode().Perm(), err)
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

func TestMigrateLegacySystemdHubPreservesSplitHubDropin(t *testing.T) {
	runner := &fakeRun{}
	env, bin := newMigrationEnv(t, "linux", runner)
	splitBin := filepath.Join(env.Root, "bin", "persona-hub")
	if err := os.WriteFile(splitBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	unitDir := UnitDir(env)
	if err := os.MkdirAll(unitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	svcPath := filepath.Join(unitDir, compat.HubService+".service")
	sockPath := filepath.Join(unitDir, compat.HubSocket)
	_, legacyHome := compat.EnvNames("PERSONA_HOME")
	service := "[Unit]\nAfter=" + compat.HubSocket + "\n[Service]\nExecStart=" + filepath.Join(env.Root, "bin", compat.DaemonBinary) + " hub\nEnvironment=\"" + legacyHome + "=" + env.Root + "\"\n"
	if err := os.WriteFile(svcPath, []byte(service), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sockPath, []byte("[Socket]\nListenStream=18660\nService="+compat.HubService+".service\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(svcPath+".d", 0o755); err != nil {
		t.Fatal(err)
	}
	splitDropin := "[Service]\nExecStart=\nExecStart=\"" + splitBin + "\" run\n"
	if err := os.WriteFile(filepath.Join(svcPath+".d", "90-hub-only-binary.conf"), []byte(splitDropin), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := SystemdService(context.Background(), env, SetupServiceConfig{Listen: ":18660"}, bin); err != nil {
		t.Fatal(err)
	}
	newSvc := filepath.Join(unitDir, "personad.service")
	// Both 90-hub-only-binary.conf and 90-persona-compat.conf exist and both run persona-hub.
	migratedSplit, err := os.ReadFile(filepath.Join(newSvc+".d", "90-hub-only-binary.conf"))
	if err != nil || !strings.Contains(string(migratedSplit), splitBin) {
		t.Fatalf("90-hub-only-binary.conf not preserved: %v\n%s", err, string(migratedSplit))
	}
	compatDropin, err := os.ReadFile(filepath.Join(newSvc+".d", CompatDropin))
	if err != nil || !strings.Contains(string(compatDropin), splitBin+`" run`) {
		t.Fatalf("90-persona-compat.conf broke split-hub ExecStart: %v\n%s", err, string(compatDropin))
	}
	if got := UnitProgram(env, "personad.service"); got != splitBin {
		t.Fatalf("UnitProgram(personad.service) = %q, want %q", got, splitBin)
	}
}

func TestCanonicalSystemdHubSelfHealsResidualAliasSymlinksAndDropins(t *testing.T) {
	runner := &fakeRun{}
	env, bin := newMigrationEnv(t, "linux", runner)
	unitDir := UnitDir(env)
	if err := os.MkdirAll(unitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	canonSvc := filepath.Join(unitDir, "personad.service")
	canonSock := filepath.Join(unitDir, "personad.socket")
	oldSvc := filepath.Join(unitDir, compat.HubService+".service")
	oldSock := filepath.Join(unitDir, compat.HubSocket)
	sibling := filepath.Join(unitDir, "persona-sidecar.service")
	_, legacyHome := compat.EnvNames("PERSONA_HOME")
	_, legacyEdge := compat.EnvNames("PERSONA_HUB_EDGE")
	// Simulate a host already migrated by an earlier version: canonical unit exists with residual legacy
	// env/binary lines, legacy alias symlinks still exist, and a sibling unit still references the old name.
	residual := "[Unit]\nAfter=" + compat.HubSocket + "\n[Service]\nExecStart=\"" + filepath.Join(env.Root, "bin", compat.DaemonBinary) + "\" hub\nEnvironment=\"PERSONA_HOME=" + env.Root + "\"\nEnvironment=\"" + legacyHome + "=" + env.Root + "\"\nEnvironment=\"" + legacyEdge + "=0\"\n"
	if err := os.WriteFile(canonSvc, []byte(residual), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(canonSock, []byte(HubSocketUnit([]string{":18660"})), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("personad.service", oldSvc); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("personad.socket", oldSock); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sibling, []byte("[Unit]\nAfter="+compat.HubService+".service\nWants="+compat.HubSocket+"\n[Service]\nExecStart=/usr/bin/true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(canonSvc+".d", 0o755); err != nil {
		t.Fatal(err)
	}
	customDropin := filepath.Join(canonSvc+".d", "80-proxy.conf")
	if err := os.WriteFile(customDropin, []byte("[Unit]\nAfter="+compat.HubSocket+"\n[Service]\nEnvironment=\""+legacyEdge+"=0\"\nEnvironment=HTTP_PROXY=http://127.0.0.1:8080\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := SystemdService(context.Background(), env, SetupServiceConfig{Listen: ":18660"}, bin); err != nil {
		t.Fatal(err)
	}
	for _, old := range []string{oldSvc, oldSock} {
		if _, err := os.Lstat(old); !os.IsNotExist(err) {
			t.Fatalf("residual alias symlink %s not removed: %v", old, err)
		}
	}
	if b, err := os.ReadFile(sibling); err != nil || !strings.Contains(string(b), "After=personad.service") || !strings.Contains(string(b), "Wants=personad.socket") {
		t.Fatalf("sibling unit not rewritten during self-heal: %v\n%s", err, string(b))
	}
	if info, err := os.Lstat(sibling); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("sibling file mode = %v (%v), want 0600", info.Mode().Perm(), err)
	}
	if b, err := os.ReadFile(canonSvc); err != nil || strings.Contains(string(b), legacyHome) || strings.Contains(string(b), "/bin/"+compat.DaemonBinary) {
		t.Fatalf("canonical unit still has legacy references: %v\n%s", err, string(b))
	}
	if info, err := os.Lstat(canonSvc); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("canonical service file mode = %v (%v), want 0600", info.Mode().Perm(), err)
	}
	if b, err := os.ReadFile(customDropin); err != nil || strings.Contains(string(b), legacyEdge) ||
		!strings.Contains(string(b), "PERSONA_HUB_EDGE=0") || !strings.Contains(string(b), "After=personad.socket") ||
		!strings.Contains(string(b), "HTTP_PROXY=http://127.0.0.1:8080") {
		t.Fatalf("custom drop-in not scrubbed cleanly: %v\n%s", err, string(b))
	}
	if info, err := os.Lstat(customDropin); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("custom drop-in file mode = %v (%v), want 0600", info.Mode().Perm(), err)
	}
}
