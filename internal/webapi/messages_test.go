package webapi_test

import (
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// listedCodes are the names and values of the envelope codes api.go lists (its Code constants
// but CodeInvalidValue, a field problem's code): the codes with a default message.
func listedCodes(t *testing.T) map[string]string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "api.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, name := range vs.Names {
				lit, ok := vs.Values[i].(*ast.BasicLit)
				if !strings.HasPrefix(name.Name, "Code") || name.Name == "CodeInvalidValue" || !ok {
					continue
				}
				v, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatal(err)
				}
				out[name.Name] = v
			}
		}
	}
	if len(out) == 0 {
		t.Fatal("api.go lists no codes")
	}
	return out
}

// TestCodeDefaults: every code api.go lists has a message webapi.<code>, which an Error with a
// zero Msg renders (envelope and Error()); a code outside the list has none.
func TestCodeDefaults(t *testing.T) {
	t.Parallel()
	c := i18ntest.Catalog(t)
	for name, code := range listedCodes(t) {
		want, ok := c.English(core.MsgID("webapi." + code))
		if !ok {
			t.Errorf("%s (%s): no message webapi.%s", name, code, code)
			continue
		}
		e := &webapi.Error{Status: 400, Code: code}
		if got := e.Error(); got != code+": "+want {
			t.Errorf("%s: Error() = %q, want %q", code, got, code+": "+want)
		}
		rec := httptest.NewRecorder()
		webapi.WriteError(rec, c.Printer(), e, "")
		var env webapi.Envelope
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || env.Error.Message != want {
			t.Errorf("%s: envelope %s, want message %q", code, rec.Body, want)
		}
	}
	e := &webapi.Error{Status: 400, Code: "query_short"}
	if got := e.Error(); got != "query_short: " {
		t.Errorf("unlisted code: Error() = %q", got)
	}
	if got := (&webapi.Error{Code: webapi.CodeNotFound, Msg: webapi.MsgBadCursor()}).Error(); got != "not_found: Invalid cursor." {
		t.Errorf("own message: Error() = %q", got)
	}
}

// TestNoZeroMsgOutsideList: every *webapi.Error the module builds as a composite literal of
// webapi.Error outside tests, with a code outside api.go's list, sets a Msg that isn't an explicit
// core.Msg{}: such a code has no default message. A literal with no code at all (dashboard's 499,
// never written) is let through. It reads literals only, untyped: it can't see an Error built
// field by field (e.Msg = …), a Msg from a variable or call that turns out zero, a code from a
// variable whose value is outside the list, or another package's alias of webapi.Error.
func TestNoZeroMsgOutsideList(t *testing.T) {
	t.Parallel()
	listed := listedCodes(t)
	root := filepath.Join("..", "..")
	found := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if name := d.Name(); path != root && (strings.HasPrefix(name, ".") || name == "testdata" || name == "web" ||
				name == "node_modules" || name == "private-docs") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, src, 0)
		if err != nil {
			return err
		}
		inWebapi := f.Name.Name == "webapi"
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.CompositeLit)
			if !ok || !isErrorType(lit.Type, inWebapi) {
				return true
			}
			found++
			code, hasMsg := literalCode(lit)
			if hasMsg || code == nil {
				return true
			}
			if name := constName(code, inWebapi); name == "" || listed[name] == "" {
				t.Errorf("%s: webapi.Error with code %s outside webapi's list and no Msg", path, render(code))
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if found < 40 {
		t.Errorf("found %d webapi.Error literals; the walk missed the module", found)
	}
}

// isErrorType reports whether expr names webapi.Error (Error inside package webapi).
func isErrorType(expr ast.Expr, inWebapi bool) bool {
	switch e := expr.(type) {
	case *ast.Ident:
		return inWebapi && e.Name == "Error"
	case *ast.SelectorExpr:
		x, ok := e.X.(*ast.Ident)
		return ok && x.Name == "webapi" && e.Sel.Name == "Error"
	}
	return false
}

// literalCode is the Code value of an Error literal (nil without one) and whether it sets Msg.
func literalCode(lit *ast.CompositeLit) (ast.Expr, bool) {
	var code ast.Expr
	hasMsg := false
	for _, el := range lit.Elts {
		kv, ok := el.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		switch key, _ := kv.Key.(*ast.Ident); {
		case key == nil:
		case key.Name == "Code":
			code = kv.Value
		case key.Name == "Msg":
			hasMsg = !isZeroMsg(kv.Value)
		}
	}
	return code, hasMsg
}

