package launchers

import (
	"context"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/lazyre"
	"github.com/nwverse/persona/server/internal/node/agentexec/agy"
	"github.com/nwverse/persona/server/internal/node/agentexec/agy/panebind"
	"github.com/nwverse/persona/server/internal/node/agentexec/codex/codexdiscovery"
	"github.com/nwverse/persona/server/internal/node/agentexec/codex/codexwrapper"
	"github.com/nwverse/persona/server/internal/node/agentexec/light"
	"github.com/nwverse/persona/server/internal/node/agentexec/usagequota"
	mprobe "github.com/nwverse/persona/server/internal/node/machineops/probe"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/secretref"
	"github.com/nwverse/persona/server/internal/shellcmd"
	"mvdan.cc/sh/v3/syntax"
)

// Wrapper scripts on PATH (#5954, #18891) let a user launch Claude Code, Codex, or Antigravity from an executable file.
// The launcher list takes them as launchers of source "path". Their text is only ever read, never run: the probe's
// stubs are shell functions, which a script (another process) does not see, so running one would start the real
// agent. What the probe would have found comes from the text instead (ScriptProbe); the probe itself reports a
// launcher the shell finds as a file rather than run it (probeScript), whether or not the list has it.

// scriptHeadLines: how much of a file is read for the agent command, its first screen.
const scriptHeadLines = 40

// ScriptMaxSize: anything bigger is no wrapper (a binary, a whole program) and is not opened.
const ScriptMaxSize = 64 << 10

// scriptHeadSize: how much of a file is read at most, more than its first screen ever takes.
const scriptHeadSize = 16 << 10

// pathScanTimeout: how long a scan of PATH may take (a directory on a network mount that hangs); past it the last
// scan's scripts stand.
var pathScanTimeout = 3 * time.Second

// notScriptLaunchers are names that stand for an agent itself, never a wrapper's.
var notScriptLaunchers = []string{"claude", "codex", string(proto.DriverFamilyTraex), "omp", agy.AgentName, "dsh"}

type pathScan struct {
	list     []proto.Launcher
	settings map[string]string
	files    map[string]string
	agyEnvs  map[string]map[string]string
}

type pathCache struct {
	sync.Mutex
	running bool // a scan that ran out of time has not come back: no other starts until it does
	got     *pathScan
}

// pathLaunchers lists the first executable wrapper of each name on pathVar, skipping names shadowed by a function
// or alias. It returns Claude's --settings and each script's path keyed by name. On timeout it returns the last scan.
func (sh *Shell) pathLaunchers(pathVar string, taken map[string]bool) (list []proto.Launcher, settings, files map[string]string) {
	list, settings, files, _ = sh.pathLaunchersWithAgyEnv(pathVar, taken)
	return list, settings, files
}

func (sh *Shell) pathLaunchersWithAgyEnv(pathVar string, taken map[string]bool) (list []proto.Launcher, settings, files map[string]string, agyEnvs map[string]map[string]string) {
	sh.paths.Lock()
	defer sh.paths.Unlock()
	if sh.paths.running {
		return sh.paths.got.resultWithAgyEnv(taken)
	}
	var s *pathScan // this call's own: another call's scan, still in its time, may be of another PATH
	late, ended := false, make(chan struct{})
	go func() {
		got := scanPath(pathVar, taken)
		sh.paths.Lock()
		s, sh.paths.got, sh.paths.running = got, got, sh.paths.running && !late
		sh.paths.Unlock()
		close(ended)
	}()
	sh.paths.Unlock() // while it scans; held again for the result
	select {
	case <-ended:
	case <-time.After(pathScanTimeout):
	}
	sh.paths.Lock()
	if s == nil { // it ran out of time: this call and the ones after it get the last scan's scripts until it is back
		late, sh.paths.running = true, true
		return sh.paths.got.resultWithAgyEnv(taken)
	}
	return s.resultWithAgyEnv(taken)
}

// result is the scan without the names taken now (a function defined since it ran is what the shell runs).
func (s *pathScan) result(taken map[string]bool) ([]proto.Launcher, map[string]string, map[string]string) {
	list, settings, files, _ := s.resultWithAgyEnv(taken)
	return list, settings, files
}

