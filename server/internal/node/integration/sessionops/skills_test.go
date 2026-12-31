package sessionops_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantskills"
	"github.com/nwverse/persona/server/internal/proto"
)

const skillOwner = "agents:helper"

func reviewSkill(t *testing.T, dir string) string {
	t.Helper()
	file := filepath.Join(dir, "skills", "review", "SKILL.md")
	skillTestFile(t, file, "---\nname: review\ndescription: Review\nallowed-tools: Bash(*)\n---\n!`must-not-execute`\n")
	path, err := filepath.EvalSymlinks(file)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func reviewSelection(t *testing.T, got reply) (id, text string) {
	t.Helper()
	var catalog assistantskills.Catalog
	if err := json.Unmarshal([]byte(got.result), &catalog); err != nil || catalog.Version != 1 || len(catalog.Skills) != 1 || catalog.Skills[0].Name != "review" || catalog.Skills[0].ID == "" {
		t.Fatalf("skill catalog: %+v, %v", got, err)
	}
	id = catalog.Skills[0].ID
	return id, `<persona-context kind="skill" ref="` + id + `">review</persona-context>` + "\nReview"
}

func checkSkillInstructions(t *testing.T, got, file, id string) {
	t.Helper()
	if !strings.Contains(got, "Instruction file:") || !strings.Contains(got, file) || !strings.Contains(got, id) ||
		strings.Contains(got, "must-not-execute") || strings.Contains(got, "allowed-tools: Bash") {
		t.Fatalf("missing or unsafe skill instructions: %s", got)
	}
}

func TestSkillDeliveryClaudeSourceProfile(t *testing.T) {
	n := startNode(t, nil)
	n.configure()
	installStartClaude(t, startClaudeScript)
	cwd, profile := startAssistantDir(), t.TempDir()
	file := reviewSkill(t, profile)
	session := startAssistantReplyOf(t, n.call("assistant.send", map[string]any{
		"cwd": cwd, "launcher": "claude", "config_dir": profile, "permission_mode": "default",
	})).SessionID
	id, text := reviewSelection(t, n.ask("skills.list", session, map[string]any{
		"catalog": true, "cwd": cwd, "launcher": "claude", "machine_id": "box", "skill_owner": skillOwner,
	}))
	n.must("assistant.content", map[string]any{"session_id": session, "cwd": cwd, "launcher": "claude", "skill_owner": skillOwner, "text": text})
	n.must("assistant.send", map[string]any{"session_id": session, "launcher": "claude", "skill_owner": skillOwner, "text": text, "resume_only": true, "task_input": true})
	n.until("Claude received the skill", func() bool { return startUserWrites(t) == 1 })
	checkSkillInstructions(t, readFileString(t, filepath.Join(os.Getenv("HOME"), "stdin")), file, id)
}

func TestSkillDeliveryClaudePane(t *testing.T) {
	n, h, cwd := claudeTerminalWithState(t, proto.StatusIdle, map[string]any{claudeID: map[string]any{"launcher": "claude", "config_dir": "default"}})
	installStartClaude(t, startClaudeScript)
	home := os.Getenv("HOME")
	writeClaudeTranscript(t, home, cwd, claudeID, claudeUserLine(cwd, "earlier"))
	file := reviewSkill(t, filepath.Join(cwd, ".claude"))
	id, text := reviewSelection(t, n.ask("session.skills", claudeID, map[string]any{"skill_owner": skillOwner}))
	h.setBeforeAnswer(func(method string, raw json.RawMessage) {
		if method == "agent.prompt" {
			var p struct{ Text string }
			if err := json.Unmarshal(raw, &p); err != nil {
				t.Error(err)
			}
			if err := appendClaudeTranscriptE(home, cwd, claudeID, claudeUserLine(cwd, p.Text)); err != nil {
				t.Error(err)
			}
		}
	})
	read(t, n.ask(send, claudeID, map[string]any{"skill_owner": skillOwner, "text": text}), delivered)
	writes := h.typedMethods("agent.prompt")
	if len(writes) != 1 {
		t.Fatalf("pane received %d prompts", len(writes))
	}
	checkSkillInstructions(t, writes[0], file, id)
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if got := n.ask(send, claudeID, map[string]any{"skill_owner": skillOwner, "text": text}); got.code != "skill_unavailable" || len(h.typedMethods("agent.prompt")) != 1 {
		t.Fatalf("deleted skill reached the terminal: %+v", got)
	}
}

func TestSkillDeliveryUnsupportedRuntime(t *testing.T) {
	n := startNode(t, nil)
	n.configure()
	c := n.connect(takes("acme", nil))
	c.list(chat)
	text := `<persona-context kind="skill" ref="old-selection">review</persona-context>` + "\nReview"
	got := n.ask(send, chat, map[string]any{"skill_owner": skillOwner, "text": text})
	if got.code != "skill_unavailable" || !strings.Contains(got.data, `"delivered":"none"`) || len(c.asked(send)) != 0 {
		t.Fatalf("unsupported runtime received a skill: %+v", got)
	}
	n.must(send, map[string]any{"session_id": chat, "text": "Literal @review"})
	if len(c.asked(send)) != 1 {
		t.Fatal("plain chat was not delivered once")
	}
}

func TestSkillDeliveryAgy(t *testing.T) {
	n := startNode(t, nil)
	n.configure()
	t.Setenv("ANTIGRAVITY_CLI_CONFIG_DIR", t.TempDir())
	cwd := startAssistantDir()
	const sid = "agy-aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	agy := n.connect(plugin{id: "agy", caps: map[string]bool{"start": true, "send": true, "assistant": true},
		answer: func(_ *pluginConn, method string, _ json.RawMessage) (any, error) {
			if method == "session.start" {
				return map[string]any{"session": proto.Session{SessionID: sid, Cwd: cwd, Status: proto.StatusIdle}}, nil
			}
			return map[string]any{"ok": true}, nil
		}})
	file := reviewSkill(t, filepath.Join(cwd, ".agents"))
	id, text := reviewSelection(t, n.call("skills.list", map[string]any{"catalog": true, "skill_owner": skillOwner, "machine_id": "box", "cwd": cwd, "launcher": "agy"}))
	n.must("assistant.send", map[string]any{"launcher": "agy", "cwd": cwd, "skill_owner": skillOwner, "text": text})
	n.must(send, map[string]any{"session_id": sid, "skill_owner": skillOwner, "public": true, "text": text})
	sent := agy.asked(send)
	if len(sent) != 2 {
		t.Fatalf("got %d sends, want the first message and one follow-up", len(sent))
	}
	for _, raw := range sent {
		var got struct {
			ID            string `json:"session_id"`
			Text, Context string
		}
		if err := json.Unmarshal([]byte(raw), &got); err != nil || got.ID != sid || got.Text != text || !strings.Contains(got.Context, `<persona-context kind="skill-instructions">`) {
			t.Fatalf("unexpected runtime message: %+v, %v", got, err)
		}
		checkSkillInstructions(t, got.Context, file, id)
	}
	for _, owner := range []string{"other", skillOwner} {
		if owner == skillOwner {
			if err := os.Remove(file); err != nil {
				t.Fatal(err)
			}
		}
		if got := n.ask(send, sid, map[string]any{"skill_owner": owner, "text": text}); got.code != "skill_unavailable" || len(agy.asked(send)) != 2 {
			t.Fatalf("invalid selection delivered: %+v", got)
		}
	}
	n.must(send, map[string]any{"session_id": sid, "text": "Literal @review me@example.com"})
	if len(agy.asked(send)) != 3 {
		t.Fatal("plain chat was not delivered once")
	}
}

