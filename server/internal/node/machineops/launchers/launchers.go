package launchers

import (
	"bufio"
	"cmp"
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/node/agentexec/agy"
	"github.com/nwverse/persona/server/internal/node/agentexec/claude"
	"github.com/nwverse/persona/server/internal/node/agentexec/claude/desktop"
	"github.com/nwverse/persona/server/internal/node/agentexec/codex"
	"github.com/nwverse/persona/server/internal/node/agentexec/codex/codexdesktop"
	"github.com/nwverse/persona/server/internal/node/agentexec/codex/codexdiscovery"
	"github.com/nwverse/persona/server/internal/node/agentexec/codex/codexwrapper"
	"github.com/nwverse/persona/server/internal/node/agentexec/cursor"
	"github.com/nwverse/persona/server/internal/node/agentexec/light"
	"github.com/nwverse/persona/server/internal/node/agentexec/termhost/hostproc"
	"github.com/nwverse/persona/server/internal/node/agentexec/usagequota"
	mprobe "github.com/nwverse/persona/server/internal/node/machineops/probe"
	"github.com/nwverse/persona/server/internal/node/workspace"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/shellcmd"
)

// Shell reads the computer's login environment and owns the last completed
// PATH scan. Discovery shares the shell and its snapshots across callers.
type Shell struct {
	output       func(context.Context, string, ...string) ([]byte, error)
	paths        pathCache
	probeTimeout time.Duration
}

const ProbeTimeout = 15 * time.Second

func NewShell(output func(context.Context, string, ...string) ([]byte, error), probeTimeout time.Duration) *Shell {
	return &Shell{output: output, probeTimeout: probeTimeout}
}

// How long a launcher list read from the login shell is fresh (#19132): a read sources the user's rc files, seconds on some
// machines (PERSONA_LAUNCHER_SCAN=1 lets an rc file skip what launchers do not need). An edited startup file (launcherRCFiles,
// checked every mprobe.DiscoveryRCCheck), a refresh or invalidateLauncherCache reads it again; a failure keeps it mprobe.DiscoveryRetry.
func DiscoveredAgyWrapperEnv(name string) (map[string]string, bool) {
	if name == "" {
		return nil, false
	}
	env, ok := mprobe.DefaultDiscovery.AgyEnv(name)
	if !ok || len(env) == 0 {
		return nil, false
	}
	return env, true
}

func HasDiscoveredAgyWrapperEnv(name string) bool {
	if name == "" {
		return false
	}
	env, ok := mprobe.DefaultDiscovery.AgyEnv(name)
	return ok && len(env) > 0
}

// setExtraPath puts the hub's machines[].extra_path directories at the front of PATH. A launcher may be found in them, or
// no longer: the login shell is asked again.
func (sh *Shell) SetExtraPath(home string, dirs []string) {
	if workspace.NodePath.SetExtra(home, dirs) {
		sh.Invalidate()
	}
}

// invalidateLauncherCache clears cached shell/PATH launcher discovery after local environment
// changes (such as node.configure updating extra_path) so the next launchers.list re-scans.
func (sh *Shell) Invalidate() {
	mprobe.DefaultDiscovery.Invalidate()
	sh.paths.Lock()
	sh.paths.got = nil
	sh.paths.Unlock()
}

