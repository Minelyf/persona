package node

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestAgyCompanionModelDiscovery(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake agy executable uses a Unix shell")
	}
	source := filepath.Join("..", "..", "..", "integrations", "antigravity")
	if _, err := os.Stat(filepath.Join(source, "lib")); errors.Is(err, os.ErrNotExist) {
		t.Skip("Antigravity companion sources are unavailable in this checkout")
	} else if err != nil {
		t.Fatal(err)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is needed to run the Antigravity companion")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if _, err := agyJSVersion(ctx, jsRuntime{Path: node}); err != nil {
		t.Skipf("companion test runtime: %v", err)
	}
	suite := filepath.Join(source, "test", "models-discovery.test.js")
	cmd := exec.CommandContext(ctx, node, "--test", suite)
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("companion discovery tests: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}
