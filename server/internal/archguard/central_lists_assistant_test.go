package archguard

import (
	"go/ast"
	"go/types"
	"strings"
	"testing"
)

// The freeze of the assistant toolNames literal: the assistant_tool_names row of centralLists (#13401). The four
// kb_history_* tools stay behind the trusted history host (knowledgeuihost.Tools).
// A kernel module adds declared tools with modapi.Host.AddMCPTool, and an
// extension declares them in contributes.mcp_tools. So the literal in internal/assistant/tools.go takes no new name.

// The row is appended from this file, as the proto_features and node_handle_method rows are, so that a PR adding
// another list's row to the literal in central_lists_test.go never meets this one in a hunk, and the test below finds
// it by id, not by index.
func init() {
	centralLists = append(centralLists, centralList{
		id:     "assistant_tool_names",
		source: "internal/assistant/tools.go",
		what:   "entry of the toolNames literal",
		names:  literalEntries("toolNames"),
		seam: "do not add an assistant tool to toolNames: a module declares it in its module.json mcp_tools and adds " +
			"it with modapi.Host.AddMCPTool (or lists it through its provider seam, as knowledgeuihost.Tools does for " +
			"the existing kb_history_* tools), and an extension declares it in " +
			"contributes.mcp_tools (docs/architecture/core-and-modules.md \"Slots\")",
	}, centralList{
		id:     "assistant_new_calls",
		source: "internal/assistant/service.go",
		what:   "top-level s.X() call in the assistant's New",
		names:  assistantNewCalls,
		seam:   "call registerRoutes(seam.NewModuleName(\"x\"), (*Service).xRoutes) from init in the domain's own file, or register a module through reg.Register",
	}, centralList{
		id:     "assistant_run_loops",
		source: "internal/assistant/service_run.go",
		what:   "goroutine started by Service.Run",
		names:  assistantRunLoops,
		seam:   "call registerLoop(seam.NewLoopName(\"x\"), (*Service).xLoop) from init in the domain's own file, or use Kernel.Loop in a module",
	})
}

// The assistant_tool_names freeze on a planted tools.go: a new entry of the literal, a string or a constant, fails and
// names the seam and the doc; a tool a module declares in its own manifest or seam is no entry of the literal, so the
// unplanted source passes with one; a pending entry passes once its PR merges.
func TestAssistantToolNamesFreeze(t *testing.T) {
	l := centralListByID(t, "assistant_tool_names")
	const src = `package assistant

const pageToolName = "page"

var toolNames = []string{
	"kb_search", "kb_list", "kb_update",
	pageToolName,
}

var otherNames = []string{"kb_history_plan"}
`
	const list = "\"kb_list\"\n\"kb_search\"\n\"kb_update\"\npageToolName\n"
	check := func(src, list string) ([]string, []string) {
		t.Helper()
		failures, notices, err := checkCentralList(l, []byte(src), list)
		if err != nil {
			t.Fatal(err)
		}
		return failures, notices
	}
	if failures, notices := check(src, list); len(failures)+len(notices) != 0 {
		t.Fatalf("unplanted source reports %q, %q", failures, notices)
	}
	for _, c := range []struct {
		at, planted, name string
	}{
		{"var toolNames = []string{\n", "\t\"planted_tool\",\n", `"planted_tool"`},
		{"\tpageToolName,\n", "\tplantedToolName,\n", "plantedToolName"},
	} {
		planted := strings.Replace(src, c.at, c.at+c.planted, 1)
		failures, _ := check(planted, list)
		if len(failures) != 1 || !strings.Contains(failures[0], " "+c.name+" is a new ") ||
			!strings.Contains(failures[0], "toolNames") ||
			!strings.Contains(failures[0], "knowledgeuihost.Tools") ||
			!strings.Contains(failures[0], "contributes.mcp_tools") ||
			!strings.Contains(failures[0], centralListsDoc) {
			t.Errorf("planting %s reports %q, want one failure naming it, the toolNames freeze seam and the doc",
				c.name, failures)
		}
		if failures, _ := check(planted, list+c.name+" #4512\n"); len(failures) != 0 {
			t.Errorf("%s, pending with its PR, still fails once its PR merges: %q", c.name, failures)
		}
	}
}