// ListScript lists the login shell's launchers in one go (sourcing ~/.zshrc takes a while): what the
// `_claude_launchers` helper prints when the rc file has one, a GS byte, then every alias as its name and its words
// as zsh itself splits and unquotes them (name US word US … RS), so quoting never has to be parsed here (bash prints
// `alias -p` after bashAliasMark instead, launchers_shell.go); then, each after a GS byte, where codex, traex, omp,
// pi, cursor-agent and agy are on the PATH, the names of the shell's functions and aliases (one a line: they come
// before a file on PATH of the same name), its PATH (for the wrapper scripts on it, pathlaunchers.go), and
// the Claude executable on that original PATH. All of it between ListBegin and ListEnd, so what
// the rc files print around it is never read as a section (ListOutput).
const ListScript = `printf '\001persona-launchers-begin\001'
__jl_path=$PATH
_claude_launchers 2>/dev/null || true
printf '\035'
if [ -n "$ZSH_VERSION" ]; then
  eval 'for __k __v in "${(@kv)aliases}"; do
    print -rn -- "$__k"$'\''\x1f'\''
    for __w in "${(@Q)${(z)__v}}"; do print -rn -- "$__w"$'\''\x1f'\''; done
    print -rn -- $'\''\x1e'\''
  done'
elif [ -n "$BASH_VERSION" ]; then
  printf '\002'
  alias -p
fi
printf '\035'
PATH="$PATH:$HOME/.local/bin:/opt/homebrew/bin:/usr/local/bin:$HOME/.harmonybrew/bin:$HOME/.harmonybrew/sbin"
if [ -n "$ZSH_VERSION" ]; then whence -p codex 2>/dev/null; elif [ -n "$BASH_VERSION" ]; then builtin type -P codex 2>/dev/null; else command -v codex 2>/dev/null; fi
printf '\035'
if [ -n "$ZSH_VERSION" ]; then whence -p traex 2>/dev/null; else command -v traex 2>/dev/null; fi
printf '\035'
if [ -n "$ZSH_VERSION" ]; then whence -p omp 2>/dev/null; else command -v omp 2>/dev/null; fi
printf '\035'
if [ -n "$ZSH_VERSION" ]; then whence -p pi 2>/dev/null; else command -v pi 2>/dev/null; fi
printf '\035'
if [ -n "$ZSH_VERSION" ]; then whence -p cursor-agent 2>/dev/null; else command -v cursor-agent 2>/dev/null; fi
printf '\035'
if [ -n "$ZSH_VERSION" ]; then whence -p agy 2>/dev/null; else command -v agy 2>/dev/null; fi
printf '\035'
if [ -n "$ZSH_VERSION" ]; then eval 'print -rl -- ${(k)functions} ${(k)aliases}'; elif [ -n "$BASH_VERSION" ]; then compgen -A function; compgen -a; fi
printf '\035'
printf '%s' "$__jl_path"
printf '\035'
PATH=$__jl_path
if [ -n "$ZSH_VERSION" ]; then builtin whence -p claude 2>/dev/null; else builtin type -P claude 2>/dev/null; fi
printf '\035'
if [ -n "$ZSH_VERSION" ]; then whence -f agy 2>/dev/null || true; elif [ -n "$BASH_VERSION" ]; then declare -f agy 2>/dev/null || true; fi
printf '\001persona-launchers-end\001'`

// ListBegin and ListEnd frame what ListScript prints (ListOutput).
const (
	ListBegin = "\x01persona-launchers-begin\x01"
	ListEnd   = "\x01persona-launchers-end\x01"
)

// ListOutput returns the script's framed output and whether the frame completed. Ignore rc startup text and
// exit traps outside the markers (#6310). An interrupted script can leave a body without its end marker.
func ListOutput(out string) (string, bool) {
	i := strings.LastIndex(out, ListBegin)
	if i < 0 {
		return "", false
	}
	body, _, complete := strings.Cut(out[i+len(ListBegin):], ListEnd)
	return body, complete
}

func (sh *Shell) List(ctx context.Context, refresh ...bool) ([]proto.Launcher, error) {
	forced := len(refresh) > 0 && refresh[0]
	return mprobe.DefaultDiscovery.Refresh(ctx, forced, sh.Discover, RCStamp, nil)
}

// discoveryScan is the shell/parser seam the discovery owner drives.
func (sh *Shell) Discover(ctx context.Context) (mprobe.DiscoveryScan, error) {
	out, err := sh.Scan(ctx, "PERSONA_LAUNCHER_SCAN=1")
	if err != nil {
		return mprobe.DiscoveryScan{}, err
	}
	list, codex, settings, scripts, agyEnvs := sh.MergeWithAgyEnv(string(out))
	return mprobe.NewDiscoveryScan(list, settings, scripts).
		WithCodex(codex, CodexAliasNames(string(out))).
		WithCodexPaths(discoveredCodexPaths(string(out))).
		WithAgy(discoveredAgyBin(string(out)), agyEnvs), nil
}

