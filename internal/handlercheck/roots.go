package handlercheck

import (
	"go/ast"
	"go/token"
	"go/types"
	"strings"

	"golang.org/x/tools/go/analysis"
)

// roots finds a package's roots and reports those that block or can't be checked.
type roots struct {
	pass *analysis.Pass
	c    *checker
	g    *graph
	// methods maps a root method's name to the core interface its type implements.
	methods map[string]rootIface
}

type rootIface struct {
	name  string // "Trigger"
	iface *types.Interface
}

// rootMethods are the core interfaces whose method is a root, by interface name.
func rootMethods() map[string]string {
	return map[string]string{"Trigger": "OnMessage", "DropObserver": "EventsDropped"}
}

func newRoots(pass *analysis.Pass, c *checker, g *graph) *roots {
	r := &roots{pass: pass, c: c, g: g, methods: map[string]rootIface{}}
	for _, imp := range pass.Pkg.Imports() {
		if imp.Path() != c.core {
			continue
		}
		for iface, method := range rootMethods() {
			if obj, ok := imp.Scope().Lookup(iface).(*types.TypeName); ok {
				if it, ok := obj.Type().Underlying().(*types.Interface); ok {
					r.methods[method] = rootIface{name: iface, iface: it}
				}
			}
		}
	}
	return r
}

func (r *roots) check() {
	for _, f := range r.pass.Files {
		if strings.HasSuffix(r.pass.Fset.File(f.Pos()).Name(), "_test.go") {
			continue
		}
		for _, d := range f.Decls {
			if fd, ok := d.(*ast.FuncDecl); ok {
				r.checkMethod(fd)
			}
		}
		called := map[*ast.Ident]bool{} // core.On identifiers in call position
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.CallExpr:
				r.checkCall(n, called)
			case *ast.CompositeLit:
				r.checkComposite(n)
			case *ast.AssignStmt:
				r.checkAssign(n)
			}
			return true
		})
		r.checkOnUses(f, called)
	}
}

// checkMethod reports a root method (OnMessage of a Trigger, EventsDropped of a DropObserver)
// that blocks.
func (r *roots) checkMethod(fd *ast.FuncDecl) {
	root, ok := r.methods[fd.Name.Name]
	if fd.Recv == nil || fd.Body == nil || !ok {
		return
	}
	fn, ok := r.pass.TypesInfo.Defs[fd.Name].(*types.Func)
	if !ok {
		return
	}
	t := fn.Signature().Recv().Type()
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	if types.Implements(t, root.iface) || types.Implements(types.NewPointer(t), root.iface) {
		r.report(fd.Name.Pos(), root.name+"."+fd.Name.Name, r.g.decls[fn].path)
	}
}

// checkCall checks the key and handler of a call of core.On.
func (r *roots) checkCall(call *ast.CallExpr, called map[*ast.Ident]bool) {
	fn := callee(r.pass.TypesInfo, call)
	if !r.c.isCoreOn(fn) {
		return
	}
	called[calleeIdent(call.Fun)] = true
	for _, arg := range call.Args[1:] {
		r.checkValue(arg, "core.On handler")
	}
}

// checkComposite checks the root fields set in a composite literal.
func (r *roots) checkComposite(lit *ast.CompositeLit) {
	st, name := r.structOf(r.pass.TypesInfo.TypeOf(lit))
	if st == nil {
		return
	}
	for i, elt := range lit.Elts {
		field, value := "", elt
		if kv, ok := elt.(*ast.KeyValueExpr); ok {
			id, _ := kv.Key.(*ast.Ident)
			if id == nil {
				continue
			}
			field, value = id.Name, kv.Value
		} else if i < st.NumFields() {
			field = st.Field(i).Name()
		}
		if r.c.rootFields[name+"."+field] {
			r.checkValue(value, shortField(name, field))
		}
	}
}

