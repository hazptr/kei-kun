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
	publish bool                  // it brought something new: not only downgrades and versions seen before
	rebuild bool                  // more than maxSet updates
	out     map[string]fixPackage // what it published, by package
	gone    map[string]fixPackage // what it removed
	matcher *extmatch.Matcher
}

// noNews reports whether c brings no new version: a downgrade, or one that was listed before, as when an
// index is restored after a rollback.
func noNews(c *extindex.Change) bool {
	return c.Kind != extindex.Removed && (c.Downgrade || c.Seen)
}

// newSetView reads set against catalog, the extensions listed now, and listed, where the packages it
// changed are listed now. A package more than one repository lists counts for nothing: which of them the
// issue is about isn't known. The matcher also knows every name
// the set's packages had, a renamed package's old names as the new one's, but ignore.
func newSetView(set *extindex.ChangeSet, catalog []extmatch.Extension, listed map[string][]extindex.Listing, ignore []string, interval time.Duration) *setView {
	counts := maps.Clone(set.Omitted)
	if counts == nil {
		counts = map[extindex.ChangeKind]int{}
	}
	for i := range set.Changes {
		if !noNews(&set.Changes[i]) {
			counts[set.Changes[i].Kind]++
		}
	}
	v := &setView{
		set: set, publish: len(counts) > 0, maxSpan: max(spanPolls*interval, minSpan), rebuild: counts[extindex.Updated] > maxSet,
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
		switch {
		case noNews(c) || len(listed[pkg]) > 1:
		case c.Kind == extindex.Removed:
			// One another repository lists, or listed again since, can still be installed.
			if counts[c.Kind] <= maxSet && len(listed[pkg]) == 0 {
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

// waitsFrom is when f, waiting, began to: its closing, or since it was withdrawn.
func (f *fix) waitsFrom() time.Time {
	if f.decided.After(f.closed) {
		return f.decided
	}
	return f.closed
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
	if later && !passed && v.publish {
		f.passed = append(f.passed, v.set.URL)
	}
	var about []string
	switch {
	case f.reason == reasonWithdrawn: // its packages are known: any newer version of them has the change
		for i := range f.packages {
			about = append(about, f.packages[i].Pkg)
		}
	case v.rebuild && passed:
		return // a rebuild fits every closing still waiting
	default:
		about = named(v.matcher, f.title, f.form)
	}
	reason, pkgs := v.tie(about)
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

// stillThere are the packages of f that are still as it says by listed, where each is listed now: by its
// repository alone at its version or a later one, or for a removal by none.
func stillThere(f *fix, listed map[string][]extindex.Listing) []fixPackage {
	var out []fixPackage
	for i := range f.packages {
		p := &f.packages[i]
		in := listed[p.Pkg]
		if f.reason == reasonRemoved && len(in) == 0 ||
			f.reason == reasonOut && len(in) == 1 && in[0].URL == p.URL && in[0].Code >= p.Code {
			out = append(out, *p)
		}
	}
	return out
}