func (sh *Shell) Scan(ctx context.Context, env ...string) ([]byte, error) {
	began := time.Now()
	script := ListScript
	if runtime.GOOS == "windows" {
		script = hostproc.PowerShellLauncherScript
	}
	out, err := sh.output(ctx, script, env...)
	// A background child can hold stdout open after a complete scan. A partial frame can be just a banner.
	if _, complete := ListOutput(string(out)); !complete {
		took := time.Since(began).Round(time.Millisecond)
		if err != nil {
			return nil, fmt.Errorf("list launchers: incomplete shell output after %v: %w", took, err)
		}
		return nil, fmt.Errorf("list launchers: the login shell exited before completing the list after %v", took)
	}
	return out, nil
}

// launcherRCFiles are the startup files the login shell reads itself (loginShellProgram: zsh -ic / -lic, or bash):
// zsh's in $ZDOTDIR (else home), bash's and the profile in home, and PowerShell 7's user profiles on Windows.
// A file they source is not followed.
func launcherRCFiles() []string {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	zdot := cmp.Or(os.Getenv("ZDOTDIR"), home)
	files := []string{
		filepath.Join(zdot, ".zshenv"), filepath.Join(zdot, ".zprofile"), filepath.Join(zdot, ".zshrc"),
		filepath.Join(zdot, ".zlogin"), filepath.Join(home, ".bash_profile"), filepath.Join(home, ".bash_login"),
		filepath.Join(home, ".profile"), filepath.Join(home, ".bashrc"),
	}
	if runtime.GOOS == "windows" {
		profileDir := filepath.Join(home, "Documents", "PowerShell")
		files = append(files, filepath.Join(profileDir, "Microsoft.PowerShell_profile.ps1"), filepath.Join(profileDir, "profile.ps1"))
	}
	return files
}

// RCStamp says each startup file's size and time, through links ("-" for one that is not there); never "".
func RCStamp() string {
	stamp := "rc:"
	for _, f := range launcherRCFiles() {
		stamp += codexdesktop.FileStamp(f)
	}
	return stamp
}

// mergeLaunchers is ListScript's output as the launcher list: the helper's, then the aliases it does not name,
// then the wrapper scripts on PATH no function or alias shadows (otherwise plain claude, when installed), then Codex's — plain
// codex when it is on the PATH (else the ChatGPT app's bundled one, bundledCodexCLI), and the aliases that run it (how each runs: codex) — then plain traex and plain omp when
// they are on the PATH, then pi, the Cursor CLI, the Antigravity CLI and its aliases (workagent.go).
// settings holds the Claude aliases' and scripts' own --settings by name (launcher_settings.go).
// The shell runs an alias even when the helper lists that name too.
// scripts: where each standalone PATH launcher is. The probe resolves helper names through the shell.
func (sh *Shell) Merge(out string) (list []proto.Launcher, codex map[string][]string, settings, scripts map[string]string) {
	list, codex, settings, scripts, _ = sh.MergeWithAgyEnv(out)
	return list, codex, settings, scripts
}

