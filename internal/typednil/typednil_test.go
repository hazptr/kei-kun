package typednil_test

import (
	"fmt"
	"strings"
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"

	"github.com/hazptr/kei-kun/internal/typednil"
)

const module = "example.com/kk"

// config exempts typed's Refusal from the results rule, as cmd/handlercheck exempts
// *webapi.Error.
func config() typednil.Config {
	return typednil.Config{AllowResults: []string{"*" + module + "/internal/typed.Refusal"}}
}

// TestTypednil runs typed (bare, wrapped, joined and stored typed nils, literals and addresses,
// checked branches and φs, loops, errors.As and type assertions, results and aliases, the
// exemption, sentinels, stdlib types, other conversions), sentinel (its facts) and testskip
// (violations in a test file only).
func TestTypednil(t *testing.T) {
	t.Parallel()
	for _, pkg := range []string{"typed", "sentinel", "testskip"} {
		t.Run(pkg, func(t *testing.T) {
			t.Parallel()
			analysistest.Run(t, analysistest.TestData(), typednil.New(config()), module+"/internal/"+pkg)
		})
	}
}

// TestResultNeedsExemption: without AllowResults, refuse's *Refusal result is reported too, and
// nothing else changes.
func TestResultNeedsExemption(t *testing.T) {
	t.Parallel()
	rec := &recorder{}
	analysistest.Run(rec, analysistest.TestData(), typednil.New(typednil.Config{}), module+"/internal/typed")
	want := "unexpected diagnostic: result *Refusal is a concrete error pointer"
	if len(rec.errs) != 1 || !strings.Contains(rec.errs[0], want) {
		t.Fatalf("errors = %q, want one containing %q", rec.errs, want)
	}
}

// recorder collects analysistest's errors instead of failing.
type recorder struct{ errs []string }

func (r *recorder) Errorf(format string, args ...any) {
	r.errs = append(r.errs, fmt.Sprintf(format, args...))
}
