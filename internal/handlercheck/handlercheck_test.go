package handlercheck_test

import (
	"fmt"
	"strings"
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"

	"github.com/hazptr/kei-kun/internal/handlercheck"
)

const module = "example.com/kk"

// config is the test module's configuration, as cmd/handlercheck's is the real one's.
func config(allow ...handlercheck.Allowed) handlercheck.Config {
	return handlercheck.Config{
		Module:     module,
		Core:       module + "/internal/core",
		RootFields: []string{module + "/internal/actionq.Item.Drop"},
		Enqueue: []string{
			"(*" + module + "/internal/actionq.Queue).Enqueue",
			"(*" + module + "/internal/logpost.Poster).EnqueueEdit",
		},
		Blocking: []string{"(*" + module + "/internal/actionq.Queue).Drain"},
		Allow:    allow,
	}
}

// allowJoin permits allowed's onJoin its GetMember.
func allowJoin() handlercheck.Allowed {
	return handlercheck.Allowed{
		In:   "(*example.com/kk/internal/allowed.Module).onJoin",
		Call: "(github.com/disgoorg/disgo/rest.Members).GetMember",
		Why:  "test",
	}
}

// TestHandlercheck runs each testdata package: feature (REST, HTTP, helpers, method values,
// recursion, packages, Enqueue, Trigger), sinks (each blocking operation), values (defer, go,
// method expressions, generics, variables, package-level literals), unresolved (each root form
// it can't follow), observer (EventsDropped and Item.Drop) and testskip (roots in test files).
func TestHandlercheck(t *testing.T) {
	t.Parallel()
	for _, pkg := range []string{"feature", "sinks", "values", "unresolved", "observer", "testskip"} {
		t.Run(pkg, func(t *testing.T) {
			t.Parallel()
			analysistest.Run(t, analysistest.TestData(), handlercheck.New(config()), module+"/internal/"+pkg)
		})
	}
}

// TestAllowed: an allowed call passes in its function and is reported from any other.
func TestAllowed(t *testing.T) {
	t.Parallel()
	a := handlercheck.New(config(allowJoin()))
	analysistest.Run(t, analysistest.TestData(), a, module+"/internal/allowed")
}

// TestAllowedNeedsEntry: without the entry, onJoin's call is reported too (and onJoin gets
// the fact).
func TestAllowedNeedsEntry(t *testing.T) {
	t.Parallel()
	rec := &recorder{}
	a := handlercheck.New(config())
	analysistest.Run(rec, analysistest.TestData(), a, module+"/internal/allowed")
	want := []string{
		"unexpected diagnostic: core.On handler blocks: (*allowed.Module).onJoin → (rest.Members).GetMember",
		"unexpected fact: reaches (rest.Members).GetMember",
	}
	if len(rec.errs) != len(want) {
		t.Fatalf("errors = %q, want %d", rec.errs, len(want))
	}
	for i, w := range want {
		if !strings.Contains(rec.errs[i], w) {
			t.Errorf("error %d = %q, want it to contain %q", i, rec.errs[i], w)
		}
	}
}

// recorder collects analysistest's errors instead of failing.
type recorder struct{ errs []string }

func (r *recorder) Errorf(format string, args ...any) {
	r.errs = append(r.errs, fmt.Sprintf(format, args...))
}
