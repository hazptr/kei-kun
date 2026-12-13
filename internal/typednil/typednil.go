// Package typednil is ADR 0014 G20: a go/analysis pass that fails where a typed nil error could
// be built, a nil concrete error pointer held in an interface. errors.As matches one and the next
// field read panics, and so do its Error method, disgo's helpers and the standard library's walk
// (the G15 amendment).
//
// A concrete error pointer is a pointer type, ours or a library's (*rest.Error, *url.Error,
// *net.OpError), whose method set implements error. Outside test files the pass reports:
//
//   - a declared function or function literal with a result of such a type: it returns error
//     instead, and a literal nil for no error;
//   - a value of such a type converted to an interface, unless the value is known non-nil
//     there. Any conversion counts, not only to error: returned or stored as an error, passed to
//     errors.Join, errors.Is or fmt.Errorf's %w, but also a log or format argument, a panic
//     value and a comparison with an interface (err == e);
//   - a use of another package's sentinel (below) other than reading it.
//
// A value is known non-nil when it is the address of a composite literal or a variable (&T{…},
// new(T), &x, &h.f, &s[i]), a sentinel, a φ that is itself checked or whose every edge is known
// non-nil or arrives through the non-nil branch of a nil check of that edge's value (`if e ==
// nil { e = &T{} }`), or when the conversion sits in a block dominated by the non-nil branch of
// a comparison of the same value with nil. Two loads of one local variable count as the same
// value, so `if re != nil { return re }` holds after errors.As(err, &re). Anything else, a call's
// result, a struct field, a load through a pointer, a type assertion's value or a method
// receiver, is unknown and reported: check it against nil first.
//
// A sentinel is a package-level variable of such a type whose only assignment is its
// initialiser, the address of a composite literal, and whose address its package never takes
// (var ErrTooBroad = &Error{…}). Its package exports a fact on it; another package may only read
// it, and the pass reports an assignment or an address taken there, so the promise holds across
// every package it checks.
//
// Gaps, by design:
//
//   - a store to a checked local variable between the check and the conversion is not seen,
//     and neither is one by a closure or goroutine that captured it;
//   - generic code: a value of a type parameter converted to an interface is not followed;
//   - the result rule sees declared functions and literals only: an interface method, a function
//     type or a function-typed field with such a result is caught where a value is converted;
//   - nil slice, map, func or channel types implementing error, and a nil pointer embedded in a
//     struct implementing error, are out of scope.
//
// Config.AllowResults exempts result types from the result rule only: a function may return one
// of them for callers that compare it with nil, and the conversion rule still reports any
// conversion of an unchecked one.
//
// A leaf: the standard library and golang.org/x/tools only.
package typednil

import (
	"errors"
	"go/ast"
	"go/token"
	"go/types"
	"iter"
	"strings"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/passes/buildssa"
	"golang.org/x/tools/go/analysis/passes/inspect"
	"golang.org/x/tools/go/ast/inspector"
	"golang.org/x/tools/go/ssa"
)

// Config lists the exemptions.
type Config struct {
	// AllowResults are concrete error pointer types functions may return, in types.TypeString
	// form: "*example.com/m/internal/webapi.Error".
	AllowResults []string
}

// New returns the analyzer for cfg.
func New(cfg Config) *analysis.Analyzer {
	allow := make(map[string]bool, len(cfg.AllowResults))
	for _, t := range cfg.AllowResults {
		allow[t] = true
	}
	run := func(pass *analysis.Pass) (any, error) {
		ins, ok := pass.ResultOf[inspect.Analyzer].(*inspector.Inspector)
		if !ok {
			return nil, errors.New("typednil: no inspector")
		}
		in, ok := pass.ResultOf[buildssa.Analyzer].(*buildssa.SSA)
		if !ok {
			return nil, errors.New("typednil: no SSA")
		}
		results(pass, ins, allow)
		conversions(pass, in)
		return nil, nil //nolint:nilnil // an analyzer without a result returns (nil, nil)
	}
	return &analysis.Analyzer{
		Name:      "typednil",
		Doc:       "no typed nil error is built: no *T error results, no unchecked *T converted to an interface (ADR 0014 G20)",
		URL:       "https://github.com/hazptr/kei-kun/blob/main/docs/adr/0014-action-queue.md",
		Run:       run,
		Requires:  []*analysis.Analyzer{buildssa.Analyzer, inspect.Analyzer},
		FactTypes: []analysis.Fact{new(sentinel)},
	}
}

