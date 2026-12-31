package node

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/node/secgate/secrets"
	"github.com/nwverse/persona/server/internal/nodeproto"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/testkit/fakeexe"
)

// What the node tells the owner of hand-offs (secgate/secrets, which tests the rules and the socket and hook entries):
// whether it is resident, and what its launchers are.

// stagedTicket stages one value through secret.stage, as the manager does.
func stagedTicket(t *testing.T, n *Node) string {
	t.Helper()
	return stagedTicketWith(t, n, "synthetic-handoff-value-5b1e9d")
}

// stagedTicketWith stages val through secret.stage, as the manager does.
func stagedTicketWith(t *testing.T, n *Node, val string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("secret.stage refuses Windows: hand-offs are not given to Agents there yet")
	}
	stage := func(p proto.SecretStageParams) proto.SecretStageResult {
		t.Helper()
		raw, _ := json.Marshal(p)
		out, err := n.handle(context.Background(), proto.MethodSecretStage, raw)
		if err != nil {
			t.Fatal(err)
		}
		return out.(proto.SecretStageResult)
	}
	k := stage(proto.SecretStageParams{Check: true})
	sealed, err := proto.SealSecretEnv(k.Key, k.KeyID, []proto.SecretEnvVar{{Name: "GITHUB_TOKEN", Value: []byte(val)}})
	if err != nil {
		t.Fatal(err)
	}
	return stage(proto.SecretStageParams{KeyID: k.KeyID, Sealed: sealed}).Ticket
}

// secret_env comes only from a resident node: a node that serves one connection forgets what it hides.
func TestSecretEnvOnlyFromAResidentNode(t *testing.T) {
	single := &Node{}
	if caps := single.capabilities(); slices.Contains(caps, nodeproto.SecretEnv) || !slices.Contains(caps, nodeproto.SecretRun) {
		t.Fatalf("one connection's node: %v", caps)
	}
	if _, err := single.handle(context.Background(), proto.MethodSecretStage, json.RawMessage(`{"check":true}`)); err == nil || !strings.Contains(err.Error(), "resident") {
		t.Fatalf("one connection's node took a hand-off: %v", err)
	}
	if caps := (&Node{handsOn: newResidentShare().kept}).capabilities(); !slices.Contains(caps, nodeproto.SecretEnv) {
		t.Fatalf("a resident node: %v", caps)
	}
}

// A launcher script on PATH and a function or alias of the login shell take a hand-off too (#20563, owner decision
// 2026-12-02): the script is exec'd by its path, a function or alias through the login shell; another agent's
// launcher, a runtime's and one the computer does not list still do not.
func TestSecretStartThroughScriptsAndShellLaunchers(t *testing.T) {
	n := &Node{bin: "/opt/persona/personad"}
	residentOf(n) // only such a node takes hand-offs
	n.setManaged([]proto.ManagedLauncher{{Name: "gw", BaseURL: "http://gw.example.com", Model: "m1", APIKey: launchKeyTestSecret},
		{Name: "cx", Agent: "codex", BaseURL: "http://gw.example.com", Model: "m1", APIKey: launchKeyTestSecret}})
	dir := "~/.claude-work"
	n.claudeStartDir.Store(&dir)
	saveAndRestoreNodeLauncherState(t)
	tkSetDiscoveryList([]proto.Launcher{{Name: "claude-work", Source: "path", Path: "~/.local/bin/claude-work"},
		{Name: "ca", ShellKind: proto.LauncherShellFunction}, {Name: "cb", Source: "zshrc", ShellKind: proto.LauncherShellAlias},
		{Name: "cx-alias", Agent: "codex", Source: "zshrc"}, {Name: "rt", Source: "zshrc", External: &proto.ExternalLauncher{}},
		{Name: "lost-script", Source: "path"}})
	tkSetDiscoveryScripts(map[string]string{"claude-work": "/home/me/.local/bin/claude-work"})
	const run = "/opt/persona/personad launch --ticket "
	for name, want := range map[string][2]string{
		"gw":          {run, " gw --session-id x"},
		"claude":      {`CLAUDE_CONFIG_DIR="$HOME"/.claude-work ` + run, " -- claude --session-id x"},
		"claude-work": {run, " -- /home/me/.local/bin/claude-work --session-id x"},
		"ca":          {run, " --shell -- ca --session-id x"},
		"cb":          {run, " --shell -- cb --session-id x"},
	} {
		ticket := stagedTicket(t, n)
		start, err := secrets.Process().Reserve(ticket, "claude", "", n.secretLauncher(name))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		line := start.Command(n.claudeCommandLine(claudeLaunch{Launcher: name}, "--session-id x", shellQuote), n.launcherConfig().LauncherCommandQ(name, shellQuote), n.bin, shellQuote)
		if !strings.HasPrefix(line, want[0]+ticket+want[1]) {
			t.Errorf("%s: %s", name, line)
		}
		start.Drop()
	}
	ticket := stagedTicket(t, n)
	for _, name := range []string{"cx", "cx-alias", "rt", "lost-script", "not-listed", "ca;rm"} {
		if _, err := secrets.Process().Reserve(ticket, "claude", "", n.secretLauncher(name)); rpcCode(err) != "secret_env_agent" {
			t.Errorf("%s took a hand-off: %v", name, err)
		}
	}
	// Rejected launchers must not consume the ticket; claim and drop it so nothing lingers in the process stage.
	clean, err := secrets.Process().Reserve(ticket, "claude", "", n.secretLauncher("claude"))
	if err != nil {
		t.Fatalf("rejected launchers left ticket unusable for claude: %v", err)
	}
	clean.Drop()
}

// secret.run through Node.handle must zero the caller's original raw params buffer on both refusal and success.
func TestSecretRunZeroesRawParamsThroughNodeHandle(t *testing.T) {
	n := &Node{home: t.TempDir()}
	refusalRaw, err := json.Marshal(proto.SecretRunParams{
		Commands:  nil,
		Password:  []byte("node-handle-zero-refusal-pw"),
		TimeoutMS: 5000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := n.handle(context.Background(), proto.MethodSecretRun, refusalRaw); err == nil {
		t.Fatal("empty-commands secret.run unexpectedly succeeded")
	}
	if !bytes.Equal(refusalRaw, make([]byte, len(refusalRaw))) {
		t.Fatalf("Node.handle(secret.run) refusal did not zero raw params: %q", refusalRaw)
	}

	if runtime.GOOS == "windows" {
		return
	}
	sudoPath := fakeexe.Write(t, filepath.Join(t.TempDir(), "sudo"), "#!/bin/sh\ncat >/dev/null\necho ok\n")
	successRaw, err := json.Marshal(proto.SecretRunParams{
		Commands:  []string{sudoPath + " -S true"},
		Password:  []byte("node-handle-zero-success-pw"),
		TimeoutMS: 5000,
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err := n.handle(context.Background(), proto.MethodSecretRun, successRaw)
	if err != nil || out == nil {
		t.Fatalf("Node.handle(secret.run) success failed: out=%v err=%v", out, err)
	}
	if !bytes.Equal(successRaw, make([]byte, len(successRaw))) {
		t.Fatalf("Node.handle(secret.run) success did not zero raw params: %q", successRaw)
	}
}
