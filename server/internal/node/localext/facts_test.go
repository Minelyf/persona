package localext

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// skillTempDir creates a fixture root outside the real user home tree.
func skillTempDir(t *testing.T) string {
	t.Helper()
	home, _ := os.UserHomeDir()
	for _, base := range []string{"/tmp", os.TempDir()} {
		if base == "" || (home != "" && strings.HasPrefix(base, home)) {
			continue
		}
		d, err := os.MkdirTemp(base, "persona-skill-")
		if err == nil {
			t.Cleanup(func() { _ = os.RemoveAll(d) })
			return d
		}
	}
	d, err := os.MkdirTemp("", "persona-skill-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	return d
}

func writeSkillFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func resolvedPath(t *testing.T, path string) string {
	t.Helper()
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return path
	}
	return real
}
