package localext

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/nwverse/persona/server/internal/assistantwire"
)

func inspectSkill(t *testing.T, p facts, in assistantwire.SkillInspectRequest) assistantwire.SkillInspection {
	t.Helper()
	req, refusal := PlanInspection(in)
	if refusal != nil {
		return *refusal
	}
	return Inspect(context.Background(), in, req, p)
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks unsupported")
		}
		t.Fatal(err)
	}
}

func TestInspectSharedSkillSources(t *testing.T) {
	home := skillTempDir(t)
	p := facts{Home: home}
	user, plugins := skillTempDir(t), skillTempDir(t)
	t.Setenv("PERSONA_SKILLS_DIR", user)
	t.Setenv("PERSONA_PLUGIN_SKILLS_DIR", plugins)
	const skillText = "---\ndescription: Example notes\n---\nRead the example.\n"
	writeSkillFile(t, filepath.Join(user, "imported", "SKILL.md"), skillText)
	writeSkillFile(t, filepath.Join(plugins, "contributed", "SKILL.md"), skillText)
	for _, tc := range []struct {
		name, file string
		source     assistantwire.SkillInspectSource
	}{
		{"persona-views", "references/charts-and-diagrams.md", assistantwire.SkillInspectBuiltin},
		{"imported", "SKILL.md", assistantwire.SkillInspectUser},
		{"contributed", "SKILL.md", assistantwire.SkillInspectExtension},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := inspectSkill(t, p, assistantwire.SkillInspectRequest{
				Scope: assistantwire.SkillInspectShared, Cwd: home, Name: tc.name, File: tc.file,
			})
			if out.Status != assistantwire.SkillInspectReady || out.Source != tc.source || out.ActiveFile != tc.file ||
				out.Content == "" || out.ContentBytes != int64(len(out.Content)) || out.Truncated || len(out.Files) == 0 ||
				out.Files[0].Path != "SKILL.md" || out.TotalBytes < out.ContentBytes {
				t.Fatalf("inspection = %+v", out)
			}
			if tc.source != assistantwire.SkillInspectBuiltin && out.Content != skillText {
				t.Fatalf("unexpected shared skill text: %q", out.Content)
			}
		})
	}
	writeSkillFile(t, filepath.Join(user, "persona-views", "SKILL.md"), skillText)
	for _, name := range []string{"persona-views", "persona-machine-ops"} {
		out := inspectSkill(t, p, assistantwire.SkillInspectRequest{
			Scope: assistantwire.SkillInspectShared, Cwd: home, Name: name, File: "SKILL.md",
		})
		if name == "persona-views" && (out.Source != assistantwire.SkillInspectUser || out.Content != skillText) ||
			name == "persona-machine-ops" && out.Status != assistantwire.SkillInspectNotFound {
			t.Fatalf("shared precedence or provisioning was ignored: %+v", out)
		}
	}
}

