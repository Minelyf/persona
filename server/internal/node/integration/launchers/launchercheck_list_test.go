package launchers

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/compat"
	"github.com/nwverse/persona/server/internal/proto"
)

// A launcher health check runs a real headless claude a hundred times a day on each computer, each leaving a
// transcript: they filled the 80 newest offline sessions the list keeps and pushed the user's own Agents out of it
// (#2959, 76–80 of the 80 newest were checks on every machine looked at). The check's transcripts are no sessions of
// the user's: both the current and the older name are left out before the newest are counted.
func TestLauncherCheckTranscriptsTakeNoSlots(t *testing.T) {
	n := start(t, launchKeyHome(t))
	projects := filepath.Join(n.home, ".claude", "projects")
	writeIn := func(project, id, cwd string, age time.Duration) {
		dir := filepath.Join(projects, project)
		_ = os.MkdirAll(dir, 0o700)
		p := filepath.Join(dir, id+".jsonl")
		body := `{"type":"user","uuid":"u1","timestamp":"2026-11-10T10:00:00Z","cwd":"` + cwd + `","message":{"role":"user","content":"hi"}}` + "\n" +
			`{"type":"assistant","uuid":"a1","timestamp":"2026-11-10T10:00:05Z","message":{"role":"assistant","content":[{"type":"text","text":"hello"}]}}` + "\n"
		_ = os.WriteFile(p, []byte(body+strings.Repeat(" ", 4096)+"\n"), 0o600)
		at := time.Now().Add(-age)
		_ = os.Chtimes(p, at, at)
	}
	write := func(project, id string, age time.Duration) { writeIn(project, id, "/src/app", age) }
	const gone = "dddddddd-0000-0000-0000-000000000001"    // a check's: its temp directory is gone
	const mine = "dddddddd-0000-0000-0000-000000000002"    // the user's: its directory exists
	kept := filepath.Join(t.TempDir(), "persona-check-42") // named like a check's, and real
	_ = os.MkdirAll(kept, 0o700)
	writeIn("-tmp-persona-check-42", mine, kept, 30*time.Hour)
	writeIn("-tmp-persona-check-1001641372", gone, "/tmp/persona-check-1001641372", 30*time.Hour)
	old := compat.LauncherCheckDir + "3821031972" // an older node's check, old prefix
	writeIn("-private-tmp-"+old, gone, "/tmp/"+old, 25*time.Hour)
	for i := 0; i < 100; i++ {
		writeIn("-tmp-persona-check-1000"+fmt.Sprint(500000+i), fmt.Sprintf("eeeeeeee-0000-0000-0000-%012d", i), "/tmp/persona-check-100050000"+fmt.Sprint(i), time.Duration(100-i)*time.Minute)
	}
	for i := 0; i < 5; i++ { // the user's own, quieter than the checks
		write("-src-app", fmt.Sprintf("cccccccc-0000-0000-0000-%012d", i), 10*time.Hour+time.Duration(i)*time.Minute)
	}
	listed := map[string]bool{}
	for _, s := range n.sessions() {
		listed[s.SessionID] = true
	}
	for i := 0; i < 5; i++ {
		if id := fmt.Sprintf("cccccccc-0000-0000-0000-%012d", i); !listed[id] {
			t.Fatalf("a quiet session of the user's is pushed out by the checks: %v", listed)
		}
	}
	for id := range listed {
		if strings.HasPrefix(id, "eeeeeeee") || id == gone {
			t.Fatalf("a check's transcript is listed: %v", listed)
		}
	}
	if !listed[mine] {
		t.Fatal("the user's own work in a directory named like a check's is hidden")
	}
}

// Only sessions that are listed take one of the 80: a transcript in a blocked directory (an automation's own
// directory) or a probe that never said anything used to take a slot and push a listed session out.
func TestOnlyListedSessionsTakeSlots(t *testing.T) {
	n := start(t, launchKeyHome(t))
	projects := filepath.Join(n.home, ".claude", "projects")
	words := `{"type":"user","uuid":"u1","timestamp":"2026-11-10T10:00:00Z","cwd":"%s","message":{"role":"user","content":"hi"}}` + "\n" +
		`{"type":"assistant","uuid":"a1","timestamp":"2026-11-10T10:00:05Z","message":{"role":"assistant","content":[{"type":"text","text":"hello"}]}}` + "\n"
	write := func(project, id, cwd string, body string, age time.Duration) {
		dir := filepath.Join(projects, project)
		_ = os.MkdirAll(dir, 0o700)
		p := filepath.Join(dir, id+".jsonl")
		_ = os.WriteFile(p, []byte(fmt.Sprintf(body, cwd)+strings.Repeat(" ", 4096)), 0o600)
		at := time.Now().Add(-age)
		_ = os.Chtimes(p, at, at)
	}
	const quiet = "dddddddd-0000-0000-0000-000000000003" // the user's, quieter than everything below
	write("-src-app", quiet, "/src/app", words, 10*time.Hour)
	for i := 0; i < 80; i++ { // newer, and none of them is listed
		write("-src-bot", fmt.Sprintf("eeeeeeee-0000-0000-0000-%012d", i), "/src/bot", words, 5*time.Hour+time.Duration(79-i)*time.Minute)
		write("-src-probe", fmt.Sprintf("ffffffff-0000-0000-0000-%012d", i), "/src/probe",
			`{"type":"system","timestamp":"2026-11-10T10:00:00Z","cwd":"%s"}`+"\n", 3*time.Hour+time.Duration(79-i)*time.Minute)
	}
	n.call("node.configure", map[string]any{"claude_dirs_blocked": []string{"/src/bot"}}, nil)
	listed := map[string]bool{}
	for _, s := range n.sessions() {
		listed[s.SessionID] = true
	}
	if !listed[quiet] {
		t.Fatal("blocked and wordless transcripts took all 80 slots and pushed the user's quieter session out")
	}
	for id := range listed {
		if strings.HasPrefix(id, "eeeeeeee") || strings.HasPrefix(id, "ffffffff") {
			t.Fatalf("a blocked or wordless transcript is listed: %v", listed)
		}
	}
}

func (n *fixture) sessions() []proto.Session {
	var result struct {
		Sessions []proto.Session `json:"sessions"`
	}
	n.call("sessions.list", struct{}{}, &result)
	return result.Sessions
}
