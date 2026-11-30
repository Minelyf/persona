package domainrules

import (
	"go/ast"
	"go/token"
)

const maxAccessorCallDepth = 4

// bodyFieldReturn walks body tracking local aliases of field-derived values across assignments, var declarations,
// named results, if/else, and switch branches. It returns a representative field expression when body has at least one
// return statement and every return statement hands out a field-derived value for every result (or, when requireAll is
// false as in seamGetter, at least one result of every return statement is a receiver field).
func bodyFieldReturn(
	body *ast.BlockStmt,
	namedResults []string,
	requireAll bool,
	eval func(e ast.Expr, env map[string]ast.Expr) ast.Expr,
) ast.Expr {
	if body == nil {
		return nil
	}
	w := &fieldReturnWalker{
		namedResults: namedResults,
		requireAll:   requireAll,
		eval:         eval,
	}
	w.walkStmts(body.List, map[string]ast.Expr{})
	if w.returns == 0 || w.nonField {
		return nil
	}
	return w.sample
}

type fieldReturnWalker struct {
	namedResults []string
	requireAll   bool
	eval         func(e ast.Expr, env map[string]ast.Expr) ast.Expr
	returns      int
	nonField     bool
	sample       ast.Expr
}

// walkStmts walks stmts updating env in place and returns true when control cannot fall through past stmts.
func (w *fieldReturnWalker) walkStmts(stmts []ast.Stmt, env map[string]ast.Expr) bool {
	for _, s := range stmts {
		if w.walkStmt(s, env) {
			return true
		}
	}
	return false
}

func (w *fieldReturnWalker) walkStmt(s ast.Stmt, env map[string]ast.Expr) bool {
	switch x := s.(type) {
	case *ast.ReturnStmt:
		w.checkReturn(x, env)
		return true

	case *ast.AssignStmt:
		w.applyAssign(x, env)
		return false

	case *ast.DeclStmt:
		w.applyDecl(x, env)
		return false

	case *ast.BlockStmt:
		return w.walkStmts(x.List, env)

	case *ast.IfStmt:
		base := cloneEnv(env)
		if x.Init != nil {
			w.walkStmt(x.Init, base)
		}
		thenEnv := cloneEnv(base)
		thenStops := w.walkStmts(x.Body.List, thenEnv)
		elseEnv := cloneEnv(base)
		elseStops := false
		if x.Else != nil {
			elseStops = w.walkStmt(x.Else, elseEnv)
		}
		switch {
		case thenStops && elseStops:
			return true
		case thenStops:
			replaceEnv(env, elseEnv)
			return false
		case elseStops:
			replaceEnv(env, thenEnv)
			return false
		default:
			intersectEnv(env, thenEnv, elseEnv)
			return false
		}

	case *ast.SwitchStmt:
		return w.walkSwitch(x.Init, x.Body, env)

	case *ast.TypeSwitchStmt:
		base := cloneEnv(env)
		if x.Init != nil {
			w.walkStmt(x.Init, base)
		}
		if as, ok := x.Assign.(*ast.AssignStmt); ok {
			for _, lhs := range as.Lhs {
				if id, ok := lhs.(*ast.Ident); ok {
					delete(base, id.Name)
				}
			}
		}
		return w.walkSwitch(nil, x.Body, base)

	case *ast.ForStmt:
		w.walkOpaque(x.Body, env)
		return false

	case *ast.RangeStmt:
		w.walkOpaque(x.Body, env)
		return false

	case *ast.SelectStmt:
		w.walkOpaque(x.Body, env)
		return false

	case *ast.LabeledStmt:
		return w.walkStmt(x.Stmt, env)

	case *ast.BranchStmt:
		return x.Tok == token.GOTO

	default:
		// ExprStmt (e.g. zero-value guard n.known(...)), DeferStmt, EmptyStmt, etc. do not rebind locals.
		return false
	}
}

