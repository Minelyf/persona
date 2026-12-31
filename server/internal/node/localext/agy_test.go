package localext

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantskills"
	"github.com/nwverse/persona/server/internal/rpc"
)

func agyRuntimeView(id string) runtimeView {
	return NewRuntimeView(id, agyAgent, true, true)
}

func TestAgySkillCatalogDiscoveryPrecedenceAndDedup(t *testing.T) {
	home := skillTempDir(t)
	p := facts{Home: home, Machine: "computer-a", AssistantRuntime: agyRuntimeView("agy")}
	agyConfig := skillTempDir(t)
	t.Setenv("ANTIGRAVITY_CLI_CONFIG_DIR", agyConfig)

	// Build a repository tree: <home>/outer/.agents/skills (outside repo) -> <home>/outer/repo (.git) -> <home>/outer/repo/sub
	outer := filepath.Join(home, "outer")
	repo := filepath.Join(outer, "repo")
	sub := filepath.Join(repo, "sub")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}

	writeSkillFile(t, filepath.Join(outer, ".agents", "skills", "outside-repo", "SKILL.md"),
		"---\nname: outside-repo\ndescription: Must not leak past repo root\n---\nInstructions\n")
	writeSkillFile(t, filepath.Join(repo, ".agents", "skills", "review", "SKILL.md"),
		"---\nname: review\ndescription: Repo root review\n---\nInstructions\n")
	writeSkillFile(t, filepath.Join(repo, ".agents", "skills", "repo-only", "SKILL.md"),
		"---\nname: repo-only\ndescription: Repo skill\n---\nInstructions\n")
	subReview := filepath.Join(sub, ".agents", "skills", "review", "SKILL.md")
	writeSkillFile(t, subReview,
		"---\nname: review\ndescription: Subdir review wins\n---\nInstructions\n")
	writeSkillFile(t, filepath.Join(sub, ".agents", "skills", "internal", "SKILL.md"),
		"---\nname: internal\nuser-invocable: false\ndescription: Hidden\n---\nInstructions\n")

	writeSkillFile(t, filepath.Join(home, ".agents", "skills", "review", "SKILL.md"),
		"---\nname: review\ndescription: User review\n---\nInstructions\n")
	userTool := filepath.Join(home, ".agents", "skills", "user-tool", "SKILL.md")
	writeSkillFile(t, userTool, "---\nname: user-tool\ndescription: From ~/.agents/skills\n---\nInstructions\n")
	writeSkillFile(t, filepath.Join(home, ".gemini", "config", "skills", "user-tool", "SKILL.md"),
		"---\nname: user-tool\ndescription: Lower-priority gemini config duplicate\n---\nInstructions\n")
	geminiTool := filepath.Join(home, ".gemini", "config", "skills", "gemini-global", "SKILL.md")
	writeSkillFile(t, geminiTool, "---\nname: gemini-global\ndescription: From ~/.gemini/config/skills\n---\nInstructions\n")

	writeSkillFile(t, filepath.Join(agyConfig, "builtin", "skills", "user-tool", "SKILL.md"),
		"---\nname: user-tool\ndescription: Builtin shadowed by user\n---\nInstructions\n")
	builtinWorkflow := filepath.Join(agyConfig, "builtin", "skills", "run-workflow", "SKILL.md")
	writeSkillFile(t, builtinWorkflow, "---\nname: run-workflow\ndescription: Builtin workflow\n---\nInstructions\n")

	catalog, err := Catalog(context.Background(), request{
		Owner: "helper-a", Machine: "computer-a", Cwd: sub, Launcher: agyAgent,
	}, p)
	if err != nil {
		t.Fatalf("agy skillCatalog: %v", err)
	}
	if catalog.Version != 1 || catalog.Complete {
		t.Fatalf("bounded local agy catalog metadata: %+v", catalog)
	}

	byName := map[string]assistantskills.Entry{}
	for _, s := range catalog.Skills {
		if _, dup := byName[s.Name]; dup {
			t.Fatalf("duplicate skill name %q in catalog: %+v", s.Name, catalog.Skills)
		}
		byName[s.Name] = s
	}
	if _, leaked := byName["outside-repo"]; leaked {
		t.Fatalf("skill outside .git root leaked into catalog: %+v", byName["outside-repo"])
	}
	if _, hidden := byName["internal"]; hidden {
		t.Fatalf("non-invocable skill appeared in catalog: %+v", byName["internal"])
	}
	want := []struct {
		name, desc, source, path string
	}{
		{"review", "Subdir review wins", "project · .", resolvedPath(t, subReview)},
		{"repo-only", "Repo skill", "project · ..", resolvedPath(t, filepath.Join(repo, ".agents", "skills", "repo-only", "SKILL.md"))},
		{"user-tool", "From ~/.agents/skills", "user", resolvedPath(t, userTool)},
		{"gemini-global", "From ~/.gemini/config/skills", "user", resolvedPath(t, geminiTool)},
		{"run-workflow", "Builtin workflow", "builtin", resolvedPath(t, builtinWorkflow)},
	}
	if len(catalog.Skills) != len(want) {
		t.Fatalf("got %d skills (%+v), want %d", len(catalog.Skills), catalog.Skills, len(want))
	}
	for _, w := range want {
		got, ok := byName[w.name]
		if !ok {
			t.Fatalf("missing skill %q from %+v", w.name, catalog.Skills)
		}
		if got.Description != w.desc || got.Source != w.source || got.Path != w.path || got.ID == "" {
			t.Fatalf("skill %q = %+v, want desc=%q source=%q path=%q", w.name, got, w.desc, w.source, w.path)
		}
	}

	asstDir := filepath.Join(home, ".persona", "assistant")
	asstSkill := filepath.Join(asstDir, ".agents", "skills", "persona-office", "SKILL.md")
	writeSkillFile(t, asstSkill, "---\nname: persona-office\ndescription: Office\n---\nInstructions\n")
	asstCatalog, err := Catalog(context.Background(), request{
		Owner: "helper-a", Machine: "computer-a", Cwd: asstDir, Launcher: agyAgent,
	}, p)
	if err != nil {
		t.Fatalf("assistant dir agy catalog: %v", err)
	}
	asstByName := map[string]assistantskills.Entry{}
	for _, s := range asstCatalog.Skills {
		asstByName[s.Name] = s
	}
	if got := asstByName["persona-office"]; got.Source != "project · ." || got.Path != resolvedPath(t, asstSkill) {
		t.Fatalf("assistant dir skill = %+v", got)
	}
	if got := asstByName["user-tool"]; got.Source != "user" {
		t.Fatalf("home skill mislabeled as project ancestor: %+v", got)
	}

	badCwd := skillTempDir(t)
	writeSkillFile(t, filepath.Join(badCwd, ".agents", "skills"), "not a directory")
	if _, err := Catalog(context.Background(), request{
		Owner: "helper-a", Machine: "computer-a", Cwd: badCwd, Launcher: agyAgent,
	}, p); err == nil {
		t.Fatal("unreadable agy skill root succeeded")
	}
}

