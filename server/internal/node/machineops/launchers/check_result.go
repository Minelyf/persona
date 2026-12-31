package launchers

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/compat"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/lazyre"
	"github.com/nwverse/persona/server/internal/node/agentexec/agy"
	"github.com/nwverse/persona/server/internal/node/agentexec/modelpool"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/secretref"
	"github.com/nwverse/persona/server/internal/textfmt"
)

// CheckDir starts the name of the temp directory a check runs in; Claude Code names the projects directory it
// keeps for it after it, which is how the session list tells a check's leftovers from the user's sessions.
const CheckDir = "persona-check-"

// CheckTimeout bounds Settings › Models' "Test": no answer by then is a failure. A request through a shared
// gateway queues behind the account's other traffic; 150 seconds outlasts the queue of a health round burst
// (2026-11-13: 90 seconds did not). A caller-supplied deadline (tests, upstream request timeouts) tightens it.
const CheckTimeout = 150 * time.Second

// CheckDeadline is the shorter of the default bound and the parent context's remaining deadline.
func CheckDeadline(ctx context.Context) time.Duration {
	if dl, ok := ctx.Deadline(); ok {
		if remaining := time.Until(dl); remaining > 0 && remaining < CheckTimeout {
			return remaining
		}
	}
	return CheckTimeout
}

// CheckResult interprets the final CLI status and the model actually used by a local launcher.
func CheckResult(ctx context.Context, res proto.LauncherCheck, name, requested string, local bool) proto.LauncherCheck {
	res.FailOnCLIError()
	// A local launcher's script may name a model of its own over the one asked for: only the answer tells.
	if res.OK && requested != "" && res.Model != "" && local && !ranModel(res.Model, requested) {
		res.OK = false
		res.Error = i18n.T(i18n.From(ctx), "node-assistant-start.local_model_pinned",
			i18n.Args{"launcher": name, "model": requested, "actual": res.Model})
	}
	return res
}

// ranModel reports whether reported, the model that answered, is the one asked for: the same id, a dated release of it,
// or for a tier alias one of that family. best, opusplan, default and inherit name no one model.
func ranModel(reported, asked string) bool {
	reported, asked = proto.TrimModelWindow(reported), proto.TrimModelWindow(asked)
	switch alias := strings.ToLower(asked); alias {
	case "best", "opusplan", "default", "inherit":
		return true
	case "opus", "sonnet", "haiku", "fable":
		// A gateway may answer an alias with another vendor's model, which names no family to compare.
		low := strings.ToLower(reported)
		return strings.Contains(low, alias) || !strings.Contains(low, "claude")
	}
	if i := strings.LastIndexByte(reported, '-'); i > 0 && len(reported)-i == 9 && strings.Trim(reported[i+1:], "0123456789") == "" {
		if proto.SameLauncherModel(reported[:i], asked) {
			return true
		}
	}
	return proto.SameLauncherModel(reported, asked)
}

