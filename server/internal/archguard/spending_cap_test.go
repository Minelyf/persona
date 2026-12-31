package archguard

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strings"
	"testing"
)

// The runtime tests exercise selected transports and RPCs. Pin the other branches too (#22316).
// Resolvers and delegates forward the request without charging it. Only the concrete client
// reserves a call. Both device paths must refuse before entering the lane or invoking its callback.
func TestSpendingCapDispatch(t *testing.T) {
	const ai = "internal/ai/ai.go"
	const devices = "internal/devices/devices.go"
	for _, tc := range []struct {
		file, method string
		want         []string
	}{
		{ai, "Chat", []string{"c.chat"}},
		{ai, "chat", []string{"c.resolve", "resolved.Chat", "c.delegate", "spendcap.BeginModelCall", "c.run",
			"spendcap.BeginModelCall", "c.respond", "c.chatCompletionsWithBreakdown",
			"c.geminiGenerateContentWithBreakdown", "c.messagesWithBreakdown"}},
		{devices, "Call", []string{"d.callNode"}},
		{devices, "callNode", []string{"d.admitAgentRun", "m.callWithSnapshot", "m.callWithSessionLane", "m.callWithSnapshot"}},
		{devices, "CallNode", []string{"d.admitAgentRun", "m.callWithSessionLane", "m.call"}},
	} {
		fs := token.NewFileSet()
		fn := parseFunc(t, fs, tc.file, tc.method)
		got, bad := spendDispatches(fn.Body)
		for _, call := range bad {
			t.Errorf("%s: %s must forward the caller context or return the spending cap error before dispatch", pos(fs, call), callName(call))
		}
		slices.Sort(got)
		slices.Sort(tc.want)
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: review spending cap routes in %s: got %v, want %v", tc.file, tc.method, got, tc.want)
		}
	}
}

func spendDispatches(body *ast.BlockStmt) (routes []string, bad []*ast.CallExpr) {
	ast.PreorderStack(body, nil, func(n ast.Node, stack []ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		name := callName(call)
		ctx := len(call.Args) > 0 && exprName(call.Args[0]) == "ctx"
		valid := true
		switch name {
		case "spendcap.BeginModelCall", "d.admitAgentRun":
			// Count reservations too: an extra one on a wrapper would charge twice.
		case "resolved.Chat", "c.delegate":
			ret, ok := stack[len(stack)-1].(*ast.ReturnStmt)
			valid = ok && len(ret.Results) == 1 && ctx && len(call.Args) == 2 && exprName(call.Args[1]) == "r" &&
				!spendAdmitted(stack, call, "")
		case "c.resolve":
			valid = ctx
		case "c.chat", "d.callNode":
			valid = ctx && len(call.Args) == 2 && (name == "c.chat" && exprName(call.Args[1]) == "r" ||
				name == "d.callNode" && exprName(call.Args[1]) == "p")
		case "c.run", "c.respond", "c.chatCompletionsWithBreakdown", "c.geminiGenerateContentWithBreakdown", "c.messagesWithBreakdown":
			valid = ctx && spendAdmitted(stack, call, "")
		default:
			switch {
			case strings.HasPrefix(name, "m.call"):
				valid = ctx && len(call.Args) > 1 && (exprName(call.Args[1]) == "method" || exprName(call.Args[1]) == "p.Method") &&
					spendAdmitted(stack, call, exprName(call.Args[1]))
			case strings.HasPrefix(name, "c.") && ctx:
				// Review new context-taking client routes even if the old ones remain.
				valid = false
			default:
				return true
			}
		}
		routes = append(routes, name)
		if !valid {
			bad = append(bad, call)
		}
		return true
	})
	return routes, bad
}