// errorPointer reports whether t is a pointer type implementing error.
func errorPointer(t types.Type) bool {
	if _, ok := types.Unalias(t).(*types.Pointer); !ok {
		return false
	}
	return types.AssignableTo(t, types.Universe.Lookup("error").Type())
}

// inTest reports whether pos is in a test file; a position the source lacks is not.
func inTest(pass *analysis.Pass, pos token.Pos) bool {
	f := pass.Fset.File(pos)
	return f != nil && strings.HasSuffix(f.Name(), "_test.go")
}

// results reports functions and literals with a concrete error pointer result.
func results(pass *analysis.Pass, ins *inspector.Inspector, allow map[string]bool) {
	ins.Preorder([]ast.Node{(*ast.FuncDecl)(nil), (*ast.FuncLit)(nil)}, func(n ast.Node) {
		var ft *ast.FuncType
		switch n := n.(type) {
		case *ast.FuncDecl:
			ft = n.Type
		case *ast.FuncLit:
			ft = n.Type
		}
		if ft.Results == nil || inTest(pass, ft.Pos()) {
			return
		}
		for _, f := range ft.Results.List {
			t := pass.TypesInfo.TypeOf(f.Type)
			if t == nil {
				continue
			}
			t = types.Unalias(t)
			if errorPointer(t) && !allow[types.TypeString(t, nil)] {
				pass.ReportRangef(f.Type, "result %s is a concrete error pointer: return error, a literal nil for none (ADR 0014 G20)",
					typeString(pass, t))
			}
		}
	})
}

// conversions reports concrete error pointers converted to an interface while not known non-nil,
// and any use of another package's sentinel but a read.
func conversions(pass *analysis.Pass, in *buildssa.SSA) {
	funcs := allFuncs(in)
	c := &checker{pass: pass, sentinels: sentinels(pass, in.Pkg, funcs)}
	for fn, instr := range instructions(funcs) {
		c.foreignSentinels(instr, fn)
		mi, ok := instr.(*ssa.MakeInterface)
		if !ok || !errorPointer(mi.X.Type()) {
			continue
		}
		pos := c.position(mi, fn)
		if inTest(pass, pos) || c.nonNil(mi.X, mi.Block(), map[ssa.Value]bool{}) {
			continue
		}
		pass.Reportf(pos, "%s converted to %s may be a typed nil: check it against nil first, or return error (ADR 0014 G20)",
			typeString(pass, mi.X.Type()), typeString(pass, mi.Type()))
	}
}

// typeString is t relative to the package, an empty interface as any.
func typeString(pass *analysis.Pass, t types.Type) string {
	if i, ok := t.Underlying().(*types.Interface); ok && i.Empty() {
		if _, named := types.Unalias(t).(*types.Named); !named {
			return "any"
		}
	}
	return types.TypeString(types.Unalias(t), types.RelativeTo(pass.Pkg))
}

// allFuncs is the package's source functions and literals, with the package initialiser and the
// literals in package-level variables.
func allFuncs(in *buildssa.SSA) []*ssa.Function {
	funcs := append([]*ssa.Function(nil), in.SrcFuncs...)
	init, ok := in.Pkg.Members["init"].(*ssa.Function)
	if !ok {
		return funcs
	}
	var add func(f *ssa.Function)
	add = func(f *ssa.Function) {
		funcs = append(funcs, f)
		for _, a := range f.AnonFuncs {
			add(a)
		}
	}
	add(init)
	return funcs
}