// CommandResult reads a shell check's output, including a partial answer on timeout.
func CommandResult(ctx context.Context, res proto.LauncherCheck, checkTimeout time.Duration, model, requested, text string, err error, local bool) proto.LauncherCheck {
	if ctx.Err() != nil {
		// What it printed before the time ran out usually names the cause (an upstream 401 or 402, a proxy that
		// refuses, a host that does not resolve); with nothing printed, how the command ended (#5951).
		res.Error = fmt.Sprintf("%d 秒内没有回答", int(checkTimeout.Seconds()))
		if tail := CheckOutput(text); tail != "" {
			res.Error += "；最后的输出：" + tail
		} else if err != nil {
			res.Error += "；" + textfmt.ClipText(RedactCheck(err.Error()), 200)
		}
		return res
	}
	if res.Agent == "claude" {
		if r, ok := modelpool.ParseClaudeResult(text); ok {
			isError := r.IsError()
			res.Model, res.Answer = r.Model(), textfmt.ClipText(textfmt.StripTerminalEscapes(r.Result()), 200)
			if local { // any model of the run may be the one asked for
				res.Model = r.Answered(requested, func(m string) bool { return ranModel(m, requested) })
			}
			if res.AssistantTurn && r.Subtype() == "error_max_turns" {
				// The model answered with a tool call, which the one turn allowed did not run: the request went through.
				isError, res.Answer = false, ""
			}
			if isError {
				res.Error = textfmt.ClipText(RedactCheck(textfmt.LauncherErrorSummary(r.Result(), 400)), 400)
				res.Answer = textfmt.ClipText(RedactCheck(textfmt.StripTerminalEscapes(r.Result())), 200) // masked before the cut: half a key is not seen as one
				// A result that is only its kind (error_during_execution…) says nothing of why; what claude printed
				// besides its result line often does.
				if r.Bare() {
					if tail := CheckOutput(withoutResultLines(text)); tail != "" {
						res.Error += "；" + tail
					}
				}
			} else {
				res.OK = true
			}
			if r.Millis() > 0 {
				res.Millis = r.Millis()
			}
			return res
		}
	} else if res.Agent == agy.AgentName && model != "" {
		out := modelpool.ParseAgyStreamOutput(text)
		res.Model = out.Model()
		if err == nil && out.HasResult() && out.Status() == "SUCCESS" && strings.TrimSpace(out.Response()) != "" {
			res.OK, res.Answer = true, textfmt.ClipText(textfmt.StripTerminalEscapes(out.Response()), 200)
			return res
		}
		if out.ErrMsg() != "" {
			text = out.ErrMsg()
		}
	} else if err == nil && text != "" {
		lines := strings.Split(textfmt.StripTerminalEscapes(text), "\n")
		res.OK, res.Answer = true, textfmt.ClipText(lines[len(lines)-1], 200)
		return res
	}
	res.Error = CheckOutput(text)
	if res.Error == "" && err != nil {
		res.Error = textfmt.ClipText(RedactCheck(err.Error()), 400)
	}
	return res
}

// CheckOutput is what a check printed, as its error says it: terminal escapes and the shell's startup noise gone, keys,
// URLs and IPs redacted (the escapes around an address are stripped first, so one a prompt wrapped still matches), and
// the result summarized to its error line.
func CheckOutput(text string) string {
	return textfmt.LauncherErrorSummary(RedactCheck(textfmt.StripTerminalEscapes(text)), 400)
}

var (
	checkURL = lazyre.New(`(?i)\b[a-z][a-z0-9+.-]*://[^\s"'<>]+`)
	checkIP  = lazyre.New(`\b\d{1,3}(\.\d{1,3}){3}(:\d+)?\b`)
)

// RedactCheck keeps keys, gateway URLs and addresses out of a check's error (it is shown and may be logged).
func RedactCheck(s string) string {
	return checkIP.ReplaceAllString(checkURL.ReplaceAllString(secretref.MaskFreeText(s), "<url>"), "<ip>")
}

// withoutResultLines is what claude printed besides its JSON result.
func withoutResultLines(text string) string {
	var keep []string
	for _, l := range strings.Split(text, "\n") {
		if !strings.Contains(l, `"is_error"`) {
			keep = append(keep, l)
		}
	}
	return strings.TrimSpace(strings.Join(keep, "\n"))
}

var nonAlnum = lazyre.New(`[^A-Za-z0-9]`)

// RemoveCheckProject removes the projects directory Claude Code keeps for the check's temp directory dir: it makes one
// (holding an empty memory directory) even under --no-session-persistence, and a claude without the flag writes the
// transcript there. The name is the encoded path of dir (as assistantProject encodes), so only that one goes; on macOS
// Claude Code encodes the resolved path while MkdirTemp returns the symlinked one (/var → /private/var), so both names go.
func RemoveCheckProject(dir string, projects []string) {
	names := []string{nonAlnum.ReplaceAllString(dir, "-")}
	if real, err := filepath.EvalSymlinks(dir); err == nil && real != dir {
		names = append(names, nonAlnum.ReplaceAllString(real, "-"))
	}
	for _, p := range projects {
		for _, name := range names {
			_ = os.RemoveAll(filepath.Join(p, name))
		}
	}
}

// IsCheckDir: dir is the temp directory a launcher check runs in ("<temp parent>/persona-check-<digits>", or
// an older node's prefix), or "" (unknown).
func IsCheckDir(dir string) bool {
	for _, prefix := range []string{CheckDir, compat.LauncherCheckDir} {
		i := strings.LastIndex(dir, "/"+prefix)
		if i < 0 {
			continue
		}
		digits := dir[i+1+len(prefix):]
		if digits != "" && strings.Trim(digits, "0123456789") == "" {
			return true
		}
	}
	return false
}
