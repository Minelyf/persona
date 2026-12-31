package localext

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantskills"
	"github.com/nwverse/persona/server/internal/nodeproto"
)

func agentSkillFiles() map[string][]byte {
	return map[string][]byte{
		"SKILL.md":       []byte("---\nname: trip-notes\ndescription: Keep notes of a trip\n---\nRun scripts/run.sh.\n"),
		"scripts/run.sh": []byte("#!/bin/sh\necho notes\n"),
	}
}

func agentSkill(name string, files map[string][]byte) nodeproto.AgentSkill {
	s := nodeproto.AgentSkill{Name: name, Extension: "trips", Digest: assistantskills.ProgramSkillDigest(agentSkillFiles())}
	if files != nil {
		s.Files = files
	}
	return s
}

func applySkills(t *testing.T, root string, skills []nodeproto.AgentSkill) ([]string, error) {
	t.Helper()
	applied, _, err := ApplyAgentSkills(nodeproto.AgentSkillsApply{Skills: skills}, root)
	if err != nil {
		return nil, err
	}
	return applied.Need, nil
}

func skillsPluginRoot(t *testing.T) string {
	t.Helper()
	root := skillTempDir(t)
	if err := assistantskills.WritePlugin(root); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestAgentSkillsApply(t *testing.T) {
	root := skillsPluginRoot(t)
	before := assistantskills.PluginPath(root)

	need, err := applySkills(t, root, []nodeproto.AgentSkill{agentSkill("trip-notes", nil)})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(need, []string{"trip-notes"}) {
		t.Fatalf("digest only: need %q, want [trip-notes]", need)
	}
	if assistantskills.PluginPath(root) != before {
		t.Fatalf("a skill the node lacks changed the plugin: %s, was %s", assistantskills.PluginPath(root), before)
	}

	need, err = applySkills(t, root, []nodeproto.AgentSkill{agentSkill("trip-notes", agentSkillFiles())})
	if err != nil {
		t.Fatal(err)
	}
	if len(need) != 0 {
		t.Fatalf("with its files: need %q", need)
	}
	plugin := assistantskills.PluginPath(root)
	if plugin == before || filepath.Dir(plugin) != root {
		t.Fatalf("the plugin after the apply is %s, want a new version under %s (was %s)", plugin, root, before)
	}
	for rel, want := range agentSkillFiles() {
		got, err := os.ReadFile(filepath.Join(plugin, "skills", "trip-notes", filepath.FromSlash(rel)))
		if err != nil || string(got) != string(want) {
			t.Fatalf("%s in the plugin: %q, %v", rel, got, err)
		}
	}
	if st, err := os.Stat(filepath.Join(plugin, "skills", "trip-notes", "scripts", "run.sh")); err != nil || runtime.GOOS != "windows" && st.Mode()&0o111 == 0 {
		t.Fatalf("the skill's script is not executable: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(plugin, "skills", "persona-office")); !os.IsNotExist(err) {
		t.Fatalf("built-in persona-office must not be in plugin: %v", err)
	}
	if got := assistantskills.AgentSkillNames(root); !slices.Equal(got, []string{"trip-notes"}) {
		t.Fatalf("the plugin's extension skills: %q", got)
	}

	need, err = applySkills(t, root, []nodeproto.AgentSkill{agentSkill("trip-notes", nil)})
	if err != nil {
		t.Fatal(err)
	}
	if len(need) != 0 || assistantskills.PluginPath(root) != plugin {
		t.Fatalf("the same set again by digest: need %q, plugin %s (was %s)", need, assistantskills.PluginPath(root), plugin)
	}
}

func TestAgentSkillsApplyWithoutSkillsChangesNothing(t *testing.T) {
	root := skillsPluginRoot(t)
	if _, err := applySkills(t, root, []nodeproto.AgentSkill{agentSkill("trip-notes", agentSkillFiles())}); err != nil {
		t.Fatal(err)
	}
	plugin := assistantskills.PluginPath(root)
	for _, label := range []string{"absent", "null"} {
		var skills []nodeproto.AgentSkill // both params {} and {"skills": null} decode to nil
		need, err := applySkills(t, root, skills)
		if err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		if len(need) != 0 {
			t.Fatalf("%s: need %q", label, need)
		}
		if assistantskills.PluginPath(root) != plugin {
			t.Fatalf("%s: the plugin is %s, was %s", label, assistantskills.PluginPath(root), plugin)
		}
		if got := assistantskills.AgentSkillNames(root); !slices.Equal(got, []string{"trip-notes"}) {
			t.Fatalf("%s: the plugin's extension skills: %q", label, got)
		}
	}
}

func TestAgentSkillsApplyEmptyRemovesThem(t *testing.T) {
	root := skillsPluginRoot(t)
	builtins := assistantskills.PluginPath(root)
	if _, err := applySkills(t, root, []nodeproto.AgentSkill{agentSkill("trip-notes", agentSkillFiles())}); err != nil {
		t.Fatal(err)
	}
	if assistantskills.PluginPath(root) == builtins {
		t.Fatal("the apply made no new version")
	}
	need, err := applySkills(t, root, []nodeproto.AgentSkill{})
	if err != nil {
		t.Fatal(err)
	}
	if len(need) != 0 {
		t.Fatalf("need %q", need)
	}
	if got := assistantskills.AgentSkillNames(root); len(got) != 0 {
		t.Fatalf("extension skills left: %q", got)
	}
	plugin := assistantskills.PluginPath(root)
	if plugin != builtins {
		t.Fatalf("the plugin is %s, want the built-ins' version %s", plugin, builtins)
	}
	if _, err := os.Stat(filepath.Join(plugin, "skills", "trip-notes")); !os.IsNotExist(err) {
		t.Fatalf("the removed skill is in the plugin: %v", err)
	}
	if _, err := os.Stat(filepath.Join(plugin, ".claude-plugin", "plugin.json")); err != nil {
		t.Fatalf("the empty plugin manifest: %v", err)
	}
}

func TestAgentSkillsApplyRefusesAnInvalidSet(t *testing.T) {
	root := skillsPluginRoot(t)
	if _, err := applySkills(t, root, []nodeproto.AgentSkill{agentSkill("trip-notes", agentSkillFiles())}); err != nil {
		t.Fatal(err)
	}
	plugin := assistantskills.PluginPath(root)
	files := map[string][]byte{"SKILL.md": []byte("---\nname: other\ndescription: other\n---\n")}
	other := nodeproto.AgentSkill{Name: "other", Extension: "trips", Digest: assistantskills.ProgramSkillDigest(files), Files: files}
	for _, name := range []string{"../escape", ".hidden", "a/b", ""} {
		bad := agentSkill(name, agentSkillFiles())
		if _, err := applySkills(t, root, []nodeproto.AgentSkill{other, bad}); err == nil {
			t.Fatalf("%q: no error", name)
		}
		if assistantskills.PluginPath(root) != plugin {
			t.Fatalf("%q: the plugin is %s, was %s", name, assistantskills.PluginPath(root), plugin)
		}
		if got := assistantskills.AgentSkillNames(root); !slices.Equal(got, []string{"trip-notes"}) {
			t.Fatalf("%q: the plugin's extension skills: %q", name, got)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "extension-skills", "other")); !os.IsNotExist(err) {
		t.Fatalf("the refused set's valid skill was kept: %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "escape")); !os.IsNotExist(err) {
		t.Fatalf("a skill was written outside the store: %v", err)
	}
}

func TestApplyGrantedProgramWritesItAndNamesNoAskProgram(t *testing.T) {
	root := skillsPluginRoot(t)
	files := map[string][]byte{
		"SKILL.md":   []byte("---\nname: persona-office\ndescription: office\n---\nRun bin/office.\n"),
		"bin/office": []byte("the office program"),
	}
	skill := nodeproto.AgentSkill{
		Name: "persona-office", Extension: "office", Digest: assistantskills.ProgramSkillDigest(files),
		Files: files, Programs: []string{"office"}, Granted: true,
	}
	need, err := applySkills(t, root, []nodeproto.AgentSkill{skill})
	if err != nil || len(need) != 0 {
		t.Fatalf("granted apply: need=%q err=%v", need, err)
	}
	plugin := assistantskills.PluginPath(root)
	programs := assistantskills.NoAskPluginPrograms(plugin)
	if len(programs) != 1 || !strings.HasSuffix(programs[0], filepath.Join("skills", "persona-office", "bin", "office")) {
		t.Fatalf("granted program rules: %v", programs)
	}

	// Without the grant the skill is not written into the Agents plugin.
	root2 := skillsPluginRoot(t)
	skill.Granted = false
	if _, err := applySkills(t, root2, []nodeproto.AgentSkill{skill}); err != nil {
		t.Fatal(err)
	}
	if got := assistantskills.AgentSkillNames(root2); len(got) != 0 {
		t.Fatalf("ungrounded grant wrote a skill: %v", got)
	}
}
