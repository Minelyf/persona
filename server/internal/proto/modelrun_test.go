package proto

import "testing"

// A run's whole answer that is the CLI's error line is no answer (#18444): the kind says what went wrong and the
// words are the service's. Text that only mentions such a line, or holds one among other lines, is an answer.
func TestCLIErrorKind(t *testing.T) {
	for _, c := range []struct{ text, kind, words string }{
		{"⚠ RESOURCE_EXHAUSTED (code 429): Individual quota reached. Resets in 118h.", CLIErrorQuota, "Individual quota reached. Resets in 118h."},
		{"\n⚠ RESOURCE_EXHAUSTED (code 429): Individual quota reached. Resets in 30h.\n", CLIErrorQuota, "Individual quota reached. Resets in 30h."},
		{"⚠ FAILED_PRECONDITION (code 400): The quota for this project is used up.", CLIErrorQuota, "The quota for this project is used up."},
		{"⚠ UNAVAILABLE (code 429): Slow down.", CLIErrorQuota, "Slow down."},
		{"⚠ UNAUTHENTICATED (code 401): Please sign in.", CLIErrorSignedOut, "Please sign in."},
		{"⚠ INTERNAL (code 500): Something went wrong.", CLIErrorOther, "Something went wrong."},
		{"", "", ""},
		{"OK", "", ""},
		{"Here is the answer about quota planning.", "", ""},
		{`{"texts":["⚠ RESOURCE_EXHAUSTED (code 429): Individual quota reached."]}`, "", ""},
		{"Done.\n⚠ RESOURCE_EXHAUSTED (code 429): Slow down.", "", ""},
		{"⚠ RESOURCE_EXHAUSTED (code 429): Individual quota reached.\nMore text.", "", ""},
	} {
		if kind, words := CLIErrorKind(c.text); kind != c.kind || words != c.words {
			t.Errorf("%q: %q %q, want %q %q", c.text, kind, words, c.kind, c.words)
		}
	}
}

// A check that passed with the CLI's error line as its answer is the failure the line names; a real answer and a
// check that already failed stay as they are.
func TestLauncherCheckFailsOnCLIError(t *testing.T) {
	const line = "⚠ RESOURCE_EXHAUSTED (code 429): Individual quota reached. Resets in 118h."
	c := LauncherCheck{OK: true, Agent: "agy", Model: "m", Answer: line, Millis: 204}
	c.FailOnCLIError()
	if c.OK || c.Error != line || c.Answer != "" || c.Agent != "agy" || c.Model != "m" || c.Millis != 204 {
		t.Fatalf("a quota line passed the check: %+v", c)
	}
	ok := LauncherCheck{OK: true, Answer: "OK"}
	ok.FailOnCLIError()
	if !ok.OK || ok.Answer != "OK" || ok.Error != "" {
		t.Fatalf("an answer failed the check: %+v", ok)
	}
	failed := LauncherCheck{Error: "connect refused", Answer: line}
	failed.FailOnCLIError()
	if failed.OK || failed.Error != "connect refused" || failed.Answer != line {
		t.Fatalf("a failed check changed: %+v", failed)
	}
}
