package sessionops_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantskills"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/compat"
	"github.com/nwverse/persona/server/internal/node/agentexec"
	"github.com/nwverse/persona/server/internal/node/agentexec/modelswitch"
	"github.com/nwverse/persona/server/internal/node/assistant"
	"github.com/nwverse/persona/server/internal/nodeproto"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestAgentSkillsCapabilityAnnounced(t *testing.T) {
	if !slices.Contains(nodeproto.Announced, nodeproto.AgentSkills) {
		t.Fatalf("nodeproto.Announced missing %q", nodeproto.AgentSkills)
	}
	n := startNode(t, nil)
	got := n.call("node.info", map[string]any{"manager_features": []string{nodeproto.DeferredClaudeVersion}})
	var info proto.NodeInfo
	if err := json.Unmarshal([]byte(got.result), &info); err != nil || !slices.Contains(info.Capabilities, nodeproto.AgentSkills) {
		t.Fatalf("node.info capabilities %v missing %q: %v", info.Capabilities, nodeproto.AgentSkills, err)
	}
}

func skillTestFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// grantedOfficeProgram is where the office extension's program is in a persona-office skill on this computer.
var grantedOfficeProgram = assistantskills.ProgramFile("office", runtime.GOOS)

// grantedOfficeFiles are the office extension's persona-office skill: its own SKILL.md and its program, no office.sh.
func grantedOfficeFiles() map[string][]byte {
	return map[string][]byte{
		"SKILL.md":           []byte("---\nname: persona-office\ndescription: the office extension's\n---\nRun bin/office.\n"),
		grantedOfficeProgram: []byte("the office program"),
	}
}

// grantedOfficeSkill is the office extension's persona-office as agent.skills.apply sends it, granted the built-in's
// place, with its files.
func grantedOfficeSkill() map[string]any {
	files := grantedOfficeFiles()
	return map[string]any{"name": "persona-office", "plugin": "office", "digest": assistantskills.ProgramSkillDigest(files),
		"files": files, "programs": []string{"office"}, "granted": true}
}

func agentSkillFiles() map[string][]byte {
	return map[string][]byte{
		"SKILL.md":       []byte("---\nname: trip-notes\ndescription: Keep notes of a trip\n---\nRun scripts/run.sh.\n"),
		"scripts/run.sh": []byte("echo notes\n"),
	}
}

func agentSkill(name string, files map[string][]byte) map[string]any {
	s := map[string]any{"name": name, "plugin": "trips", "digest": assistantskills.ProgramSkillDigest(agentSkillFiles())}
	if files != nil {
		s["files"] = files
	}
	return s
}

// Start an Agent after applying a full skill set, and inspect the command
// captured by the terminal that would actually execute it.
func startWithAgentSkill(t *testing.T, skill map[string]any) (before, plugin, line string) {
	t.Helper()
	n := startNode(t, nil)
	installStartClaude(t, startClaudeScript)
	h := n.listenTerminal()
	home := os.Getenv("HOME")
	cwd := filepath.Join(home, "proj")
	if err := os.MkdirAll(cwd, 0o700); err != nil {
		t.Fatal(err)
	}
	const id = "ca000000-1111-4222-8333-000000000001"
	h.setScreen(claudeScreenFixture(t, "claude-2.1.312-empty-162.txt"), claudeScreenFixture(t, "claude-2.1.312-empty-162.ansi"))
	h.setBeforeAnswer(func(method string, _ json.RawMessage) {
		if method == "pane.send_input" {
			h.configureClaude(id, proto.StatusIdle, cwd)
		}
	})
	n.configure()
	root := filepath.Join(home, ".persona", "agent-plugin")
	if err := assistantskills.WritePlugin(root); err != nil {
		t.Fatal(err)
	}
	before = assistantskills.PluginPath(root)
	got := n.call(nodeproto.MethodAgentSkillsApply, map[string]any{"skills": []any{skill}})
	var applied nodeproto.AgentSkillsApplied
	if err := json.Unmarshal([]byte(got.result), &applied); err != nil || applied.Need == nil || len(applied.Need) != 0 {
		t.Fatalf("agent.skills.apply: %+v", got)
	}
	plugin = assistantskills.PluginPath(root)
	n.must("session.start", map[string]any{"launcher": "claude", "session_id": id, "cwd": cwd})
	line = startScriptClaudeLine(h.startScript())
	for _, arg := range []string{"HERDR_AGENT=claude claude --session-id " + id, "--mcp-config ", "--strict-mcp-config", "--plugin-dir " + plugin, "--plugin-dir " + filepath.Join(home, ".persona", "claude-hooks")} {
		if !strings.Contains(strings.ReplaceAll(line, "'", ""), arg) {
			t.Errorf("start missing %q: %s", arg, line)
		}
	}
	return before, plugin, line
}

