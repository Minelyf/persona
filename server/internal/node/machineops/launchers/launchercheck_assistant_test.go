package launchers

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A fake claude that writes what it was started with (the environment the assistant sets, one argument a line, its
// --settings file) into the home directory, then answers RESULT_LINE (a claude -p JSON line).
const checkRecorder = `printf 'ENABLE_TOOL_SEARCH=%s\nPERSONA_ASSISTANT=%s\nCLAUDE_CONFIG_DIR=%s\n' "${ENABLE_TOOL_SEARCH-unset}" "$PERSONA_ASSISTANT" "${CLAUDE_CONFIG_DIR-unset}" > "$HOME/check-env"
: > "$HOME/check-args"
prev=""
for a in "$@"; do
  printf '%s\n' "$a" >> "$HOME/check-args"
  [ "$prev" = --settings ] && cp "$a" "$HOME/check-settings"
  prev=$a
done
printf '%s\n' "$RESULT_LINE"
`

const resultOK = `{"type":"result","subtype":"success","is_error":false,"result":"ok","modelUsage":{"opus":{}}}`

// recorded is what the fake claude was started with: its environment's three values and its arguments.
func recorded(t *testing.T, home string) (map[string]string, []string) {
	t.Helper()
	env := map[string]string{}
	b, err := os.ReadFile(filepath.Join(home, "check-env"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		k, v, _ := strings.Cut(line, "=")
		env[k] = v
	}
	b, err = os.ReadFile(filepath.Join(home, "check-args"))
	if err != nil {
		t.Fatal(err)
	}
	return env, strings.Split(strings.TrimRight(string(b), "\n"), "\n")
}

// The check's tool search is the assistant start's decision for the launcher and model (WithToolSearch): none
// leaves Claude Code to decide.
func TestLauncherCheckAssistantTurnToolSearch(t *testing.T) {
	home := repairHome(t, checkRecorder)
	t.Setenv("RESULT_LINE", resultOK)
	n := testConfig(home, t.TempDir())
	for _, want := range []string{"false", ""} {
		var asked []string
		turn := assistantTurn(t)
		defer turn.Cleanup()
		turn = turn.WithToolSearch("claude", "opus", os.Environ(), func(launcher, model string) (string, bool) {
			asked = append(asked, launcher+"/"+model)
			return want, false
		})
		runClaudeCheck(t, t.Context(), n, "claude", "opus", turn)
		env, _ := recorded(t, home)
		got := env["ENABLE_TOOL_SEARCH"]
		if want == "" && got != "unset" || want != "" && got != want || !slices.Equal(asked, []string{"claude/opus"}) {
			t.Fatalf("tool search %q: env %q, asked %v", want, got, asked)
		}
	}
}

func assistantTurn(t *testing.T) AssistantCheck {
	t.Helper()
	turn, err := NewAssistantCheck("", "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	return turn
}