func (s *pathScan) resultWithAgyEnv(taken map[string]bool) ([]proto.Launcher, map[string]string, map[string]string, map[string]map[string]string) {
	if s == nil {
		return nil, map[string]string{}, map[string]string{}, map[string]map[string]string{}
	}
	list := slices.DeleteFunc(slices.Clone(s.list), func(l proto.Launcher) bool { return taken[l.Name] })
	settings, files := mapsClone(s.settings), mapsClone(s.files)
	agyEnvs := maps.Clone(s.agyEnvs)
	for name := range taken {
		delete(settings, name)
		delete(files, name)
		delete(agyEnvs, name)
	}
	return list, settings, files, agyEnvs
}

func mapsClone(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func scanPath(pathVar string, taken map[string]bool) *pathScan {
	s := &pathScan{settings: map[string]string{}, files: map[string]string{}, agyEnvs: map[string]map[string]string{}}
	first := map[string]bool{}
	seenDir := map[string]bool{}
	for _, dir := range filepath.SplitList(pathVar) {
		if !filepath.IsAbs(dir) || seenDir[dir] {
			continue // "" and "." are the current directory, which says nothing about this machine
		}
		seenDir[dir] = true
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			name := e.Name()
			if first[name] || !shellcmd.NameRe.MatchString(name) || !(e.Type().IsRegular() || e.Type()&fs.ModeSymlink != 0) {
				continue
			}
			path := filepath.Join(dir, name)
			st, err := os.Stat(path) // a link (to a dotfiles checkout) counts as what it points to
			if err != nil || !st.Mode().IsRegular() || st.Mode()&0o111 == 0 {
				continue
			}
			first[name] = true // what the shell runs for name; a later directory's file of that name never runs
			if taken[name] || slices.Contains(notScriptLaunchers, name) || st.Size() > ScriptMaxSize {
				continue
			}
			head, err := ScriptHead(path)
			if err != nil {
				continue
			}
			w, ok := parsePathWrapper(path, head, light.Home())
			if !ok {
				continue
			}
			l := proto.Launcher{Name: name, Model: w.model(), Source: "path"}
			if w.agent == "codex" {
				l.Agent, l.PromptOptional, l.RunHere = "codex", true, true
				l.ReadonlyUnsupported = w.codexReadonlyUnsupported()
				if dir := w.env["CODEX_HOME"]; filepath.IsAbs(dir) {
					l.QuotaScope = usagequota.ProfileScopeForDir("codex", filepath.Clean(dir), realPath)
				}
			} else if w.agent == agy.AgentName {
				l.Agent, l.RunHere = agy.AgentName, true
				l.RemoteAgent = slices.Contains(w.args, AgyRemoteAgentFlag)
				if env, ok := agyWrapperChannelEnv(w); ok {
					s.agyEnvs[name] = env
				}
			} else {
				l.BaseURL = w.shown("ANTHROPIC_BASE_URL")
				l.ConfigDir = shellcmd.LiteralPath(w.env["CLAUDE_CONFIG_DIR"], light.Home())
				if w.settings != "" {
					s.settings[name] = w.settings
				}
			}
			s.list = append(s.list, l)
			s.files[name] = path
		}
	}
	slices.SortFunc(s.list, func(a, b proto.Launcher) int { return strings.Compare(a.Name, b.Name) })
	return s
}

// ScriptHead is a script's first scriptHeadLines lines; an error for what is no script (no #!, or binary).
func ScriptHead(path string) (string, error) {
	return codexwrapper.ReadScriptHead(path, scriptHeadLines, scriptHeadSize)
}

// wrapper is what a wrapper script's text says about the agent it starts.
type wrapper struct {
	agent      string            // empty for a forwarded Claude helper
	program    string            // resolved absolute target program when statically known
	helperPath string            // resolved helper path for forwarded wrappers
	env        map[string]string // exported variables and assignments in front of the command
	args       []string          // the agent's arguments, "$@" where the script's own go
	settings   string            // Claude's own --settings (the last one, as Claude Code takes it)
	// branch: the command may be skipped at runtime.
	branch     bool
	envUnknown bool // the script may have changed inherited variables the probe cannot reconstruct
}

func parseCodexWrapper(path, head, home string) (wrapper, bool) {
	if home == "" {
		home = light.Home()
	}
	program, helperPath, env, args, envUnknown, branch, _, ok := codexwrapper.ParseCodexScript(
		path, head, home, ScriptHead, ScriptMaxSize, scriptHeadSize,
	)
	if !ok {
		return wrapper{}, false
	}
	return wrapper{
		agent:      "codex",
		program:    program,
		helperPath: helperPath,
		env:        env,
		args:       args,
		branch:     branch,
		envUnknown: envUnknown,
	}, true
}

