package launchers

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/nwverse/persona/server/internal/node/agentexec"
	"github.com/nwverse/persona/server/internal/node/agentexec/agy"
	"github.com/nwverse/persona/server/internal/osproc"
	"github.com/nwverse/persona/server/internal/prompts"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/testkit/fakeexe"
)

func TestNativeLoginPrecheckAgyTokenFileAndKeychain(t *testing.T) {
	for _, k := range []string{"GEMINI_API_KEY", "GOOGLE_API_KEY", "ANTIGRAVITY_CLI_CONFIG_DIR", agy.FileSignInEnv} {
		t.Setenv(k, "")
	}
	_ = os.Unsetenv(agy.FileSignInEnv)
	marker := filepath.Join(t.TempDir(), "agy-model-called")
	home := zshHome(t)
	bin := mkdir(t, filepath.Join(home, "bin"))
	writeExecutable(t, filepath.Join(bin, "agy"), "#!/bin/sh\ntouch "+osproc.ShellQuote(marker)+"\necho OK\n")
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	useTestDiscovery(t)
	tkSetDiscoveryLoaded(true)
	n := testConfig(home, t.TempDir())
	agyRuntimeGOOS := runtime.GOOS
	prevNodeOS, prevAgyOS, prevProg, prevKC := agyRuntimeGOOS, agy.RuntimeGOOS, agy.KeychainProgram, agy.KeychainStampFn
	t.Cleanup(func() {
		agyRuntimeGOOS, agy.RuntimeGOOS, agy.KeychainProgram, agy.KeychainStampFn = prevNodeOS, prevAgyOS, prevProg, prevKC
	})
	check := func(label string, wantOut, wantProbe bool) {
		t.Helper()
		res, done := agentexec.NativeLoginPrecheck(t.Context(), "agy", agentexec.NativeLoginOps{AgyAbsent: func() bool { return n.AgyNativeNotLoggedIn(agyRuntimeGOOS) }})
		if !done {
			res = n.RunCheck(t.Context(), "agy", "agy", "", t.TempDir(), prompts.RenderLauncherCheck(), "", "agy", AssistantCheck{}, repairShell)
		}
		if res.OK == wantOut || res.NotLoggedIn != wantOut || (!wantOut && res.Agent != "agy") {
			t.Fatalf("%s: got %+v, want NotLoggedIn=%v", label, res, wantOut)
		}
		if _, err := os.Stat(marker); (wantOut && !os.IsNotExist(err)) || (wantProbe && err != nil) {
			t.Fatalf("%s: marker stat=%v (wantOut=%v wantProbe=%v)", label, err, wantOut, wantProbe)
		}
		_ = os.Remove(marker)
	}
	// 1. Linux and Windows without a token file fail open to the real probe (#19638).
	for _, goos := range []string{"linux", "windows"} {
		agyRuntimeGOOS = goos
		check(goos+" missing token file", false, true)
	}
	// 2. macOS wrapper/shim & shell overrides fail open (#45626); verified native Mach-O short-circuits.
	setNativeRow := func(fallback bool) {
		tkSetDiscoveryList([]proto.Launcher{{Name: "agy", Source: "zshrc", Agent: "agy", RuntimeFallback: fallback}})
	}
	setNativeRow(true)
	agyRuntimeGOOS, agy.KeychainStampFn = "darwin", func() string { return "keychain:none" }
	check("darwin shim script + keychain:none", false, true)
	basePath, agyBin, machoDir := os.Getenv("PATH"), filepath.Join(home, "bin", "agy"), t.TempDir()
	if runtime.GOOS != "windows" {
		symDir, machoLinkDir, machoBin := t.TempDir(), t.TempDir(), filepath.Join(machoDir, "agy")
		mustSucceed(t, os.Symlink(agyBin, filepath.Join(symDir, "agy")))
		mustSucceed(t, os.WriteFile(machoBin, []byte{0xcf, 0xfa, 0xed, 0xfe, 0, 0, 0, 0}, 0o755))
		mustSucceed(t, os.Symlink(machoBin, filepath.Join(machoLinkDir, "agy")))
		t.Setenv("PATH", symDir+":"+basePath)
		check("darwin symlink to shim + keychain:none", false, true)
		for _, dir := range []string{machoDir, machoLinkDir} {
			t.Setenv("PATH", dir+":"+basePath)
			check("darwin native Mach-O + keychain:none", true, false)
		}
		setNativeRow(false) // shell function/alias shadowing agy must fail open even with native Mach-O on PATH
		shadowed := n.AgyNativeNotLoggedIn(agyRuntimeGOOS)
		setNativeRow(true)
		agy.KeychainStampFn = func() string { return "keychain:20261130000000Z:20261130010000Z" }
		if shadowed || n.AgyNativeNotLoggedIn(agyRuntimeGOOS) {
			t.Fatalf("darwin shell override (%v) or valid keychain on native Mach-O must fail open", shadowed)
		}
		t.Setenv("PATH", basePath)
	}
	agy.KeychainStampFn = func() string { return "keychain:20261130000000Z:20261130010000Z" }
	check("darwin with keychain login", false, false)
	// 4. Real agy.KeychainStamp end-to-end with agy 1.6.4 antigravity-unified keychain item and unified-session marker.
	if runtime.GOOS != "windows" {
		kcDir := t.TempDir()
		script := "#!/bin/sh\nf=\"" + kcDir + "/$5\"; [ -f \"$f\" ] || exit 44\n[ \"$6\" = -w ] && { sed -n 2p \"$f\"; exit 0; }\nprintf '    \"cdat\"<timedate>=0x00  \"20261224010000Z\\\\000\"\\n    \"mdat\"<timedate>=0x00  \"%s\\\\000\"\\n' \"$(sed -n 1p \"$f\")\"\n"
		agy.RuntimeGOOS, agy.KeychainProgram, agy.KeychainStampFn = "darwin", fakeexe.Write(t, filepath.Join(kcDir, "security"), script), agy.KeychainStamp
		tok := agy.KeyringPrefix + base64.StdEncoding.EncodeToString([]byte(`{"token":{"access_token":"at-1","refresh_token":"rt-unified"},"id_token_email":"unified@example.com"}`))
		uFile := filepath.Join(kcDir, agy.KeychainUnifiedAccount)
		writeFile(t, filepath.Join(home, ".gemini", agy.KeychainUnifiedSessionFile), "")
		writeFile(t, uFile, "20261224010000Z\n"+tok+"\n")
		check("darwin unified keychain", false, false)
		if got, want := agy.RuntimeQuotaScope("agy", "agy", filepath.Join(home, ".gemini", "antigravity-cli"), func(path string) string { return agy.EffectiveSignInStamp(path, nil) }), proto.RuntimeAccountQuotaScope("agy", "agy", "account:0874dfa7001863c8:c9ea13ed7e57649b"); got != want {
			t.Fatalf("unified runtimeQuotaScope = %q, want %q", got, want)
		}
		if _, signedIn, isolation := agy.DefaultSignIn(filepath.Join(home, ".gemini", "antigravity-cli", agy.LegacyTokenFile), nil, agyRuntimeGOOS, agy.KeychainStampFn); signedIn != proto.BoolTrue || isolation != "keychain" {
			t.Fatalf("unified profile = (%+v, %v)", signedIn, isolation)
		}
		_ = os.Remove(uFile)
		t.Setenv("PATH", machoDir+":"+basePath)
		check("darwin both keychain accounts missing", true, false)
		t.Setenv("PATH", basePath)
	}
	// 5. Linux legacy token file and macOS unified token file pair both proceed to probe.
	agyCfgDir := filepath.Join(home, ".gemini", "antigravity-cli")
	writeFile(t, filepath.Join(agyCfgDir, "antigravity-oauth-token"), "oauth-token-value")
	agyRuntimeGOOS = "linux"
	check("linux with token file", false, false)
	_ = os.Remove(filepath.Join(agyCfgDir, "antigravity-oauth-token"))
	writeFile(t, filepath.Join(agyCfgDir, agy.UnifiedTokenFile), "unified-oauth-token")
	writeFile(t, filepath.Join(agyCfgDir, agy.UnifiedSessionFile), "")
	agyRuntimeGOOS, agy.KeychainStampFn = "darwin", func() string { return "keychain:none" }
	check("darwin with unified token file + keychain:none", false, false)
}

