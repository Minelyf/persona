package launchers

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	nodeassistant "github.com/nwverse/persona/server/internal/node/assistant"
	"github.com/nwverse/persona/server/internal/osproc"
	"github.com/nwverse/persona/server/internal/prompts"
	"github.com/nwverse/persona/server/internal/proto"
)

// "Test" runs claude without hooks (Persona's could hold it past the timeout, #3412), and reads the answer behind a
// shell integration's escape codes on the same line.
func TestLauncherCheckRunsWithoutHooks(t *testing.T) {
	seen := filepath.Join(t.TempDir(), "settings.json")
	repairHome(t, `last=""; while [ $# -gt 0 ]; do [ "$1" = --settings ] && last=$2; shift; done
cat "$last" > `+osproc.ShellQuote(seen)+`
printf '\033]1337;ShellIntegrationVersion=14;shell=zsh\007{"type":"result","subtype":"success","is_error":false,"duration_ms":900,"result":"ok","modelUsage":{"m":{}}}\n'
`)
	home := os.Getenv("HOME")
	n := testConfig(home, filepath.Join(home, ".persona"))
	r := runClaudeCheck(t, context.Background(), n, "claude", "", AssistantCheck{})
	if !r.OK || r.Answer != "ok" || r.Model != "m" {
		t.Fatalf("check: %+v", r)
	}
	if b, _ := os.ReadFile(seen); !strings.Contains(string(b), `"disableAllHooks":true`) || !strings.Contains(string(b), `"verbose":false`) {
		t.Fatalf("settings it ran with: %s", b)
	}
}

// checkWithFakeClaude runs "Test" against a fake claude, with the timeout cut to timeout through the parent context (#5951).
func checkWithFakeClaude(t *testing.T, script string, timeout time.Duration) proto.LauncherCheck {
	t.Helper()
	repairHome(t, script)
	home := os.Getenv("HOME")
	n := testConfig(home, filepath.Join(home, ".persona"))
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return runClaudeCheck(t, ctx, n, "claude", "", AssistantCheck{})
}

// A check that runs out of time says what was printed before it did: the upstream's error, not only that no answer
// came. Keys and gateway addresses stay out of it.
func TestLauncherCheckTimeoutCarriesTheLastLines(t *testing.T) {
	r := checkWithFakeClaude(t, fakeClaudeSignedIn+`echo 'API Error: 402 {"error":"insufficient credits"} from https://gateway.example.com/v1 key sk-ant-api03-Abc123Def456Ghi789Jkl012'
sleep 30
`, 3*time.Second)
	if r.OK || !strings.Contains(r.Error, "秒内没有回答；最后的输出：") || !strings.Contains(r.Error, "402") || !strings.Contains(r.Error, "insufficient credits") {
		t.Fatalf("timeout error: %q", r.Error)
	}
	if strings.Contains(r.Error, "gateway.example.com") || strings.Contains(r.Error, "Abc123Def456") {
		t.Fatalf("the error shows an address or a key: %q", r.Error)
	}
}

// A check that printed nothing before its time ran out says how the command ended, so a command that never started
// is told from an upstream that never answered.
func TestLauncherCheckTimeoutWithoutOutputSaysHowItEnded(t *testing.T) {
	r := checkWithFakeClaude(t, fakeClaudeSignedIn+"sleep 30\n", 3*time.Second)
	if r.OK || !strings.Contains(r.Error, "秒内没有回答；") {
		t.Fatalf("timeout error: %q", r.Error)
	}
}

// Output that is no claude result (a proxy refusing, a shell error) is the error as it is, last lines first; a result
// that only names its kind gets what claude printed besides it.
func TestLauncherCheckUnreadableOutputIsTheError(t *testing.T) {
	r := checkWithFakeClaude(t, `echo 'Error: connect ECONNREFUSED 127.0.0.1:17890' >&2
exit 1
`, 30*time.Second)
	if r.OK || !strings.Contains(r.Error, "ECONNREFUSED") || strings.Contains(r.Error, "127.0.0.1") {
		t.Fatalf("parse-failure error: %q", r.Error)
	}
	r = checkWithFakeClaude(t, `echo 'upstream said: 401 Unauthorized' >&2
printf '{"type":"result","subtype":"error_during_execution","is_error":true,"result":""}\n'
`, 30*time.Second)
	if r.OK || !strings.Contains(r.Error, "error_during_execution") || !strings.Contains(r.Error, "401 Unauthorized") {
		t.Fatalf("bare result error: %q", r.Error)
	}
}

// A failed check's answer is what claude printed: a key or an address in it is masked before it is cut to length, so a
// key across the cut does not show its first half.
func TestLauncherCheckFailedAnswerShowsNoKey(t *testing.T) {
	pad := strings.Repeat("word ", 36) // the key starts at 180, the answer is cut at 200
	r := checkWithFakeClaude(t, `printf '{"type":"result","subtype":"success","is_error":true,"result":"`+pad+`Abc123Def456Ghi789Jkl012Mno345Pqr678"}\n'
`, 30*time.Second)
	if r.OK || !strings.HasPrefix(r.Answer, "word ") || strings.Contains(r.Answer, "Abc123") {
		t.Fatalf("failed check's answer: %+v", r)
	}
	r = checkWithFakeClaude(t, `printf '{"type":"result","subtype":"success","is_error":true,"result":"401 from https://gateway.example.com key sk-ant-api03-Abc123Def456"}\n'
`, 30*time.Second)
	if strings.Contains(r.Answer, "gateway.example.com") || strings.Contains(r.Answer, "Abc123") || !strings.Contains(r.Answer, "401") {
		t.Fatalf("failed check's answer: %q", r.Answer)
	}
}

const fakeClaudeSignedIn = `case " $* " in *" auth status "*) echo '{"loggedIn":true}'; exit 0 ;; esac
`

func runClaudeCheck(t *testing.T, ctx context.Context, n Config, name, model string, turn AssistantCheck) proto.LauncherCheck {
	t.Helper()
	dir, err := os.MkdirTemp("", CheckDir)
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path, failure := n.CheckSettings(ctx, name, dir, turn)
	if failure.Error != "" {
		return failure
	}
	command := n.LauncherCommand(name)
	if turn.on {
		command = nodeassistant.CommandInProfile(command, turn.ProfileDir(), osproc.ShellQuote)
	}
	r := n.RunCheck(ctx, name, "claude", model, dir, prompts.RenderLauncherCheck(), path, command, turn, func(ctx context.Context, line string) *exec.Cmd {
		cmd := repairShell(ctx, line)
		osproc.KillGroupOnCancel(cmd)
		return cmd
	})
	return CheckResult(ctx, r, name, model, n.LocalLauncher(name))
}
