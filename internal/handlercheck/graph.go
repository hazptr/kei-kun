package handlercheck

import (
	"go/ast"
	"go/token"
	"go/types"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/types/typeutil"
)

// graph is one package's functions and function literals with what each calls.
type graph struct {
	c     *checker
	pass  *analysis.Pass
	decls map[*types.Func]*node
	lits  map[*ast.FuncLit]*node
	// vars maps a variable to the function values assigned to it anywhere in the package.
	vars  map[*types.Var][]ast.Expr
	nodes []*node // in source order
}

// node is a declared function or a function literal.
type node struct {
	name  string
	owner string // the declared function or package-level variable it is or sits in, for Allow
	body  *ast.BlockStmt
	edges []*node
	// path, once known, runs from the first callee to a blocking call; nil while none is known.
	path []string
}

// build collects the package's nodes, then each node's blocking calls and edges.
func (c *checker) build(pass *analysis.Pass) *graph {
	g := &graph{
		c: c, pass: pass,
		decls: map[*types.Func]*node{}, lits: map[*ast.FuncLit]*node{}, vars: map[*types.Var][]ast.Expr{},
	}
	for _, f := range pass.Files {
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				g.addDecl(d)
			case *ast.GenDecl:
				g.addPackageVars(d)
			}
		}
	}
	for _, n := range g.nodes {
		g.link(n)
	}
	return g
}

func (g *graph) addDecl(fd *ast.FuncDecl) {
	fn, ok := g.pass.TypesInfo.Defs[fd.Name].(*types.Func)
	if !ok || fd.Body == nil {
		return
	}
	n := &node{name: shortName(fn), owner: fn.FullName(), body: fd.Body}
	g.decls[fn] = n
	g.nodes = append(g.nodes, n)
	g.collect(fd.Body, fn.Name(), n.owner)
}

// addPackageVars collects the literals in package-level variable initialisers, owned by their
// variable.
func (g *graph) addPackageVars(gd *ast.GenDecl) {
	for _, spec := range gd.Specs {
		vs, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}
		for i, v := range vs.Values {
			name := "init"
			if len(vs.Names) == len(vs.Values) {
				name = vs.Names[i].Name
			}
			g.collect(v, name, g.pass.Pkg.Path()+"."+name)
		}
		g.recordSpec(vs)
	}
}

// collect adds a node for every function literal under root, and records the function values
// assigned to variables.
func (g *graph) collect(root ast.Node, name, owner string) {
	ast.Inspect(root, func(x ast.Node) bool {
		switch x := x.(type) {
		case *ast.FuncLit:
			l := &node{name: name + " func literal", owner: owner, body: x.Body}
			g.lits[x] = l
			g.nodes = append(g.nodes, l)
		case *ast.AssignStmt:
			if len(x.Lhs) == len(x.Rhs) {
				for i, lhs := range x.Lhs {
					g.recordVar(lhs, x.Rhs[i])
				}
			}
		case *ast.ValueSpec:
			g.recordSpec(x)
		}
		return true
	})
}

func (g *graph) recordSpec(vs *ast.ValueSpec) {
	if len(vs.Names) == len(vs.Values) {
		for i, name := range vs.Names {
			g.recordVar(name, vs.Values[i])
		}
	}
}

func (g *graph) recordVar(lhs, rhs ast.Expr) {
	id, ok := ast.Unparen(lhs).(*ast.Ident)
	if !ok {
		return
	}
	if v, ok := g.pass.TypesInfo.ObjectOf(id).(*types.Var); ok {
		if _, isSig := v.Type().Underlying().(*types.Signature); isSig {
			g.vars[v] = append(g.vars[v], rhs)
		}
	}
}

// link finds n's blocking operations and calls, without entering the function literals inside
// it (nodes of their own).
func (g *graph) link(n *node) {
	inSelect := map[ast.Node]bool{} // channel operations that are a select's cases
	ast.Inspect(n.body, func(x ast.Node) bool {
		switch x := x.(type) {
		case *ast.FuncLit:
			return false
		case *ast.SelectStmt:
			markCases(x, inSelect)
			if !hasDefault(x) {
				g.block(n, "select without default", "select without default")
			}
		case *ast.SendStmt:
			if !inSelect[x] {
				g.block(n, "channel send", "channel send")
			}
		case *ast.UnaryExpr:
			if x.Op == token.ARROW && !inSelect[x] {
				g.block(n, "channel receive", "<-"+types.ExprString(x.X))
			}
		case *ast.RangeStmt:
			if _, ok := g.pass.TypesInfo.TypeOf(x.X).Underlying().(*types.Chan); ok {
				g.block(n, "range over channel", "range over channel")
			}
		case *ast.CallExpr:
			g.linkCall(n, x)
		}
		return true
	})
}

// markCases records a select's channel operations, which block only as the select does.
func markCases(s *ast.SelectStmt, inSelect map[ast.Node]bool) {
	for _, cl := range s.Body.List {
		cc, ok := cl.(*ast.CommClause)
		if !ok {
			continue
		}
		switch comm := cc.Comm.(type) {
		case *ast.SendStmt:
			inSelect[comm] = true
		case *ast.ExprStmt:
			inSelect[ast.Unparen(comm.X)] = true
		case *ast.AssignStmt:
			inSelect[ast.Unparen(comm.Rhs[0])] = true
		}
	}
}

