package assistant

import (
	"context"
	"encoding/json"
	"os"
	"strings"

	"github.com/nwverse/persona/server/internal/node/agentexec/modelswitch"
)

// CompactSettings adds the launcher's overrides to the merged settings.
type CompactSettings struct {
	env                   []string
	direct, toolSearchOff bool
}

func NewCompactSettings(env []string, toolSearchOff, direct bool) CompactSettings {
	return CompactSettings{env: env, toolSearchOff: toolSearchOff, direct: direct}
}

func section(doc map[string]any, key string) map[string]any {
	m, _ := doc[key].(map[string]any)
	if m == nil {
		m = map[string]any{}
		doc[key] = m
	}
	return m
}

var disabledDevelopmentPlugins = []string{
	"feature-dev@claude-plugins-official", "frontend-design@claude-plugins-official",
	"mattpocock-skills@claude-plugins-official", "gopls-lsp@claude-plugins-official",
	"context7@claude-plugins-official", "claude-hud@claude-hud",
}

var disabledDevelopmentSkills = []string{
	"design", "doctor", "plugin-authoring", "ui-ux-pro-max",
}

func (c CompactSettings) Apply(doc map[string]any, proxy, upper, lower string) {
	env := section(doc, "env")
	for _, kv := range c.env {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	if c.toolSearchOff { // the endpoint refused tool search: over the provider's, the launcher's and the user's (#10365)
		env[toolSearchEnvName] = "false"
	}
	if proxy != "" {
		env["ANTHROPIC_BASE_URL"] = proxy
		// The refresh replays only requests that declare a one-hour cache (cachewarm.Replay). Claude Code declares
		// one only for a subscriber or with this switch; on an API key or a gateway it sends a bare five-minute
		// ephemeral marker, so nothing was ever retained to refresh.
		env[PromptCaching1hEnv] = "1"
		if upper == "" && lower == "" {
			upper, lower = modelswitch.AddNoProxy(loopbackNoProxyBase, func(k string) string {
				if v, ok := env[k]; ok {
					switch v := v.(type) {
					case string:
						return v
					case float64, bool:
						b, _ := json.Marshal(v)
						return string(b)
					}
					return ""
				}
				return os.Getenv(k)
			})
		}
		env["NO_PROXY"] = upper
		env["no_proxy"] = lower
	}

	// Keep the assistant's project/user instructions, data skills and auto-memory. Only the development workflows and
	// providers it does not use are hidden; bundled-skill and per-skill switches preserve explicitly enabled integrations.
	if !c.direct {
		env["CLAUDE_CODE_DISABLE_BUNDLED_SKILLS"] = "1"
	}
	plugins := section(doc, "enabledPlugins")
	for _, name := range disabledDevelopmentPlugins {
		plugins[name] = false
	}
	overrides := section(doc, "skillOverrides")
	if !c.direct {
		for _, name := range disabledDevelopmentSkills {
			overrides[name] = "off"
		}
	}
}

// CompactMemoryOff checks the attested session before consulting local settings.
// Inbox and visitor starts never consult the owner's memory configuration.
func CompactMemoryOff(origin string, visitor bool, cwd string, localOff func(context.Context, string) bool) bool {
	return origin == modelswitch.OriginInbox || visitor || localOff(context.Background(), cwd)
}

// SetCompactMemory runs after profile setup. An isolated start must not
// inherit the owner's memory directory, even from explicit launcher settings.
func SetCompactMemory(doc map[string]any, isolated bool, dir string) {
	if isolated {
		delete(doc, "autoMemoryDirectory")
		section(doc, "env")["CLAUDE_CODE_DISABLE_AUTO_MEMORY"] = "1"
	} else if dir != "" {
		doc["autoMemoryDirectory"] = dir
	}
}