// Look only at completed statements of enclosing blocks. A check in a sibling branch,
// a closure, or the dispatch statement itself cannot establish admission.
func spendAdmitted(stack []ast.Node, dispatch *ast.CallExpr, method string) bool {
	for _, parent := range stack {
		block, ok := parent.(*ast.BlockStmt)
		if !ok {
			continue
		}
		for i, stmt := range block.List {
			if stmt.End() > dispatch.Pos() {
				break
			}
			check, ok := stmt.(*ast.IfStmt)
			if !ok || check.Else != nil || len(check.Body.List) != 1 {
				continue
			}
			init := check.Init
			if method == "" && init == nil && i > 0 {
				init = block.List[i-1]
			}
			assign, ok := init.(*ast.AssignStmt)
			if !ok || assign.Tok != token.DEFINE || len(assign.Rhs) != 1 {
				continue
			}
			gate, ok := assign.Rhs[0].(*ast.CallExpr)
			if !ok || len(gate.Args) < 3 || exprName(gate.Args[0]) != "ctx" {
				continue
			}
			if method == "" {
				if callName(gate) != "spendcap.BeginModelCall" || len(assign.Lhs) != 2 || exprName(gate.Args[1]) != "c.cfg.Model" {
					continue
				}
			} else if callName(gate) != "d.admitAgentRun" || len(assign.Lhs) != 1 || exprName(gate.Args[1]) != "m.cfg.ID" || exprName(gate.Args[2]) != method {
				continue
			}
			err := exprName(assign.Lhs[len(assign.Lhs)-1])
			cond, ok := check.Cond.(*ast.BinaryExpr)
			if !ok || cond.Op != token.NEQ || exprName(cond.X) != err || exprName(cond.Y) != "nil" {
				continue
			}
			ret, ok := check.Body.List[0].(*ast.ReturnStmt)
			if !ok || len(ret.Results) != 2 || exprName(ret.Results[1]) != err {
				continue
			}
			if method != "" {
				return exprName(ret.Results[0]) == "nil"
			}
			if empty, ok := ret.Results[0].(*ast.CompositeLit); ok && len(empty.Elts) == 0 && exprName(empty.Type) == "Reply" {
				return true
			}
		}
	}
	return false
}

