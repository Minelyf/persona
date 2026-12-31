package launchers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"

	"github.com/nwverse/persona/server/internal/compat"
	"github.com/nwverse/persona/server/internal/identity"
	"github.com/nwverse/persona/server/internal/node/agentexec/modelpool"
	"github.com/nwverse/persona/server/internal/node/agentexec/modelswitch"
	nodeassistant "github.com/nwverse/persona/server/internal/node/assistant"
	"github.com/nwverse/persona/server/internal/osproc"
)

// The readiness probe's check ("Try it", docs/assistant/onboarding.md "Main-chat readiness") asks launchers.check with
// assistant_turn: a Claude Code launcher then runs the one-word check as the assistant runs a turn of the conversation
// (assistant_start.go), so the check meets what the chat meets. The plain check said the launcher's default model
// answered in the login shell's profile, with no tools, while the chat ran another model in its own profile with
// Persona's tools and tool search, and failed (#10365). It keeps what makes it a check: the one-word prompt, one turn, nothing saved, no
// hooks, an empty directory. Settings › Models' "Test" and the launcher health checks never ask for it.

// AssistantCheck is what an assistant-turn check of a Claude Code launcher adds to the plain one (the zero value: the
// plain check).
type AssistantCheck struct {
	on         bool
	args       string   // after --model: the effort and Persona's MCP server with the chat's tool flags, quoted
	env        []string // the process's environment
	configDir  string   // CLAUDE_CONFIG_DIR, "" for Claude Code's default
	configPath string   // the profile's directory, for the managed settings merge
	// toolSearchOff: the start would write ENABLE_TOOL_SEARCH=false into its settings (toolSearchStart.forceOff), over
	// the provider's and the launcher's own value; withSettings does the same to the check's.
	toolSearchOff bool
	done          func()
}

func NewAssistantCheck(effort, configDir, configPath string, flags []string) (AssistantCheck, error) {
	c := AssistantCheck{on: true, configDir: configDir, configPath: configPath}
	if modelpool.IsClaudeEffort(effort) {
		c.args = modelpool.ModeFlags("", effort)
	}
	flags, cleanup, err := nodeassistant.CLIMCPFlags(personaMCPOnly(flags))
	if err != nil {
		return AssistantCheck{}, err
	}
	c.done = cleanup
	for _, f := range flags {
		c.args += " " + osproc.ShellQuote(f)
	}
	return c, nil
}

// WithToolSearch uses the chat's decision for the requested model, before provider alias expansion.
func (c AssistantCheck) WithToolSearch(launcher, model string, profileEnv []string, decide func(launcher, model string) (string, bool)) AssistantCheck {
	value, forceOff := decide(launcher, model)
	env := []string{"PERSONA_ASSISTANT=1"}
	if value != "" {
		env = append(env, nodeassistant.ToolSearchEnv+"="+value)
	}
	c.toolSearchOff = forceOff
	c.env = identity.Environment(modelswitch.WithoutEnv(profileEnv, []string{nodeassistant.ToolSearchEnv}), env...)
	return c
}

// withSettings is the check's --settings (path, what claudeSettings gave) as the start's are: with tool search forced
// off, ENABLE_TOOL_SEARCH=false over the env the provider or the launcher merged in (assistantCompactionSettings does
// the same), else path. The copy goes in the check's directory (dir), which goes with it.
func (c AssistantCheck) withSettings(path, dir, home string) (string, error) {
	if !c.toolSearchOff {
		return path, nil
	}
	s, err := ReadSettings(path, dir, home)
	if err != nil {
		return "", err
	}
	env, _ := s["env"].(map[string]any)
	if env == nil {
		env = map[string]any{}
	}
	env[nodeassistant.ToolSearchEnv] = "false"
	s["env"] = env
	b, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	out := filepath.Join(dir, "check-settings-tools.json")
	return out, os.WriteFile(out, b, 0o600)
}

// personaMCPOnly narrows a conversation's MCP and tool flags to Persona's own server,
// with --strict-mcp-config: the extensions' servers may be slow to start or act as they start, which a check must not
// wait for or set off. The tool flags stay the chat's.
func personaMCPOnly(flags []string) []string {
	out := slices.Clone(flags)
	if i := slices.Index(out, "--mcp-config"); i >= 0 && i+1 < len(out) {
		var cfg struct {
			Servers map[string]json.RawMessage `json:"mcpServers"`
		}
		if json.Unmarshal([]byte(out[i+1]), &cfg) == nil {
			for name := range cfg.Servers {
				if !compat.IsMCPServer(name) {
					delete(cfg.Servers, name)
				}
			}
			if b, err := json.Marshal(map[string]any{"mcpServers": cfg.Servers}); err == nil {
				out[i+1] = string(b)
			}
		}
	}
	if !slices.Contains(out, "--strict-mcp-config") {
		out = append(out, "--strict-mcp-config")
	}
	return out
}

// profile is the profile claudeSettings merges a managed launcher's settings for: none for the plain check.
func (c AssistantCheck) profile() []string {
	if !c.on {
		return nil
	}
	return []string{c.configPath}
}

func (c AssistantCheck) Cleanup() {
	if c.done != nil {
		c.done()
	}
}

func (c AssistantCheck) ProfileDir() string { return c.configDir }