func (w *fieldReturnWalker) walkSwitch(init ast.Stmt, body *ast.BlockStmt, env map[string]ast.Expr) bool {
	if body == nil {
		return false
	}
	base := cloneEnv(env)
	if init != nil {
		w.walkStmt(init, base)
	}
	hasDefault := false
	allStop := true
	var fallthroughEnvs []map[string]ast.Expr
	for _, stmt := range body.List {
		cc, ok := stmt.(*ast.CaseClause)
		if !ok {
			continue
		}
		if len(cc.List) == 0 {
			hasDefault = true
		}
		cEnv := cloneEnv(base)
		stops := w.walkStmts(cc.Body, cEnv)
		if !stops {
			allStop = false
			fallthroughEnvs = append(fallthroughEnvs, cEnv)
		}
	}
	if hasDefault && allStop && len(body.List) > 0 {
		return true
	}
	if !hasDefault {
		fallthroughEnvs = append(fallthroughEnvs, base)
	}
	if len(fallthroughEnvs) == 1 {
		replaceEnv(env, fallthroughEnvs[0])
	} else if len(fallthroughEnvs) > 1 {
		merged := cloneEnv(fallthroughEnvs[0])
		for _, other := range fallthroughEnvs[1:] {
			intersectEnv(merged, merged, other)
		}
		replaceEnv(env, merged)
	}
	return false
}

// walkOpaque inspects returns inside loops/selects conservatively (any non-field return disqualifies the function)
// and clears any variable assigned inside the block from env.
func (w *fieldReturnWalker) walkOpaque(body *ast.BlockStmt, env map[string]ast.Expr) {
	if body == nil {
		return
	}
	ast.Inspect(body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.AssignStmt:
			for _, lhs := range x.Lhs {
				if id, ok := lhs.(*ast.Ident); ok {
					delete(env, id.Name)
				}
			}
		case *ast.ReturnStmt:
			w.checkReturn(x, env)
		}
		return true
	})
}

func (w *fieldReturnWalker) applyAssign(as *ast.AssignStmt, env map[string]ast.Expr) {
	if (as.Tok == token.ASSIGN || as.Tok == token.DEFINE) && len(as.Lhs) == len(as.Rhs) {
		vals := make([]ast.Expr, len(as.Rhs))
		for i, rhs := range as.Rhs {
			vals[i] = w.eval(rhs, env)
		}
		for i, lhs := range as.Lhs {
			id, ok := lhs.(*ast.Ident)
			if !ok || id.Name == "_" {
				continue
			}
			if vals[i] != nil {
				env[id.Name] = vals[i]
			} else {
				delete(env, id.Name)
			}
		}
		return
	}
	for _, lhs := range as.Lhs {
		if id, ok := lhs.(*ast.Ident); ok {
			delete(env, id.Name)
		}
	}
}

func (w *fieldReturnWalker) applyDecl(ds *ast.DeclStmt, env map[string]ast.Expr) {
	gd, ok := ds.Decl.(*ast.GenDecl)
	if !ok || gd.Tok != token.VAR {
		return
	}
	for _, spec := range gd.Specs {
		vs, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}
		if len(vs.Values) == len(vs.Names) {
			vals := make([]ast.Expr, len(vs.Values))
			for i, rhs := range vs.Values {
				vals[i] = w.eval(rhs, env)
			}
			for i, name := range vs.Names {
				if name.Name == "_" {
					continue
				}
				if vals[i] != nil {
					env[name.Name] = vals[i]
				} else {
					delete(env, name.Name)
				}
			}
		} else {
			for _, name := range vs.Names {
				delete(env, name.Name)
			}
		}
	}
}

func (w *fieldReturnWalker) checkReturn(ret *ast.ReturnStmt, env map[string]ast.Expr) {
	w.returns++
	exprs := ret.Results
	if len(exprs) == 0 {
		if len(w.namedResults) == 0 {
			w.nonField = true
			return
		}
		exprs = make([]ast.Expr, len(w.namedResults))
		for i, name := range w.namedResults {
			exprs[i] = &ast.Ident{NamePos: ret.Pos(), Name: name}
		}
	}
	if w.requireAll {
		for _, e := range exprs {
			rep := w.eval(e, env)
			if rep == nil {
				w.nonField = true
				return
			}
			if w.sample == nil {
				w.sample = rep
			}
		}
		return
	}
	var found ast.Expr
	for _, e := range exprs {
		if rep := w.eval(e, env); rep != nil {
			found = rep
			break
		}
	}
	if found == nil {
		w.nonField = true
		return
	}
	if w.sample == nil {
		w.sample = found
	}
}

