package localext

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantskills"
)

type fakeThread struct {
	replyJSON string
	calls     int
}

func (t *fakeThread) Call(_ context.Context, method string, _ any, out any) error {
	if method == "skills/list" {
		t.calls++
		return json.Unmarshal([]byte(t.replyJSON), out)
	}
	return nil
}

func TestOrdinaryClaudeSkillsCatalogAndSend(t *testing.T) {
	p := managedFacts(t)
	cwd, profile := skillTempDir(t), skillTempDir(t)
	otherProfile := skillTempDir(t)
	file := filepath.Join(profile, "skills", "review", "SKILL.md")
	writeSkillFile(t, file, "---\nname: review\ndescription: Inspect boundaries\n---\n!`never-run`\n")

	const sidA, sidB = "sid-a", "sid-b"
	p.PaneLive, p.PaneAgent, p.PaneCwd, p.PaneID = true, "claude", cwd, "pane-a"
	p.PaneKind, p.PaneKindOK = "orca", true
	p.Launcher, p.HasLauncher = "claude", true
	p.ProfileDir, p.SelectedConfigDir = profile, profile
	owner := "agents:helper"
	catalog, err := SessionCatalog(context.Background(), owner, sidA, p)
	if err != nil || len(catalog.Skills) != 1 {
		t.Fatalf("ordinary catalog: %+v %v", catalog, err)
	}
	text := `<persona-context kind="skill" ref="` + catalog.Skills[0].ID + `">review</persona-context>` + "\nCheck this"

	for _, change := range []string{"manager", "machine", "session", "cwd", "profile", "launcher", "switch", "offline"} {
		otherOwner, otherID := owner, sidA
		otherFacts := p
		switch change {
		case "manager":
			otherOwner = "agents:other"
		case "session":
			otherID = sidB
		case "machine":
			otherFacts.Machine = "other-computer"
		case "launcher":
			otherFacts.Launcher = "unknown-launcher"
		case "switch":
			otherFacts.PendingSwitch = true
		case "offline":
			otherFacts.PaneLive = false
		case "cwd":
			otherFacts.PaneCwd = skillTempDir(t)
		case "profile":
			otherFacts.ProfileDir, otherFacts.SelectedConfigDir = otherProfile, otherProfile
		}
		other, err := SessionCatalog(context.Background(), otherOwner, otherID, otherFacts)
		if err == nil {
			if _, err := assistantskills.Resolve(text, other.Skills); err == nil {
				t.Fatalf("selection crossed %s", change)
			}
		}
	}

	ctx := WithOwner(context.Background(), owner)
	selected, err := SelectSessionMentions(ctx, sidA, text, p)
	if err != nil || len(selected) != 1 {
		t.Fatalf("session selection: %+v %v", selected, err)
	}
	block := Instructions(selected)
	if !strings.Contains(block, resolvedPath(t, file)) || !strings.Contains(block, catalog.Skills[0].ID) || strings.Contains(block, "never-run") {
		t.Fatalf("missing exact-file intent: %s", block)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if _, err := SelectSessionMentions(ctx, sidA, text, p); err == nil {
		t.Fatal("deleted skill was sent")
	}
	if selected, err := SelectSessionMentions(ctx, sidA, "Literal @review", p); err != nil || len(selected) != 0 {
		t.Fatalf("ordinary text selection: %v %v", selected, err)
	}
}

func TestOrdinarySkillsNeverReachUnsupportedRuntime(t *testing.T) {
	p := facts{Home: skillTempDir(t)}
	id := "session-skills"
	if _, err := SelectSessionMentions(WithOwner(context.Background(), "agents:helper"), id,
		`<persona-context kind="skill" ref="old-selection">review</persona-context>`+"\nReview", p); !isSkillUnavailable(err) {
		t.Fatalf("unsupported runtime accepted a selection: %v", err)
	}
	if selected, err := SelectSessionMentions(context.Background(), id, "Literal @review", p); err != nil || len(selected) != 0 {
		t.Fatalf("plain chat failed: %v %v", selected, err)
	}
}

func TestOrdinarySkillsRefuseUnboundCodexFirstMessage(t *testing.T) {
	p := facts{Home: skillTempDir(t)}
	id := "codex-wait-unbound"
	if _, err := SelectSessionMentions(WithOwner(context.Background(), "agents:helper"), id,
		`<persona-context kind="skill" ref="old-selection">review</persona-context>`, p); !isSkillUnavailable(err) {
		t.Fatalf("unbound thread selection: %v", err)
	}
}

func TestOrdinaryCodexSkillsUseOwningConnection(t *testing.T) {
	home, err := filepath.EvalSymlinks(skillTempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(home, ".agents", "skills", "review", "SKILL.md")
	writeSkillFile(t, file, "---\nname: review\n---\nInstructions\n")
	thread := &fakeThread{
		replyJSON: `{"data":[{"cwd":"` + home + `","skills":[{"name":"review","path":"` + file + `","scope":"repo","enabled":true}],"errors":[]}]}`,
	}
	p := facts{Home: home, ThreadCwd: home, ThreadHome: home, ThreadGen: "gen-1", ThreadOK: true, ThreadCaller: thread}
	owner := "agents:helper"
	id := "codex-session-1"
	catalog, err := SessionCatalog(context.Background(), owner, id, p)
	if err != nil || !catalog.Complete || len(catalog.Skills) != 1 {
		t.Fatalf("catalog: %+v %v", catalog, err)
	}
	text := `<persona-context kind="skill" ref="` + catalog.Skills[0].ID + `">review</persona-context>` + "\nReview"
	ctx := WithOwner(context.Background(), owner)
	selected, err := SelectSessionMentions(ctx, id, text, p)
	if err != nil || len(selected) != 1 {
		t.Fatalf("selection: %+v %v", selected, err)
	}
	if _, err := SelectSessionMentions(WithOwner(context.Background(), "agents:other"), id, text, p); !isSkillUnavailable(err) {
		t.Fatalf("foreign manager ref accepted: %v", err)
	}

	// A replacement connection has a new generation, so the old scope id no longer resolves.
	p.ThreadGen = "gen-2"
	newCatalog, err := SessionCatalog(context.Background(), owner, id, p)
	if err != nil {
		t.Fatal(err)
	}
	if newCatalog.Skills[0].ID == catalog.Skills[0].ID {
		t.Fatal("scope id did not bind to the connection generation")
	}
	if _, err := assistantskills.Resolve(text, newCatalog.Skills); err == nil {
		t.Fatal("old connection selection resolved against the replacement")
	}
	if selected, err := SelectSessionMentions(context.Background(), id, "Literal @review", p); err != nil || len(selected) != 0 {
		t.Fatalf("ordinary text failed: %v %v", selected, err)
	}
	if thread.calls == 0 {
		t.Fatal("catalog did not query the owning thread")
	}
}