func (sh *Shell) MergeWithAgyEnv(out string) (list []proto.Launcher, codexWords map[string][]string, settings, scripts map[string]string, agyEnvs map[string]map[string]string) {
	body, _ := ListOutput(out)
	helper, rest, _ := strings.Cut(body, "\x1d")
	aliases, rest, _ := strings.Cut(rest, "\x1d")
	if a, ok := strings.CutPrefix(aliases, bashAliasMark); ok {
		aliases = bashAliases(a)
	}
	codexPath, rest, _ := strings.Cut(rest, "\x1d")
	_, rest, _ = strings.Cut(rest, "\x1d") // the retired traex probe slot stays positional for the shell protocol
	ompPath, rest, _ := strings.Cut(rest, "\x1d")
	piPath, rest, _ := strings.Cut(rest, "\x1d")
	cursorPath, rest, _ := strings.Cut(rest, "\x1d")
	agyPath, rest, _ := strings.Cut(rest, "\x1d")
	shellNames, rest, _ := strings.Cut(rest, "\x1d")
	pathVar, rest, _ := strings.Cut(rest, "\x1d")
	claudePath, agyFuncDef, _ := strings.Cut(rest, "\x1d")
	list = parseLaunchers(helper)
	if list == nil {
		list = []proto.Launcher{} // an empty discovery is still a valid cache entry
	}
	helperRows := map[string]int{}
	for i, l := range list {
		helperRows[l.Name] = i
		list[i].ShellKind = proto.LauncherShellFunction // the helper names the rc file's claude wrapper functions
	}
	claudeAliases, settings := ParseAliasLaunchers(aliases)
	for _, l := range claudeAliases {
		if i, listed := helperRows[l.Name]; listed {
			list[i].ConfigDir = l.ConfigDir
			list[i].ShellKind = proto.LauncherShellAlias // the shell runs the alias even when the helper names it
		} else {
			l.ShellKind = proto.LauncherShellAlias
			list = append(list, l)
		}
	}
	taken := map[string]bool{}
	for _, name := range strings.Fields(shellNames) {
		taken[name] = true
	}
	for _, rec := range strings.Split(aliases, "\x1e") {
		if name, _, ok := strings.Cut(rec, "\x1f"); ok {
			taken[name] = true
		}
	}
	pathList, pathSettings, scripts, agyEnvs := sh.pathLaunchersWithAgyEnv(pathVar, taken)
	for _, l := range pathList {
		if i, listed := helperRows[l.Name]; listed {
			// Keep the helper's public identity for saved opt-ins. The PATH file can still supply its settings.
			list[i].ConfigDir = l.ConfigDir
			list[i].QuotaScope = l.QuotaScope
			delete(scripts, l.Name)
			delete(agyEnvs, l.Name)
			continue
		}
		l.Path = scriptShown(scripts[l.Name], light.Home())
		list = append(list, l)
	}
	maps.Copy(settings, pathSettings)
	if strings.TrimSpace(claudePath) != "" && !slices.ContainsFunc(list, func(l proto.Launcher) bool { return l.Agent == "" || l.Agent == "claude" }) {
		list = append(list, proto.Launcher{Name: claude.AgentName, DisplayName: "Claude Code"})
	}
	codexWords = map[string][]string{}
	ls, words := ParseCodexAliases(aliases)
	codexWord := ""
	_, helperCodex := helperRows[codex.AgentName]
	if strings.TrimSpace(codexPath) != "" {
		codexWord = codex.AgentName
	} else if !taken[codex.AgentName] && !helperCodex {
		if cli := codexdesktop.BundledCodexCLIs; cli != nil {
			if paths := cli(); len(paths) > 0 {
				codexWord = paths[0]
			}
		}
	}
	canonicalReadonlyUnsupported := false
	canonicalQuotaScope := ""
	if p := strings.TrimSpace(codexPath); filepath.IsAbs(p) {
		if w, ok := codexScriptWrapper(p); ok {
			canonicalReadonlyUnsupported = w.codexReadonlyUnsupported()
			if dir := w.env["CODEX_HOME"]; filepath.IsAbs(dir) {
				canonicalQuotaScope = usagequota.ProfileScopeForDir(codex.AgentName, filepath.Clean(dir), realPath)
			}
		} else if !codexdiscovery.IsCLIExecutable(p) {
			roConflict, hasRemote, _, unverified := CodexScriptStaticAudit(p, light.Home())
			canonicalReadonlyUnsupported = roConflict || hasRemote || unverified
		}
	}
	if codexWord != "" && words[codex.AgentName] == nil && !slices.ContainsFunc(list, func(l proto.Launcher) bool { return l.Name == "codex" }) {
		l := proto.Launcher{Name: codex.AgentName, Agent: codex.AgentName, Source: "zshrc", DisplayName: "Codex", PromptOptional: true, RunHere: true}
		if !taken[codex.AgentName] {
			l.ReadonlyUnsupported = canonicalReadonlyUnsupported
			l.QuotaScope = canonicalQuotaScope
		}
		list = append(list, l)
		codexWords[codex.AgentName] = []string{codexWord}
	}
	for _, l := range ls {
		if _, listed := helperRows[l.Name]; !listed {
			if (canonicalReadonlyUnsupported && codexwrapper.CodexArgvInvokesBareCodex(words[l.Name])) || codexwrapper.CodexArgvUsesUnsafeLookup(words[l.Name]) {
				l.ReadonlyUnsupported = true
			}
			list = append(list, l)
			codexWords[l.Name] = words[l.Name]
		}
	}
	for _, l := range pathList {
		if _, listed := helperRows[l.Name]; l.Agent == "codex" && !listed {
			codexWords[l.Name] = []string{scripts[l.Name]}
		}
	}
	if _, listed := helperRows["omp"]; strings.TrimSpace(ompPath) != "" && !listed && codexWords["omp"] == nil {
		list = append(list, proto.Launcher{Name: "omp", Agent: "omp", Source: "zshrc", DisplayName: "Oh My Pi"})
	}
	for _, bin := range []struct{ name, agent, displayName, path string }{
		{"pi", "pi", "", piPath},
		{"cursor", "cursor", "Cursor", cursorPath},
		{"agy", agy.AgentName, "Antigravity CLI", agyPath},
	} {
		if _, listed := helperRows[bin.name]; strings.TrimSpace(bin.path) != "" && !listed && codexWords[bin.name] == nil {
			l := proto.Launcher{Name: bin.name, Agent: bin.agent, Source: "zshrc",
				DisplayName: bin.displayName, RuntimeFallback: bin.agent == agy.AgentName && !taken[bin.name], RunHere: bin.agent == agy.AgentName}
			if bin.agent == "cursor" {
				l.PermissionModes = cursor.ECursorACPPermissionModes
			}
			list = append(list, l)
			if bin.agent == agy.AgentName && taken[bin.name] {
				if proxyEnv, ok := agy.ParseProxyOverride(aliases, agyFuncDef); ok {
					agyEnvs[agy.AgentName] = proxyEnv
				}
			}
		}
	}
	agyAliases, agyAliasEnvs := parseAgyAliases(aliases)
	for _, l := range agyAliases {
		if !slices.ContainsFunc(list, func(existing proto.Launcher) bool { return existing.Name == l.Name }) {
			list = append(list, l)
			if env, ok := agyAliasEnvs[l.Name]; ok && !taken[agy.AgentName] {
				agyEnvs[l.Name] = env
			}
		}
	}
	// The same agy, its conversations on remote agents, in a pane only (AgyRemoteCLILauncher): listed last, so any
	// launcher of the user's own with that name (a function, an alias, a script) keeps it, and never a runtime fallback.
	// Only beside the built-in agy row, and only when agy is no function or alias of the user's (taken), whatever agent
	// it starts: an interactive pane would run `agy --remote-agent` through it.
	if !taken[agy.AgentName] &&
		slices.ContainsFunc(list, func(l proto.Launcher) bool {
			return l.Name == agy.AgentName && l.Agent == agy.AgentName && l.Source == "zshrc"
		}) &&
		codexWords[AgyRemoteCLILauncher] == nil &&
		!slices.ContainsFunc(list, func(existing proto.Launcher) bool { return existing.Name == AgyRemoteCLILauncher }) {
		list = append(list, proto.Launcher{Name: AgyRemoteCLILauncher, Agent: agy.AgentName, Source: "zshrc",
			DisplayName: AgyRemoteCLIDisplayName, RemoteAgent: true, RunHere: true})
	}
	return list, codexWords, settings, scripts, agyEnvs
}

