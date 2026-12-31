package launchers

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/nwverse/persona/server/internal/node/agentexec/modelswitch"
	"github.com/nwverse/persona/server/internal/node/netdiag"
	"github.com/nwverse/persona/server/internal/proto"
)

// netdiag owns proxy reachability. The launcher selects the profile and reads its settings.

// userSettingsEnv is the env of the user's settings.json, in the Claude config directory the launcher's claude uses
// (env's CLAUDE_CONFIG_DIR, else the legacy default): what Claude Code applies over the environment it starts with. nil when
// there is none.
func (n Config) userSettingsEnv(env map[string]any, configDir ...string) map[string]any {
	dir := n.defaultDir
	if len(configDir) > 0 {
		dir = configDir[0]
	}
	if d, ok := env["CLAUDE_CONFIG_DIR"].(string); ok && d != "" {
		dir = proto.ExpandHome(d, n.home)
	}
	b, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil {
		return nil
	}
	var user struct {
		Env map[string]any `json:"env"`
	}
	if json.Unmarshal(b, &user) != nil {
		return nil
	}
	return user.Env
}

// UserNoProxy is the bypass lists the user's settings env sets for l's claude, by spelling (userSettingsEnv): what
// Claude Code applies over the environment it starts with, so they come before the shell's or the node's (#6238).
func (n Config) UserNoProxy(l proto.ManagedLauncher, configDir ...string) map[string]string {
	env := map[string]any{}
	if len(configDir) == 0 {
		env["CLAUDE_CONFIG_DIR"] = modelswitch.ProviderEnv(l, "", "", false)["CLAUDE_CONFIG_DIR"]
	}
	user := n.userSettingsEnv(env, configDir...)
	out := map[string]string{}
	for _, k := range []string{"NO_PROXY", "no_proxy"} {
		if v, _ := user[k].(string); v != "" {
			out[k] = v
		}
	}
	return out
}

// DeadSettingsProxies: the proxy variables the user's settings env (settings.json of the Claude config directory the
// launcher's claude uses, which Claude Code applies over the environment it starts with) names a proxy in that does
// not answer, for a launcher's settings env that sets none of them itself, when its gateway at base answers without:
// each to be set empty there (settings env cannot unset).
func (n Config) DeadSettingsProxies(env map[string]any, base string, configDir ...string) []string {
	user := n.userSettingsEnv(env, configDir...)
	var dead []string
	for _, k := range netdiag.ProxyVars {
		if _, ours := env[k]; ours {
			continue
		}
		if v, ok := user[k].(string); ok && v != "" && !netdiag.ProxyAnswers(v) {
			dead = append(dead, k)
		}
	}
	if len(dead) == 0 || !netdiag.GatewayAnswers(base) {
		return nil
	}
	return dead
}
