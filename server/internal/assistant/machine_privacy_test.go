package assistant

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/proto"
)

type privacyHub struct {
	*fakeHub
	phoneCalls int
}

func (f *privacyHub) AppCall(ctx context.Context, p AppCall) (json.RawMessage, error) {
	if p.AppID == assistantwire.AppPhone {
		f.phoneCalls++
		if p.Method == assistantwire.PhoneTools {
			return json.Marshal(map[string]any{"tools": []proto.Tool{{Name: "phone_contacts"}}})
		}
		return json.Marshal(proto.TextResult("phone result", false))
	}
	return f.fakeHub.AppCall(ctx, p)
}

type privacyExt struct {
	guestExt
	lark proto.AssistantLark
}

func (e *privacyExt) AgentTools(_ context.Context, assistant bool) ([]proto.Tool, []proto.Tool) {
	agents := []proto.Tool{{Name: "mail_search"}}
	if assistant {
		return agents, []proto.Tool{{Name: "lark_chats"}, {Name: "computer_run"}}
	}
	return agents, nil
}
func (e *privacyExt) CallTool(ctx context.Context, machine, session, name string, args json.RawMessage, assistant bool) (proto.ToolResult, bool) {
	if name == "mail_search" {
		e.called = append(e.called, name)
		return proto.TextResult("mail result", false), true
	}
	if !assistant {
		return proto.ToolResult{}, false
	}
	return e.guestExt.CallTool(ctx, machine, session, name, args, assistant)
}
func (e *privacyExt) AssistantLark(context.Context) (proto.AssistantLark, error) {
	e.called = append(e.called, "assistant.lark")
	return e.lark, nil
}

func privacyService(t *testing.T) (*Service, *fleetDevs, *privacyHub, *privacyExt) {
	t.Helper()
	f := &privacyHub{fakeHub: newFakeHub().withMachine()}
	f.hello.Assistant.Machines = []string{"server", "twin", "other", "work"}
	f.hello.Models.InboxAgentMachine = "twin"
	d := newFleetDevs()
	for _, id := range f.hello.Assistant.Machines {
		d.add(id, id)
	}
	d.machines["work"].trust = "work"
	s := New(Options{Hub: f, Devices: d, Logf: t.Logf})
	e := &privacyExt{}
	s.SetExtensions(e)
	return s, d, f, e
}
func privacyRequest(t *testing.T, s *Service, machine, method string, p any) any {
	t.Helper()
	raw, _ := json.Marshal(p)
	out, handled, err := s.NodeRequest(context.Background(), machine, method, raw)
	if err != nil || !handled {
		t.Fatalf("%s: %v handled=%v", method, err, handled)
	}
	return out
}
func privacyTools(t *testing.T, s *Service, machine, session string, assistant bool) []string {
	t.Helper()
	out := privacyRequest(t, s, machine, "mcp.tools", map[string]any{"session_id": session, "assistant": assistant})
	var names []string
	for _, tool := range out.(map[string]any)["tools"].([]proto.Tool) {
		names = append(names, tool.Name)
	}
	return names
}
func privacyCall(t *testing.T, s *Service, machine, session, name string, assistant bool) proto.ToolResult {
	t.Helper()
	return privacyRequest(t, s, machine, "mcp.call", map[string]any{"session_id": session, "name": name, "assistant": assistant, "args": map[string]any{}}).(proto.ToolResult)
}

