package launchers

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/node"
	"github.com/nwverse/persona/server/internal/node/machineops/launchers"
)

func TestSecretLaunchArgv(t *testing.T) {
	script := filepath.Join(t.TempDir(), "claude-work")
	if err := os.WriteFile(script, []byte("exec claude \"$@\"\n"), 0o755); err != nil { // never run here
		t.Fatal(err)
	}
	plain := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(plain, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	shellFlag := "-ic"
	if runtime.GOOS == "darwin" {
		shellFlag = "-lic"
	}
	login := func() (string, string) { return "sh", shellFlag }
	programs := launchers.NewPrograms(nil, "")
	exe, argv, err := programs.SecretLaunchArgv(false, []string{script, "--session-id", "x y"}, nil, login)
	if err != nil || exe != script || !slices.Equal(argv, []string{script, "--session-id", "x y"}) {
		t.Fatalf("script: %s %q %v", exe, argv, err)
	}
	exe, argv, err = programs.SecretLaunchArgv(true, []string{"ca", "--session-id", "x y; rm -rf ~"}, nil, login)
	if err != nil || filepath.Base(exe) != "sh" || !slices.Equal(argv, []string{"sh", shellFlag, `ca "$@"`, "ca", "--session-id", "x y; rm -rf ~"}) {
		t.Fatalf("shell: %s %q %v", exe, argv, err)
	}
	for what, c := range map[string]struct {
		shell bool
		argv  []string
	}{
		"a relative command":       {false, []string{"sh", "-c", "env"}},
		"a file that is not run":   {false, []string{plain}},
		"a missing file":           {false, []string{filepath.Join(t.TempDir(), "gone")}},
		"shell code as the name":   {true, []string{"ca; env"}},
		"a path as a shell name":   {true, []string{script}},
		"no command":               {false, nil},
		"no command for the shell": {true, nil},
	} {
		if _, _, err := programs.SecretLaunchArgv(c.shell, c.argv, nil, login); err == nil {
			t.Errorf("%s: accepted", what)
		}
	}
	if err := node.LaunchWithSecrets(context.Background(), "tk", false, []string{"sh", "-c", "env"}); err == nil || !strings.Contains(err.Error(), "only -- claude") {
		t.Fatalf("another command: %v", err)
	}
}
