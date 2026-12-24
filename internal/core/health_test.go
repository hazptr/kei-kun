package core_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/healthtest"
)

func problems(n int, last core.State) []core.Problem {
	out := make([]core.Problem, n)
	for i := range out {
		out[i] = core.Problem{State: core.StateDegraded, Text: core.Literal(fmt.Sprint("problem ", i)), Fix: core.FixSetting("tags", fmt.Sprint(i))}
	}
	out[n-1].State = last
	return out
}

// TestHealthWorst: a report is as bad as its worst problem; a group's badge is no problem.
func TestHealthWorst(t *testing.T) {
	t.Parallel()
	h := core.Health{Groups: []core.Group{{Title: core.Literal("r"), State: core.StateDown}}}
	if s := h.Worst(); s != core.StateOK {
		t.Errorf("without problems = %v, want OK", s)
	}
	h.AddAll(problems(2, core.StateDown))
	h.Add(core.NoStatus())
	if s := h.Worst(); s != core.StateDown {
		t.Errorf("worst = %v, want Down", s)
	}
}

// TestHealthAddAll: MaxListed problems of a kind are listed, then one that counts the rest, as bad
// as the worst of them, fixed where the first of them is.
func TestHealthAddAll(t *testing.T) {
	t.Parallel()
	var h core.Health
	h.AddAll(problems(core.MaxListed, core.StateDegraded))
	if n := len(h.Problems); n != core.MaxListed {
		t.Fatalf("%d problems, want %d", n, core.MaxListed)
	}
	h = core.Health{}
	h.AddAll(problems(core.MaxListed+3, core.StateDown))
	if n := len(h.Problems); n != core.MaxListed+1 {
		t.Fatalf("%d problems, want %d and the rest as one", n, core.MaxListed)
	}
	if got, want := healthtest.Problem(&h.Problems[core.MaxListed]), "! down and 3 more\n  fix: tags/10"; got != want {
		t.Errorf("the rest = %q, want %q", got, want)
	}
}

// TestHealthGroups: figures without a group go to an untitled one, which comes first; groups of a
// kind are bounded as problems are.
func TestHealthGroups(t *testing.T) {
	t.Parallel()
	groups := make([]core.Group, core.MaxListed+2)
	for i := range groups {
		groups[i] = core.Group{Title: core.Literal(fmt.Sprint("repo ", i))}
	}
	groups[core.MaxListed+1].State = core.StateDegraded
	var h core.Health
	h.AddGroups(groups)
	h.Headline(core.Literal("Repositories"), core.Count(12))
	h.Figure(core.Literal("Checked"), core.At(time.Time{}))
	if n := len(h.Groups); n != core.MaxListed+2 || h.Groups[0].Title != nil {
		t.Fatalf("%d groups, first titled %v; want the untitled one, %d and the rest as one", n, h.Groups[0].Title, core.MaxListed)
	}
	if f := h.Groups[0].Figures; len(f) != 2 || !f[0].Headline || f[1].Headline {
		t.Errorf("own figures = %+v, want a headline and a detail", f)
	}
	if last := h.Groups[core.MaxListed+1]; healthtest.Value(last.Title) != "and 2 more" || last.State != core.StateDegraded {
		t.Errorf("the rest = %+v, want 2 more, Degraded", last)
	}
}

// TestNewList: a list keeps MaxListed values and counts the rest, leaving its input alone.
func TestNewList(t *testing.T) {
	t.Parallel()
	values := make([]core.Value, core.MaxListed+1)
	for i := range values {
		values[i] = core.Count(i)
	}
	if l := core.NewList(values[:core.MaxListed]); len(l) != core.MaxListed {
		t.Errorf("%d values, want all %d", len(l), core.MaxListed)
	}
	l := core.NewList(values)
	if len(l) != core.MaxListed+1 || healthtest.Value(l[core.MaxListed]) != "and 1 more" || values[core.MaxListed] != core.Value(core.Count(core.MaxListed)) {
		t.Errorf("list = %v, want %d values and 1 more", l, core.MaxListed)
	}
}

// TestFieldErrorNamed: Named keeps a field error for rendering later, its setting and the other
// settings it mentions named.
func TestFieldErrorNamed(t *testing.T) {
	t.Parallel()
	name := func(key, value string) (core.Msg, bool) {
		return core.Literal("Label " + key), value == ""
	}
	e := core.ErrNotInt("tags.prefix")
	if got, want := e.Named(name).English(), "Label tags.prefix: must be a whole number"; got != want {
		t.Errorf("Named = %q, want %q", got, want)
	}
}
