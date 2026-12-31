package launchers

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/modelhttp"
	"github.com/nwverse/persona/server/internal/modelhttp/sourceproxy"
	"github.com/nwverse/persona/server/internal/node/agentexec"
	"github.com/nwverse/persona/server/internal/node/agentexec/agy"
	"github.com/nwverse/persona/server/internal/node/agentexec/codex/codexstart"
	"github.com/nwverse/persona/server/internal/node/agentexec/cursor"
	"github.com/nwverse/persona/server/internal/node/agentexec/modelswitch"
	"github.com/nwverse/persona/server/internal/node/agentexec/termhost/hostproc"
	nodeassistant "github.com/nwverse/persona/server/internal/node/assistant"
	mprobe "github.com/nwverse/persona/server/internal/node/machineops/probe"
	"github.com/nwverse/persona/server/internal/osproc"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/shellcmd"
	"github.com/nwverse/persona/server/internal/textfmt"
)

// CheckSettings writes a disposable, hooks-disabled profile for the local check.
func (n Config) CheckSettings(ctx context.Context, name, dir string, turn AssistantCheck) (string, proto.LauncherCheck) {
	ours := filepath.Join(dir, "check-settings.json")
	if err := os.WriteFile(ours, []byte(`{"disableAllHooks":true,"verbose":false}`), 0600); err != nil {
		return "", proto.LauncherCheck{Error: err.Error()}
	}
	settings, err := turn.withSettings(n.ClaudeSettings(ctx, name, ours, dir, turn.profile()...), dir, n.home)
	if err != nil {
		return "", proto.LauncherCheck{Agent: "claude", Error: err.Error()}
	}
	return settings, proto.LauncherCheck{}
}