func TestAssistantMachineAuthorization(t *testing.T) {
	s, d, _, ext := privacyService(t)
	ctx := context.Background()
	d.setSessions("server", []proto.Session{
		{SessionID: "main", Cwd: "/home/u/.persona/assistant"},
		{SessionID: "health", Cwd: "/home/u/.persona/health"},
		{SessionID: "pane", Cwd: "/home/u/.persona/assistant", PaneID: "pane-1"},
		{SessionID: "ordinary", Cwd: "/code/example"},
	})
	for _, test := range []struct {
		machine, session string
		allowed          bool
	}{
		{"server", "main", true}, {"server", "health", true}, {"server", "", true},
		{"server", "proc-starting", true}, {"twin", "starting-twin", true},
		{"server", "pane", false}, {"server", "ordinary", false},
		{"other", "", false}, {"other", "main", false}, {"work", "main", false},
	} {
		t.Run(test.machine+"/"+test.session, func(t *testing.T) {
			names := privacyTools(t, s, test.machine, test.session, true)
			if got := slices.Contains(names, "kb_search"); got != test.allowed {
				t.Fatalf("assistant tools=%v: %v", got, names)
			}
			res := privacyCall(t, s, test.machine, test.session, "lark_chats", true)
			if res.IsError == test.allowed {
				t.Fatalf("call=%+v", res)
			}
			raw, _ := json.Marshal(map[string]any{"session_id": test.session})
			for _, method := range []string{"assistant.context", "assistant.model"} {
				out, handled, err := s.NodeAnswer(ctx, test.machine, method, raw)
				if err != nil || !handled {
					t.Fatalf("%s: %v", method, err)
				}
				data, _ := json.Marshal(out)
				if !test.allowed && string(data) != "{}" && string(data) != `{"text":""}` {
					t.Fatalf("%s leaked %s", method, data)
				}
				if test.allowed && method == "assistant.context" && out.(ContextResult).Text == "" {
					t.Fatal("missing assistant context")
				}
			}
		})
	}
	ext.lark = proto.AssistantLark{
		Rules:      []proto.LarkRule{{Method: "CLI", Path: "/im/+messages-send", Action: "confirm"}},
		CLI:        &proto.LarkCLI{Bin: "/opt/lark/bin/lark-cli", Profile: "manager-profile"},
		Prefer:     "cli",
		Gates:      []proto.CommandGate{{Command: "gated", Secret: []string{"GATED_TOKEN"}}},
		MCPServers: []proto.AssistantMCPServer{{ID: "ext", Command: "ext-mcp"}},
	}
	if got, err := s.assistantLark(ctx, "server"); err != nil || !reflect.DeepEqual(got, ext.lark) {
		t.Fatalf("assistant's machine: %+v %v", got, err)
	}
	// Another personal machine: the rules and lark-cli's name for its gate (#5479); never the command gates, the
	// extensions' MCP servers or the manager computer's profile.
	want := proto.AssistantLark{Rules: ext.lark.Rules, CLI: &proto.LarkCLI{Bin: "lark-cli"}}
	if got, err := s.assistantLark(ctx, "other"); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("other machine: %+v %v", got, err)
	}
	ext.lark.CLI = &proto.LarkCLI{} // the default name stays the default, not filepath.Base's "."
	if got, _ := s.assistantLark(ctx, "other"); got.CLI == nil || got.CLI.Bin != "" {
		t.Fatalf("other machine, default bin: %+v", got.CLI)
	}
	wantWork := proto.AssistantLark{Rules: ext.lark.Rules, CLI: &proto.LarkCLI{}}
	if got, err := s.assistantLark(ctx, "work"); err != nil || !reflect.DeepEqual(got, wantWork) {
		t.Fatalf("legacy work machine: %+v %v", got, err)
	}
}