func parsePathWrapper(path, head, home string) (wrapper, bool) {
	if w, ok := parseCodexWrapper(path, head, home); ok {
		return w, true
	}
	if w, ok := wrapperScript(head); ok {
		return w, true
	}
	return forwardedClaudeWrapper(path, head, home)
}

func codexScriptWrapper(path string) (wrapper, bool) {
	head, err := ScriptHead(path)
	if err != nil {
		return wrapper{}, false
	}
	return parseCodexWrapper(path, head, light.Home())
}

func CodexScriptHasRemote(path, home string) bool {
	_, hasRemote, _, _ := CodexScriptStaticAudit(path, home)
	return hasRemote
}

func CodexScriptStaticAudit(path, home string) (readonlyConflict, hasRemote, setsHome, unverified bool) {
	if home == "" {
		home = light.Home()
	}
	return codexwrapper.AuditCodexScriptFile(path, home, ScriptMaxSize, scriptHeadSize, scriptHeadLines, codexdiscovery.IsCLIExecutable)
}

func ScriptProbeFingerprint(path, home string) string {
	if home == "" {
		home = light.Home()
	}
	return codexwrapper.ScriptProbeFingerprint(path, home, ScriptHead, ScriptMaxSize)
}

func agyWrapperChannelEnv(w wrapper) (map[string]string, bool) {
	if w.agent != agy.AgentName {
		return nil, false
	}
	return agy.WrapperChannelEnv(w.branch, w.envUnknown, w.env, w.args)
}

// shown is the variable k as the list shows it: "" when the text alone does not say (another variable, a command's
// output), never a guess.
func (w wrapper) shown(k string) string {
	if v := w.env[k]; !strings.ContainsAny(v, "$`") {
		return v
	}
	return ""
}

// model returns the fixed model flag value and also checks ANTHROPIC_MODEL for Claude.
func (w wrapper) model() string {
	if w.agent == "codex" {
		return codexwrapper.CodexWrapperModel(w.args)
	}
	for i, a := range w.args {
		if a == "--model" && i+1 < len(w.args) && !strings.ContainsAny(w.args[i+1], "$`") {
			return w.args[i+1]
		}
		if m, ok := strings.CutPrefix(a, "--model="); ok && !strings.ContainsAny(m, "$`") {
			return m
		}
	}
	if w.agent != "claude" && w.agent != "" {
		return ""
	}
	return w.shown("ANTHROPIC_MODEL")
}

// forwardsArgs: "$@" (or $*) among claude's arguments, which every wrapper Persona can start through has: the start
// passes its own (the session, the settings with Persona's hooks) after the launcher's name.
func forwardsArgs(args []string) bool {
	return slices.ContainsFunc(args, isScriptArgs)
}

func isScriptArgs(a string) bool { return a == "$@" || a == "${@}" || a == "$*" || a == "${*}" }

// fixedAgyArgs accepts interactive options and optionally the script's forwarded arguments. --remote-agent runs the
// conversations on remote agents; --project then names the remote project, a literal agyRemoteProjectRe accepts, and
// only beside --remote-agent (agy's local --project is not something a launcher picks).
func fixedAgyArgs(args []string, script bool) bool {
	remote, project := false, false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--sandbox" || arg == "--dangerously-skip-permissions" || script && isScriptArgs(arg) {
			continue
		}
		if arg == AgyRemoteAgentFlag {
			remote = true
			continue
		}
		flag, value, inline := strings.Cut(arg, "=")
		switch flag {
		case "--mode", "--model", "--effort", "--settings":
		case "--project":
			if project {
				return false
			}
			project = true
		default:
			return false
		}
		if !inline {
			i++
			if i == len(args) {
				return false
			}
			value = args[i]
		}
		if value == "" || strings.HasPrefix(value, "-") || isScriptArgs(value) {
			return false
		}
		if flag == "--project" && !agyRemoteProjectRe.MatchString(value) {
			return false
		}
	}
	return remote || !project
}

