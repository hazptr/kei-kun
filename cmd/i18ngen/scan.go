package main

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path"
	"strconv"
	"strings"
)

// goFile is a parsed Go file the scan reads: not a test, not generated, compiled by the default
// build context.
type goFile struct {
	dir  string // from the root
	file *ast.File
}

// scan reports every accessor no reference uses (ADR 0007 §9): unexported accessors are looked
// for in their owner, exported ones in the whole module. A reference is an identifier that
// resolves to the package-level name (not a local, a field, a method or a struct literal's key)
// or, in another package, a selector on the owner's import. Tests, generated files and files the
// host's default build context excludes (another GOOS, a build tag) don't count.
func scan(fsys fs.FS, g *generation) error {
	files, err := readGoFiles(fsys)
	if err != nil {
		return err
	}
	byDir := map[string]*owner{}
	for i := range g.owners {
		byDir[g.owners[i].dir] = &g.owners[i]
	}
	used := map[string]map[string]bool{} // owner dir → names referred to
	for _, f := range files {
		refer(f, ownerImports(f.file, g.module, byDir), byDir[f.dir] != nil, func(dir, name string) {
			if used[dir] == nil {
				used[dir] = map[string]bool{}
			}
			used[dir][name] = true
		})
	}
	var errs []error
	for _, o := range g.owners {
		for _, a := range o.accessors {
			if !used[o.dir][a.name] {
				errs = append(errs, fmt.Errorf("%s: %s.%s (%s) is unused", o.dir, o.pkg, a.name, a.id))
			}
		}
	}
	return errors.Join(errs...)
}

// refer calls use with each reference in f: to its own package's names when own (f's package
// owns namespaces), and to imported owners' names.
func refer(f goFile, imports map[string]string, own bool, use func(dir, name string)) {
	skip := nonRefs(f.file)
	ast.Inspect(f.file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.SelectorExpr:
			if x, ok := n.X.(*ast.Ident); ok && !local(x) && imports[x.Name] != "" {
				use(imports[x.Name], n.Sel.Name)
			}
		case *ast.Ident:
			if own && !skip[n] && !local(n) {
				use(f.dir, n.Name)
			}
		}
		return true
	})
}

// nonRefs are the identifiers in f the parser leaves unresolved that can't name a package-level
// function: selected fields and methods, struct literal keys (a function can't be a map key)
// and method names.
func nonRefs(f *ast.File) map[*ast.Ident]bool {
	skip := map[*ast.Ident]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.SelectorExpr:
			skip[n.Sel] = true
		case *ast.KeyValueExpr:
			if id, ok := n.Key.(*ast.Ident); ok {
				skip[id] = true
			}
		case *ast.FuncDecl:
			if n.Recv != nil {
				skip[n.Name] = true
			}
		}
		return true
	})
	return skip
}

// local reports whether the parser resolved id within its file: a local, a parameter, a field,
// a label or a name the file itself declares. References to another file's package-level names,
// such as the generated accessors, stay unresolved.
func local(id *ast.Ident) bool {
	return id.Obj != nil
}

// ownerImports maps the names under which f imports an owner package of exported accessors to
// that owner's directory.
func ownerImports(f *ast.File, module string, byDir map[string]*owner) map[string]string {
	out := map[string]string{}
	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		dir, ok := strings.CutPrefix(p, module+"/")
		o := byDir[dir]
		if !ok || o == nil || !o.exported {
			continue
		}
		name := o.pkg
		if imp.Name != nil {
			name = imp.Name.Name
		}
		out[name] = dir
	}
	return out
}

// readGoFiles parses the module's Go files the scan reads.
func readGoFiles(fsys fs.FS) ([]goFile, error) {
	ctx := buildContext(fsys)
	var files []goFile
	err := walkModule(fsys, func(p string) error {
		dir, name := path.Split(p)
		dir = path.Clean(dir)
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		if ok, err := ctx.MatchFile(dir, name); err != nil || !ok {
			return nil //nolint:nilerr // a file the build context can't read or excludes isn't compiled either
		}
		src, err := fs.ReadFile(fsys, p)
		if err != nil {
			return fmt.Errorf("read: %w", err)
		}
		f, err := parser.ParseFile(token.NewFileSet(), p, src, parser.ParseComments)
		if err != nil {
			return fmt.Errorf("parse: %w", err)
		}
		if !ast.IsGenerated(f) {
			files = append(files, goFile{dir: dir, file: f})
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read Go files: %w", err)
	}
	return files, nil
}

// walkModule calls fn with each file's path in the module, skipping nested modules (a
// directory with its own go.mod), vendor, testdata, web, node_modules, hidden and underscore
// directories.
func walkModule(fsys fs.FS, fn func(p string) error) error {
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return fn(p)
		}
		if p == "." {
			return nil
		}
		name := d.Name()
		if name == "vendor" || name == "testdata" || name == "web" || name == "node_modules" ||
			strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
			return fs.SkipDir
		}
		if _, err := fs.Stat(fsys, path.Join(p, "go.mod")); err == nil {
			return fs.SkipDir
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("walk: %w", err)
	}
	return nil
}
