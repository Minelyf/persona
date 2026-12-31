package launchers

import (
	"context"
	"fmt"
	"runtime"
	"strings"

	"github.com/nwverse/persona/server/internal/node/agentexec/termhost/hostproc"
	nodeassistant "github.com/nwverse/persona/server/internal/node/assistant"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/secretref"
	"github.com/nwverse/persona/server/internal/shellcmd"
)

// launcherDefinition is a ~/.zshrc launcher's function body (a wrapper script's text, pathlaunchers.go), for its page
// in "Settings › Model", with anything that looks like a key or token replaced by •••.
func (n Config) Definition(ctx context.Context, name string) (string, error) {
	if proto.IsExternalLauncher(name) {
		return "", nodeassistant.ExternalRefusal(ctx, "adapter_probe_unsupported")
	}
	if !shellcmd.NameRe.MatchString(name) {
		return "", fmt.Errorf("invalid launcher %q", name)
	}
	if path := n.shell.ScriptPath(ctx, name); path != "" {
		return ScriptText(path, n.home)
	}
	script := "whence -f " + name + " 2>/dev/null || type " + name
	if runtime.GOOS == "windows" {
		script = "(Get-Command -Name " + hostproc.PowerShellQuote(name) + " -ErrorAction Stop).Definition"
	}
	out, err := n.shell.output(ctx, script)
	if err != nil && len(out) == 0 {
		return "", fmt.Errorf("no launcher %s on this machine", name)
	}
	return secretref.MaskFreeText(strings.TrimSpace(string(out))), nil
}
