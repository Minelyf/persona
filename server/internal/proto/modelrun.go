package proto

import (
	"regexp"
	"strings"
	"sync"

	"github.com/nwverse/persona/server/internal/aiwire"
)

// model.run: one request of an API purpose answered by a launcher's CLI run headless on a computer
// (docs/assistant/model-config.md "Running API purposes on a launcher", docs/protocol/protocol.md "hub ↔ node RPC").

// MethodModelRun is the node method.
const MethodModelRun = "model.run"

// model.run's error codes (rpc.Error.Code), for the manager to say in the user's language.
const (
	CodeModelRunTimeout   = "model_run_timeout"    // no answer within timeout_ms
	CodeModelRunLoggedOut = "model_run_logged_out" // the CLI is not logged in there
)

// ModelRunParams are model.run's params. System and Prompt are the request's text: the node neither keeps nor logs them.
type ModelRunParams struct {
	Launcher   string `json:"launcher"`
	Configured bool   `json:"configured,omitempty"` // the manager vouches for a launcher its config names (launchers.* "configured")
	Model      string `json:"model,omitempty"`      // "": the launcher's own
	Effort     string `json:"effort,omitempty"`     // "": the launcher's own
	System     string `json:"system,omitempty"`
	Prompt     string `json:"prompt"`
	TimeoutMS  int64  `json:"timeout_ms,omitempty"` // the whole run, waiting for a slot included; the node caps it
}

// ModelRunAnswer is the final text, model and usage reported by the CLI.
type ModelRunAnswer struct {
	Text  string       `json:"text"`
	Model string       `json:"model,omitempty"`
	Usage aiwire.Usage `json:"usage,omitzero"`
}

// A CLI can end a run normally with its own error where the answer would be. agy streams an account or service error
// as the whole answer, one line ("⚠ RESOURCE_EXHAUSTED (code 429): Individual quota reached. Resets in 118h.", the
// shape the Antigravity runtime reads in integrations/antigravity/lib/errors.js), and the run still ends in success.
// That line is no answer (#18444): taken as one, a used-up quota counted as an answered call, a JSON purpose then
// failed with "no JSON object in reply", and the connection test passed with the line as its answer.

// What a CLI's error line says went wrong (CLIErrorKind).
const (
	CLIErrorQuota     = "quota"      // the account's quota is used up
	CLIErrorSignedOut = "signed_out" // the account is signed out, or its sign-in was refused
	CLIErrorOther     = "error"      // any other status the CLI reported in place of an answer
)

// cliErrorLine is agy's streamed error line: a status name, its code and the service's words. Compiled on first use;
// a contract depends on the standard library only, so not internal/lazyre.
var cliErrorLine = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`^⚠ ([A-Z][A-Z_]*) \(code (\d{3})\): ([^\n]+)$`)
})

// CLIErrorKind says what a run's whole answer reports when it is the CLI's error line instead of an answer, and the
// words that follow the status in it; kind is "" for an answer. Only the whole text counts: an answer that quotes
// such a line, or a JSON object holding one, is an answer.
func CLIErrorKind(text string) (kind, words string) {
	m := cliErrorLine().FindStringSubmatch(strings.TrimSpace(text))
	if m == nil {
		return "", ""
	}
	switch {
	case m[1] == "RESOURCE_EXHAUSTED", m[2] == "429", strings.Contains(strings.ToLower(m[3]), "quota"):
		return CLIErrorQuota, m[3]
	case m[1] == "UNAUTHENTICATED", m[2] == "401":
		return CLIErrorSignedOut, m[3]
	}
	return CLIErrorOther, m[3]
}