// NewDelegate bypasses Client.chat's own reservation. Keep its production users enumerable
// and check that the judge and each fallback attempt pass their context to a concrete Chat.
func TestSpendingCapDelegates(t *testing.T) {
	t.Parallel()
	want := map[string]string{
		"internal/assistant/models/judge_usage.go":     "judgeClient",
		"internal/assistant/models/purpose_circuit.go": "resolveFallbackChainClient",
	}
	scan := sourceScan{root: serverDir, skip: skipTestdata, holds: mentions("NewDelegate")}
	err := scan.each(func(f scannedFile) error {
		imports := nodeImports(f.ast)
		ast.PreorderStack(f.ast, nil, func(n ast.Node, stack []ast.Node) bool {
			id, ok := n.(*ast.Ident)
			if !ok || id.Name != "NewDelegate" {
				return true
			}
			parent := stack[len(stack)-1]
			sel, selected := parent.(*ast.SelectorExpr)
			if !selected || sel.Sel != id || imports[exprName(sel.X)] != modulePath+"internal/ai" {
				if imports["."] == modulePath+"internal/ai" {
					t.Errorf("%s: use a qualified ai.NewDelegate for spending cap review", pos(f.fset, id))
				}
				return true
			}
			file := serverPath(f.path)
			fn, _ := stack[1].(*ast.FuncDecl)
			call, _ := stack[len(stack)-2].(*ast.CallExpr)
			if fn == nil || fn.Name.Name != want[file] || call == nil || call.Fun != sel || !spendDelegateForwards(call) {
				t.Errorf("%s: unreviewed ai.NewDelegate or missing forwarding to Chat with the caller context", pos(f.fset, id))
			}
			delete(want, file)
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for file, fn := range want {
		t.Errorf("%s: missing ai.NewDelegate in %s", file, fn)
	}
}

func spendDelegateForwards(call *ast.CallExpr) bool {
	if len(call.Args) != 2 {
		return false
	}
	fn, ok := call.Args[1].(*ast.FuncLit)
	if !ok || len(fn.Body.List) == 0 {
		return false
	}
	// The judge returns the wrapped client's Chat directly. The fallback chain
	// returns RunChain and invokes Chat in its attempt callback.
	last, ok := fn.Body.List[len(fn.Body.List)-1].(*ast.ReturnStmt)
	if !ok || len(last.Results) != 1 {
		return false
	}
	out, ok := last.Results[0].(*ast.CallExpr)
	if !ok || !spendForwardsRequest(fn, out) {
		return false
	}
	if callName(out) != "fallback.RunChain" {
		sel, ok := out.Fun.(*ast.SelectorExpr)
		return ok && sel.Sel.Name == "Chat"
	}
	if len(out.Args) < 4 {
		return false
	}
	attempt, ok := out.Args[3].(*ast.FuncLit)
	if !ok || len(attempt.Body.List) == 0 {
		return false
	}
	body := attempt.Body.List
	ret, ok := body[len(body)-1].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 2 {
		return false
	}
	for _, stmt := range body {
		a, ok := stmt.(*ast.AssignStmt)
		if !ok || len(a.Rhs) != 1 || len(a.Lhs) != 2 {
			continue
		}
		c, ok := a.Rhs[0].(*ast.CallExpr)
		if ok && callName(c) == "sub.Chat" {
			err, ok := ret.Results[1].(*ast.Ident)
			return ok && err.Obj != nil && err.Obj.Decl == a && exprName(a.Lhs[1]) == err.Name && spendForwardsRequest(attempt, c)
		}
	}
	return false
}

// Each callback takes the context first and request last. Match the actual parameters
// so a captured context with the same spelling cannot stand in for the caller's.
func spendForwardsRequest(fn *ast.FuncLit, call *ast.CallExpr) bool {
	params := fn.Type.Params.List
	if len(params) < 2 || len(call.Args) < 2 {
		return false
	}
	ctx, ok := call.Args[0].(*ast.Ident)
	req, okReq := call.Args[1].(*ast.Ident)
	return ok && okReq && ctx.Obj != nil && ctx.Obj.Decl == params[0] &&
		req.Obj != nil && req.Obj.Decl == params[len(params)-1]
}

func TestSpendingCapPlantedBypasses(t *testing.T) {
	const begin = `finish, denied := spendcap.BeginModelCall(ctx, c.cfg.Model, route); `
	const stop = `if denied != nil { return Reply{}, denied }; `
	const run = `c.run(ctx, r)`
	const admit = `if e := d.admitAgentRun(ctx, m.cfg.ID, method, false); e != nil { return nil, e }; `
	const lane = `m.callWithSessionLane(ctx, method, params, func() { m.call(ctx, method, params, out) })`
	for _, tc := range []struct {
		name, body string
		wantBad    int
	}{
		{"admitted", begin + stop + run, 0},
		{"missing", run, 1},
		{"late", run + "; " + begin + stop, 1},
		{"sibling", "if cli { " + begin + stop + run + " }; c.respond(ctx, h, key, r)", 1},
		{"ignored", begin + run, 1},
		{"swallowed", begin + "if denied != nil { return Reply{}, nil }; " + run, 1},
		{"inverted", begin + "if denied == nil { return Reply{}, denied }; " + run, 1},
		{"wrong error", begin + "if err != nil { return Reply{}, err }; " + run, 1},
		{"new branch", "c.otherTransport(ctx, r)", 1},
		{"admitted lane", admit + lane, 0},
		{"late admission", lane + "; " + admit, 2},
		{"conditional admission", "if interactive { " + admit + " }; " + lane, 2},
		{"wrong method", strings.Replace(admit, "method", "other", 1) + lane, 2},
		{"ignored device error", strings.Replace(admit, "return nil, e", "log(e)", 1) + lane, 2},
		{"forwarded", "return c.delegate(ctx, r)", 0},
		{"double charge", begin + stop + "return c.delegate(ctx, r)", 1},
		{"dropped context", "return resolved.Chat(context.Background(), r)", 1},
	} {
		f, err := parser.ParseFile(token.NewFileSet(), "dispatch.go", "package p; func dispatch() { "+tc.body+" }", 0)
		if err != nil {
			t.Fatal(err)
		}
		got, bad := spendDispatches(f.Decls[0].(*ast.FuncDecl).Body)
		if len(got) == 0 || len(bad) != tc.wantBad {
			t.Errorf("%s: routes %v, got %d bypasses, want %d", tc.name, got, len(bad), tc.wantBad)
		}
	}
}

func TestSpendingCapDelegateBypasses(t *testing.T) {
	const chain = `return fallback.RunChain(ctx, r, targets, func(inner Context, i int, t Target, req Request) (Reply, error) {
		reply, err := sub.Chat(inner, req)
		return reply, err
	}, nil)`
	for _, tc := range []struct {
		body string
		want bool
	}{
		{"return client.Chat(ctx, r)", true},
		{"return client.Chat(context.Background(), r)", false},
		{"return direct(ctx, r)", false},
		{chain, true},
		{strings.Replace(chain, "Chat(inner", "Chat(ctx", 1), false},
		{strings.Replace(chain, "return reply, err", "return reply, nil", 1), false},
	} {
		src := "package p; var client = ai.NewDelegate(cfg, func(ctx Context, r Request) (Reply, error) { " + tc.body + " })"
		f, err := parser.ParseFile(token.NewFileSet(), "delegate.go", src, 0)
		if err != nil {
			t.Fatal(err)
		}
		expr := f.Decls[0].(*ast.GenDecl).Specs[0].(*ast.ValueSpec).Values[0]
		if got := spendDelegateForwards(expr.(*ast.CallExpr)); got != tc.want {
			t.Errorf("%s: forwards request and error = %v, want %v", tc.body, got, tc.want)
		}
	}
}
