package main

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/compat"
	"github.com/nwverse/persona/server/internal/link"
	"github.com/nwverse/persona/server/internal/mdns"
)

func compatSeed(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCompatDaemonFlags(t *testing.T) {
	for _, args := range [][]string{{"--jarvisd", "file"}, {"--jarvisd=file"}, {"--personad", "file"}, {"--personad=file"}} {
		v, _, ok, err := flagValue(args, 0, "--personad")
		if err != nil || !ok || v != "file" {
			t.Fatalf("%v: %s %v %v", args, v, ok, err)
		}
	}
	if _, _, _, err := flagValue([]string{"--jarvisd"}, 0, "--personad"); err == nil {
		t.Fatal("missing value accepted")
	}
	for _, command := range []string{"install", "node"} {
		t.Run(command, func(t *testing.T) {
			f := newFakeEnv(t)
			from := filepath.Join(t.TempDir(), "daemon")
			compatSeed(t, from, "binary")
			var err error
			if command == "install" {
				err = install(f.env, []string{"--jarvisd=" + from})
			} else {
				err = nodeCmd(f.env, []string{"install", "--jarvisd", from})
			}
			if err != nil {
				t.Fatal(err)
			}
			if !fileExists(f.nodeBin()) {
				t.Fatal("alias did not install the node")
			}
		})
	}
}

func TestCompatExistingLinuxInstallationMigratesSmoothly(t *testing.T) {
	f := newFakeEnv(t)
	dir := filepath.Dir(f.unitPath())
	oldUnit := filepath.Join(dir, legacyLinkUnit)
	oldNode := filepath.Join(dir, legacyNodeUnit)
	sibling := filepath.Join(dir, "persona-agy8-runtime.service")
	_, legacyHome := compat.EnvNames("PERSONA_HOME")
	compatSeed(t, oldUnit, "[Service]\nExecStart=old-connector\n")
	compatSeed(t, filepath.Join(oldUnit+".d", "80-proxy.conf"), "[Service]\nEnvironment=HTTP_PROXY=http://127.0.0.1:8080\n")
	compatSeed(t, oldNode, "[Unit]\nDescription=Old node\n[Service]\nExecStart=\""+filepath.Join(f.personaDir(), "bin", legacyNodeBinary)+"\" node --attach\nEnvironment=\""+legacyHome+"="+f.personaDir()+"\"\nEnvironmentFile=%h/node.env\nEnvironment=CUSTOM_KEY=keep-me\n")
	if err := os.Chmod(oldNode, 0o600); err != nil {
		t.Fatal(err)
	}
	compatSeed(t, filepath.Join(oldNode+".d", "90-persona-protect.conf"), "[Service]\nMemoryLow=512M\n")
	compatSeed(t, filepath.Join(oldNode+".d", "90-persona-compat.conf"),
		"[Service]\nExecStart=\nExecStart=\""+filepath.Join(f.personaDir(), "bin", legacyNodeBinary)+"\" node --attach\nEnvironment=\""+legacyHome+"="+f.personaDir()+"\"\nEnvironment=PATH=%h/.local/bin:/usr/bin\n")
	compatSeed(t, sibling, "[Unit]\nAfter="+legacyNodeUnit+" extra-"+legacyNodeUnit+"\n[Service]\nExecStart=/usr/bin/true\n")
	if err := os.Chmod(sibling, 0o600); err != nil {
		t.Fatal(err)
	}
	compatSeed(t, filepath.Join(f.personaDir(), "bin", legacyLinkBinary), "old binary")
	compatSeed(t, filepath.Join(f.personaDir(), "bin", legacyNodeBinary), "old daemon")
	compatSeed(t, filepath.Join(f.personaDir(), "bin", programPersonad), "new daemon")
	if err := install(f.env, []string{}); err != nil {
		t.Fatal(err)
	}
	newUnit := filepath.Join(dir, unitName)
	newNode := filepath.Join(dir, nodeUnitName)
	if !fileExists(newUnit) || !fileExists(newNode) {
		t.Fatalf("canonical services not created: link=%v node=%v", fileExists(newUnit), fileExists(newNode))
	}
	// Legacy unit files and drop-in directories are removed cleanly (no symlinks left behind to confuse older lexists callers).
	for _, old := range []string{oldUnit, oldNode} {
		if _, err := os.Lstat(old); !os.IsNotExist(err) {
			t.Fatalf("legacy unit path %s still exists after migration: %v", old, err)
		}
		if _, err := os.Lstat(old + ".d"); !os.IsNotExist(err) {
			t.Fatalf("legacy drop-in dir %s.d still exists after migration: %v", old, err)
		}
	}
	// Sibling user unit dependency directive is rewritten on exact token boundaries without altering file mode.
	if b, err := os.ReadFile(sibling); err != nil || !strings.Contains(string(b), "After="+nodeUnitName+" extra-"+legacyNodeUnit) {
		t.Fatalf("sibling unit dependency not updated: %v\n%s", err, string(b))
	}
	if info, err := os.Lstat(sibling); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("sibling file mode = %v (%v), want 0600", info.Mode().Perm(), err)
	}
	// Custom drop-ins AND 90-persona-compat.conf migrated and scrubbed (canonical ExecStart, PERSONA_HOME, PATH).
	if b, err := os.ReadFile(filepath.Join(newNode+".d", "90-persona-protect.conf")); err != nil || !strings.Contains(string(b), "MemoryLow=512M") {
		t.Fatalf("node drop-in lost: %v %q", err, string(b))
	}
	if b, err := os.ReadFile(filepath.Join(newNode+".d", "90-persona-compat.conf")); err != nil ||
		!strings.Contains(string(b), filepath.Join(f.personaDir(), "bin", programPersonad)) ||
		strings.Contains(string(b), legacyHome) ||
		!strings.Contains(string(b), "PERSONA_HOME="+f.personaDir()) ||
		!strings.Contains(string(b), "Environment=PATH=%h/.local/bin:/usr/bin") {
		t.Fatalf("node compat drop-in lost or not retargeted: %v\n%s", err, string(b))
	}
	if b, err := os.ReadFile(filepath.Join(newUnit+".d", "80-proxy.conf")); err != nil || !strings.Contains(string(b), "HTTP_PROXY") {
		t.Fatalf("link drop-in lost: %v %q", err, string(b))
	}
	// Node unit scrubs legacy env/binary path while preserving custom env, EnvironmentFile, and file mode.
	nodeText, _ := os.ReadFile(newNode)
	if strings.Contains(string(nodeText), legacyHome) ||
		strings.Contains(string(nodeText), "/bin/"+legacyNodeBinary) ||
		!strings.Contains(string(nodeText), "PERSONA_HOME="+f.personaDir()) ||
		!strings.Contains(string(nodeText), filepath.Join(f.personaDir(), "bin", programPersonad)) ||
		!strings.Contains(string(nodeText), "EnvironmentFile=%h/node.env") ||
		!strings.Contains(string(nodeText), "CUSTOM_KEY=keep-me") {
		t.Fatalf("migrated node unit unexpected:\n%s", string(nodeText))
	}
	if info, err := os.Lstat(newNode); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("migrated node unit mode = %v (%v), want 0600", info.Mode().Perm(), err)
	}
	// Link unit points at canonical persona-link binary.
	linkText, _ := os.ReadFile(newUnit)
	if !strings.Contains(string(linkText), "persona-link") {
		t.Fatalf("migrated link unit does not use canonical binary:\n%s", string(linkText))
	}
	// Second install is idempotent and does not raise an installation conflict.
	if err := install(f.env, []string{}); err != nil {
		t.Fatalf("idempotent rerun failed: %v", err)
	}
	st := gather(f.env)
	if st.Service.Unit != unitName || nodeStatus(f.env).File != newNode {
		t.Fatalf("wrong service report after migration: %+v / %+v", st.Service, nodeStatus(f.env))
	}
	if err := uninstall(f.env, nil); err != nil {
		t.Fatal(err)
	}
	if err := nodeCmd(f.env, []string{"uninstall"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(oldUnit); !os.IsNotExist(err) {
		t.Fatalf("legacy link remained after uninstall: %v", err)
	}
	if _, err := os.Lstat(oldNode); !os.IsNotExist(err) {
		t.Fatalf("legacy node remained after uninstall: %v", err)
	}
	calls := strings.Join(f.calls, "\n")
	for _, want := range []string{
		"disable --now " + legacyNodeUnit,
		"enable --now " + nodeUnitName,
		"disable --now " + legacyLinkUnit,
		"restart " + unitName,
		"is-active " + unitName,
		"disable --now " + unitName,
		"disable --now " + nodeUnitName,
	} {
		if !strings.Contains(calls, want) {
			t.Errorf("missing %s in %s", want, calls)
		}
	}
}

func TestCompatTransitionalPersonadNodeMigratesToPersonaNode(t *testing.T) {
	f := newFakeEnv(t)
	dir := filepath.Dir(f.unitPath())
	oldNode := filepath.Join(dir, transitionalNodeUnit)
	compatSeed(t, oldNode, "[Unit]\nDescription=Transitional node\n[Service]\nExecStart=\""+filepath.Join(f.personaDir(), "bin", programPersonad)+"\" node --attach\n")
	compatSeed(t, filepath.Join(oldNode+".d", "90-persona-protect.conf"), "[Service]\nOOMScoreAdjust=100\n")
	if err := nodeInstall(f.env, ""); err != nil {
		t.Fatal(err)
	}
	newNode := filepath.Join(dir, nodeUnitName)
	if !fileExists(newNode) {
		t.Fatal("persona-node.service not created")
	}
	if b, err := os.ReadFile(filepath.Join(newNode+".d", "90-persona-protect.conf")); err != nil || !strings.Contains(string(b), "OOMScoreAdjust=100") {
		t.Fatalf("transitional drop-in lost: %v %q", err, string(b))
	}
	calls := strings.Join(f.calls, "\n")
	if !strings.Contains(calls, "disable --now "+transitionalNodeUnit) || !strings.Contains(calls, "enable --now "+nodeUnitName) {
		t.Fatalf("unexpected calls:\n%s", calls)
	}
}

func TestCompatCanonicalLinuxServicesSelfHealAliasSymlinksAndResidualLegacyText(t *testing.T) {
	f := newFakeEnv(t)
	dir := filepath.Dir(f.unitPath())
	newUnit := filepath.Join(dir, unitName)
	newNode := filepath.Join(dir, nodeUnitName)
	oldUnit := filepath.Join(dir, legacyLinkUnit)
	oldNode := filepath.Join(dir, legacyNodeUnit)
	sibling := filepath.Join(dir, "persona-agy8-runtime.service")
	_, legacyHome := compat.EnvNames("PERSONA_HOME")

	compatSeed(t, filepath.Join(f.personaDir(), "bin", programPersonad), "new daemon")
	compatSeed(t, newUnit, "[Service]\nExecStart=old\n")
	compatSeed(t, filepath.Join(newUnit+".d", "80-proxy.conf"),
		"[Unit]\nAfter="+legacyLinkUnit+"\n[Service]\nEnvironment=\""+legacyHome+"="+f.personaDir()+"\"\nEnvironment=HTTP_PROXY=http://127.0.0.1:8080\n")
	compatSeed(t, newNode, "[Unit]\nDescription=Migrated node\n[Service]\nExecStart=\""+filepath.Join(f.personaDir(), "bin", legacyNodeBinary)+"\" node --attach\nEnvironment=\"PERSONA_HOME="+f.personaDir()+"\"\nEnvironment=\""+legacyHome+"="+f.personaDir()+"\"\nEnvironmentFile=%h/node.env\nEnvironment=CUSTOM_KEY=keep\n")
	if err := os.Chmod(newNode, 0o600); err != nil {
		t.Fatal(err)
	}
	compatSeed(t, sibling, "[Unit]\nAfter="+legacyNodeUnit+" "+legacyLinkUnit+"\n[Service]\nExecStart=/usr/bin/true\n")
	if err := os.Chmod(sibling, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(unitName, oldUnit); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(nodeUnitName, oldNode); err != nil {
		t.Fatal(err)
	}

	if err := install(f.env, []string{}); err != nil {
		t.Fatal(err)
	}
	for _, old := range []string{oldUnit, oldNode} {
		if _, err := os.Lstat(old); !os.IsNotExist(err) {
			t.Fatalf("residual alias symlink %s was not removed: %v", old, err)
		}
	}
	if b, err := os.ReadFile(sibling); err != nil || !strings.Contains(string(b), "After="+nodeUnitName+" "+unitName) {
		t.Fatalf("sibling unit not rewritten during self-heal: %v\n%s", err, string(b))
	}
	if info, err := os.Lstat(sibling); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("sibling file mode = %v (%v), want 0600", info.Mode().Perm(), err)
	}
	nodeText, err := os.ReadFile(newNode)
	if err != nil || strings.Contains(string(nodeText), legacyHome) || strings.Contains(string(nodeText), "/bin/"+legacyNodeBinary) ||
		!strings.Contains(string(nodeText), "PERSONA_HOME="+f.personaDir()) ||
		!strings.Contains(string(nodeText), filepath.Join(f.personaDir(), "bin", programPersonad)) ||
		!strings.Contains(string(nodeText), "EnvironmentFile=%h/node.env") ||
		!strings.Contains(string(nodeText), "CUSTOM_KEY=keep") {
		t.Fatalf("canonical node unit not self-healed cleanly: %v\n%s", err, string(nodeText))
	}
	if strings.Count(string(nodeText), "PERSONA_HOME=") != 1 {
		t.Fatalf("duplicate PERSONA_HOME after deduplicating legacy env:\n%s", string(nodeText))
	}
	if info, err := os.Lstat(newNode); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("canonical node unit mode = %v (%v), want 0600", info.Mode().Perm(), err)
	}
	if b, err := os.ReadFile(filepath.Join(newUnit+".d", "80-proxy.conf")); err != nil ||
		strings.Contains(string(b), legacyHome) || !strings.Contains(string(b), "After="+unitName) ||
		!strings.Contains(string(b), "HTTP_PROXY=http://127.0.0.1:8080") {
		t.Fatalf("link drop-in not self-healed: %v\n%s", err, string(b))
	}
}

