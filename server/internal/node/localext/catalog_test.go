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

func managedFacts(t *testing.T) facts {
	t.Helper()
	p := facts{Home: skillTempDir(t), Machine: "computer-a", AgentFamily: "claude"}
	file, dir := filepath.Join(skillTempDir(t), "managed-settings.json"), filepath.Join(skillTempDir(t), "managed-settings.d")
	p.ManagedPaths = managedSettingsPaths{MacFiles: []string{file}, MacDirs: []string{dir}}
	t.Setenv("ProgramFiles", "")
	return p
}

func TestSkillCatalogIsolationProfilesDeletionAndFailure(t *testing.T) {
	p := managedFacts(t)
	cwd, profile := skillTempDir(t), skillTempDir(t)
	file := filepath.Join(profile, "skills", "review", "SKILL.md")
	writeSkillFile(t, file, "---\nname: review\ndescription: Inspect boundaries\n---\nPrivate instructions\n")
	request := request{Owner: "helper-a", Machine: "computer-a", Cwd: cwd, Launcher: "claude", ConfigDir: profile}
	ctx := context.Background()
	catalog, err := Catalog(ctx, request, p)
	if err != nil || len(catalog.Skills) != 1 || catalog.Complete {
		t.Fatalf("bounded effective profile: %+v %v", catalog, err)
	}
	text := `<persona-context kind="skill" title="review" ref="` + catalog.Skills[0].ID + `">user</persona-context>` + "\nReview this"
	for _, field := range []string{"assistant", "machine", "profile"} {
		other := request
		switch field {
		case "assistant":
			other.Owner = "helper-b"
		case "machine":
			other.Machine = "computer-b"
		case "profile":
			other.ConfigDir = skillTempDir(t)
		}
		changed, err := Catalog(ctx, other, p)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := assistantskills.Resolve(text, changed.Skills); err == nil {
			t.Fatalf("selection crossed %s boundary", field)
		}
	}
	writeSkillFile(t, filepath.Join(profile, "settings.json"), `{"skillOverrides":{"review":"off"}}`)
	disabled, err := Catalog(ctx, request, p)
	if err != nil || len(disabled.Skills) != 0 {
		t.Fatalf("disabled skills visible: %+v %v", disabled, err)
	}
	writeSkillFile(t, filepath.Join(profile, "settings.json"), `{}`)
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	missing, err := Catalog(ctx, request, p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := assistantskills.Resolve(text, missing.Skills); err == nil {
		t.Fatal("removed skill silently resolved")
	}
	writeSkillFile(t, filepath.Join(profile, "settings.json"), `{broken`)
	if _, err := Catalog(ctx, request, p); err == nil {
		t.Fatal("broken settings reported an authoritative inventory")
	}
	if selected, err := SelectMentions(ctx, "", cwd, "claude", "", "Literal @review me@example.com", p); err != nil || len(selected) != 0 {
		t.Fatalf("ordinary chat depends on catalog: %v", err)
	}
}

func TestClaudeSkillCatalogDoesNotBypassCustomizationOrSkillPermissions(t *testing.T) {
	p := managedFacts(t)
	profile, cwd := skillTempDir(t), skillTempDir(t)
	entries := []assistantskills.Entry{{Name: "review", Path: "/fixture/SKILL.md"}}
	for _, settings := range []string{
		`{"strictPluginOnlyCustomization":true}`,
		`{"strictPluginOnlyCustomization":["skills"]}`,
		`{"permissions":{"deny":["Skill(review)"]}}`,
		`{"permissions":{"ask":["Skill"]}}`,
	} {
		writeSkillFile(t, filepath.Join(profile, "settings.json"), settings)
		if _, err := VisibleClaudeSkills(entries, profile, cwd, readSettingsFile, readManagedSettings(p)); err == nil {
			t.Fatalf("exact-file adapter must not bypass policy: %s", settings)
		}
	}
	writeSkillFile(t, filepath.Join(profile, "settings.json"), `{}`)
	writeSkillFile(t, filepath.Join(profile, "remote-settings.json"), `{"strictPluginOnlyCustomization":["skills"]}`)
	if _, err := VisibleClaudeSkills(entries, profile, cwd, readSettingsFile, readManagedSettings(p)); err == nil {
		t.Fatal("managed policy cache must not be bypassed by exact-file instructions")
	}
}

func TestClaudeSkillCatalogRespectsLauncherSettings(t *testing.T) {
	p := managedFacts(t)
	p.OwnSettings = `{"permissions":{"deny":["Skill(review)"]}}`
	profile, cwd := skillTempDir(t), skillTempDir(t)
	writeSkillFile(t, filepath.Join(profile, "skills", "review", "SKILL.md"), "---\nname: review\n---\nInstructions\n")
	_, err := Catalog(context.Background(), request{Owner: "helper", Cwd: cwd, Launcher: "policy-claude", ConfigDir: profile}, p)
	if err == nil {
		t.Fatal("launcher Skill deny policy was bypassed")
	}
}

// fakeManagedSettings points the catalog's administrator paths at a temp file and directory.
func fakeManagedSettings(t *testing.T, p *facts) (file, dir string) {
	t.Helper()
	file, dir = filepath.Join(skillTempDir(t), "managed-settings.json"), filepath.Join(skillTempDir(t), "managed-settings.d")
	p.ManagedPaths = managedSettingsPaths{MacFiles: []string{file}, MacDirs: []string{dir}}
	t.Setenv("ProgramFiles", "")
	return file, dir
}

func TestClaudeSkillCatalogFollowsManagedSettings(t *testing.T) {
	p := managedFacts(t)
	file, dir := fakeManagedSettings(t, &p)
	profile, cwd := skillTempDir(t), skillTempDir(t)
	visible := func() ([]string, error) {
		entries := []assistantskills.Entry{{Name: "review", Path: "/fixture/review/SKILL.md"}, {Name: "deploy", Path: "/fixture/deploy/SKILL.md"}}
		out, err := VisibleClaudeSkills(entries, profile, cwd, readSettingsFile, readManagedSettings(p), map[string]any{"skillOverrides": map[string]any{"review": "on"}})
		names := []string{}
		for _, e := range out {
			names = append(names, e.Name)
		}
		return names, err
	}
	reset := func() {
		for _, path := range []string{file, dir, filepath.Join(profile, "remote-settings.json")} {
			if err := os.RemoveAll(path); err != nil {
				t.Fatal(err)
			}
		}
	}
	listed := func(what string, want ...string) {
		t.Helper()
		if names, err := visible(); err != nil || strings.Join(names, ",") != strings.Join(want, ",") {
			t.Fatalf("%s: got %v %v, want %v", what, names, err, want)
		}
	}

	if m, err := readSettingsFile(file); err != nil || m == nil || len(m) != 0 {
		t.Fatalf("a missing managed-settings.json: %v %v, want an empty map", m, err)
	}
	listed("no managed settings", "review", "deploy")
	writeSkillFile(t, file, `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"/opt/example/hook"}]}]}}`)
	writeSkillFile(t, filepath.Join(dir, "10-hooks.json"), `{"hooks":{}}`)
	listed("hooks only", "review", "deploy")

	deny := `{"permissions":{"deny":["Skill(review)"]}}`
	for _, c := range []struct{ what, path, body string }{
		{"deny rule in managed-settings.json", file, deny},
		{"deny rule in a drop-in", filepath.Join(dir, "20-skills.json"), `{"permissions":{"deny":["Skill"]}}`},
		{"ask rule in a drop-in", filepath.Join(dir, "20-skills.json"), `{"permissions":{"ask":["Skill(deploy *)"]}}`},
		{"strict plugin-only list", file, `{"strictPluginOnlyCustomization":["skills"]}`},
		{"strict plugin-only true", filepath.Join(dir, "20-strict.json"), `{"strictPluginOnlyCustomization":true}`},
		{"strict plugin-only it cannot read", file, `{"strictPluginOnlyCustomization":"skills"}`},
		{"policy helper", file, `{"policyHelper":{"path":"/opt/example/policy-helper"}}`},
		{"malformed managed-settings.json", file, `{broken`},
		{"malformed drop-in", filepath.Join(dir, "20-broken.json"), `{"permissions":`},
		{"null", file, `null`},
		{"not an object", filepath.Join(dir, "20-list.json"), `[]`},
		{"drop-in directory that cannot be listed", dir, `{}`},
		{"server-policy cache", filepath.Join(profile, "remote-settings.json"), `{}`},
	} {
		reset()
		writeSkillFile(t, c.path, c.body)
		if names, err := visible(); err == nil {
			t.Fatalf("%s: listed %v", c.what, names)
		}
	}
	reset()
	if err := os.MkdirAll(file, 0o700); err != nil { // there, but cannot be read as a file
		t.Fatal(err)
	}
	if names, err := visible(); err == nil {
		t.Fatalf("unreadable managed-settings.json: listed %v", names)
	}
	reset()
	writeSkillFile(t, filepath.Join(dir, ".20-skills.json"), deny) // Claude Code skips hidden files
	writeSkillFile(t, filepath.Join(dir, "notes.txt"), `{broken`)  // and files that do not end in .json
	listed("hidden and non-JSON drop-ins", "review", "deploy")

	reset()
	writeSkillFile(t, file, `{"skillOverrides":{"review":"off"}}`)
	for _, lower := range []string{filepath.Join(profile, "settings.json"), filepath.Join(cwd, ".claude", "settings.json"),
		filepath.Join(cwd, ".claude", "settings.local.json")} {
		writeSkillFile(t, lower, `{"skillOverrides":{"review":"on"}}`)
	}
	listed("managed off over every lower on", "deploy")
	writeSkillFile(t, filepath.Join(dir, "20-on.json"), `{"skillOverrides":{"review":"on"}}`)
	writeSkillFile(t, filepath.Join(dir, "10-off.json"), `{"skillOverrides":{"review":"off","deploy":"off"}}`)
	writeSkillFile(t, filepath.Join(dir, "30-unreadable.json"), `{"skillOverrides":{"deploy":true}}`)
	listed("drop-ins in order", "review")

	linux, programFiles := skillTempDir(t), skillTempDir(t)
	p.ManagedPaths = managedSettingsPaths{LinuxFiles: []string{filepath.Join(linux, "managed-settings.json")}, LinuxDirs: []string{filepath.Join(linux, "managed-settings.d")}}
	t.Setenv("ProgramFiles", programFiles)
	for _, path := range []string{filepath.Join(linux, "managed-settings.json"), filepath.Join(linux, "managed-settings.d", "x.json"),
		filepath.Join(programFiles, "ClaudeCode", "managed-settings.json"), filepath.Join(programFiles, "ClaudeCode", "managed-settings.d", "x.json")} {
		writeSkillFile(t, path, deny)
		if names, err := visible(); err == nil {
			t.Fatalf("%s not read: listed %v", path, names)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCLISkillCatalogDoesNotExposeSkillDirectory(t *testing.T) {
	p := managedFacts(t)
	profile := skillTempDir(t)
	writeSkillFile(t, filepath.Join(profile, "skills", "example", "SKILL.md"), "---\nname: example\n---\nNotes.\n")
	catalog, err := Catalog(t.Context(), request{Owner: "manager", Launcher: "claude", Cwd: skillTempDir(t), ConfigDir: profile}, p)
	if err != nil || len(catalog.Skills) != 1 {
		t.Fatalf("skill discovery = %+v, %v", catalog, err)
	}
	raw, err := json.Marshal(catalog)
	if err != nil || strings.Contains(string(raw), "SKILL.md") || strings.Contains(string(raw), profile) {
		t.Fatalf("skill catalog exposed its path: %s, %v", raw, err)
	}
}

func TestClaudeSkillCatalogUsesClaudeSettingsEncoding(t *testing.T) {
	p := managedFacts(t)
	in := request{Owner: "helper", Launcher: "claude", ConfigDir: skillTempDir(t), Cwd: skillTempDir(t)}
	writeSkillFile(t, filepath.Join(in.ConfigDir, "skills", "review", "SKILL.md"), "---\nname: review\ndescription: Review\n---\nRead this.\n")
	settings := filepath.Join(in.ConfigDir, "settings.json")
	writeSkillFile(t, settings, " \n")
	got, err := Catalog(t.Context(), in, p)
	if err != nil || len(got.Skills) != 1 {
		t.Errorf("blank settings = %+v, %v", got, err)
	}
	writeSkillFile(t, settings, "\ufeff"+`{"skillOverrides":{"review":"off"}}`)
	got, err = Catalog(t.Context(), in, p)
	if err != nil || len(got.Skills) != 0 {
		t.Errorf("settings with UTF-8 BOM = %+v, %v", got, err)
	}
}
