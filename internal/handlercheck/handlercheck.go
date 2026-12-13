// Package handlercheck is the static half of ADR 0014 §2: a go/analysis pass that fails when an
// event handler or chain step can reach a call that waits on Discord, outbound HTTP, a channel or
// a sleep.
//
// Roots, outside test files: the handler and key function passed to core.On, the OnMessage of
// every type implementing core.Trigger, the EventsDropped of every core.DropObserver, and the
// function values assigned to Config.RootFields (actionq.Item's Drop, which Enqueue runs on the
// handler's goroutine when it drops the item). A root given as anything but a function literal,
// a declared function or a concrete method value is reported as unchecked, and so is any use of
// core.On other than a direct call.
//
// From each root the pass follows, within the module: static calls of declared functions and
// concrete methods (method expressions and generic instantiations included), function literals
// called in place, function values passed to another call (which may call them) and calls
// through a variable, local or package-level, of the literals, functions, method values and
// other variables assigned to it anywhere in the package. A function value passed to a method in
// Config.Enqueue is queued work, not a call, and a handler passed to core.On is registered, not
// called. Not followed: calls through an interface, a struct field or a function's result, and
// literals stored in a struct (the queued Run, logpost's callbacks).
//
// A function blocks when it calls one of: a method whose last parameter is ...rest.RequestOpt
// (every disgo REST method and every consumer-side interface over one); a method of http.Client,
// (*http.Transport).RoundTrip or an interface method shaped like http.Client's Do, which
// http.RoundTripper's RoundTrip also is; net/http's Get, Head, Post, PostForm; net.Dial… and
// net.Dialer's Dial…; exec.Cmd's Run, Output, CombinedOutput, Wait; sync.WaitGroup's and
// sync.Cond's Wait; time.Sleep; a method in Config.Blocking; or when it receives from or sends on
// a channel outside a select with a default, ranges over a channel or selects without a default.
// An Allowed entry lets one function make one such call.
//
// Calls into another package of the module are followed through facts: each package exports,
// for every function that blocks, the path to the blocking call. A leaf: the standard library
// and golang.org/x/tools only.
package handlercheck

import (
	"go/types"
	"strings"

	"golang.org/x/tools/go/analysis"
)

// Config names the module, its core package and the module-specific roots, queues and blocking
// calls; Allow lists the exceptions.
type Config struct {
	// Module is the module path. Calls into its packages are followed.
	Module string
	// Core is the path of the package declaring On, Trigger and DropObserver.
	Core string
	// RootFields are function-typed struct fields whose assigned values are roots:
	// "example.com/m/internal/actionq.Item.Drop".
	RootFields []string
	// Enqueue are methods whose function arguments are queued, not called, in
	// types.Func.FullName form: "(*example.com/m/internal/actionq.Queue).Enqueue".
	Enqueue []string
	// Blocking are the module's own methods that wait, in FullName form:
	// "(*example.com/m/internal/actionq.Queue).Drain".
	Blocking []string
	// Allow lists the blocking calls handlers may reach, each in one function.
	Allow []Allowed
}

// Allowed lets the function In make the blocking call Call. In is a types.Func.FullName, or
// "<package path>.<variable>" for a literal assigned to a package-level variable; Call is the
// callee's FullName, or for a channel operation "channel send", "channel receive", "select
// without default" or "range over channel".
type Allowed struct {
	In   string
	Call string
	// Why names the exception and its ADR.
	Why string
}

// New returns the analyzer for cfg.
func New(cfg Config) *analysis.Analyzer {
	c := &checker{
		module:     cfg.Module,
		core:       cfg.Core,
		rootFields: set(cfg.RootFields),
		enqueue:    set(cfg.Enqueue),
		blockingFn: set(cfg.Blocking),
		allow:      map[[2]string]bool{},
	}
	for _, a := range cfg.Allow {
		c.allow[[2]string{a.In, a.Call}] = true
	}
	return &analysis.Analyzer{
		Name:      "handlercheck",
		Doc:       "event handlers and chain steps never wait on Discord, outbound HTTP, a channel or a sleep (ADR 0014 §1)",
		URL:       "https://github.com/hazptr/kei-kun/blob/main/docs/adr/0014-action-queue.md",
		Run:       c.run,
		FactTypes: []analysis.Fact{new(reaches)},
	}
}

func set(list []string) map[string]bool {
	m := make(map[string]bool, len(list))
	for _, s := range list {
		m[s] = true
	}
	return m
}

// reaches is the fact on a function of the module that blocks: Path runs from its first callee
// to the blocking call.
type reaches struct {
	Path []string
}

// AFact marks reaches as a fact.
func (*reaches) AFact() {}

func (r *reaches) String() string { return "reaches " + strings.Join(r.Path, " → ") }

type checker struct {
	module     string
	core       string
	rootFields map[string]bool
	enqueue    map[string]bool
	blockingFn map[string]bool
	allow      map[[2]string]bool
}

func (c *checker) inModule(pkg *types.Package) bool {
	if pkg == nil {
		return false
	}
	p := pkg.Path()
	return p == c.module || strings.HasPrefix(p, c.module+"/")
}

func (c *checker) run(pass *analysis.Pass) (any, error) {
	if !c.inModule(pass.Pkg) {
		return nil, nil //nolint:nilnil // an analyzer without a result returns (nil, nil)
	}
	g := c.build(pass)
	g.solve()
	for fn, n := range g.decls {
		if n.path != nil {
			pass.ExportObjectFact(fn, &reaches{Path: n.path})
		}
	}
	newRoots(pass, c, g).check()
	return nil, nil //nolint:nilnil // an analyzer without a result returns (nil, nil)
}
