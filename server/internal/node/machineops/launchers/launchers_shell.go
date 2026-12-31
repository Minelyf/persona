package launchers

import (
	"context"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/nwverse/persona/server/internal/node/agentexec"
	"github.com/nwverse/persona/server/internal/osproc"
)

// The login shell is bash on many Linux machines (no zsh at all, or a login shell left at bash): ListScript then
// prints `alias -p` (bash has no zsh's (z) and (Q) to split the words itself, and bash 3.2 on macOS no BASH_ALIASES),
// marked by bashAliasMark, and bashAliases turns it into the records zsh prints, so the same parsers read both.
const bashAliasMark = "\x02"

// launcherShell is the shell the launchers are listed and started in (loginShellProgram) and the rc file that defines
// them there, for the group titles in Settings › Model providers: zsh reads ~/.zshrc; bash run interactively (`bash -ic`,
// also Git Bash on Windows) reads ~/.bashrc, and as a login shell on macOS (`bash -lic`, shellFlag) ~/.bash_profile.
func ShellInfo(program, bashFlag string) (shell, rcFile string) {
	if runtime.GOOS == "windows" {
		return "pwsh", "$PROFILE"
	}
	if strings.TrimSuffix(filepath.Base(program), ".exe") == "zsh" {
		return "zsh", "~/.zshrc"
	}
	return "bash", BashRCFile(bashFlag)
}

// BashRCFile is the file bash started with flag reads the launchers from.
func BashRCFile(flag string) string {
	if strings.Contains(flag, "l") {
		return "~/.bash_profile"
	}
	return "~/.bashrc"
}

// bashAliases is `alias -p` (`alias name='value'`, one a line) as zsh's records: name US word US … RS, the words of
// the value split and unquoted the way the shell would, separators (; && || | &) words of their own.
func bashAliases(out string) string {
	var b strings.Builder
	for _, line := range strings.Split(out, "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "alias ")
		if !ok {
			continue
		}
		rest = strings.TrimPrefix(rest, "-- ")
		name, value, ok := strings.Cut(rest, "=")
		if !ok || name == "" {
			continue
		}
		raw := osproc.ShellWords(value)
		if len(raw) != 1 {
			continue
		}
		b.WriteString(name)
		b.WriteByte('\x1f')
		for _, w := range osproc.ShellWords(raw[0]) {
			b.WriteString(w)
			b.WriteByte('\x1f')
		}
		b.WriteByte('\x1e')
	}
	return b.String()
}

type launcherPurposeKey struct{}

// WithPurpose attaches a recognized launchers.check / launchers.models
// purpose to ctx as the unified agentexec.LaunchPurpose. An unknown wire token
// leaves ctx unchanged, so the caller's default route applies.
func WithPurpose(ctx context.Context, purpose string) context.Context {
	p, ok := agentexec.ParsePurposeWire(purpose)
	if !ok {
		return ctx
	}
	return context.WithValue(ctx, launcherPurposeKey{}, p)
}

func Purpose(ctx context.Context) agentexec.LaunchPurpose {
	purpose, _ := ctx.Value(launcherPurposeKey{}).(agentexec.LaunchPurpose)
	return purpose
}

func AssistantPurpose(ctx context.Context) bool {
	return Purpose(ctx) == agentexec.HostedAssistant
}

func ModelRunPurpose(ctx context.Context) bool {
	return Purpose(ctx) == agentexec.ModelInvocation
}