// Another manager's assistant tools are for its conversations in its own assistant and health directories on the
// machine (identity.AssistantDirName): a conversation listed in the built-in manager's ~/.persona/assistant, where a
// later message used to move it (#11047), is not its assistant, nor one in a third manager's directory, a pane or an
// ordinary session. The node keeps the conversation in its directory; the check stays as strict as it is.
func TestAnotherManagerAssistantToolsFollowItsDirectory(t *testing.T) {
	f := &privacyHub{fakeHub: newFakeHub().withMachine()}
	f.hello.Assistant.Machines = []string{"server"}
	d := newFleetDevs()
	d.add("server", "server")
	s := New(Options{ID: "m-0a1b2c3d", Hub: f, Devices: d, Logf: t.Logf})
	s.SetExtensions(&privacyExt{})
	d.setSessions("server", []proto.Session{
		{SessionID: "own", Cwd: "/home/u/.persona/assistant-m-0a1b2c3d"},
		{SessionID: "own-health", Cwd: "/home/u/.persona/health-m-0a1b2c3d"},
		{SessionID: "built-in", Cwd: "/home/u/.persona/assistant"},
		{SessionID: "third", Cwd: "/home/u/.persona/assistant-m-99999999"},
		{SessionID: "pane", Cwd: "/home/u/.persona/assistant-m-0a1b2c3d", PaneID: "pane-1"},
		{SessionID: "ordinary", Cwd: "/code/example"},
	})
	for _, test := range []struct {
		session string
		allowed bool
	}{
		{"own", true}, {"own-health", true},
		{"built-in", false}, {"third", false}, {"pane", false}, {"ordinary", false},
	} {
		t.Run(test.session, func(t *testing.T) {
			if got := s.assistantCaller(context.Background(), "server", test.session); got != test.allowed {
				t.Fatalf("assistantCaller=%v, want %v", got, test.allowed)
			}
			names := privacyTools(t, s, "server", test.session, true)
			if got := slices.Contains(names, "kb_search"); got != test.allowed {
				t.Fatalf("assistant tools=%v: %v", got, names)
			}
			if res := privacyCall(t, s, "server", test.session, "lark_chats", true); res.IsError == test.allowed {
				t.Fatalf("call=%+v", res)
			}
		})
	}
}

func TestLegacyWorkMachineHasPersonalToolAccess(t *testing.T) {
	for _, trust := range []string{"", "personal", "work"} {
		t.Run("trust="+trust, func(t *testing.T) {
			s, d, f, _ := privacyService(t)
			d.machines["other"].trust = trust
			if trust == "work" {
				// Even if an older hub still advertises work_machines, the manager treats it as personal.
				f.hello.Assistant.WorkMachines = []string{"other"}
			}
			for _, name := range []string{"phone_contacts", "mail_search"} {
				if !slices.Contains(privacyTools(t, s, "other", "ordinary", false), name) {
					t.Fatalf("missing %s", name)
				}
				if res := privacyCall(t, s, "other", "ordinary", name, false); res.IsError {
					t.Fatalf("%s: %+v", name, res)
				}
			}
		})
	}
}

func TestExplicitAssistantStartAuthority(t *testing.T) {
	s, _, _, _ := privacyService(t)
	ctx := context.Background()
	if s.assistantCaller(ctx, "other", "") {
		t.Fatal("unconfigured machine authorized")
	}
	finish := s.beginAssistantStart("other")
	if !s.assistantCaller(ctx, "other", "") {
		t.Fatal("explicit start cannot bootstrap")
	}
	s.originSet(ctx, "other", "started", OriginUser, "", "")
	finish()
	if s.assistantCaller(ctx, "other", "") || !s.assistantCaller(ctx, "other", "started") {
		t.Fatal("start authority not scoped to the recorded session")
	}
	s.origins.m["backfilled"] = &convOrigin{MachineID: "other", By: originByBackfill}
	if s.assistantCaller(ctx, "other", "backfilled") {
		t.Fatal("node-derived backfill grants authority")
	}
}

func TestAssistantSettingsAcceptLegacyWorkMachine(t *testing.T) {
	s, _, f, _ := privacyService(t)
	f.sessions["work"] = nil
	f.hello.Assistant.WorkMachines = []string{"work"}
	r := httptest.NewRequest(http.MethodPut, "/api/v1/assistant", strings.NewReader(`{"machine_id":"work"}`))
	r.Header.Set(RoleHeader, "full")
	r.Header.Set("Accept-Language", "en")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT /api/v1/assistant for legacy work machine: %d %s", w.Code, w.Body)
	}
	if got := s.effective(context.Background(), Settings{MachineID: "work"}).MachineID; got != "work" {
		t.Fatalf("persisted placement: %s, want work", got)
	}
}
