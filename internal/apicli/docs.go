package apicli

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path"
	"reflect"
	"strconv"
	"strings"
)

// module is what the import paths of the packages in the source start with.
const module = "github.com/hazptr/kei-kun/internal/"

// docs are the comments and constants of the api.go files.
type docs struct {
	fields map[string]string   // by "autoresp.RuleInput.Name"
	values map[string][]string // the constants of a type, by "autoresp.Match"
	paths  map[string]string   // the Path… constants' comments, by "autoresp /rules"
}

// readDocs parses every api.go in src.
func readDocs(src fs.FS) (*docs, error) {
	d := &docs{fields: map[string]string{}, values: map[string][]string{}, paths: map[string]string{}}
	err := fs.WalkDir(src, ".", func(name string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		b, err := fs.ReadFile(src, name)
		if err != nil {
			return fmt.Errorf("read: %w", err)
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, b, parser.ParseComments)
		if err != nil {
			return fmt.Errorf("parse: %w", err)
		}
		pkg := path.Dir(name)
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.TypeSpec:
				d.addType(pkg+"."+n.Name.Name, n.Type)
			case *ast.GenDecl:
				if c, ok := n.Specs[0].(*ast.ValueSpec); ok && !n.Lparen.IsValid() { // const X = 1: the comment is the declaration's
					c.Doc = n.Doc
				}
			case *ast.ValueSpec:
				d.addConst(pkg, n)
			}
			return true
		})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("api comments: %w", err)
	}
	return d, nil
}

func (d *docs) addType(name string, t ast.Expr) {
	st, ok := t.(*ast.StructType)
	if !ok {
		return
	}
	for _, f := range st.Fields.List {
		for _, n := range f.Names {
			d.fields[name+"."+n.Name] = strings.Join(strings.Fields(f.Doc.Text()+" "+f.Comment.Text()), " ")
		}
	}
}

func (d *docs) addConst(pkg string, c *ast.ValueSpec) {
	if len(c.Values) != 1 {
		return
	}
	lit, ok := c.Values[0].(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return
	}
	v, err := strconv.Unquote(lit.Value)
	if err != nil {
		return // the compiler takes no such literal
	}
	if t, ok := c.Type.(*ast.Ident); ok {
		d.values[pkg+"."+t.Name] = append(d.values[pkg+"."+t.Name], v)
	}
	if name := c.Names[0].Name; strings.HasPrefix(name, "Path") {
		text := strings.TrimPrefix(c.Doc.Text(), name+" ")
		d.paths[pkg+" "+v] = strings.TrimPrefix(strings.Join(strings.Fields(text), " "), "is ")
	}
}

// typeName is t's name in docs.
func typeName(t reflect.Type) string { return pkgOf(t) + "." + t.Name() }

func pkgOf(t reflect.Type) string { return strings.TrimPrefix(t.PkgPath(), module) }