func discoveredAgyBin(out string) string {
	body, _ := ListOutput(out)
	parts := strings.SplitN(body, "\x1d", 9)
	if len(parts) < 8 {
		return ""
	}
	return strings.TrimSpace(parts[7])
}

func discoveredCodexPaths(out string) (bin, script, ShellPath string) {
	body, _ := ListOutput(out)
	bin, script = codexwrapper.DiscoveredCodexPaths(body, bashAliasMark, bashAliases, func(p string) bool {
		_, ok := codexScriptWrapper(p)
		return ok
	})
	return bin, script, codexwrapper.DiscoveredShellPath(body)
}

// CodexAliasNames keeps the provenance mergeLaunchers' argv map alone cannot carry:
// a configured no-op alias and the plain PATH launcher both have the words ["codex"].
func CodexAliasNames(out string) map[string]bool {
	body, _ := ListOutput(out)
	_, rest, _ := strings.Cut(body, "\x1d")
	aliases, _, _ := strings.Cut(rest, "\x1d")
	if a, ok := strings.CutPrefix(aliases, bashAliasMark); ok {
		aliases = bashAliases(a)
	}
	_, words := ParseCodexAliases(aliases)
	names := make(map[string]bool, len(words))
	for name := range words {
		names[name] = true
	}
	return names
}