func hasDefault(s *ast.SelectStmt) bool {
	for _, cl := range s.Body.List {
		if cc, ok := cl.(*ast.CommClause); ok && cc.Comm == nil {
			return true
		}
	}
	return false
}

// block records a blocking operation of n, named label, unless Allow lets n's function make
// it: key is a callee's FullName, or the label of a channel operation.
func (g *graph) block(n *node, key, label string) {
	if n.path == nil && !g.c.allow[[2]string{n.owner, key}] {
		n.path = []string{label}
	}
}

func (g *graph) linkCall(n *node, call *ast.CallExpr) {
	fn := callee(g.pass.TypesInfo, call)
	if fn == nil {
		g.linkValue(n, call.Fun, nil)
	} else {
		g.linkFunc(n, fn)
	}
	if fn != nil && (g.c.enqueue[fn.FullName()] || g.c.isCoreOn(fn)) {
		return // queued work or a registered handler, not a call
	}
	for _, arg := range call.Args {
		g.linkValue(n, arg, nil)
	}
}

// linkValue records that n may call the function value e: a literal, a declared function or
// method value, or a variable and whatever was assigned to it.
func (g *graph) linkValue(n *node, e ast.Expr, seen map[*types.Var]bool) {
	e = ast.Unparen(e)
	if lit, ok := e.(*ast.FuncLit); ok {
		n.edges = append(n.edges, g.lits[lit])
		return
	}
	if fn := funcValue(g.pass.TypesInfo, e); fn != nil {
		g.linkFunc(n, fn)
		return
	}
	id, ok := e.(*ast.Ident)
	if !ok {
		return
	}
	v, ok := g.pass.TypesInfo.Uses[id].(*types.Var)
	if !ok || seen[v] {
		return
	}
	if seen == nil {
		seen = map[*types.Var]bool{}
	}
	seen[v] = true
	for _, rhs := range g.vars[v] {
		g.linkValue(n, rhs, seen)
	}
}

// linkFunc records a call of fn from n: a blocking call, an edge within the package or the path
// another package's fact gives.
func (g *graph) linkFunc(n *node, fn *types.Func) {
	if g.c.blocking(fn) {
		g.block(n, fn.FullName(), shortName(fn))
		return
	}
	if !g.c.inModule(fn.Pkg()) || isAbstract(fn) {
		return
	}
	if fn.Pkg() == g.pass.Pkg {
		if to := g.decls[fn]; to != nil {
			n.edges = append(n.edges, to)
		}
		return
	}
	var fact reaches
	if n.path == nil && g.pass.ImportObjectFact(fn, &fact) {
		n.path = append([]string{shortName(fn)}, fact.Path...)
	}
}

// solve gives every node that reaches a blocking call its path. Recursion terminates: a node's
// path is set once, and each round sets at least one or stops.
func (g *graph) solve() {
	for changed := true; changed; {
		changed = false
		for _, n := range g.nodes {
			if n.path != nil {
				continue
			}
			for _, to := range n.edges {
				if to.path != nil {
					n.path = append([]string{to.name}, to.path...)
					changed = true
					break
				}
			}
		}
	}
}

// funcPath is the path of a declared function or method used as a root; nil when it doesn't
// block.
func (g *graph) funcPath(fn *types.Func) []string {
	tmp := &node{owner: fn.FullName()}
	g.linkFunc(tmp, fn)
	for _, to := range tmp.edges {
		if to.path != nil {
			return append([]string{to.name}, to.path...)
		}
	}
	return tmp.path
}

// callee is the function or method call calls, its generic origin for an instantiation; nil for
// a call of a function value, a builtin or a conversion.
func callee(info *types.Info, call *ast.CallExpr) *types.Func {
	fn, ok := typeutil.Callee(info, call).(*types.Func)
	if !ok {
		return nil
	}
	return fn.Origin()
}

// funcValue is the declared function or method an expression names without calling it: an
// identifier, a qualified name, a method value or expression, an explicit instantiation.
func funcValue(info *types.Info, e ast.Expr) *types.Func {
	var fn *types.Func
	switch e := ast.Unparen(e).(type) {
	case *ast.Ident:
		fn, _ = info.Uses[e].(*types.Func)
	case *ast.SelectorExpr:
		fn, _ = info.Uses[e.Sel].(*types.Func)
	case *ast.IndexExpr:
		return funcValue(info, e.X)
	case *ast.IndexListExpr:
		return funcValue(info, e.X)
	}
	if fn == nil {
		return nil
	}
	return fn.Origin()
}

// isAbstract reports whether fn is an interface method, whose implementation isn't known.
func isAbstract(fn *types.Func) bool {
	recv := fn.Signature().Recv()
	return recv != nil && types.IsInterface(recv.Type())
}

// shortName names fn with package names instead of paths: "pkg.F", "(*pkg.T).M".
func shortName(fn *types.Func) string {
	qual := func(p *types.Package) string { return p.Name() }
	recv := fn.Signature().Recv()
	if recv == nil {
		if fn.Pkg() == nil {
			return fn.Name()
		}
		return fn.Pkg().Name() + "." + fn.Name()
	}
	return "(" + types.TypeString(recv.Type(), qual) + ")." + fn.Name()
}