// checkAssign checks assignments to a root field: it.Drop = f.
func (r *roots) checkAssign(as *ast.AssignStmt) {
	if len(as.Lhs) != len(as.Rhs) {
		return
	}
	for i, lhs := range as.Lhs {
		sel, ok := ast.Unparen(lhs).(*ast.SelectorExpr)
		if !ok {
			continue
		}
		s := r.pass.TypesInfo.Selections[sel]
		if s == nil || s.Kind() != types.FieldVal {
			continue
		}
		if _, name := r.structOf(s.Recv()); name != "" && r.c.rootFields[name+"."+sel.Sel.Name] {
			r.checkValue(as.Rhs[i], shortField(name, sel.Sel.Name))
		}
	}
}

// structOf returns t's struct and "<package path>.<type name>", dereferencing a pointer; nil
// and "" for other types.
func (*roots) structOf(t types.Type) (*types.Struct, string) {
	if t == nil {
		return nil, ""
	}
	if p, ok := types.Unalias(t).(*types.Pointer); ok {
		t = p.Elem()
	}
	n, ok := types.Unalias(t).(*types.Named)
	if !ok || n.Obj().Pkg() == nil {
		return nil, ""
	}
	st, ok := n.Underlying().(*types.Struct)
	if !ok {
		return nil, ""
	}
	return st, n.Obj().Pkg().Path() + "." + n.Obj().Name()
}

// checkValue reports a root given as a function value that blocks, or that isn't a literal, a
// declared function or a concrete method value, which the pass can't follow.
func (r *roots) checkValue(e ast.Expr, root string) {
	info := r.pass.TypesInfo
	e = unconvert(info, e)
	if tv, ok := info.Types[e]; ok && tv.IsNil() {
		return
	}
	if lit, ok := ast.Unparen(e).(*ast.FuncLit); ok {
		r.report(e.Pos(), root, r.g.lits[lit].path)
		return
	}
	fn := funcValue(info, e)
	switch {
	case fn != nil && r.c.blocking(fn):
		r.report(e.Pos(), root, []string{shortName(fn)})
	case fn != nil && !isAbstract(fn):
		r.report(e.Pos(), root, r.g.funcPath(fn))
	default:
		r.pass.Reportf(e.Pos(), "%s unchecked: not a function literal, declared function or concrete method value (ADR 0014 §2)", root)
	}
}

// checkOnUses reports every use of core.On that isn't a direct call: its handlers go unchecked.
func (r *roots) checkOnUses(f *ast.File, called map[*ast.Ident]bool) {
	ast.Inspect(f, func(n ast.Node) bool {
		id, ok := n.(*ast.Ident)
		if !ok || called[id] {
			return true
		}
		if fn, ok := r.pass.TypesInfo.Uses[id].(*types.Func); ok && r.c.isCoreOn(fn.Origin()) {
			r.pass.Reportf(id.Pos(), "core.On used other than in a direct call: its handlers go unchecked (ADR 0014 §2)")
		}
		return true
	})
}

func (r *roots) report(pos token.Pos, root string, path []string) {
	if path == nil {
		return
	}
	r.pass.Reportf(pos, "%s blocks: %s (ADR 0014 §1)", root, strings.Join(path, " → "))
}

// isCoreOn reports whether fn is core.On.
func (c *checker) isCoreOn(fn *types.Func) bool {
	return fn != nil && fn.Name() == "On" && fn.Pkg() != nil && fn.Pkg().Path() == c.core &&
		fn.Signature().Recv() == nil
}

// calleeIdent is the identifier naming the function in a call's Fun: On in core.On[E](…).
func calleeIdent(fun ast.Expr) *ast.Ident {
	switch f := ast.Unparen(fun).(type) {
	case *ast.Ident:
		return f
	case *ast.SelectorExpr:
		return f.Sel
	case *ast.IndexExpr:
		return calleeIdent(f.X)
	case *ast.IndexListExpr:
		return calleeIdent(f.X)
	}
	return nil
}

// shortField names a root field for a finding: "actionq.Item.Drop".
func shortField(typ, field string) string {
	return typ[strings.LastIndex(typ, "/")+1:] + "." + field
}

// unconvert strips conversions: (func(…))(nil) is nil.
func unconvert(info *types.Info, e ast.Expr) ast.Expr {
	for {
		call, ok := ast.Unparen(e).(*ast.CallExpr)
		if !ok || len(call.Args) != 1 || !info.Types[call.Fun].IsType() {
			return e
		}
		e = call.Args[0]
	}
}