func cloneEnv(src map[string]ast.Expr) map[string]ast.Expr {
	out := make(map[string]ast.Expr, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func copyEnv(dst, src map[string]ast.Expr) {
	for k, v := range src {
		dst[k] = v
	}
}

func replaceEnv(dst, src map[string]ast.Expr) {
	clear(dst)
	copyEnv(dst, src)
}

func intersectEnv(dst, a, b map[string]ast.Expr) {
	out := map[string]ast.Expr{}
	for k, v := range a {
		if _, ok := b[k]; ok {
			out[k] = v
		}
	}
	replaceEnv(dst, out)
}

func namedResultIdents(decl *ast.FuncDecl) []string {
	if decl.Type.Results == nil {
		return nil
	}
	var out []string
	for _, fl := range decl.Type.Results.List {
		for _, n := range fl.Names {
			out = append(out, n.Name)
		}
	}
	return out
}

// isConversionOrCloneFun says whether call.Fun (with a single argument) is a type conversion or a known stdlib Clone
// call (slices.Clone, maps.Clone, bytes.Clone, strings.Clone) that hands out the same state.
func (c *coreChecks) isConversionOrCloneFun(f *File, fun ast.Expr) bool {
	fun = ast.Unparen(fun)
	switch x := fun.(type) {
	case *ast.ArrayType, *ast.MapType, *ast.StarExpr, *ast.ChanType:
		return true
	case *ast.Ident:
		return basic[x.Name] || c.p.decls.types[x.Name] != nil
	case *ast.SelectorExpr:
		pkg, ok := x.X.(*ast.Ident)
		if !ok {
			return false
		}
		imp, ok := c.idx.imports(f)[pkg.Name]
		if !ok {
			return false
		}
		switch imp.Path {
		case "slices", "maps", "bytes", "strings":
			if x.Sel.Name == "Clone" {
				return true
			}
		}
		if td, read, err := c.idx.typeNamed(imp.Path, x.Sel.Name); err == nil && read && td != nil {
			return true
		}
	}
	return false
}

// fieldExprCore evaluates whether e in a core function/method hands out a field of one of inputs (directly, through a
// local alias, through a type conversion or Clone, or through a same-package forwarding helper/getter method).
func (c *coreChecks) fieldExprCore(
	f *File,
	e ast.Expr,
	inputs map[string]bool,
	env map[string]ast.Expr,
	depth int,
) ast.Expr {
	e = ast.Unparen(e)
	if id, ok := e.(*ast.Ident); ok {
		return env[id.Name]
	}
	if fieldOfEnv(e, inputs, env) {
		return e
	}
	switch x := e.(type) {
	case *ast.StarExpr:
		if rep := c.fieldExprCore(f, x.X, inputs, env, depth); rep != nil {
			return rep
		}
	case *ast.UnaryExpr:
		if x.Op == token.AND {
			if rep := c.fieldExprCore(f, x.X, inputs, env, depth); rep != nil {
				return rep
			}
		}
	case *ast.CallExpr:
		if depth >= maxAccessorCallDepth {
			return nil
		}
		if len(x.Args) == 1 && c.isConversionOrCloneFun(f, x.Fun) {
			if rep := c.fieldExprCore(f, x.Args[0], inputs, env, depth+1); rep != nil {
				return rep
			}
		}
		// Same-package forwarding function call: f(arg0, ...) where f returns param i (or a field of param i).
		if fnID, ok := ast.Unparen(x.Fun).(*ast.Ident); ok {
			if target := c.p.decls.funcByName(fnID.Name); target != nil {
				if rep := c.evalLocalFuncCall(target, x.Args, inputs, env, depth+1); rep != nil {
					return rep
				}
			}
		}
		// Same-package unexported getter method call on an input or field-derived receiver: n.titleHelper().
		if sel, ok := ast.Unparen(x.Fun).(*ast.SelectorExpr); ok {
			recvIsInput := isInputIdent(sel.X, inputs)
			recvField := c.fieldExprCore(f, sel.X, inputs, env, depth+1)
			if recvIsInput || recvField != nil {
				if rep := c.evalLocalMethodCall(sel.Sel.Name, x.Args, recvIsInput, recvField, sel, inputs, env, depth+1); rep != nil {
					return rep
				}
			}
		}
	}
	return nil
}

func isInputIdent(e ast.Expr, inputs map[string]bool) bool {
	for {
		switch x := ast.Unparen(e).(type) {
		case *ast.StarExpr:
			e = x.X
		case *ast.UnaryExpr:
			if x.Op != token.AND {
				return false
			}
			e = x.X
		case *ast.Ident:
			return inputs[x.Name]
		default:
			return false
		}
	}
}

func fieldOfEnv(e ast.Expr, inputs map[string]bool, env map[string]ast.Expr) bool {
	sel := false
	for {
		switch x := e.(type) {
		case *ast.ParenExpr:
			e = x.X
		case *ast.StarExpr:
			e = x.X
		case *ast.UnaryExpr:
			if x.Op != token.AND {
				return false
			}
			e = x.X
		case *ast.SelectorExpr:
			e, sel = x.X, true
		case *ast.Ident:
			if !sel {
				return false
			}
			return inputs[x.Name] || env[x.Name] != nil
		default:
			return false
		}
	}
}

// evalLocalFuncCall checks whether calling a same-package function with args hands out one of those field-derived args
// (e.g. `func forward(w Words) Words { return w }` called as `forward(n.title)`), or returns a field of an input arg.
func (c *coreChecks) evalLocalFuncCall(
	target *funcDecl,
	args []ast.Expr,
	callerInputs map[string]bool,
	callerEnv map[string]ast.Expr,
	depth int,
) ast.Expr {
	if target.decl.Body == nil || target.decl.Type.Params == nil {
		return nil
	}
	paramInputs := map[string]bool{}
	paramEnv := map[string]ast.Expr{}
	argIdx := 0
	for _, fl := range target.decl.Type.Params.List {
		for _, n := range fl.Names {
			if argIdx >= len(args) {
				break
			}
			arg := args[argIdx]
			argIdx++
			if rep := c.fieldExprCore(target.file, arg, callerInputs, callerEnv, depth); rep != nil {
				paramEnv[n.Name] = rep
			} else if isInputIdent(arg, callerInputs) {
				paramInputs[n.Name] = true
			}
		}
	}
	if len(paramInputs) == 0 && len(paramEnv) == 0 {
		return nil
	}
	return bodyFieldReturn(target.decl.Body, namedResultIdents(target.decl), true, func(e ast.Expr, env map[string]ast.Expr) ast.Expr {
		merged := cloneEnv(paramEnv)
		copyEnv(merged, env)
		return c.fieldExprCore(target.file, e, paramInputs, merged, depth)
	})
}

// evalLocalMethodCall checks whether calling a same-package method on an input/field receiver hands out a field.
// If multiple types declare the same method name, every candidate must be a getter so an unrelated type cannot trigger
// a false positive.
func (c *coreChecks) evalLocalMethodCall(
	methodName string,
	args []ast.Expr,
	recvIsInput bool,
	recvField ast.Expr,
	callSel *ast.SelectorExpr,
	callerInputs map[string]bool,
	callerEnv map[string]ast.Expr,
	depth int,
) ast.Expr {
	var candidates []*funcDecl
	for _, list := range c.p.decls.methods {
		for _, m := range list {
			if m.decl.Name.Name == methodName {
				candidates = append(candidates, m)
			}
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	for _, m := range candidates {
		if m.decl.Body == nil {
			return nil
		}
		mInputs := map[string]bool{}
		mEnv := map[string]ast.Expr{}
		if r := receiverIdent(m.decl); r != "" {
			if recvField != nil {
				mEnv[r] = recvField
			} else if recvIsInput {
				mInputs[r] = true
			}
		}
		if m.decl.Type.Params != nil {
			argIdx := 0
			for _, fl := range m.decl.Type.Params.List {
				for _, n := range fl.Names {
					if argIdx >= len(args) {
						break
					}
					arg := args[argIdx]
					argIdx++
					if rep := c.fieldExprCore(m.file, arg, callerInputs, callerEnv, depth); rep != nil {
						mEnv[n.Name] = rep
					} else if isInputIdent(arg, callerInputs) {
						mInputs[n.Name] = true
					}
				}
			}
		}
		rep := bodyFieldReturn(m.decl.Body, namedResultIdents(m.decl), true, func(e ast.Expr, env map[string]ast.Expr) ast.Expr {
			merged := cloneEnv(mEnv)
			copyEnv(merged, env)
			return c.fieldExprCore(m.file, e, mInputs, merged, depth)
		})
		if rep == nil {
			return nil
		}
	}
	return callSel
}

// fieldExprSeam evaluates whether e in a seam method hands out a declared receiver field (directly, through a local
// alias, conversion/Clone, or an unexported getter method on the same receiver type).
func (c *coreChecks) fieldExprSeam(
	types seamTypes,
	fd *funcDecl,
	recv string,
	e ast.Expr,
	env map[string]ast.Expr,
	depth int,
) ast.Expr {
	e = ast.Unparen(e)
	if id, ok := e.(*ast.Ident); ok {
		return env[id.Name]
	}
	if sel, ok := e.(*ast.SelectorExpr); ok {
		root := ast.Unparen(sel.X)
		switch ptr := root.(type) {
		case *ast.StarExpr:
			root = ast.Unparen(ptr.X)
		case *ast.UnaryExpr:
			if ptr.Op == token.AND {
				root = ast.Unparen(ptr.X)
			}
		}
		if id, ok := root.(*ast.Ident); ok {
			if id.Name == recv && types.hasField(fd.recv, fd.file, sel.Sel.Name, false, nil) {
				return sel
			}
			if rep := env[id.Name]; rep != nil {
				return sel
			}
		}
	}
	switch x := e.(type) {
	case *ast.StarExpr:
		return c.fieldExprSeam(types, fd, recv, x.X, env, depth)
	case *ast.UnaryExpr:
		if x.Op == token.AND {
			return c.fieldExprSeam(types, fd, recv, x.X, env, depth)
		}
	case *ast.CallExpr:
		if depth >= maxAccessorCallDepth {
			return nil
		}
		if len(x.Args) == 1 && c.isConversionOrCloneFun(fd.file, x.Fun) {
			return c.fieldExprSeam(types, fd, recv, x.Args[0], env, depth+1)
		}
		// Same-receiver unexported helper method: n.getName().
		if sel, ok := ast.Unparen(x.Fun).(*ast.SelectorExpr); ok {
			if isInputIdent(sel.X, map[string]bool{recv: true}) {
				for _, m := range c.p.decls.methods[fd.recv] {
					if m.decl.Name.Name == sel.Sel.Name && m.decl.Body != nil {
						mRecv := receiverIdent(m.decl)
						if mRecv == "" {
							continue
						}
						if rep := bodyFieldReturn(m.decl.Body, namedResultIdents(m.decl), false, func(expr ast.Expr, mEnv map[string]ast.Expr) ast.Expr {
							return c.fieldExprSeam(types, m, mRecv, expr, mEnv, depth+1)
						}); rep != nil {
							return sel
						}
					}
				}
			}
		}
	}
	return nil
}

func (d *decls) funcByName(name string) *funcDecl {
	for _, fd := range d.funcs {
		if fd.decl.Name.Name == name {
			return fd
		}
	}
	return nil
}
