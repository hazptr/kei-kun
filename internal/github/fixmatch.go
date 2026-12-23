package github

import (
	"maps"
	"slices"
	"time"

	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extmatch"
)

// Whether a publish has an issue's change (ADR 0027 §1). Pure.

const (
	// maxSet is the most updates of a set that can tie at any time, and the most removals and
	// re-adds that count at all: more updates are shared code rebuilt, more removals a broken index.
	maxSet = 25
	// tieAfter is how long after a closing a set has the change whatever it spans.
	tieAfter = time.Hour
	// spanPolls polls, or minSpan if longer, is the most a set from before the closing may span.
	spanPolls = 3
	minSpan   = 15 * time.Minute
	// maxTitleNames is the most extensions a title may name and tie.
	maxTitleNames = 3
)

// setView is a change set as closings are checked against it.
type setView struct {
	set *extindex.ChangeSet
	// maxSpan is the longest span a set starting before the closing may have.
	maxSpan time.Duration
	rebuild bool                  // more than maxSet updates
	out     map[string]fixPackage // what it published, by package
	gone    map[string]fixPackage // what it removed
	matcher *extmatch.Matcher
}

// newSetView reads set against catalog, the extensions listed now. The matcher also knows every name
// the set's packages had, a renamed package's old names as the new one's, but ignore.
func newSetView(set *extindex.ChangeSet, catalog []extmatch.Extension, ignore []string, interval time.Duration) *setView {
	counts := maps.Clone(set.Omitted)
	if counts == nil {
		counts = map[extindex.ChangeKind]int{}
	}
	for i := range set.Changes {
		counts[set.Changes[i].Kind]++
	}
	v := &setView{
		set: set, maxSpan: max(spanPolls*interval, minSpan), rebuild: counts[extindex.Updated] > maxSet,
		out: map[string]fixPackage{}, gone: map[string]fixPackage{},
	}
	exts := slices.Clone(catalog)
	at := make(map[string]int, len(exts))
	for i := range exts {
		at[exts[i].Pkg] = i
	}
	for i := range set.Changes {
		c := &set.Changes[i]
		pkg := c.Pkg()
		shown := c.Shown()
		p := fixPackage{URL: set.URL, Pkg: pkg, Name: extindex.ShownName(shown), Version: shown.Version, Code: shown.Code, Kind: c.Kind}
		_, listed := at[pkg]
		switch {
		case c.Downgrade:
		case c.Kind == extindex.Removed:
			// One another repository lists, or listed again since, can still be installed.
			if counts[c.Kind] <= maxSet && !listed {
				v.gone[pkg] = p
			}
		case c.Kind != extindex.Readded || counts[c.Kind] <= maxSet:
			v.out[pkg] = p
		}
		names := slices.Concat(extmatch.Names(c.Old.Name, nil), extmatch.Names(c.New.Name, nil))
		if j, ok := at[pkg]; ok {
			exts[j].Names = slices.Concat(exts[j].Names, names)
			continue
		}
		at[pkg] = len(exts)
		exts = append(exts, extmatch.Extension{Pkg: pkg, Names: names})
	}
	v.matcher = extmatch.New(exts, ignore)
	return v
}

// named are the packages an issue is about: what its form answer names when that is exactly one,
// else the one to three its title names.
func named(m *extmatch.Matcher, title, form string) []string {
	if form != "" {
		if pkgs := m.Find(form); len(pkgs) == 1 {
			return pkgs
		}
	}
	if pkgs := m.Find(title); len(pkgs) <= maxTitleNames {
		return pkgs
	}
	return nil
}

// check moves f, waiting, past the set: published when the set ties it. The decision's time is the
// caller's.
func (v *setView) check(f *fix) {
	f.after = v.set.ID
	later := v.set.Since.After(f.closed) || !v.set.At.Before(f.closed.Add(tieAfter))
	if !later && (v.set.Since.IsZero() || v.set.At.Sub(v.set.Since) > v.maxSpan) {
		return // it may hold anything since long before the closing
	}
	passed := slices.Contains(f.passed, v.set.URL)
	if later && !passed {
		f.passed = append(f.passed, v.set.URL)
	}
	if v.rebuild && passed {
		return // a rebuild fits every closing still waiting
	}
	reason, pkgs := v.tie(named(v.matcher, f.title, f.form))
	if len(pkgs) == 0 {
		return
	}
	f.state, f.reason, f.packages, f.published = fixPublished, reason, pkgs, v.set.At
}

// tie is what the set did to pkgs: published some of them, or else removed them all.
func (v *setView) tie(pkgs []string) (fixReason, []fixPackage) {
	var out, gone []fixPackage
	for _, p := range pkgs {
		if o, ok := v.out[p]; ok {
			out = append(out, o)
		}
		if g, ok := v.gone[p]; ok {
			gone = append(gone, g)
		}
	}
	switch {
	case len(out) > 0:
		return reasonOut, out
	case len(gone) > 0 && len(gone) == len(pkgs):
		return reasonRemoved, gone
	}
	return "", nil
}

// stillThere are the packages of f that are still as it says: listed at its version or a later one, or for a
// removal still not listed.
func stillThere(f *fix, codes map[extindex.PackageKey]int64) []fixPackage {
	var out []fixPackage
	for i := range f.packages {
		p := &f.packages[i]
		code, listed := codes[p.key()]
		if f.reason == reasonRemoved && !listed || f.reason == reasonOut && listed && code >= p.Code {
			out = append(out, *p)
		}
	}
	return out
}