// sentinel is the fact on a package-level variable of a concrete error pointer type whose only
// assignment is its initialiser, the address of a composite literal, and whose address its
// package never takes: it is never nil.
type sentinel struct{}

// AFact marks sentinel as a fact.
func (*sentinel) AFact() {}

func (*sentinel) String() string { return "sentinel" }

// sentinels returns the package's own sentinels and exports the fact on each.
func sentinels(pass *analysis.Pass, pkg *ssa.Package, funcs []*ssa.Function) map[*ssa.Global]bool {
	init, _ := pkg.Members["init"].(*ssa.Function)
	stores := map[*ssa.Global]int{}
	bad := map[*ssa.Global]bool{}
	for fn, instr := range instructions(funcs) {
		if load(instr) {
			continue
		}
		for _, g := range globals(instr) {
			switch {
			case g.Pkg != pkg:
			case fn == init && literalStore(instr, g):
				stores[g]++
			default:
				bad[g] = true
			}
		}
	}
	out := map[*ssa.Global]bool{}
	for g, n := range stores {
		p, ok := g.Type().(*types.Pointer)
		if n != 1 || bad[g] || !ok || !errorPointer(p.Elem()) {
			continue
		}
		out[g] = true
		if v, ok := g.Object().(*types.Var); ok {
			pass.ExportObjectFact(v, new(sentinel))
		}
	}
	return out
}

// instructions yields each instruction of funcs with its function.
func instructions(funcs []*ssa.Function) iter.Seq2[*ssa.Function, ssa.Instruction] {
	return func(yield func(*ssa.Function, ssa.Instruction) bool) {
		for _, fn := range funcs {
			for _, b := range fn.Blocks {
				for _, instr := range b.Instrs {
					if !yield(fn, instr) {
						return
					}
				}
			}
		}
	}
}

// load reports whether instr reads through a pointer, the one use a sentinel allows.
func load(instr ssa.Instruction) bool {
	u, ok := instr.(*ssa.UnOp)
	return ok && u.Op == token.MUL
}

// literalStore reports whether instr stores a composite literal's address into g.
func literalStore(instr ssa.Instruction, g *ssa.Global) bool {
	st, ok := instr.(*ssa.Store)
	if !ok || st.Addr != g {
		return false
	}
	_, lit := st.Val.(*ssa.Alloc)
	return lit
}

// globals is the package-level variables among instr's operands.
func globals(instr ssa.Instruction) []*ssa.Global {
	var out []*ssa.Global
	var ops [8]*ssa.Value
	for _, op := range instr.Operands(ops[:0]) {
		if g, ok := (*op).(*ssa.Global); ok {
			out = append(out, g)
		}
	}
	return out
}

type checker struct {
	pass      *analysis.Pass
	sentinels map[*ssa.Global]bool
}

// sentinel reports whether g is a sentinel, the package's own or another's (by its fact).
func (c *checker) sentinel(g *ssa.Global) bool {
	if c.sentinels[g] {
		return true
	}
	v, ok := g.Object().(*types.Var)
	return ok && v.Pkg() != c.pass.Pkg && c.pass.ImportObjectFact(v, new(sentinel))
}

// foreignSentinels reports instr when it uses another package's sentinel other than by reading
// it: an assignment or its address taken would break the sentinel's promise.
func (c *checker) foreignSentinels(instr ssa.Instruction, fn *ssa.Function) {
	if load(instr) {
		return
	}
	for _, g := range globals(instr) {
		v, ok := g.Object().(*types.Var)
		if !ok || v.Pkg() == c.pass.Pkg || !c.pass.ImportObjectFact(v, new(sentinel)) {
			continue
		}
		pos := instr.Pos()
		if !pos.IsValid() {
			pos = fn.Pos()
		}
		if inTest(c.pass, pos) {
			continue
		}
		c.pass.Reportf(c.valid(pos), "%s is a sentinel error of %s: only read it outside its package (ADR 0014 G20)",
			v.Name(), v.Pkg().Name())
	}
}

