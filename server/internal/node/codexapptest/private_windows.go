package codexapptest

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/tailscale/go-winio"
)

// The Codex App's bus on Windows is the named pipe \\.\pipe\codex-ipc (codexdesktop). Tests serve a fake
// one under a name of their own (codexdesktop.CodexPipeName): none may reach the user's App.

var fakePipeSeq atomic.Int64

// PipeName is a pipe name no other test, nor the App, serves.
func PipeName() string {
	return fmt.Sprintf(`\\.\pipe\persona-test-codex-ipc-%d-%d`, os.Getpid(), fakePipeSeq.Add(1))
}

// ListenBus serves a fake App bus where the App on Windows does: a named pipe, one per session — here one
// per test — with the App's home elsewhere. Its buffers are libuv's (the App is Node): with go-winio's default of none,
// a write waits for the other side to read, and the bus's question after initialize deadlocks with the next request.
func ListenBus(t *testing.T, useCodexPipe func(*testing.T, string)) (home string, l net.Listener) {
	t.Helper()
	name := PipeName()
	l, err := winio.ListenPipe(name, &winio.PipeConfig{InputBufferSize: 64 << 10, OutputBufferSize: 64 << 10})
	if err != nil {
		t.Fatal(err)
	}
	useCodexPipe(t, name)
	home = filepath.Join(t.TempDir(), ".codex")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	return home, l
}
