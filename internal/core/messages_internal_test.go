package core

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strings"
	"testing"
	"time"
)

// msgConstants lists every MsgID constant declared in this package's sources.
func msgConstants(t *testing.T) []MsgID {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "messages.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var ids []MsgID
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			if id, ok := vs.Type.(*ast.Ident); !ok || id.Name != "MsgID" {
				continue
			}
			for _, v := range vs.Values {
				lit, ok := v.(*ast.BasicLit)
				if !ok {
					t.Fatalf("MsgID constant not a literal: %#v", v)
				}
				ids = append(ids, MsgID(strings.Trim(lit.Value, `"`)))
			}
		}
	}
	return ids
}

// constructed is one FieldError per message, from its constructor: the arguments callers give.
func constructed() []FieldError {
	return []FieldError{
		TextError("t"), ErrText("k", "t"), ErrUnset("k"), ErrNotBool("k"), ErrNotInt("k"),
		ErrNotDuration("k"), ErrNotString("k"), ErrNotIDOrNull("k"), ErrNotIDList("k"), ErrBlank("k"),
		ErrPadded("k"), ErrControl("k"), ErrTooLong("k", 3), ErrNotChoice("k", "a"), ErrNotID("k", "x"),
		ErrListNotID("k", "x"), ErrContainsZero("k"), ErrListedTwice("k", 1), ErrAboveZero("k"),
		ErrAtLeast("k", 1), ErrAtLeast("k", time.Second), ErrBetween("k", 0, 1), ErrBetween("k", 0, time.Hour),
		ErrAboveZeroWhen("k", "s", "v"),
	}
}

// TestCatalog: every MsgID constant has English text; every constructor's arguments are
// exactly its text's placeholders (besides {field}); every text about a setting starts with
// {field} (Error's "key:" form relies on it) and reads as a terse lowercase phrase.
func TestCatalog(t *testing.T) {
	t.Parallel()
	catalog := EnglishCatalog()
	ids := msgConstants(t)
	if len(ids) != len(catalog) {
		t.Errorf("%d MsgID constants, %d catalog texts", len(ids), len(catalog))
	}
	for _, id := range ids {
		if catalog[id] == "" {
			t.Errorf("%s: no English text", id)
		}
	}
	covered := map[MsgID]bool{}
	for _, e := range constructed() {
		covered[e.ID] = true
		text := catalog[e.ID]
		var want []string
		got := make([]string, 0, len(e.Args))
		for _, name := range placeholders(text) {
			if !validArgName(name) {
				t.Errorf("%s: placeholder %q", e.ID, name)
			}
			if name != FieldArg {
				want = append(want, name)
			}
		}
		for _, a := range e.Args {
			got = append(got, a.Name)
		}
		slices.Sort(want)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s: arguments %v, text %q wants %v", e.ID, got, text, want)
		}
		if e.ID != MsgText && !strings.HasPrefix(text, "{field} ") {
			t.Errorf("%s: %q doesn't start with {field}", e.ID, text)
		}
		if strings.HasSuffix(text, ".") || strings.ContainsAny(strings.ReplaceAll(text, "{", ""), "%") {
			t.Errorf("%s: %q", e.ID, text)
		}
	}
	for _, id := range ids {
		if !covered[id] {
			t.Errorf("%s: no constructor in constructed()", id)
		}
	}
}

func TestFill(t *testing.T) {
	t.Parallel()
	v := func(name string) (string, bool) { return strings.ToUpper(name), name != "gone" }
	tests := map[string]string{
		"{a} and {b_1}":   "A and B_1",
		"{gone} stays":    "{gone} stays",
		"{Bad} {} { a }":  "{Bad} {} { a }",
		"open { only":     "open { only",
		"close } only":    "close } only",
		"{a}{a}":          "AA",
		"100% {a} %s %!d": "100% A %s %!d",
	}
	for in, want := range tests {
		if got := fill(in, v); got != want {
			t.Errorf("fill(%q) = %q, want %q", in, got, want)
		}
	}
}