// RunCheck runs the one-turn probe under a bounded login shell. A CLI that
// rejects --no-session-persistence gets one retry without that flag.
func (n Config) RunCheck(ctx context.Context, name, agent, requested, dir, prompt, settings, command string, turn AssistantCheck, shell func(context.Context, string) *exec.Cmd) proto.LauncherCheck {
	model := requested
	argv := agentexec.CheckArgs(agentexec.Family(agent), prompt, hostproc.LocalShellQuote)
	before, noSave, after := argv.Before, argv.NoSave, argv.After
	if agent == "claude" {
		model = n.ClaudeModelArg(name, model) // what a start of it passes (#10365)
	}
	if model != "" {
		after += " --model " + hostproc.LocalShellQuote(model)
	}
	// A shell alias can override --model. Only the model reported by the CLI can settle its quota.
	if agent == "agy" && model != "" {
		after += " --output-format stream-json"
	}

	after += turn.args
	if agent == "claude" {
		after += " --settings " + hostproc.LocalShellQuote(settings)
	}
	checkTimeout := CheckDeadline(ctx)
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()

	run := func(flag string) (string, error) {
		line := command + before + flag + after
		if runtime.GOOS != "windows" {
			line += " </dev/null"
		}
		line = hostproc.LocalDirectoryCommand(dir, line, hostproc.LocalShellQuote)
		if agent == "codex" && os.Getenv(modelhttp.SourceHostsEnv) != "" {
			line = codexstart.CodexShell(line, "")
		}
		cmd := shell(ctx, line)
		cmd.Env = turn.env
		if agent == "codex" || agent == "agy" {
			cmd.Env = append(cmd.Environ(), modelswitch.ModelSourceEnvironment(sourceproxy.BackgroundSource("launcher.check"), n.bin)...)
		} // nil (the node's own) but for an assistant turn

		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	start := time.Now()
	flag := ""
	if noSave != "" {
		flag = " " + noSave
	}
	text, err := run(flag)
	if err != nil && ctx.Err() == nil && flag != "" && strings.Contains(text, noSave) {
		// A CLI too old for the flag, or a compatible one without it, refuses it before doing anything: run without.
		start = time.Now()
		text, err = run("")
	}
	res := proto.LauncherCheck{Agent: agent, Millis: int(time.Since(start).Milliseconds()), AssistantTurn: turn.on}
	return CommandResult(ctx, res, checkTimeout, model, requested, text, err, n.LocalLauncher(name))
}

// cursorStatusTimeout bounds the zero-token `cursor-agent status` login pre-check.
var cursorStatusTimeout = 5 * time.Second

// CursorNativeNotLoggedIn runs `cursor-agent status` to check local sign-in state without spending tokens.
// Only explicit signed-out output returns true; missing binary, timeout, or ambiguous output fail open (false).
func (n Config) CursorNativeNotLoggedIn(ctx context.Context) bool {
	if strings.TrimSpace(os.Getenv("CURSOR_API_KEY")) != "" {
		return false
	}
	bin, err := exec.LookPath(agentexec.CursorProgram)
	if err != nil {
		return false
	}
	statusCtx, cancel := context.WithTimeout(ctx, cursorStatusTimeout)
	defer cancel()
	cmd := exec.CommandContext(statusCtx, bin, "status")
	if n.home != "" {
		cmd.Env = append(os.Environ(), "HOME="+n.home)
	}
	out, err := osproc.NewOneShot(cmd).CombinedOutput()
	if statusCtx.Err() != nil {
		return false
	}
	text := strings.ToLower(textfmt.StripTerminalEscapes(string(out)))
	// Explicit signed-in signals take precedence.
	if strings.Contains(text, "logged in as") ||
		strings.Contains(text, "signed in as") ||
		strings.Contains(text, "authenticated as") {
		return false
	}
	// Only short-circuit when output clearly indicates signed-out state.
	if strings.Contains(text, "not logged in") ||
		strings.Contains(text, "not signed in") ||
		strings.Contains(text, "not authenticated") ||
		strings.Contains(text, "authentication required") ||
		strings.Contains(text, "cursor-agent login") ||
		strings.Contains(text, "agent login") ||
		strings.Contains(text, "please log in") {
		return true
	}
	_ = err
	return false
}

// cursorACPHealthCheck performs a zero-session `cursor-agent acp` initialize handshake and closes immediately.
// Returns handled=false when ACP is unavailable (e.g. older cursor-agent without `acp` subcommand) so the caller
// can fall back to `-p --trust` with artifact cleanup.
func (n Config) CursorACPHealthCheck(ctx context.Context, dir, model, version string) (proto.LauncherCheck, bool) {
	checkCtx, cancel := context.WithTimeout(ctx, CheckDeadline(ctx))
	defer cancel()
	start := time.Now()
	extraEnv := map[string]string{}
	if n.home != "" {
		extraEnv["HOME"] = n.home
	}
	proc, initRes, err := cursor.EStartCursorACPProc(checkCtx, dir, model, version, extraEnv, nil, nil, nil)
	millis := int(time.Since(start).Milliseconds())
	if err != nil {
		if errors.Is(err, cursor.EErrCursorACPAuthRequired) {
			return proto.LauncherCheck{
				OK:          false,
				Agent:       "cursor",
				NotLoggedIn: true,
				Millis:      millis,
				Error:       "not logged in",
			}, true
		}
		if errors.Is(err, cursor.EErrCursorACPUnavailable) {
			return proto.LauncherCheck{}, false
		}
		return proto.LauncherCheck{
			OK:     false,
			Agent:  "cursor",
			Millis: millis,
			Error:  CheckOutput(err.Error()),
		}, true
	}
	proc.Close()
	answer := strings.TrimSpace(strings.TrimSpace(initRes.AgentInfo.Name) + " " + strings.TrimSpace(initRes.AgentInfo.Version))
	if answer == "" {
		answer = "acp"
	}
	return proto.LauncherCheck{
		OK:     true,
		Agent:  "cursor",
		Millis: millis,
		Answer: textfmt.ClipText(answer, 200),
	}, true
}

// RemoveCursorCheckArtifacts removes ~/.cursor/chats/<md5(cwd)> and ~/.cursor/projects/<slug> leftovers
// produced by a fallback `cursor-agent -p --trust` health check in temp directory dir.
func (n Config) RemoveCursorCheckArtifacts(dir string) {
	if dir == "" {
		return
	}
	cursorDir := strings.TrimSpace(os.Getenv("CURSOR_CONFIG_DIR"))
	if cursorDir == "" {
		if n.home == "" {
			return
		}
		cursorDir = filepath.Join(n.home, ".cursor")
	}
	dirs := []string{dir}
	if real, err := filepath.EvalSymlinks(dir); err == nil && real != "" && real != dir {
		dirs = append(dirs, real)
	}
	for _, d := range dirs {
		sum := md5.Sum([]byte(d))
		_ = os.RemoveAll(filepath.Join(cursorDir, "chats", hex.EncodeToString(sum[:])))
		slug := nonAlnum.ReplaceAllString(d, "-")
		_ = os.RemoveAll(filepath.Join(cursorDir, "projects", slug))
		if trimmed := strings.TrimLeft(slug, "-"); trimmed != "" && trimmed != slug {
			_ = os.RemoveAll(filepath.Join(cursorDir, "projects", trimmed))
		}
	}
}

func (n Config) AgyNativeNotLoggedIn(platform string) bool {
	cachedBin, _, snapshotOK, list, scripts, agyEnvs := mprobe.DefaultDiscovery.AgySnapshot()
	return agy.NativeNotLoggedIn(n.home, cachedBin, snapshotOK && agy.NativeLauncherSnapshotVerified(list, scripts, agyEnvs), platform, agy.KeychainStampFn)
}

// RemoteCheck reports the availability of a wrapper whose catalog is the
// only supported readiness probe.
func RemoteCheck(start time.Time, res proto.LauncherModels, err error) proto.LauncherCheck {
	check := proto.LauncherCheck{Agent: "agy", Millis: int(time.Since(start).Milliseconds())}
	switch {
	case err != nil:
		check.Error = CheckOutput(err.Error())
	case len(res.Models) == 0:
		check.Error = "no models listed"
	default:
		check.OK = true
	}
	return check
}

// CheckNativeLogin skips checks for profiles that carry their own credentials.
func (n Config) CheckNativeLogin(name string, assistantTurn bool) bool {
	_, managed := n.managed.Launcher(name)
	return !assistantTurn && !managed
}

// CodexLoginAuthoritative reports whether this provider uses Codex login.
func (n Config) CodexLoginAuthoritative(home string) bool {
	config, err := modelhttp.CodexConfig([]string{"codex"}, []string{"HOME=" + n.home, "CODEX_HOME=" + home}, n.home, n.home)
	provider, _ := config["model_provider"].(string)
	providers, _ := config["model_providers"].(map[string]any)
	selected, _ := providers[provider].(map[string]any)
	return err == nil && (provider == "" || provider == "openai" || selected["requires_openai_auth"] == true)
}

// ValidName accepts shell commands and managed Antigravity profile identifiers.
func ValidName(name string) bool {
	return shellcmd.NameRe.MatchString(name) || proto.ValidAgyProfileLauncher(name)
}

// ValidateCheck applies the same input rules before either a shell or runtime check.
func ValidateCheck(ctx context.Context, name, model string, runtimeKnown bool) proto.LauncherCheck {
	if proto.IsExternalLauncher(name) {
		return proto.LauncherCheck{Agent: "claude", Error: nodeassistant.ExternalRefusal(ctx, "adapter_probe_unsupported").Error()}
	}
	if model != "" && !proto.ValidModelID(model) {
		return proto.LauncherCheck{Error: "invalid model"}
	}
	if name != "claude" && !ValidName(name) && !runtimeKnown {
		return proto.LauncherCheck{Error: fmt.Sprintf("invalid launcher %q", name)}
	}
	return proto.LauncherCheck{}
}
