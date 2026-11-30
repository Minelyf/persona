package node

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

// liveSwitchStart is a conversation idle on fakeCLI, started on model m1 at process fingerprint proc.
func liveSwitchStart(t *testing.T) (*cliFixture, string, *assistantProc) {
	t.Helper()
	f := cliTestBash(t)
	modelProbeCache.Lock()
	for _, m := range []string{"m1", "m2"} {
		modelProbeCache.results[f.n.home+"\x00claude\x00"+m] = modelProbeResult{at: time.Now(), agent: "claude"}
	}
	modelProbeCache.Unlock()
	id, err := f.n.assistantSend(context.Background(), "", t.TempDir(), "claude", "hello", nil, "default", "", modelExecution{Model: "m1", Fingerprint: "fp-m1", ProcFingerprint: "proc"})
	if err != nil {
		t.Fatal(err)
	}
	f.idle(t, id)
	return f, id, f.proc(id)
}

func (f *cliFixture) starts() int {
	n := 0
	for _, line := range strings.Split(f.file("cli-argv"), "\n") {
		if strings.Contains(line, "--model") {
			n++
		}
	}
	return n
}

// L0 (docs/assistant/execution-spec.md, "Switch levels"): another model on the same process key goes into the running
// Claude Code by set_model, and its effort by apply_flag_settings, with no new process.
func TestLiveSwitchModelAndEffortInTheRunningProcess(t *testing.T) {
	f, id, p := liveSwitchStart(t)
	cwd := p.cwd
	if _, err := f.n.assistantSend(context.Background(), id, cwd, "claude", "again", nil, "", "", modelExecution{Model: "m2", Effort: "high", UseEffort: true, Fingerprint: "fp-m2", ProcFingerprint: "proc"}); err != nil {
		t.Fatal(err)
	}
	f.idle(t, id)
	if f.proc(id) != p || f.starts() != 1 {
		t.Fatalf("the model switch restarted the process (%d starts)", f.starts())
	}
	stdin := f.file("stdin.jsonl")
	if !strings.Contains(stdin, `"subtype":"set_model"`) || !strings.Contains(stdin, `"model":"m2"`) || !strings.Contains(stdin, `"effortLevel":"high"`) {
		t.Fatalf("no live switch requests: %s", stdin)
	}
	p.mu.Lock()
	model, effort := p.model.Model, p.effort
	p.mu.Unlock()
	if model != "m2" || effort != "high" {
		t.Fatalf("process records %s/%s", model, effort)
	}
	// The next message on the same choice goes in as it is: nothing is left to switch.
	before := strings.Count(f.file("stdin.jsonl"), "set_model")
	if _, err := f.n.assistantSend(context.Background(), id, cwd, "claude", "third", nil, "", "", modelExecution{Model: "m2", Effort: "high", UseEffort: true, Fingerprint: "fp-m2", ProcFingerprint: "proc"}); err != nil {
		t.Fatal(err)
	}
	f.idle(t, id)
	if f.proc(id) != p || strings.Count(f.file("stdin.jsonl"), "set_model") != before {
		t.Fatal("a send on the switched model switched or restarted again")
	}
}

// What is not the turn key restarts as before, and so does a set_model Claude Code refuses (check_rejected).
func TestLiveSwitchFallsBackToARestart(t *testing.T) {
	t.Run("another process key", func(t *testing.T) {
		f, id, p := liveSwitchStart(t)
		if _, err := f.n.assistantSend(context.Background(), id, p.cwd, "claude", "again", nil, "", "", modelExecution{Model: "m2", Fingerprint: "fp-m2", ProcFingerprint: "other"}); err != nil {
			t.Fatal(err)
		}
		f.idle(t, id)
		if f.proc(id) == p || strings.Contains(f.file("stdin.jsonl"), `"subtype":"set_model"`) {
			t.Fatal("a changed process key went in live")
		}
	})
	t.Run("refused set_model", func(t *testing.T) {
		f, id, p := liveSwitchStart(t)
		if err := os.WriteFile(filepath.Join(f.dir, "control-model-error.json"), []byte(`"model not changed"`), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := f.n.assistantSend(context.Background(), id, p.cwd, "claude", "again", nil, "", "", modelExecution{Model: "m2", Fingerprint: "fp-m2", ProcFingerprint: "proc"}); err != nil {
			t.Fatal(err)
		}
		f.idle(t, id)
		if f.proc(id) == p || f.starts() != 2 {
			t.Fatalf("a refused live switch kept the old process (%d starts)", f.starts())
		}
	})
}

// With a hub that sends ProcRev, the process key leaves the model list but keeps what the model in use takes of it.
func TestProcessKeySplitsTheCatalogRevision(t *testing.T) {
	n, _ := testNode(t)
	base := proto.ManagedLauncher{Name: "p", Kind: "api", BaseURL: "https://gw.example.com", Model: "m", ProcRev: "r1", Rev: "1",
		Models: []proto.ProviderModel{{ID: "m", ContextWindow: 200000}, {ID: "big", ContextWindow: 1000000}}}
	n.setManaged([]proto.ManagedLauncher{base})
	opt := modelExecution{Model: "m", Fingerprint: "b"}
	plain, key := n.executionFingerprint("p", opt), n.processKey("p", opt)
	if n.processKey("p", modelExecution{Model: "m", Effort: "high", UseEffort: true, Fingerprint: "b"}) != key {
		t.Fatal("an effort change is in the process key")
	}
	if n.processKey("p", modelExecution{Model: "big", Fingerprint: "b"}) == key {
		t.Fatal("a model with a 1M window shares the 200K one's process key")
	}
	added := base
	added.Rev, added.Models = "2", append(append([]proto.ProviderModel{}, base.Models...), proto.ProviderModel{ID: "new"})
	n.setManaged([]proto.ManagedLauncher{added})
	if n.executionFingerprint("p", opt) != plain || n.processKey("p", opt) != key {
		t.Fatal("a model added to the list restarts a process on another model")
	}
	resized := base
	resized.Rev, resized.Models = "3", []proto.ProviderModel{{ID: "m", ContextWindow: 1000000}}
	n.setManaged([]proto.ManagedLauncher{resized})
	if n.processKey("p", opt) == key {
		t.Fatal("the window of the model in use changed and kept the process")
	}
	moved := base
	moved.ProcRev = "r2"
	n.setManaged([]proto.ManagedLauncher{moved})
	if n.processKey("p", opt) == key {
		t.Fatal("a new ProcRev kept the process")
	}
}
