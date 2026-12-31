package launchers

import (
	"context"
	"fmt"

	"github.com/nwverse/persona/server/internal/node/agentexec/codex/codexwrapper"
	"github.com/nwverse/persona/server/internal/node/agentexec/modelswitch"
	"github.com/nwverse/persona/server/internal/shellcmd"
	"mvdan.cc/sh/v3/syntax"
)

// forwardedClaudeWrapper reads a thin exec wrapper and one helper targeting Claude.
func forwardedClaudeWrapper(path, head, home string) (wrapper, bool) {
	w, ok := forwardedWrapper(path, head, home)
	if !ok || w.agent != "" && w.agent != "claude" {
		return wrapper{}, false
	}
	return w, true
}

// forwardedWrapper reads a thin exec wrapper and one helper with fixed arguments for Claude
// or Codex. The helper and its setup commands are never run.
func forwardedWrapper(path, head, home string) (wrapper, bool) {
	agent, program, helperPath, settings, env, args, envUnknown, _, ok := codexwrapper.ParseForwardedWrapper(
		path, head, home, ScriptHead, SettingsArg, ScriptMaxSize, scriptHeadSize,
	)
	if !ok {
		return wrapper{}, false
	}
	return wrapper{
		agent:      agent,
		program:    program,
		helperPath: helperPath,
		settings:   settings,
		env:        env,
		args:       args,
		envUnknown: envUnknown,
	}, true
}

func launcherQuotedParam(word *syntax.Word) string {
	return shellcmd.LauncherQuotedParam(word)
}

// CheckForwarding reports whether the probe answered separately from whether
// it forwarded the model. Only completed probes may be cached.
func CheckForwarding(ctx context.Context, name, model string, probeLauncher KeptProbe) (string, bool, error) {
	probe, err := probeLauncher(ctx, name, "--model", model) // kept and renewed with the message's other probes (#9097)
	if err != nil {
		return "", false, fmt.Errorf("launcher %q probe did not answer; refusing to start a session: %w", name, err)
	}
	agent := probe.Agent
	err = modelswitch.ForwardedModel(probe.Agent, probe.Args, model)
	return agent, true, err
}