func checkAgentSkillTools(t *testing.T, line string, extra ...string) {
	t.Helper()
	tools := append(compat.MCPAllowedToolNames(assistantwire.AgentOwnTools), extra...)
	want := "--allowedTools " + strings.Join(tools, ",") + " "
	if !strings.Contains(strings.ReplaceAll(line, "'", ""), want) || strings.Contains(line, "office.sh") {
		t.Errorf("start tools in %q, want %q", line, want)
	}
}

func TestAgentStartLoadsTheAppliedSkills(t *testing.T) {
	before, plugin, line := startWithAgentSkill(t, agentSkill("trip-notes", agentSkillFiles()))
	if plugin == before || strings.Contains(line, before+string(filepath.Separator)) || strings.Contains(line, "trip-notes") {
		t.Fatalf("unexpected plugin version or tool grant: %s", line)
	}
	if _, err := os.Stat(filepath.Join(plugin, "skills", "trip-notes", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	checkAgentSkillTools(t, line)
}

func TestAgentAllowsTheGrantedOfficeProgram(t *testing.T) {
	before, plugin, line := startWithAgentSkill(t, grantedOfficeSkill())
	if plugin == before || filepath.Dir(plugin) != filepath.Dir(before) {
		t.Fatalf("the plugin after the grant is %s (was %s)", plugin, before)
	}
	program := filepath.Join(plugin, "skills", "persona-office", filepath.FromSlash(grantedOfficeProgram))
	if !filepath.IsAbs(program) {
		t.Fatalf("the program's path %s is not absolute", program)
	}
	checkAgentSkillTools(t, line, "Bash("+program+" *)")
	if got := assistantskills.NoAskPluginPrograms(plugin); !slices.Equal(got, []string{program}) {
		t.Fatalf("granted programs: %q", got)
	}
	if _, err := os.Lstat(filepath.Join(plugin, "skills", "persona-office", "scripts", "office.sh")); !os.IsNotExist(err) {
		t.Fatalf("the granted version carries legacy office.sh: %v", err)
	}
	if got := assistantskills.NoAskPluginPrograms(before); len(got) != 0 {
		t.Fatalf("the prior version acquired grants: %q", got)
	}
}

func TestAgentRejectsUngrantedOfficeSkill(t *testing.T) {
	for _, name := range []string{"not granted", "another extension"} {
		t.Run(name, func(t *testing.T) {
			skill := grantedOfficeSkill()
			if name == "not granted" {
				delete(skill, "granted")
			} else {
				skill["plugin"] = "ext.office"
			}
			before, plugin, line := startWithAgentSkill(t, skill)
			if plugin != before {
				t.Fatalf("an ungranted persona-office moved the plugin to %s", plugin)
			}
			checkAgentSkillTools(t, line)
		})
	}
}

func applyOfficeGrant(t *testing.T, dir string, granted bool) {
	t.Setenv("PERSONA_PLUGIN_SKILLS_DIR", dir)
	f := grantedOfficeFiles()
	if need, err := assistantskills.ApplyPlugins(dir, []assistantskills.PluginSkill{{Name: "persona-office", Plugin: "office", Digest: assistantskills.ProgramSkillDigest(f), Files: f, Programs: []string{"office"}, Granted: granted}}); err != nil || len(need) != 0 {
		t.Fatalf("apply persona-office grant (granted=%v): need %v, err %v", granted, need, err)
	}
}

func assistantSkillTools(t *testing.T, n *testNode) string {
	t.Helper()
	res := startAssistantReplyOf(t, n.call("assistant.send", map[string]any{"launcher": "claude", "cwd": startAssistantDir()}))
	// The send reply can arrive before the child finishes recording its arguments.
	n.until("Claude startup arguments", func() bool { return len(starts(res.SessionID)) > 0 })
	args := starts(res.SessionID)
	if len(args) != 1 {
		t.Fatalf("assistant starts = %d", len(args))
	}
	_, after, found := strings.Cut(args[0], "[--allowedTools] [")
	tools, _, _ := strings.Cut(after, "]")
	if !found {
		t.Fatal("assistant started without --allowedTools")
	}
	return tools
}

// The assistant whose skills hold the copy of the office extension's granted persona-office (the plugin skills'
// record grants it, Sync copied it in despite a user's persona-office) is allowed that copy's program at its exact
// path. A copy changed on disk loses the rule; once the manager no longer grants it, the next Sync removes the
// granted copy and leaves no persona-office skill or no-ask rule.
func TestAssistantAllowsTheGrantedOfficeProgram(t *testing.T) {
	plugins := t.TempDir()
	n := startNode(t, nil)
	n.configure()
	installStartClaude(t, startClaudeScript)
	const assistantAllowedTools = "mcp__persona"
	skills := filepath.Join(startAssistantDir(), ".claude", "skills")
	program := filepath.Join(skills, "persona-office", filepath.FromSlash(grantedOfficeProgram))
	user := t.TempDir()
	skillTestFile(t, filepath.Join(user, "persona-office", "SKILL.md"), "---\nname: persona-office\ndescription: mine\n---\n")

	applyOfficeGrant(t, plugins, true)
	if err := assistantskills.Sync(skills, user, assistantskills.Selection{}, t.Logf); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Lstat(filepath.Join(skills, "persona-office")); err != nil || !st.IsDir() {
		t.Fatalf("persona-office after Sync is not a copy: %v", err)
	}
	if got := readFileString(t, filepath.Join(skills, "persona-office", "SKILL.md")); got != string(grantedOfficeFiles()["SKILL.md"]) {
		t.Fatalf("the assistant's persona-office is not the granted one: %q", got)
	}
	want := assistantAllowedTools + ",Bash(" + program + " *)"
	if got := assistantSkillTools(t, n); got != want {
		t.Fatalf("%s\nwant %s", got, want)
	}

	// The copy changed on disk is no longer the one granted.
	skillTestFile(t, program, "not the program granted")
	if got := assistantSkillTools(t, n); got != assistantAllowedTools {
		t.Fatalf("a changed copy keeps the rule: %s", got)
	}

	// Revoked: the manager sends it without the grant; the next Sync removes the granted copy and issues no rule.
	applyOfficeGrant(t, plugins, false)
	if err := assistantskills.Sync(skills, user, assistantskills.Selection{}, t.Logf); err != nil {
		t.Fatal(err)
	}
	if got := assistantSkillTools(t, n); got != assistantAllowedTools {
		t.Fatalf("after the revoke: %s\nwant %s", got, assistantAllowedTools)
	}
	if _, err := os.Lstat(filepath.Join(skills, "persona-office")); !os.IsNotExist(err) {
		t.Fatalf("persona-office stayed after the revoke: %v", err)
	}
}

// readFileString reads p, failing the test when it cannot.
func readFileString(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A running Claude assistant reads its no-ask rules only at start: once they change under it (the built-in's script
// written, a granted skill come or gone), the next idle message resumes it in a fresh process (noAskStale); while
// they stay, it is left running.
func TestAssistantRestartsWhenItsNoAskRulesChange(t *testing.T) {
	// #49357 removed the built-in persona-office; granting its extension skill makes Sync write a real no-ask rule.
	applyOfficeGrant(t, t.TempDir(), true)
	cwd, skills := t.TempDir(), filepath.Join(t.TempDir(), ".claude", "skills")
	start := agentexec.ProcessStart{Agent: "claude", Cwd: cwd, NoAskSkills: skills, NoAsk: assistantskills.NoAskKey(skills)}
	p := assistant.NewProcess(start, agentexec.ProcessRun{}, modelswitch.Execution{}, nil)
	if p.NoAskStale() {
		t.Fatal("nothing changed, yet stale")
	}
	if err := assistantskills.Sync(skills, t.TempDir(), assistantskills.Selection{}, func(string, ...any) {}); err != nil {
		t.Fatal(err)
	}
	if key := assistantskills.NoAskKey(skills); key == "" || !p.NoAskStale() {
		t.Fatalf("granted rules changed NoAskKey but process not stale (key empty=%v)", key == "")
	}
	start.NoAsk = assistantskills.NoAskKey(skills)
	p = assistant.NewProcess(start, agentexec.ProcessRun{}, modelswitch.Execution{}, nil)
	if p.NoAskStale() {
		t.Fatal("started with the rules of now, yet stale")
	}
	codex := assistant.NewProcess(agentexec.ProcessStart{Agent: "codex", Cwd: cwd, NoAskSkills: skills}, agentexec.ProcessRun{}, modelswitch.Execution{}, nil)
	if codex.NoAskStale() {
		t.Fatal("Codex's app-server is left as it is")
	}
}
