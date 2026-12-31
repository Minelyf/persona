package launchers

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"runtime"

	"github.com/nwverse/persona/server/internal/node/agentexec/claude"
	"github.com/nwverse/persona/server/internal/osproc"
)

func ClaudePowerShellSettings(ctx context.Context, dir, settings, cwd, home string) (string, error) {
	if runtime.GOOS != "windows" {
		return settings, nil
	}
	if dir == "" {
		return "", errors.New("Claude PowerShell policy requires the node data directory")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	pwsh, err := osproc.PersonaPowerShell()
	if err != nil {
		return "", err
	}
	merged := map[string]any{}
	if settings != "" {
		merged, err = ReadSettings(settings, cwd, home)
		if err != nil {
			return "", errors.New("cannot read Claude session settings for the PowerShell policy")
		}
		if merged == nil {
			merged = map[string]any{}
		}
	}
	doc := make(map[string]json.RawMessage, len(merged))
	for key, value := range merged {
		encoded, err := json.Marshal(value)
		if err != nil {
			return "", err
		}
		doc[key] = encoded
	}
	if err := claude.ApplyPowerShellSettingsPolicy(doc, pwsh); err != nil {
		return "", err
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return "", err
	}
	return WriteModelSettings(dir, "powershell-tools", raw)
}

func claudePowerShellArgs(ctx context.Context, dir string, argv []string) ([]string, error) {
	if runtime.GOOS != "windows" {
		return argv, nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	home, _ := os.UserHomeDir()
	path, err := ClaudePowerShellSettings(ctx, dir, SettingsArg(argv), cwd, home)
	if err != nil {
		return nil, err
	}
	return claude.RewriteSettingsArgs(argv, path)
}
