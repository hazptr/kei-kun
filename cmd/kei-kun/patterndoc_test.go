package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// TestPatternLinks: every link in docs/development.md written as [`Name`](../path/file.go) names
// something that file declares, a function, method, type, variable or constant, and one to a
// TypeScript file a name it holds.
func TestPatternLinks(t *testing.T) {
	t.Parallel()
	doc, err := os.ReadFile("../../docs/development.md")
	if err != nil {
		t.Fatal(err)
	}
	links := regexp.MustCompile("\\[`(\\w+)`\\]\\(\\.\\./([^)#]+\\.(?:go|tsx?))\\)").FindAllStringSubmatch(string(doc), -1)
	if len(links) == 0 {
		t.Fatal("no links to the code")
	}
	for _, l := range links {
		name, path := l[1], "../../"+l[2]
		src, err := os.ReadFile(path)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		found := regexp.MustCompile(`\b` + name + `\b`).Match(src)
		if strings.HasSuffix(path, ".go") {
			found = slices.Contains(declaredNames(t, path, src), name)
		}
		if !found {
			t.Errorf("docs/development.md links to %s in %s, which doesn't have it", name, l[2])
		}
	}
}

// declaredNames are the names a Go file declares at package level, methods included.
func declaredNames(tb testing.TB, path string, src []byte) []string {
	tb.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), path, src, parser.SkipObjectResolution)
	if err != nil {
		tb.Fatal(err)
	}
	var names []string
	for _, d := range file.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			names = append(names, d.Name.Name)
		case *ast.GenDecl:
			for _, s := range d.Specs {
				switch s := s.(type) {
				case *ast.TypeSpec:
					names = append(names, s.Name.Name)
				case *ast.ValueSpec:
					for _, n := range s.Names {
						names = append(names, n.Name)
					}
				}
			}
		}
	}
	return names
}
