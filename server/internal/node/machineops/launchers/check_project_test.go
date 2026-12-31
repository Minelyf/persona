package launchers

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// removeCheckProject removes the projects directory Claude Code keeps for the check's temp directory — it makes one
// (with an empty memory directory) even under --no-session-persistence, and a claude without the flag writes the
// transcript there — and nothing else: the suffix's random digits make the name unique. On macOS Claude Code names it
// after the resolved path while MkdirTemp returns the symlinked one (/var → /private/var): both names are removed.
func TestRemoveCheckProjectRemovesOnlyItsOwn(t *testing.T) {
	projects := filepath.Join(t.TempDir(), ".claude", "projects")
	dir := filepath.Join(t.TempDir(), "persona-check-1001641372") // not under n.home: the encoded name is what finds it
	check := filepath.Join(projects, nonAlnum.ReplaceAllString(dir, "-"))
	mine := filepath.Join(projects, "-tmp-persona-check-42")        // a real directory the user called the same
	lookalike := filepath.Join(projects, "-tmp-x-persona-check-42") // another, differing in the middle
	for _, d := range []string{check, mine, lookalike} {
		_ = os.MkdirAll(filepath.Join(d, "memory"), 0o700)
		_ = os.WriteFile(filepath.Join(d, "memory", "m.txt"), []byte("keep"), 0o600)
	}
	RemoveCheckProject(dir, []string{projects})
	if _, err := os.Stat(check); !os.IsNotExist(err) {
		t.Fatalf("the check's directory is still there: %v", err)
	}
	for _, d := range []string{mine, lookalike} {
		if _, err := os.Stat(filepath.Join(d, "memory", "m.txt")); err != nil {
			t.Fatalf("%s was removed: %v", d, err)
		}
	}
}

// macOS's symlinked temp parent: Claude Code encodes the resolved path (/private/var/folders…), MkdirTemp hands the node
// the symlinked one (/var/folders…), and only the directory named for the resolved path is on the disk.
func TestRemoveCheckProjectResolvesTheTempSymlink(t *testing.T) {
	if runtime.GOOS != "darwin" { // /var → /private/var is the case it covers; on Linux the raw path is the real one
		t.Skip("macOS only: the raw encoding there is checked by TestRemoveCheckProjectRemovesOnlyItsOwn")
	}
	projects := filepath.Join(t.TempDir(), ".claude", "projects")
	raw, err := os.MkdirTemp("", CheckDir) // /var/folders/…/T/persona-check-<digits>
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(raw)
	real, err := filepath.EvalSymlinks(raw) // /private/var/folders/…: the name Claude Code keeps
	if err != nil {
		t.Fatal(err)
	}
	if real == raw {
		t.Skip("this machine resolves the temp directory to the same path")
	}
	coded := nonAlnum.ReplaceAllString(real, "-") // what Claude Code names it (#3101)
	check := filepath.Join(projects, coded)
	_ = os.MkdirAll(filepath.Join(check, "memory"), 0o700)
	RemoveCheckProject(raw, []string{projects})
	if _, err := os.Stat(check); !os.IsNotExist(err) {
		t.Fatalf("the directory named for the resolved path (%s) is still there: %v", coded, err)
	}
}