// isZeroMsg reports whether expr is an explicit zero message, core.Msg{}.
func isZeroMsg(expr ast.Expr) bool {
	lit, ok := expr.(*ast.CompositeLit)
	if !ok || len(lit.Elts) != 0 {
		return false
	}
	sel, ok := lit.Type.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	x, ok := sel.X.(*ast.Ident)
	return ok && x.Name == "core" && sel.Sel.Name == "Msg"
}

// constName is the webapi constant code names (webapi.CodeX, or CodeX inside webapi); "" for
// anything else.
func constName(code ast.Expr, inWebapi bool) string {
	switch e := code.(type) {
	case *ast.Ident:
		if inWebapi {
			return e.Name
		}
	case *ast.SelectorExpr:
		if x, ok := e.X.(*ast.Ident); ok && x.Name == "webapi" {
			return e.Sel.Name
		}
	}
	return ""
}

func render(e ast.Expr) string {
	switch v := e.(type) {
	case *ast.Ident:
		return v.Name
	case *ast.SelectorExpr:
		return render(v.X) + "." + v.Sel.Name
	case *ast.BasicLit:
		return v.Value
	}
	return "(expression)"
}

// TestEnvelopePseudo: webapi's messages and a field error render in en-XA through the request's
// printer, nothing in English: the envelope of each of webapi's own errors, every code's default,
// and a field error as a section renders it (Printer.FieldError, the setting named by its key).
func TestEnvelopePseudo(t *testing.T) {
	t.Parallel()
	p := i18ntest.Pseudo(t)
	codes := listedCodes(t)
	errs := make([]*webapi.Error, 0, 16+len(codes))
	errs = append(errs, webapi.ErrTooBroad)
	for _, body := range []string{`{"nope":1}`, `{"name":1}`, `{"name":`, "null"} {
		var ae *webapi.Error
		if !errors.As(decodeInto(strings.NewReader(body)), &ae) {
			t.Fatalf("%s: no *webapi.Error", body)
		}
		errs = append(errs, ae)
	}
	for _, reach := range []func() error{
		func() error { return decodeInto(failingReader{}) },
		func() error { var key struct{ ID int }; return webapi.DecodeCursor("!", &key) },
		func() error { _, err := webapi.Limit(listRequest(t, "limit=0")); return err },
		func() error { return webapi.Params(listRequest(t, "sort=new"), "q") },
		func() error { return webapi.Params(listRequest(t, "q=%zz"), "q") },
		func() error { _, _, err := webapi.Text(listRequest(t, "q=+"), "q"); return err },
	} {
		var ae *webapi.Error
		if !errors.As(reach(), &ae) {
			t.Fatal("no *webapi.Error")
		}
		errs = append(errs, ae)
	}
	for _, name := range slices.Sorted(maps.Keys(codes)) {
		errs = append(errs, &webapi.Error{Status: 400, Code: codes[name]})
	}
	errs = append(errs, &webapi.Error{
		Status: 422, Code: webapi.CodeValidation,
		Fields: webapi.FieldErrors(core.ErrAboveZero("count"), func(fe core.FieldError) string { return p.FieldError(fe, nil) }),
	})
	for _, e := range errs {
		rec := httptest.NewRecorder()
		webapi.WriteError(rec, p, e, "")
		var env webapi.Envelope
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatal(err)
		}
		if !strings.ContainsRune(env.Error.Message, '⟦') {
			t.Errorf("%s: %q not rendered by the pseudo-locale", e.Code, env.Error.Message)
		}
		i18ntest.NoEnglish(t, env.Error.Message)
		for _, f := range env.Error.Fields {
			// The setting renders as its key without a namer: a value, not text to translate.
			i18ntest.NoEnglish(t, strings.ReplaceAll(f.Message, "count", ""))
		}
	}
}

// TestTooManyIDsPlural: the count of values is a plural, so one reads in the singular.
func TestTooManyIDsPlural(t *testing.T) {
	t.Parallel()
	p := i18ntest.Catalog(t).Printer()
	for n, want := range map[int]string{1: "At most 1 value of member.", 25: "At most 25 values of member."} {
		m := webapi.MsgTooManyIDs(n, "member")
		if got := m.English(); got != want {
			t.Errorf("%d: English %q, want %q", n, got, want)
		}
		if got := p.Text(m); got != want {
			t.Errorf("%d: printer %q, want %q", n, got, want)
		}
	}
}