// Only direct statements of New belong to the list. Arguments and component calls can change independently.
func assistantNewCalls(f *ast.File) []centralName {
	var names []centralName
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "New" || fn.Recv != nil || fn.Body == nil {
			continue
		}
		for _, stmt := range fn.Body.List {
			expr, ok := stmt.(*ast.ExprStmt)
			if !ok {
				continue
			}
			call, ok := ast.Unparen(expr.X).(*ast.CallExpr)
			if !ok {
				continue
			}
			sel, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
			if ok && types.ExprString(ast.Unparen(sel.X)) == "s" {
				names = append(names, centralName{"s." + sel.Sel.Name, sel})
			}
		}
	}
	return names
}

// Include conditional starts in Run, but leave the bodies of callbacks to their owners.
func assistantRunLoops(f *ast.File) []centralName {
	var names []centralName
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "Run" || fn.Recv == nil || receiverType(fn.Recv.List[0].Type) != "Service" || fn.Body == nil {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch stmt := n.(type) {
			case *ast.FuncLit:
				return false
			case *ast.GoStmt:
				fun := ast.Unparen(stmt.Call.Fun)
				names = append(names, centralName{types.ExprString(fun), fun})
			}
			return true
		})
	}
	return names
}

func TestAssistantCentralListsFreeze(t *testing.T) {
	const service = `package assistant
func New() {
	s.archiveRoutes()
	reg.Register(s.module())
	if ready { s.nestedRoutes() }
}
func (s *Service) New() { s.otherRoutes() }
`
	const run = `package assistant
func (s *Service) Run(ctx context.Context) {
	go s.a2aLoop(ctx)
	s.kernel.StartLoops(ctx)
	s.schedule().ScheduleLoop(ctx)
}
func (s *Other) Run() { go s.otherLoop() }
`
	for _, c := range []struct{ id, src, listed, planted, name, door string }{
		{"assistant_new_calls", service, "s.archiveRoutes", "s.plantedRoutes()", "s.plantedRoutes", "registerRoutes("},
		{"assistant_run_loops", run, "s.a2aLoop", "go s.plantedLoop(ctx)", "s.plantedLoop", "registerLoop("},
		{"assistant_run_loops", run, "s.a2aLoop", "if ready { go s.conditional(ctx) }", "s.conditional", "registerLoop("},
		{"assistant_run_loops", run, "s.a2aLoop", "go func() {}()", "(func() literal)", "registerLoop("},
	} {
		l := centralListByID(t, c.id)
		check := func(src, list string) []string {
			t.Helper()
			failures, notices, err := checkCentralList(l, []byte(src), list)
			if err != nil || len(notices) != 0 {
				t.Fatalf("%s: %v, notices %v", c.id, err, notices)
			}
			return failures
		}
		list := c.listed + "\n"
		if failures := check(c.src, list); len(failures) != 0 {
			t.Errorf("%s: listed entry failed: %v", c.id, failures)
		}
		planted := strings.Replace(c.src, "{\n", "{\n"+c.planted+"\n", 1)
		failures := check(planted, list)
		if len(failures) != 1 || !strings.Contains(failures[0], " "+c.name+" is a new ") ||
			!strings.Contains(failures[0], c.door) || !strings.Contains(failures[0], centralListsDoc) {
			t.Errorf("%s: want one failure naming %s, %s and the doc, got %v", c.id, c.name, c.door, failures)
		}
		if failures := check(planted, list+c.name+" #4512\n"); len(failures) != 0 {
			t.Errorf("%s: pending entry failed: %v", c.id, failures)
		}
	}
}