// MatchLauncherByConfigDir picks the one Claude launcher in list whose config directory is dir, whatever its endpoint
// and model. Returns "" when none or several do.
func MatchLauncherByConfigDir(list []proto.Launcher, dir string) string {
	home := light.Home()
	want := NormalizeConfigDir(dir, home)
	matched := ""
	for _, l := range list {
		if l.Agent != "" && l.Agent != "claude" || l.ConfigDir == "" || NormalizeConfigDir(l.ConfigDir, home) != want {
			continue
		}
		if matched != "" && matched != l.Name {
			return ""
		}
		matched = l.Name
	}
	return matched
}

// NormalizeConfigDir canonicalizes a config directory path for comparison, expanding ~ / $HOME and resolving
// symlinks when the directory exists on disk.
func NormalizeConfigDir(dir, home string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return ""
	}
	dir = filepath.Clean(ShellPath(dir, home))
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		return real
	}
	return dir
}

// CanonicalSettingsPath canonicalizes a Claude --settings file path for comparison: trims whitespace, ignores inline
// JSON objects, expands leading ~ / $HOME, cleans the path, and resolves symlinks on a best-effort basis without
// reading file contents.
func CanonicalSettingsPath(p, home string) string {
	p = strings.TrimSpace(p)
	if p == "" || strings.HasPrefix(p, "{") {
		return ""
	}
	if home == "" {
		home = light.Home()
	}
	p = ShellPath(p, home)
	if p == "" {
		return ""
	}
	p = filepath.Clean(p)
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	return p
}

// MatchLauncherBySettings picks the unique discovered Claude launcher whose configured --settings path canonicalizes
// to the same path as procSettings. Returns "" when zero or multiple launchers match.
func MatchLauncherBySettings(list []proto.Launcher, settings map[string]string, procSettings, home string) string {
	want := CanonicalSettingsPath(procSettings, home)
	if want == "" || len(settings) == 0 {
		return ""
	}
	var matched string
	for _, l := range list {
		if l.Agent != "" && l.Agent != "claude" {
			continue
		}
		raw := settings[l.Name]
		if raw == "" {
			continue
		}
		if CanonicalSettingsPath(raw, home) != want {
			continue
		}
		if matched != "" && matched != l.Name {
			return "" // ambiguous: multiple launchers share the same --settings profile
		}
		matched = l.Name
	}
	return matched
}

// MatchLauncher picks the launcher that exports this base URL and model (and optional CLAUDE_CONFIG_DIR).
// Several launchers can share one endpoint (and a launcher whose model is chosen at run time shows a placeholder
// such as "(claude-choose)"), so: when baseURL is non-empty, the one launcher with both equal (an empty model is
// unknown, never evidence of a match); else the one launcher with that base URL; else, when baseURL matching is
// ambiguous, the one matching candidate with the same ConfigDir. When baseURL is empty, the one launcher with an
// empty base URL and the same ConfigDir. Never a guess between several.
func MatchLauncher(list []proto.Launcher, baseURL, model string, configDir ...string) string {
	home := light.Home()
	normCfgDir := ""
	if len(configDir) > 0 {
		normCfgDir = NormalizeConfigDir(configDir[0], home)
	}
	if baseURL == "" {
		if normCfgDir == "" {
			return "" // the default endpoint with no config dir: nothing to tell launchers apart by
		}
		var byDir []string
		for _, l := range list {
			if l.BaseURL != "" || l.ConfigDir == "" {
				continue
			}
			if NormalizeConfigDir(l.ConfigDir, home) == normCfgDir {
				byDir = append(byDir, l.Name)
			}
		}
		if len(byDir) == 1 {
			return byDir[0]
		}
		return ""
	}
	var byURL, byBoth, byURLAndDir, byBothAndDir []string
	for _, l := range list {
		if l.BaseURL != baseURL {
			continue
		}
		byURL = append(byURL, l.Name)
		dirMatch := normCfgDir != "" && l.ConfigDir != "" && NormalizeConfigDir(l.ConfigDir, home) == normCfgDir
		if dirMatch {
			byURLAndDir = append(byURLAndDir, l.Name)
		}
		if model != "" && (l.Model == model || l.Model != "" && proto.TrimModelWindow(l.Model) == proto.TrimModelWindow(model)) {
			byBoth = append(byBoth, l.Name)
			if dirMatch {
				byBothAndDir = append(byBothAndDir, l.Name)
			}
		}
	}
	if len(byBoth) == 1 {
		return byBoth[0]
	}
	if len(byURL) == 1 {
		return byURL[0]
	}
	if len(byBothAndDir) == 1 {
		return byBothAndDir[0]
	}
	if len(byBoth) == 0 && len(byURLAndDir) == 1 {
		return byURLAndDir[0]
	}
	return ""
}