// finalForwardedCall verifies that the candidate is a standalone final command and forwards each argument intact.
// The line scanner alone cannot distinguish a quoted literal from an expansion or see a pipeline across lines.
func finalForwardedCall(text string, line int, segment string) bool {
	tree, err := syntax.NewParser().Parse(strings.NewReader(text), "")
	if err != nil || len(tree.Stmts) == 0 {
		return false
	}
	stmt := tree.Stmts[len(tree.Stmts)-1]
	call, ok := stmt.Cmd.(*syntax.CallExpr)
	if !ok || int(stmt.Pos().Line()) != line || stmt.Background || stmt.Coprocess || stmt.Negated || len(stmt.Redirs) != 0 {
		return false
	}
	raw := text[stmt.Pos().Offset():call.End().Offset()]
	return codexwrapper.WrapperSegmentMatchesCall(raw, segment) &&
		slices.ContainsFunc(call.Args, func(arg *syntax.Word) bool { return launcherQuotedParam(arg) == "@" })
}

func fixedClaudeArgs(args []string) bool { return codexwrapper.FixedClaudeWrapperArgs(args) }

// varRef is $NAME or ${NAME}; any other ${…} form (${A:-b}, ${A%/}) is left as written, which makes the value unknown.
var varRef = lazyre.New(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}|\$([A-Za-z_][A-Za-z0-9_]*)`)

// singleQuotedDollar: a line with a $ in single quotes, which the shell keeps as written (the words the line is split
// into have lost their quotes, so its values are not expanded at all).
var singleQuotedDollar = lazyre.New(`'[^']*\$[^']*'`)

// heredocStart: a here-document, whose body lines are text, not commands (<<EOF, <<-'EOF', <<"EOF"; not <<< word).
var heredocStart = lazyre.New(`(?:^|[^<])<<-?\s*['"]?([A-Za-z_][A-Za-z0-9_]*)['"]?`)

// blockOpen / blockClose / blockWords: a branch or a loop and its parts. A claude command inside one may not be what
// runs.
var (
	blockOpen  = []string{"if", "case", "while", "until", "for", "select"}
	blockClose = []string{"fi", "esac", "done"}
	blockWords = []string{"then", "else", "elif", "do"}
)

// wrapperScript reads a script's first screen line by line as the shell would run it top to bottom: assignments and
// exports, unset, then a command running Claude, Codex, or Antigravity through exec, env or command. Each must pass
// the script's arguments on and supply only options of its own. Claude can be inside a branch. Codex and Antigravity
// must be the standalone final command.
func wrapperScript(text string) (wrapper, bool) {
	vars := map[string]string{}
	exported := map[string]bool{}
	var varsUnknown, envUnknown, literalDollar, otherSetup bool
	depth := 0 // how many branches and loops the line is in
	heredoc := ""
	lines := logicalLines(text)
	for li, line := range lines {
		if heredoc != "" {
			if strings.TrimLeft(strings.TrimSpace(line), "\t") == heredoc {
				heredoc = ""
			}
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		if m := heredocStart.FindStringSubmatch(line); m != nil {
			otherSetup = true
			heredoc = m[1]
			continue
		}
		literal := singleQuotedDollar.MatchString(line)
		literalDollar = literalDollar || literal || strings.Contains(line, `\$`)
		expand := func(v string) string {
			if literal {
				return v
			}
			return varRef.ReplaceAllStringFunc(v, func(ref string) string {
				m := varRef.FindStringSubmatch(ref)
				if x, ok := vars[m[1]+m[2]]; ok {
					return x
				}
				return ref
			})
		}
		segs, ok := shellcmd.Split(line)
		if !ok {
			otherSetup = true
			continue
		}
		seps := separators(line, segs)
		for si, seg := range segs {
			cmd := seg.Words
			if len(cmd) == 0 {
				continue
			}
			switch {
			case slices.Contains(blockOpen, cmd[0]):
				otherSetup = true
				depth++
				continue // its condition is no command of the script's own
			case slices.Contains(blockClose, cmd[0]):
				depth = max(0, depth-1)
				continue
			case slices.Contains(blockWords, cmd[0]):
				cmd = cmd[1:] // `then exec claude …` on one line: the command after the word
				if len(cmd) == 0 {
					continue
				}
			}
			// After && or ||, or inside a branch or a loop, a command may not run.
			guarded := depth > 0 || si > 0 && (seps[si-1] == "&&" || seps[si-1] == "||")
			switch {
			case cmd[0] == "export":
				varsUnknown = varsUnknown || guarded
				for _, w := range cmd[1:] {
					if k, v, ok := strings.Cut(w, "="); ok && shellcmd.AssignRe.MatchString(w) {
						vars[k], exported[k] = expand(v), true
					} else if shellcmd.NameRe.MatchString(w) {
						exported[w] = true
						if _, known := vars[w]; !known {
							otherSetup = true
						}
					} else {
						otherSetup = true
					}
				}
			case cmd[0] == "unset":
				envUnknown = true
				varsUnknown = varsUnknown || guarded || slices.Contains(cmd[1:], "HOME")
				for _, k := range cmd[1:] {
					delete(vars, k)
					delete(exported, k)
				}
			case !slices.ContainsFunc(cmd, func(w string) bool { return !shellcmd.AssignRe.MatchString(w) }): // A=1 B=2
				varsUnknown = varsUnknown || guarded
				for _, w := range cmd {
					k, v, _ := strings.Cut(w, "=")
					vars[k] = expand(v)
				}
			case cmd[0] == "exit" && !guarded:
				return wrapper{}, false // the script ends before it reaches an agent
			case cmd[0] == "." || cmd[0] == "source" || cmd[0] == "eval":
				varsUnknown = true
			case codexwrapper.IsSafeWrapperSetCommand(cmd):
				continue
			default:
				words := normalizeWrapperEnv(cmd)
				front := map[string]string{}
				i, reset := shellcmd.CommandEnvironment(words, front)
				if i < 0 {
					otherSetup = true
					continue
				}
				cmdWord := expand(words[i])
				agent := filepath.Base(cmdWord)
				if agent != "claude" && agent != agy.AgentName {
					otherSetup = true
					if slices.Contains(words[:i], "exec") {
						return wrapper{}, false // the script becomes something else here
					}
					continue
				}
				args := words[i+1:]
				if agent == agy.AgentName {
					if si != len(segs)-1 || !fixedAgyArgs(args, true) || !finalForwardedCall(strings.Join(lines, "\n"), li+1, seg.Text) {
						if !guarded && slices.Contains(words[:i], "exec") {
							return wrapper{}, false
						}
						continue
					}
				} else if !forwardsArgs(args) || !fixedClaudeArgs(args) || si > 0 && seps[si-1] == "|" || si < len(seps) && seps[si] == "|" {
					return wrapper{}, false
				}
				w := wrapper{agent: agent, env: map[string]string{}, branch: guarded,
					envUnknown: envUnknown || varsUnknown || (agent != "claude" && otherSetup) || reset || envOptions(words[:i])}
				if filepath.IsAbs(cmdWord) && !strings.ContainsAny(cmdWord, "$`") {
					w.program = cmdWord
				}
				if !reset {
					for k := range exported {
						if v, ok := vars[k]; ok {
							w.env[k] = v
						}
					}
				}
				for k, v := range front {
					w.env[k] = expand(v)
				}
				if _, setsHome := w.env["HOME"]; setsHome {
					w.envUnknown = true
				}
				for _, a := range args {
					w.args = append(w.args, expand(a))
				}
				if agent == "claude" && !guarded && !varsUnknown {
					settings := SettingsArg(w.args)
					if !strings.ContainsAny(settings, "$`") || !literalDollar && shellcmd.LiteralPath(settings, light.Home()) != "" {
						w.settings = settings
					}
				}
				return w, true
			}
		}
	}
	return wrapper{}, false
}

func envOptions(prefix []string) bool { return shellcmd.WrapperEnvOptions(prefix) }

func normalizeWrapperEnv(cmd []string) []string {
	return shellcmd.NormalizeWrapperEnv(cmd, shellcmd.AssignRe.MatchString)
}

func separators(line string, segs []shellcmd.Segment) []string {
	return codexwrapper.Separators(line, segs)
}

func logicalLines(text string) []string { return codexwrapper.LogicalLines(text) }

// scriptLauncher is where launcher name's script is when it is one on PATH, "" otherwise. The list is read first when
// it has not been since the node started.
func (s *Shell) ScriptPath(ctx context.Context, name string) string {
	if !mprobe.DefaultDiscovery.Loaded() {
		_, _ = s.List(ctx)
	}
	return mprobe.DefaultDiscovery.ScriptPath(name)
}

func (w wrapper) codexReadonlyUnsupported() bool {
	return w.branch || w.envUnknown || codexwrapper.CodexReadonlyConflict(w.args) || slices.ContainsFunc(w.args, func(arg string) bool {
		return !isScriptArgs(arg) && strings.ContainsAny(arg, "$`*?[")
	})
}

func CodexPathReadonlyUnsupported(path string) bool {
	w, ok := codexScriptWrapper(path)
	return !ok || w.codexReadonlyUnsupported()
}

// ScriptProbe is the probe of a wrapper script, read from its text: the agent, its arguments with args in
// place of the script's own, and the environment the script gives it. A value the text does not say (another
// variable, a command's output) is left out rather than passed on as written: it would go to a gateway as a key. A
// command inside a branch is not seen: which one runs, the text cannot say.
func ScriptProbe(path string, args []string) (mprobe.Probe, error) {
	return ScriptProbeIn(path, light.Home(), args)
}

func ScriptProbeIn(path, home string, args []string) (mprobe.Probe, error) {
	if home == "" {
		home = light.Home()
	}
	beforeFP := ScriptProbeFingerprint(path, home)
	head, err := ScriptHead(path)
	if err != nil {
		return mprobe.Probe{}, usagequota.ErrProbeUnseen
	}
	w, ok := parseCodexWrapper(path, head, home)
	if !ok {
		w, ok = wrapperScript(head)
	}
	if !ok || w.branch {
		return mprobe.Probe{}, usagequota.ErrProbeUnseen
	}
	agent := w.agent
	if agent == "" {
		agent = "claude"
	}
	p := mprobe.Probe{Agent: agent, Env: map[string]string{}, File: path, Program: w.program, HelperPath: w.helperPath, EnvUnknown: w.envUnknown}
	if beforeFP != "" && ScriptProbeFingerprint(path, home) == beforeFP {
		p.FileFP = beforeFP
	}
	for _, a := range w.args {
		if isScriptArgs(a) {
			p.Args = append(p.Args, args...)
		} else {
			p.Args = append(p.Args, a)
		}
	}
	if agent == "codex" {
		// AST evaluation already expanded unquoted/double-quoted $HOME and kept single-quoted/escaped values literal.
		maps.Copy(p.Env, w.env)
	} else {
		_, setsHome := w.env["HOME"]
		for k, v := range w.env {
			if v == "" || w.shown(k) != "" {
				p.Env[k] = v
			} else if !w.envUnknown && !setsHome {
				if resolved := shellcmd.LiteralPath(v, home); resolved != "" {
					p.Env[k] = resolved
				} else {
					p.EnvUnknown = true
				}
			} else {
				p.EnvUnknown = true
			}
		}
	}
	if _, ok := p.Env["HOME"]; ok {
		p.EnvUnknown = true
	}
	return p, nil
}

// ScriptText is a wrapper script for its launcher page: the path (from ~), then its first screen, anything that looks
// like a key or token masked.
func ScriptText(path, home string) (string, error) {
	head, err := ScriptHead(path)
	if err != nil {
		return "", err
	}
	return "# " + scriptShown(path, home) + "\n" + secretref.MaskFreeText(strings.TrimSpace(head)), nil
}

// scriptShown is a wrapper script's path as the apps show it: from "~" under home.
func scriptShown(path, home string) string { return codexwrapper.ScriptShown(path, home) }

var agyRemoteProjectRe = lazyre.New(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

func AgyPathPlanUnsupported(path string) bool {
	if path == "" {
		return false
	}
	head, err := ScriptHead(path)
	if err != nil {
		return err.Error() != "not a script" || !panebind.IsNativeExecutablePath(path)
	}
	w, ok := wrapperScript(head)
	if !ok || w.agent != agy.AgentName || w.branch || w.envUnknown || !forwardsArgs(w.args) || panebind.AgyPlanArgvConflict(w.args) {
		return true
	}
	return slices.ContainsFunc(w.args, func(arg string) bool {
		return !isScriptArgs(arg) && strings.ContainsAny(arg, "$`*?[")
	})
}

// ScanPath reads a single search path without consulting or populating the discovery cache.
func ScanPath(pathVar string, taken map[string]bool) ([]proto.Launcher, map[string]string, map[string]string) {
	return scanPath(pathVar, taken).result(taken)
}
