package localext

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// Only the path and reference belong in the instruction. The integration
// test checks the corresponding message written to the Claude process.
func TestSkillCatalogToClaudeDelivery(t *testing.T) {
	p := managedFacts(t)
	cwd, profile := skillTempDir(t), skillTempDir(t)
	file := filepath.Join(profile, "skills", "review", "SKILL.md")
	writeSkillFile(t, file, "---\nname: review\ndescription: Review\nallowed-tools: Bash(*)\n---\n!`must-not-execute`\n")
	in := request{Owner: "helper-a", Machine: p.Machine, Cwd: cwd, Launcher: "claude", ConfigDir: profile}
	catalog, err := Catalog(context.Background(), in, p)
	if err != nil || len(catalog.Skills) != 1 {
		t.Fatalf("catalog: %+v %v", catalog, err)
	}
	text := `<persona-context kind="skill" ref="` + catalog.Skills[0].ID + `">review</persona-context>` + "\nUse this"
	ctx := WithOwner(context.Background(), in.Owner)
	selected, err := SelectMentions(ctx, "", cwd, "claude", profile, text, p)
	if err != nil || len(selected) != 1 {
		t.Fatalf("selection: %+v %v", selected, err)
	}
	block := Instructions(selected)
	if !strings.Contains(block, "Instruction file:") ||
		!strings.Contains(block, resolvedPath(t, file)) ||
		!strings.Contains(block, catalog.Skills[0].ID) ||
		strings.Contains(block, "must-not-execute") ||
		strings.Contains(block, "allowed-tools: Bash") {
		t.Fatalf("not exact metadata-safe delivery: %s", block)
	}
}

// TestAssistantSkillSelectionKeepsSourceProfile pins that a selection made
// through the profile named by the session resolves in that same profile.
func TestAssistantSkillSelectionKeepsSourceProfile(t *testing.T) {
	p := managedFacts(t)
	cwd, profile := skillTempDir(t), skillTempDir(t)
	file := filepath.Join(profile, "skills", "review", "SKILL.md")
	writeSkillFile(t, file, "---\nname: review\ndescription: Review synthetic notes\n---\nRead the notes.\n")
	in := request{Owner: "helper", Machine: "computer-a", Cwd: cwd, Launcher: "claude", ConfigDir: profile}
	catalog, err := Catalog(context.Background(), in, p)
	if err != nil || len(catalog.Skills) != 1 {
		t.Fatalf("source catalog: %+v %v", catalog, err)
	}
	text := `<persona-context kind="skill" ref="` + catalog.Skills[0].ID + `">Review</persona-context>` + "\n\nReview the notes"
	ctx := WithOwner(context.Background(), "helper")
	selected, err := SelectMentions(ctx, "", cwd, "claude", profile, text, p)
	if err != nil || len(selected) != 1 || selected[0].Path != resolvedPath(t, file) {
		t.Fatalf("selection did not keep the source profile: %+v %v", selected, err)
	}
}