// ParseAliasLaunchers keeps the alias records Claude owns: the common scan splits and validates the shell records,
// claude.ParseAlias reads what each alias says. Sorted by name: the shell keeps no order.
func ParseAliasLaunchers(out string) (list []proto.Launcher, settings map[string]string) {
	settings = map[string]string{}
	for _, rec := range strings.Split(out, "\x1e") {
		words := strings.Split(rec, "\x1f")
		if len(words) < 2 {
			continue
		}
		name := words[0]
		if !shellcmd.NameRe.MatchString(name) || name == "claude" {
			continue
		}
		if l, set, ok := claude.ParseAlias(words[1:len(words)-1], light.Home()); ok {
			l.Name = name
			list = append(list, l)
			if set != "" {
				settings[name] = set
			}
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	return list, settings
}

// ParseCodexAliases keeps the alias records Codex owns; codex.ParseAlias reads each command. How each runs is its
// words for codex-start: the variables, then the command and its arguments. An alias that does more (`cd x && codex`)
// is left out.
func ParseCodexAliases(out string) ([]proto.Launcher, map[string][]string) {
	var list []proto.Launcher
	words := map[string][]string{}
	for _, rec := range strings.Split(out, "\x1e") {
		w := strings.Split(rec, "\x1f")
		if len(w) < 2 || !shellcmd.NameRe.MatchString(w[0]) {
			continue
		}
		l, argv, home, ok := codex.ParseAlias(w[1:len(w)-1], light.Home())
		if !ok {
			continue
		}
		l.Name = w[0]
		l.QuotaScope = usagequota.ProfileScopeForDir(codex.AgentName, home, realPath)
		l.ReadonlyUnsupported = codexwrapper.CodexReadonlyConflict(argv)
		list = append(list, l)
		words[w[0]] = argv
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	return list, words
}

// parseAgyAliases lists the aliases Antigravity owns; agy.ParseAlias reads each command and its channel environment.
func parseAgyAliases(out string) ([]proto.Launcher, map[string]map[string]string) {
	var list []proto.Launcher
	envs := map[string]map[string]string{}
	for _, rec := range strings.Split(out, "\x1e") {
		fields := strings.Split(rec, "\x1f")
		name := fields[0]
		if len(fields) < 2 || name == agy.AgentName || !shellcmd.NameRe.MatchString(name) {
			continue
		}
		l, env, ok := agy.ParseAlias(fields[1 : len(fields)-1])
		if !ok {
			continue
		}
		l.Name = name
		list = append(list, l)
		if env != nil {
			envs[name] = env
		}
	}
	slices.SortFunc(list, func(a, b proto.Launcher) int { return strings.Compare(a.Name, b.Name) })
	return list, envs
}

// parseLaunchers parses `_claude_launchers` output: name padded to 26, base URL padded to 40, then model.
func parseLaunchers(out string) []proto.Launcher {
	var list []proto.Launcher
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		line := sc.Text()
		if strings.TrimSpace(line) == "" {
			continue
		}
		f := strings.Fields(line)
		if len(f) == 0 || !shellcmd.NameRe.MatchString(f[0]) {
			continue
		}
		l := proto.Launcher{Name: f[0]}
		rest := ""
		if len(line) > 26 {
			rest = line[26:]
		}
		if len(rest) > 40 {
			l.BaseURL = strings.TrimSpace(rest[:40])
			l.Model = strings.TrimSpace(rest[40:])
		} else {
			l.BaseURL = strings.TrimSpace(rest)
		}
		if l.BaseURL == "-" {
			l.BaseURL = ""
		}
		// Older shell helpers used display text for an unspecified model; it is not a model ID.
		if l.Model == "默认" { // i18n-ignore: legacy wire value, never displayed
			l.Model = ""
		}
		list = append(list, l)
	}
	return list
}

// Infer resolves a running terminal's observed settings and profile against
// shell launchers before the managed catalog. Ambiguous matches stay unknown.
func (n Config) Infer(env claude.ProcEnv, cached []proto.Launcher, cachedSettings map[string]string) string {
	if env.Settings != "" {
		if name := MatchLauncherBySettings(cached, cachedSettings, env.Settings, n.home); name != "" {
			return name
		}
	}
	if name := MatchLauncher(cached, env.BaseURL, env.Model); name != "" {
		return name
	}
	managed := n.managed.Infer()
	if name := MatchLauncher(managed, env.BaseURL, env.Model); name != "" {
		return name
	}
	if env.ConfigDir == "" {
		return ""
	}
	if env.BaseURL == "" {
		// A default-endpoint match must be unique across both launcher lists.
		return MatchLauncher(slices.Concat(cached, managed), "", env.Model, env.ConfigDir)
	}
	if name := MatchLauncher(cached, env.BaseURL, env.Model, env.ConfigDir); name != "" {
		return name
	}
	return MatchLauncher(managed, env.BaseURL, env.Model, env.ConfigDir)
}

// ForRequest serves the last usable list immediately during a background
// refresh. Explicit refreshes require the shell to answer.
func (sh *Shell) ForRequest(ctx context.Context, forced, cacheOnly bool, changed func([]proto.Launcher, []proto.Launcher)) ([]proto.Launcher, error) {

	var ls []proto.Launcher
	var err error
	// An edited startup file clears at like an invalidation: that list is wrong, not just old.
	if cached, ok := mprobe.DefaultDiscovery.CachedForRequest(forced, cacheOnly, RCStamp); ok {
		ls = cached
	}
	if ls == nil && !cacheOnly { // only a refresh, or no usable list yet, waits for the login shell
		ls, err = sh.List(ctx, forced)
	} else if !cacheOnly { // an expired list is answered at once and read again in the background
		ls, _ = mprobe.DefaultDiscovery.CachedWithSettings(sh.Discover, RCStamp, changed)
	}
	return ls, err
}

// ProfileLauncher names the launcher of a stopped Claude session nothing else names (Persona did not start it, or its
// record lost the launcher) from the profile directory its transcript lives in: the one Claude launcher on this
// computer, shell or managed, whose CLAUDE_CONFIG_DIR is that directory. Plain claude reads another profile, which may
// not be signed in and does not hold the transcript (#30251). "" when there is no transcript, it lives in Claude
// Code's default profile (which every launcher without a directory of its own shares), or no launcher or several
// name the directory.
func (n Config) ProfileLauncher(profile string, cached func() []proto.Launcher) string {
	if profile == "" || sameScopePath(profile, filepath.Join(n.home, ".claude")) {
		return ""
	}
	return MatchLauncherByConfigDir(slices.Concat(cached(), n.managed.Infer()), profile)
}

// ClaudeNames lists the Claude Code launchers this computer offers besides plain claude, shell and managed,
// sorted, for a refusal that asks for the one a session ran on.
func (n Config) ClaudeNames(cached []proto.Launcher, shellNames map[string]bool) []string {
	names := []string{}
	for _, l := range slices.Concat(cached, n.managed.Infer()) {
		if (l.Agent == "" || l.Agent == "claude") && l.Name != "claude" && !desktop.IsLauncher(l.Name, shellNames) {
			names = append(names, l.Name)
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}