func TestInspectCLISkillConfinesAndBoundsFiles(t *testing.T) {
	p := managedFacts(t)
	cwd, profile := skillTempDir(t), skillTempDir(t)
	skill := filepath.Join(profile, "skills", "packaged")
	const skillText = "---\nname: review\ndescription: Inspect a change\n---\nReview the change.\n"
	const note = "Notes for the review.\n"
	writeSkillFile(t, filepath.Join(skill, "SKILL.md"), skillText)
	writeSkillFile(t, filepath.Join(skill, "references", "nested", "notes.md"), note)
	writeSkillFile(t, filepath.Join(skill, "references", "data.bin"), "readable\x00binary")
	writeSkillFile(t, filepath.Join(skill, "references", "invalid.txt"), "broken\xff")
	writeSkillFile(t, filepath.Join(skill, "references", ".hidden", "detail.md"), "hidden details")
	writeSkillFile(t, filepath.Join(skill, "scripts", "manual.txt"), "outside the inspection surface")
	largePrefix := strings.Repeat("a", SkillInspectFileLimit-1)
	large := largePrefix + "\u65e5\n"
	writeSkillFile(t, filepath.Join(skill, "references", "large.md"), large)

	outside := skillTempDir(t)
	writeSkillFile(t, filepath.Join(outside, "private.md"), "outside file")
	symlink(t, filepath.Join(outside, "private.md"), filepath.Join(skill, "references", "escape.md"))
	symlink(t, outside, filepath.Join(skill, "references", "external"))
	symlink(t, filepath.Join("nested", "notes.md"), filepath.Join(skill, "references", "alias.md"))

	in := assistantwire.SkillInspectRequest{Scope: assistantwire.SkillInspectCLI, Cwd: cwd, ConfigDir: profile,
		Name: "review", File: "references/large.md", Launcher: "claude", Owner: "manager", Machine: "computer"}
	out := inspectSkill(t, p, in)
	wantFiles := []assistantwire.SkillInspectFile{
		{Path: "SKILL.md", SizeBytes: int64(len(skillText))},
		{Path: "references/alias.md", SizeBytes: int64(len(note))},
		{Path: "references/large.md", SizeBytes: int64(len(large))},
		{Path: "references/nested/notes.md", SizeBytes: int64(len(note))},
	}
	if out.Status != assistantwire.SkillInspectReady || out.Source != assistantwire.SkillInspectLocalCLI || out.ActiveFile != in.File ||
		!slices.Equal(out.Files, wantFiles) || out.TotalBytes != int64(len(skillText)+len(large)+2*len(note)) ||
		!out.Truncated || out.ContentBytes != int64(len(large)) || !utf8.ValidString(out.Content) || out.Content != largePrefix {
		t.Fatalf("large file: status %s, source %s, files %+v, sizes %d/%d, active %q, truncated %v, content length %d",
			out.Status, out.Source, out.Files, out.TotalBytes, out.ContentBytes, out.ActiveFile, out.Truncated, len(out.Content))
	}
	for _, invalid := range []string{"references/escape.md", "references/external/private.md", "references/data.bin", "references/.hidden/detail.md", "references/../SKILL.md", "/SKILL.md", "references/x\x00.md"} {
		in.File = invalid
		out := inspectSkill(t, p, in)
		if out.Status != assistantwire.SkillInspectNotFound || out.Content != "" || out.ActiveFile != "" {
			t.Errorf("opening %q returned %+v", in.File, out)
		}
	}
	in.File = "references/alias.md"
	if out := inspectSkill(t, p, in); out.Status != assistantwire.SkillInspectReady || out.Content != note {
		t.Fatalf("in-root alias returned %+v", out)
	}
	in.File = "SKILL.md"
	writeSkillFile(t, filepath.Join(profile, "settings.json"), `{"skillOverrides":{"review":"off"}}`)
	if out := inspectSkill(t, p, in); out.Status != assistantwire.SkillInspectNotFound || out.Content != "" {
		t.Fatalf("disabled CLI skill remained visible: %+v", out)
	}
	outsideSkill := filepath.Join(outside, "SKILL.md")
	writeSkillFile(t, outsideSkill, "---\nname: redirected\n---\nOutside instructions.\n")
	redirected := filepath.Join(profile, "skills", "redirected", "SKILL.md")
	writeSkillFile(t, filepath.Join(filepath.Dir(redirected), "placeholder"), "")
	symlink(t, outsideSkill, redirected)
	in.Name = "redirected"
	if out := inspectSkill(t, p, in); out.Status != assistantwire.SkillInspectNotFound || len(out.Files) != 0 || out.Content != "" {
		t.Fatalf("outside SKILL.md redefined the skill root: %+v", out)
	}
}

func TestInspectSharedSkillFileCountLimit(t *testing.T) {
	p := facts{Home: skillTempDir(t)}
	user := skillTempDir(t)
	t.Setenv("PERSONA_SKILLS_DIR", user)
	t.Setenv("PERSONA_PLUGIN_SKILLS_DIR", skillTempDir(t))
	writeSkillFile(t, filepath.Join(user, "example", "SKILL.md"), "Notes.")
	for i := range 101 {
		writeSkillFile(t, filepath.Join(user, "example", "references", fmt.Sprintf("note-%03d.md", i)), "x")
	}
	out := inspectSkill(t, p, assistantwire.SkillInspectRequest{
		Scope: assistantwire.SkillInspectShared, Cwd: p.Home, Name: "example", File: "references/note-100.md",
	})
	if out.Status != assistantwire.SkillInspectNotFound || out.Content != "" || len(out.Files) != 100 || out.TotalBytes != 105 ||
		out.Files[len(out.Files)-1].Path != "references/note-098.md" {
		t.Fatalf("oversized manifest: %+v", out)
	}
}

func TestInspectAgySkillDoesNotProvisionFiles(t *testing.T) {
	home := skillTempDir(t)
	agy := agyRuntimeView("agy")
	p := facts{Home: home, AssistantRuntime: agy}
	t.Setenv("ANTIGRAVITY_CLI_CONFIG_DIR", skillTempDir(t))
	t.Setenv("PERSONA_SKILLS_DIR", skillTempDir(t))
	t.Setenv("PERSONA_PLUGIN_SKILLS_DIR", skillTempDir(t))
	cwd := filepath.Join(home, "prepared-assistant")
	p.PreparedDirectory = true
	const body = "---\nname: example\n---\nInstructions.\n"
	root := filepath.Join(cwd, ".agents", "skills")
	writeSkillFile(t, filepath.Join(root, "example", "SKILL.md"), body)
	out := inspectSkill(t, p, assistantwire.SkillInspectRequest{Scope: assistantwire.SkillInspectCLI, Name: "example",
		File: "SKILL.md", Cwd: cwd, Owner: "manager", Machine: "computer", Launcher: agyAgent})
	if out.Status != assistantwire.SkillInspectReady || out.Content != body {
		t.Fatalf("agy inspection = %+v", out)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 1 || entries[0].Name() != "example" {
		t.Fatalf("inspection changed the prepared skill directory: %v, %v", entries, err)
	}
}