func TestSkillDeliveryUnboundCodexPane(t *testing.T) {
	n := startNode(t, nil)
	h := listenMultiHerdr(n)
	work := t.TempDir()
	workspaces := []map[string]any{{"workspace_id": "w1", "label": "Project", "number": 1, "cwd": work}}
	tabs := []map[string]any{{"tab_id": "w1:t1", "workspace_id": "w1", "label": "shell", "number": 1}}
	p := map[string]any{"pane_id": "w1:p1", "tab_id": "w1:t1", "workspace_id": "w1", "cwd": work}
	h.setSnapshot(workspaces, tabs, []map[string]any{p}, nil)
	n.configure()
	agent := map[string]any{"agent": "codex", "agent_status": proto.StatusIdle, "foreground_pid": 51001,
		"pane_id": "w1:p1", "tab_id": "w1:t1", "workspace_id": "w1", "cwd": work}
	h.setSnapshot(workspaces, tabs, []map[string]any{agent}, []map[string]any{agent})
	var id string
	n.until("a Codex pane waiting for its first message", func() bool {
		n.mu.Lock()
		defer n.mu.Unlock()
		for _, row := range n.rows {
			if row.PaneID == "w1:p1" && row.AwaitingFirstMessage {
				id = row.SessionID
				return true
			}
		}
		return false
	})
	got := n.ask(send, id, map[string]any{"skill_owner": skillOwner, "text": `<persona-context kind="skill" ref="old-selection">review</persona-context>`})
	if got.code != "skill_unavailable" || !strings.Contains(got.data, `"delivered":"none"`) {
		t.Fatalf("unbound Codex selection: %+v", got)
	}
}

func TestSkillDeliveryCodexReplacement(t *testing.T) {
	s := codexOn(t, "")
	file := reviewSkill(t, filepath.Join(s.n.codexHome, ".agents"))
	skills := []map[string]any{{"name": "review", "path": file, "scope": "repo", "enabled": true}}
	s.set(func() { s.skills = skills })
	_, text := reviewSelection(t, s.n.ask("session.skills", thread, map[string]any{"skill_owner": skillOwner}))
	s.took(t)
	s.mu.Lock()
	resumed := len(s.resumed)
	s.mu.Unlock()
	if resumed != 0 {
		t.Fatal("catalog resumed the thread")
	}
	s.stop()
	next := s.n.startAppServer("replacement", "")
	next.set(func() { next.skills = skills })
	s.n.configure(next.as("replacement"))
	next.joined()
	if got := s.n.tell("m-stale", map[string]any{"text": text, "skill_owner": skillOwner}); got.code != "skill_unavailable" {
		t.Fatalf("old connection reference accepted: %+v", got)
	}
	next.took(t)
	s.took(t)
	read(t, s.n.tell("m-plain", map[string]any{"text": "Literal @review"}), delivered)
}