func TestAgySkillCatalogScopeIsolationAndManagedLauncher(t *testing.T) {
	home := skillTempDir(t)
	p := facts{Home: home, Machine: "computer-a", AssistantRuntime: agyRuntimeView("agy")}
	t.Setenv("ANTIGRAVITY_CLI_CONFIG_DIR", skillTempDir(t))
	p.ManagedAgent, p.ManagedFound = "agy", true

	cwd := filepath.Join(home, ".persona", "assistant")
	file := filepath.Join(cwd, ".agents", "skills", "review", "SKILL.md")
	writeSkillFile(t, file, "---\nname: review\ndescription: Inspect boundaries\n---\nInstructions\n")

	req := request{Owner: "helper-a", Machine: "computer-a", Cwd: cwd, Launcher: agyAgent}
	catalog, err := Catalog(context.Background(), req, p)
	if err != nil || len(catalog.Skills) != 1 {
		t.Fatalf("agy catalog: %+v %v", catalog, err)
	}
	text := `<persona-context kind="skill" title="review" ref="` + catalog.Skills[0].ID + `">project</persona-context>` + "\nReview this"

	for _, boundary := range []string{"owner", "machine", "cwd", "launcher"} {
		other := req
		switch boundary {
		case "owner":
			other.Owner = "helper-b"
		case "machine":
			other.Machine = "other-machine"
		case "cwd":
			other.Cwd = skillTempDir(t)
			writeSkillFile(t, filepath.Join(other.Cwd, ".agents", "skills", "review", "SKILL.md"), "---\nname: review\n---\nOther\n")
		case "launcher":
			other.Launcher = "my-agy"
		}
		changed, err := Catalog(context.Background(), other, p)
		if err != nil {
			t.Fatalf("%s catalog: %v", boundary, err)
		}
		if _, err := assistantskills.Resolve(text, changed.Skills); err == nil {
			t.Fatalf("agy selection crossed %s boundary", boundary)
		}
	}

	withProfile := req
	withProfile.ConfigDir = "private"
	if _, err := Catalog(context.Background(), withProfile, p); err == nil {
		t.Fatal("agy accepted Claude-only config_dir")
	}

	const sid = "agy-11111111-2222-3333-4444-555555555555"
	p.RuntimeAssistant, p.HasLauncher, p.Launcher = true, true, agyAgent
	p.OwnerRuntime = agyRuntimeView(agyAgent)
	fromSession, err := Catalog(context.Background(), request{
		Owner: req.Owner, Machine: "computer-a", SessionID: sid, Cwd: cwd,
	}, p)
	if err != nil || len(fromSession.Skills) != 1 || fromSession.Skills[0].ID != catalog.Skills[0].ID {
		t.Fatalf("existing agy session catalog mismatch: %+v vs %+v (%v)", fromSession, catalog, err)
	}

	p.Launcher, p.AssistantRuntime = "", runtimeView{}
	afterReset, err := Catalog(context.Background(), request{
		Owner: req.Owner, Machine: "computer-a", SessionID: sid, Cwd: cwd,
	}, p)
	if err != nil || len(afterReset.Skills) != 1 || afterReset.Skills[0].ID != catalog.Skills[0].ID {
		t.Fatalf("stateless agy session catalog mismatch: %+v (%v)", afterReset, err)
	}
}

