package localext

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type fakeLiveCodex struct {
	reply    string
	calls    int
	deadline time.Time
}

func (c *fakeLiveCodex) Call(ctx context.Context, _ string, _ any, out any) error {
	c.calls++
	c.deadline, _ = ctx.Deadline()
	return json.Unmarshal([]byte(c.reply), out)
}

func TestCodexSkillCatalogToTypedTurnAndSteer(t *testing.T) {
	home, err := filepath.EvalSymlinks(skillTempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	cwd := home
	file := filepath.Join(cwd, ".agents", "skills", "review", "SKILL.md")
	writeSkillFile(t, file, "---\nname: review\ndescription: Review\n---\nInstructions\n")
	codex := &fakeLiveCodex{reply: `{"data":[{"cwd":"` + cwd + `","skills":[
			{"name":"review","description":"Review","path":"` + file + `","scope":"repo","enabled":true},
			{"name":"hidden","path":"/hidden/SKILL.md","enabled":false}
		],"errors":[]}]}`}
	p := facts{Home: home, Machine: "computer-a", AgentFamily: "codex", CodexLauncher: "cx-test", CodexCwd: cwd, CodexCaller: codex, CodexLive: true}

	const testThread = "thread-1"
	launcher := "cx-test"
	request := request{Owner: "helper-a", Machine: p.Machine, SessionID: testThread, Cwd: cwd, Launcher: launcher}
	before := time.Now()
	catalog, err := Catalog(context.Background(), request, p)
	if codex.deadline.Before(before.Add(10*time.Second)) || codex.deadline.After(time.Now().Add(10*time.Second)) {
		t.Fatalf("live skills/list deadline = %s, want a ten-second budget", codex.deadline)
	}
	if err != nil || !catalog.Complete || len(catalog.Skills) != 1 {
		t.Fatalf("native catalog: %+v %v", catalog, err)
	}
	text := `<persona-context kind="skill" ref="` + catalog.Skills[0].ID + `">review</persona-context>` + "\nReview"
	ctx := WithOwner(context.Background(), request.Owner)
	entries, err := SelectMentions(ctx, testThread, cwd, launcher, "", text, p)
	if err != nil || len(entries) != 1 {
		t.Fatalf("catalog-to-send resolution: %+v %v", entries, err)
	}
	if _, err := SelectMentions(WithOwner(context.Background(), "helper-b"), testThread, cwd, launcher, "", text, p); !isSkillUnavailable(err) {
		t.Fatalf("Codex selection crossed assistant ownership: %v", err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if _, err := SelectMentions(ctx, testThread, cwd, launcher, "", text, p); !isSkillUnavailable(err) {
		t.Fatal("Codex selected a deleted instruction file")
	}
	if codex.calls == 0 {
		t.Fatal("catalog did not query the live Codex process")
	}
}

func TestCodexSkillProbeCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	shell, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	in := request{Launcher: "codex", Cwd: t.TempDir()}
	_, _, err = codexCatalog(ctx, in, facts{Shell: shell, ShellFlag: "-test.run=^$"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled probe = %v, want context.Canceled", err)
	}
}

func TestCodexSkillProbeShellError(t *testing.T) {
	want := errors.New("no interactive shell")
	in := request{Launcher: "codex", Cwd: t.TempDir()}
	_, _, err := codexCatalog(t.Context(), in, facts{ShellError: want})
	if !errors.Is(err, want) {
		t.Fatalf("probe error = %v, want the shell lookup error", err)
	}
}