// valid is pos, or the package clause of the first file for a position the source lacks.
func (c *checker) valid(pos token.Pos) token.Pos {
	if pos.IsValid() || len(c.pass.Files) == 0 {
		return pos
	}
	return c.pass.Files[0].Package
}

// position is where mi's conversion shows in the source: its own position, else (an implicit
// conversion) the instruction using it, the converted value's, the function's, or the package
// clause. An implicit conversion into a local variable is reported where the variable is used:
// `var err error = e; return err` at the return.
func (c *checker) position(mi *ssa.MakeInterface, fn *ssa.Function) token.Pos {
	if mi.Pos().IsValid() {
		return mi.Pos()
	}
	if refs := mi.Referrers(); refs != nil {
		for _, r := range *refs {
			if r.Pos().IsValid() {
				return r.Pos()
			}
		}
	}
	if mi.X.Pos().IsValid() {
		return mi.X.Pos()
	}
	return c.valid(fn.Pos())
}

// nonNil reports whether v is known non-nil in block b (the package doc).
func (c *checker) nonNil(v ssa.Value, b *ssa.BasicBlock, seen map[ssa.Value]bool) bool {
	switch v := v.(type) {
	case *ssa.Alloc, *ssa.FieldAddr, *ssa.IndexAddr:
		return true
	case *ssa.Const:
		return false
	case *ssa.UnOp:
		if g, ok := v.X.(*ssa.Global); ok && v.Op == token.MUL && c.sentinel(g) {
			return true
		}
	case *ssa.Phi:
		if checked(v, b) {
			return true
		}
		if seen[v] {
			return true // a loop: decided by the other edges
		}
		seen[v] = true
		for i, e := range v.Edges {
			p := v.Block().Preds[i]
			if !rulesOutNil(e, p, v.Block()) && !c.nonNil(e, p, seen) {
				return false
			}
		}
		return true
	}
	return checked(v, b)
}

// checked reports whether b is dominated by the non-nil branch of a comparison of v with nil.
func checked(v ssa.Value, b *ssa.BasicBlock) bool {
	for d := b; d != nil; d = d.Idom() {
		if len(d.Preds) == 1 && rulesOutNil(v, d.Preds[0], d) {
			return true
		}
	}
	return false
}

// rulesOutNil reports whether p ends in a branch on a comparison of v with nil whose successor
// succ is taken only when v is not nil.
func rulesOutNil(v ssa.Value, p, succ *ssa.BasicBlock) bool {
	// An If with one successor twice is never seen: go/ssa rewrites it to a Jump.
	ifs, ok := p.Instrs[len(p.Instrs)-1].(*ssa.If)
	if !ok {
		return false
	}
	cmp, ok := ifs.Cond.(*ssa.BinOp)
	if !ok || (cmp.Op != token.NEQ && cmp.Op != token.EQL) {
		return false
	}
	var other ssa.Value
	switch {
	case same(cmp.X, v):
		other = cmp.Y
	case same(cmp.Y, v):
		other = cmp.X
	default:
		return false
	}
	if c, ok := other.(*ssa.Const); !ok || !c.IsNil() {
		return false
	}
	return (cmp.Op == token.NEQ) == (succ == p.Succs[0])
}

// same reports whether a and b are the same value, or loads of the same local variable.
func same(a, b ssa.Value) bool {
	if a == b {
		return true
	}
	la, ok := a.(*ssa.UnOp)
	if !ok || la.Op != token.MUL {
		return false
	}
	lb, ok := b.(*ssa.UnOp)
	if !ok || lb.Op != token.MUL {
		return false
	}
	_, local := la.X.(*ssa.Alloc)
	return local && la.X == lb.X
}