func TestAgySkillCatalogToRuntimeDeliveryAndFailure(t *testing.T) {
	home := skillTempDir(t)
	p := facts{Home: home, Machine: "computer-a", AssistantRuntime: agyRuntimeView("agy")}
	t.Setenv("ANTIGRAVITY_CLI_CONFIG_DIR", skillTempDir(t))

	cwd := filepath.Join(home, ".persona", "assistant")
	file := filepath.Join(cwd, ".agents", "skills", "review", "SKILL.md")
	writeSkillFile(t, file, "---\nname: review\ndescription: Review\nallowed-tools: Bash(*)\n---\n!`must-not-execute`\n")

	catalog, err := Catalog(context.Background(), request{
		Owner: "helper-a", Machine: "computer-a", Cwd: cwd, Launcher: agyAgent,
	}, p)
	if err != nil || len(catalog.Skills) != 1 {
		t.Fatalf("catalog: %+v %v", catalog, err)
	}
	text := `<persona-context kind="skill" ref="` + catalog.Skills[0].ID + `">review</persona-context>` + "\nCheck this"

	// The selection and the exact-file instruction block are what the runtime send embeds as context.
	ctx := WithOwner(context.Background(), "helper-a")
	selected, err := SelectMentions(ctx, "", cwd, agyAgent, "", text, p)
	if err != nil || len(selected) != 1 {
		t.Fatalf("agy selection: %+v %v", selected, err)
	}
	block := Instructions(selected)
	if !strings.Contains(block, resolvedPath(t, file)) ||
		!strings.Contains(block, catalog.Skills[0].ID) ||
		strings.Contains(block, "must-not-execute") ||
		strings.Contains(block, "allowed-tools: Bash") {
		t.Fatalf("unexpected skill delivery context: %s", block)
	}

	if _, err := SelectMentions(WithOwner(context.Background(), "helper-b"), "", cwd, agyAgent, "", text, p); !isSkillUnavailable(err) {
		t.Fatalf("wrong owner should fail closed: %v", err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if _, err := SelectMentions(ctx, "", cwd, agyAgent, "", text, p); !isSkillUnavailable(err) {
		t.Fatalf("deleted skill should fail closed: %v", err)
	}
	if selected, err := SelectMentions(ctx, "", cwd, agyAgent, "", "Literal @review me@example.com", p); err != nil || len(selected) != 0 {
		t.Fatalf("ordinary agy chat should not select: %v %v", selected, err)
	}
}

func isSkillUnavailable(err error) bool {
	var rpcErr *rpc.Error
	return errors.As(err, &rpcErr) && rpcErr.Code == "skill_unavailable"
}

func TestAgySkillCatalogRejectsUnsupportedRuntimesAndGuests(t *testing.T) {
	home := skillTempDir(t)
	p := facts{Home: home}
	t.Setenv("ANTIGRAVITY_CLI_CONFIG_DIR", skillTempDir(t))
	cwd := filepath.Join(home, ".persona", "assistant")
	writeSkillFile(t, filepath.Join(cwd, ".agents", "skills", "review", "SKILL.md"), "---\nname: review\n---\nInstructions\n")

	const dshID = "dsh-session"
	const ordinaryAgy = "agy-ordinary-session"
	const guestID = "550e8400-e29b-41d4-a716-446655440000"
	const claudeID = "550e8400-e29b-41d4-a716-446655440001"

	agy := agyRuntimeView("agy")
	dsh := NewRuntimeView("dsh", "dsh", true, true)
	runtimes := map[string]runtimeView{agyAgent: agy, "dsh": dsh}
	owners := map[string]runtimeView{dshID: dsh, ordinaryAgy: NewRuntimeView(ordinaryAgy, agyAgent, false, true)}
	cases := []struct {
		name string
		req  request
	}{
		{"dsh new session", request{Owner: "helper", Machine: "computer-a", Cwd: cwd, Launcher: "dsh"}},
		{"dsh existing session", request{Owner: "helper", Machine: "computer-a", SessionID: dshID, Cwd: cwd}},
		{"dsh existing session spoofing agy launcher", request{Owner: "helper", Machine: "computer-a", SessionID: dshID, Cwd: cwd, Launcher: agyAgent}},
		{"non-assistant runtime launcher", request{Owner: "helper", Machine: "computer-a", Cwd: cwd, Launcher: "plain-rt"}},
		{"ordinary non-assistant agy session", request{Owner: "helper", Machine: "computer-a", SessionID: ordinaryAgy, Cwd: cwd, Launcher: agyAgent}},
		{"existing claude session with agy launcher", request{Owner: "helper", Machine: "computer-a", SessionID: claudeID, Cwd: cwd, Launcher: agyAgent}},
		{"guest session", request{Owner: "helper", Machine: "computer-a", SessionID: guestID, Cwd: cwd, Launcher: agyAgent}},
	}
	for _, tc := range cases {
		p.RuntimeAssistant = tc.req.SessionID == dshID
		p.OwnerRuntime = owners[tc.req.SessionID]
		p.RuntimeSessionID = tc.req.SessionID == ordinaryAgy
		p.AssistantRuntime = runtimes[tc.req.Launcher]
		p.RuntimeOf = NewRuntimeView("plain-rt", "plain-rt", false, tc.req.Launcher == "plain-rt")
		p.Guest = tc.req.SessionID == guestID
		if _, err := Catalog(context.Background(), tc.req, p); err == nil {
			t.Errorf("%s: expected error, got catalog", tc.name)
		}
	}

	// The send path refuses the same references through the session catalog.
	for _, id := range []string{dshID, ordinaryAgy} {
		p := facts{Home: home, RuntimeAssistant: id == dshID, RuntimeSessionID: true, OwnerRuntime: owners[id]}
		if _, err := SelectSessionMentions(WithOwner(context.Background(), "helper"), id,
			`<persona-context kind="skill" ref="deadbeef">review</persona-context>`+"\nReview", p); !isSkillUnavailable(err) {
			t.Fatalf("%s send should fail closed: %v", id, err)
		}
	}
}

func TestAgyConnectedPreservesBuiltinUUIDSessionWithOmittedLauncher(t *testing.T) {
	home := skillTempDir(t)
	agy := agyRuntimeView("agy")
	p := facts{Home: home, Machine: "computer-a", AgentFamily: "claude", HasLauncher: true, Launcher: "claude"}
	t.Setenv("ANTIGRAVITY_CLI_CONFIG_DIR", skillTempDir(t))

	cwd, profile := skillTempDir(t), skillTempDir(t)
	claudeSkill := filepath.Join(profile, "skills", "claude-review", "SKILL.md")
	writeSkillFile(t, claudeSkill, "---\nname: claude-review\ndescription: Built-in Claude skill\n---\nInstructions\n")
	writeSkillFile(t, filepath.Join(cwd, ".agents", "skills", "agy-only", "SKILL.md"),
		"---\nname: agy-only\ndescription: Agy skill\n---\nInstructions\n")

	const claudeID = "550e8400-e29b-41d4-a716-446655440010"
	const managedClaudeID = "550e8400-e29b-41d4-a716-446655440011"
	catalog, err := Catalog(context.Background(), request{
		Owner: "helper-a", Machine: "computer-a", SessionID: claudeID, Cwd: cwd, ConfigDir: profile,
	}, p)
	if err != nil || len(catalog.Skills) != 1 || catalog.Skills[0].Name != "claude-review" || catalog.Skills[0].Path != resolvedPath(t, claudeSkill) {
		t.Fatalf("expected built-in Claude catalog, got %+v (%v)", catalog.Skills, err)
	}
	text := `<persona-context kind="skill" ref="` + catalog.Skills[0].ID + `">claude-review</persona-context>` + "\nCheck this"
	ctx := WithOwner(context.Background(), "helper-a")
	for _, sendLauncher := range []string{"", "claude"} {
		selected, err := SelectMentions(ctx, claudeID, cwd, sendLauncher, profile, text, p)
		if err != nil || len(selected) != 1 || selected[0].Path != resolvedPath(t, claudeSkill) {
			t.Fatalf("selectedSkills(launcher=%q) failed: %+v %v", sendLauncher, selected, err)
		}
	}

	p.Launcher, p.ManagedAgent, p.ManagedFound = "gw-claude", "claude", true
	managedCatalog, err := Catalog(context.Background(), request{
		Owner: "helper-a", Machine: "computer-a", SessionID: managedClaudeID, Cwd: cwd, ConfigDir: profile,
	}, p)
	if err != nil || len(managedCatalog.Skills) != 1 || managedCatalog.Skills[0].Name != "claude-review" {
		t.Fatalf("managed Claude UUID session with omitted launcher failed: %+v (%v)", managedCatalog.Skills, err)
	}
	managedText := `<persona-context kind="skill" ref="` + managedCatalog.Skills[0].ID + `">claude-review</persona-context>` + "\nCheck this"
	for _, sendLauncher := range []string{"", "gw-claude"} {
		if selected, err := SelectMentions(ctx, managedClaudeID, cwd, sendLauncher, profile, managedText, p); err != nil || len(selected) != 1 {
			t.Fatalf("managed Claude selectedSkills(launcher=%q) mismatch: %+v %v", sendLauncher, selected, err)
		}
	}

	p.AssistantRuntime = agy
	if _, err := Catalog(context.Background(), request{
		Owner: "helper-a", Machine: "computer-a", SessionID: claudeID, Cwd: cwd, Launcher: agyAgent,
	}, p); err == nil {
		t.Fatal("explicit agy launcher on UUID Claude session must be rejected")
	}
}

func TestAgySkillCatalogRequiresOwningConnection(t *testing.T) {
	in := request{Owner: "helper", Cwd: t.TempDir(), Launcher: agyAgent, SessionID: "agy-session"}
	p := facts{RuntimeAssistant: true, AssistantRuntime: agyRuntimeView(agyAgent), OwnerRuntime: agyRuntimeView(agyAgent)}
	p.AssistantRuntime.Serial, p.OwnerRuntime.Serial = 1, 2
	if _, err := ResolveTarget(in, p); err == nil {
		t.Fatal("a different connection with the same runtime ID supplied the session catalog")
	}
	p.AssistantRuntime.Serial = p.OwnerRuntime.Serial
	if target, err := ResolveTarget(in, p); err != nil || !target.Agy {
		t.Fatalf("owning connection was refused: %+v, %v", target, err)
	}
}