func TestCompatNodeMigrationRollsBackOnFailure(t *testing.T) {
	f := newFakeEnv(t)
	dir := filepath.Dir(f.unitPath())
	oldNode := filepath.Join(dir, legacyNodeUnit)
	original := "[Service]\nExecStart=/bin/true\n"
	compatSeed(t, oldNode, original)
	f.onCommand = func(call string) (string, error) {
		if call == "systemctl --user enable --now "+nodeUnitName {
			return "boom", errors.New("exit 1")
		}
		return "", nil
	}
	if err := nodeInstall(f.env, ""); err == nil {
		t.Fatal("expected migration failure")
	}
	if fileExists(filepath.Join(dir, nodeUnitName)) {
		t.Fatal("canonical unit left behind after failed migration")
	}
	if b, err := os.ReadFile(oldNode); err != nil || string(b) != original {
		t.Fatalf("legacy unit not preserved after rollback: %v %q", err, string(b))
	}
	calls := strings.Join(f.calls, "\n")
	if !strings.Contains(calls, "enable --now "+legacyNodeUnit) {
		t.Fatalf("legacy unit not re-enabled on rollback:\n%s", calls)
	}
}

func TestCompatConflictingInstallationsHaveNoSideEffects(t *testing.T) {
	f := newFakeEnv(t)
	dir := filepath.Dir(f.unitPath())
	compatSeed(t, filepath.Join(dir, unitName), "new")
	compatSeed(t, filepath.Join(dir, legacyLinkUnit), "old")
	if err := install(f.env, nil); err == nil {
		t.Fatal("ambiguous installations accepted")
	}
	if len(f.calls) != 0 || fileExists(f.canonicalBinPath()) || fileExists(f.configPath()) {
		t.Fatal("conflict check mutated the installation")
	}
}