func mustSucceed(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestManagedLauncherNeverHitsNativeLoginPrecheck(t *testing.T) {
	home := t.TempDir()
	n := testConfig(home, filepath.Join(home, ".persona"))
	n.managed.SetManaged([]proto.ManagedLauncher{{Name: "claude", BaseURL: "https://gw.example", APIKey: "k"}})
	if n.CheckNativeLogin("claude", false) {
		t.Fatal("managed launcher overriding name 'claude' must never short-circuit native login precheck")
	}
}

// A model provider with its own credentials (no requires_openai_auth) makes
// `codex login status` non-authoritative: the precheck must fail open without
// spawning codex at all, rather than running it and discarding the answer.
func TestNativeLoginPrecheckCustomProviderNeverRunsCodex(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "codex-ran")
	home := zshHome(t)
	writeExecutable(t, filepath.Join(home, "bin", "codex"), "#!/bin/sh\n"+"touch \""+marker+"\"\necho OK\n")
	t.Setenv("PATH", filepath.Join(home, "bin")+":"+os.Getenv("PATH"))
	config := filepath.Join(home, ".codex", "config.toml")
	if err := os.MkdirAll(filepath.Dir(config), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte("model_provider = \"custom\"\n\n[model_providers.custom]\nname = \"Custom\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	n := testConfig(home, filepath.Join(home, ".persona"))
	if pre := n.CodexLoginAuthoritative(filepath.Join(home, ".codex")); pre {
		t.Fatalf("custom provider must fail open: %+v", pre)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("codex login status ran even though the provider owns credentials: %v", err)
	}
}
