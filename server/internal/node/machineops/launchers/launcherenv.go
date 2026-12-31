package launchers

import (
	"context"
	"encoding/json"

	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/node/agentexec/modelswitch"
	"github.com/nwverse/persona/server/internal/node/sessionexec"
	"github.com/nwverse/persona/server/internal/rpc"
)

func (n Config) ClaudeModelArg(launcher, model string) string {
	if l, ok := n.managed.Launcher(launcher); ok {
		return modelswitch.ProviderModelArg(l, model)
	}
	return model
}

func (n Config) ResolveClaudeModelArg(ctx context.Context, launcher, model string) (string, error) {
	if model == "" {
		return "", nil
	}
	resolved := n.ClaudeModelArg(launcher, model)
	if resolved != "" || modelswitch.IsDefaultAlias(model) {
		return resolved, nil
	}
	if l, ok := n.managed.Launcher(launcher); ok && modelswitch.MatchesManagedDefault(l, model) {
		return "", nil
	}
	data, _ := json.Marshal(map[string]any{"model": model, "launcher": launcher, "retryable": false, "delivered": sessionexec.DeliveredNone})
	return "", &rpc.Error{Code: "assistant_model_unresolved", Message: i18n.T(i18n.From(ctx), "rpc-errors.assistant_model_unresolved", i18n.Args{"model": model, "launcher": launcher}), Data: data}
}