func TestCompatExistingMacNodeMigratesSmoothly(t *testing.T) {
	f := newFakeEnv(t)
	f.goos = "darwin"
	old := filepath.Join(f.home, "Library", "LaunchAgents", legacyNodeLabel+".plist")
	canonical := filepath.Join(f.home, "Library", "LaunchAgents", nodeLabel+".plist")
	_, legacyHome := compat.EnvNames("PERSONA_HOME")
	compatSeed(t, filepath.Join(f.personaDir(), "bin", programPersonad), "daemon")
	compatSeed(t, old, `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
  <key>Label</key><string>`+legacyNodeLabel+`</string>
  <key>ProgramArguments</key><array><string>`+filepath.Join(f.personaDir(), "bin", legacyNodeBinary)+`</string><string>node</string><string>--attach</string></array>
  <key>EnvironmentVariables</key><dict><key>`+legacyHome+`</key><string>`+f.personaDir()+`</string><key>CUSTOM</key><string>value</string></dict>
</dict></plist>`)
	if err := nodeInstall(f.env, ""); err != nil {
		t.Fatal(err)
	}
	if fileExists(old) || !fileExists(canonical) {
		t.Fatalf("mac node not migrated: old=%v canonical=%v", fileExists(old), fileExists(canonical))
	}
	b, _ := os.ReadFile(canonical)
	if !strings.Contains(string(b), "<string>"+nodeLabel+"</string>") ||
		!strings.Contains(string(b), "<key>PERSONA_HOME</key><string>"+f.personaDir()+"</string>") ||
		strings.Contains(string(b), legacyHome) ||
		!strings.Contains(string(b), "<key>CUSTOM</key><string>value</string>") ||
		!strings.Contains(string(b), filepath.Join(f.personaDir(), "bin", programPersonad)) {
		t.Fatalf("unexpected migrated plist:\n%s", string(b))
	}
	if nodeStatus(f.env).File != canonical {
		t.Fatal("canonical node not reported")
	}
	calls := strings.Join(f.calls, "\n")
	if !strings.Contains(calls, "launchctl bootout gui/1000/"+legacyNodeLabel) || !strings.Contains(calls, "launchctl bootstrap gui/1000 "+canonical) {
		t.Fatalf("unexpected launchctl calls:\n%s", calls)
	}
	if err := nodeCmd(f.env, []string{"uninstall"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(f.calls, "\n"), "bootout gui/1000/"+nodeLabel) {
		t.Fatal("wrong launchd label on uninstall")
	}
}

func TestCompatExistingMacLinkMigratesSmoothly(t *testing.T) {
	f := newFakeEnv(t)
	f.goos = "darwin"
	old := filepath.Join(f.home, "Library", "LaunchAgents", legacyLinkLabel+".plist")
	canonical := filepath.Join(f.home, "Library", "LaunchAgents", linkLabel+".plist")
	compatSeed(t, old, "<plist><dict><key>Label</key><string>"+legacyLinkLabel+"</string></dict></plist>")
	if err := install(f.env, []string{"--no-node"}); err != nil {
		t.Fatal(err)
	}
	if fileExists(old) || !fileExists(canonical) {
		t.Fatalf("mac link not migrated: old=%v canonical=%v", fileExists(old), fileExists(canonical))
	}
	calls := strings.Join(f.calls, "\n")
	if !strings.Contains(calls, "launchctl bootout gui/1000/"+legacyLinkLabel) || !strings.Contains(calls, "launchctl bootstrap gui/1000 "+canonical) {
		t.Fatalf("unexpected mac link calls:\n%s", calls)
	}
}

func TestCompatWindowsInstallationPathsMigrateSmoothly(t *testing.T) {
	f, registered := newWindowsEnv(t)
	*registered = true
	oldFile := filepath.Join(f.personaDir(), legacyTaskFile)
	oldExe := filepath.Join(f.personaDir(), "bin", legacyServiceExe)
	compatSeed(t, oldExe, "old exe")
	if err := writeUTF16(oldFile, taskXML("demo", oldExe, "supervise", f.now())); err != nil {
		t.Fatal(err)
	}
	if f.taskFile() != oldFile || f.serviceExePath() != oldExe || !f.taskRunsNode() {
		t.Fatal("old scheduled task paths not detected before migration")
	}
	if st := f.taskState(); st.Unit != "Persona Link" || st.File != oldFile {
		t.Fatalf("wrong task %+v", st)
	}
	if err := install(f.env, []string{"--no-node"}); err != nil {
		t.Fatal(err)
	}
	canonicalFile := filepath.Join(f.personaDir(), "persona-link-task.xml")
	canonicalExe := filepath.Join(f.personaDir(), "bin", serviceExe)
	if !fileExists(canonicalFile) || !fileExists(canonicalExe) {
		t.Fatal("canonical Windows task artifacts not created")
	}
	if fileExists(oldFile) || fileExists(oldExe) {
		t.Fatal("legacy Windows task artifacts not cleaned up after migration")
	}
	for _, call := range f.calls {
		if strings.HasPrefix(call, "schtasks ") && !strings.Contains(call, "/TN Persona Link") {
			t.Fatalf("task identity changed: %s", call)
		}
	}
}

func TestCompatDiscoveryBothNamesDeduplicateAndGoodbye(t *testing.T) {
	old := runMDNS
	t.Cleanup(func() { runMDNS = old })
	var mu sync.Mutex
	seen := map[string]bool{}
	runMDNS = func(ctx context.Context, o mdns.Options) error {
		mu.Lock()
		seen[o.Browse] = true
		mu.Unlock()
		e := mdns.Entry{Port: 80, TTL: time.Minute, TXT: map[string]string{"hub_id": "same", "name": "demo", "tls": "443"}, Addrs: []netip.Addr{netip.MustParseAddr("192.0.2.1")}}
		o.Found(e)
		if o.Browse == legacyHubService {
			e.TTL = 0
			o.Found(e)
		}
		return nil
	}
	hubs, err := browseCompatibleHubs(context.Background(), time.Second)
	if err != nil || len(hubs) != 1 || len(hubs[0].Addresses) != 1 || len(seen) != 2 {
		t.Fatalf("%+v %v %v", hubs, err, seen)
	}
}

func TestCompatDiscoveryLegacyOnlyAndOneBrowserFails(t *testing.T) {
	old := runMDNS
	t.Cleanup(func() { runMDNS = old })
	runMDNS = func(ctx context.Context, o mdns.Options) error {
		if o.Browse == hubService {
			return errors.New("unavailable")
		}
		o.Found(mdns.Entry{Port: 443, TTL: time.Minute, TXT: map[string]string{"hub_id": "old"}, Addrs: []netip.Addr{netip.MustParseAddr("192.0.2.2")}})
		return nil
	}
	hubs, err := browseCompatibleHubs(context.Background(), time.Second)
	if err != nil || len(hubs) != 1 {
		t.Fatalf("%+v %v", hubs, err)
	}
}

func TestCompatInviteOutputUsesOneCode(t *testing.T) {
	f := newFakeEnv(t)
	inv, err := link.PairListen(f.configPath(), "", []string{"example.com:18663"}, f.now())
	if err != nil {
		t.Fatal(err)
	}
	printInvite(f.env, inv)
	if !strings.Contains(f.out.String(), inv.Link+"\n"+inv.LegacyLink+"\n") {
		t.Fatal("both URLs not printed")
	}
}

func TestCompatPairListenPipeKeepsSingleCanonicalURL(t *testing.T) {
	f := newFakeEnv(t)
	stderr := &bytes.Buffer{}
	f.stderr = stderr
	if err := pairListen(f.env, "", []string{"example.com:18663"}); err != nil {
		t.Fatal(err)
	}
	canonical := strings.TrimSpace(f.out.String())
	if strings.Contains(canonical, "\n") || !strings.HasPrefix(canonical, "persona://connector?") {
		t.Fatal("pipe output changed")
	}
	if !strings.Contains(stderr.String(), link.LegacyPairLink(canonical)+"\n") {
		t.Fatal("baseline URL not exposed")
	}
}

func TestCompatServiceAliasIsNotIndependentInstallation(t *testing.T) {
	f := newFakeEnv(t)
	canonical := f.unitPath()
	compatSeed(t, canonical, "shared unit")
	if err := os.Symlink(canonical, filepath.Join(filepath.Dir(canonical), legacyLinkUnit)); err != nil {
		t.Fatal(err)
	}
	if err := f.installationConflict(false); err != nil {
		t.Fatalf("alias treated as independent: %v", err)
	}
}

func TestCompatLogsUsesExistingLinuxUnit(t *testing.T) {
	f := newFakeEnv(t)
	compatSeed(t, filepath.Join(filepath.Dir(f.unitPath()), legacyLinkUnit), "old connector")
	if err := logs(f.env, []string{"-n", "25", "-f"}); err != nil {
		t.Fatal(err)
	}
	want := "journalctl --user -u " + legacyLinkUnit + " -n 25 --no-pager -f"
	if len(f.calls) != 1 || f.calls[0] != want {
		t.Fatalf("got calls %q, want [%q]", f.calls, want)
	}
}
