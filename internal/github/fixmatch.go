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
	back    map[string]fixPackage // what it lists at a version seen before
	several map[string]bool       // what it published that other repositories list too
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
		set: set, publish: len(counts) > 0, maxSpan: longestSpan(interval), rebuild: counts[extindex.Updated] > maxSet,
		out: map[string]fixPackage{}, gone: map[string]fixPackage{},
		back: map[string]fixPackage{}, several: map[string]bool{},
	}
	exts := slices.Clone(catalog)
	at := make(map[string]int, len(exts))
	for i := range exts {
		at[exts[i].Pkg] = i
	}
	for i := range set.Changes {
		c := &set.Changes[i]
		pkg := c.Pkg()
		v.sort(c, len(listed[pkg]), counts[c.Kind])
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

// sort puts c where it counts; its package is listed by listed repositories now, and the set has n changes
// of its kind.
func (v *setView) sort(c *extindex.Change, listed, n int) {
	pkg, shown := c.Pkg(), c.Shown()
	p := fixPackage{URL: v.set.URL, Pkg: pkg, Name: extindex.ShownName(shown), Version: shown.Version, Code: shown.Code, Kind: c.Kind}
	switch {
	case c.Kind == extindex.Removed:
		// One another repository lists, or listed again since, can still be installed.
		if n <= maxSet && listed == 0 {
			v.gone[pkg] = p
		}
	case listed > 1:
		v.several[pkg] = !noNews(c)
	case c.Seen:
		v.back[pkg] = p
	case !c.Downgrade && (c.Kind != extindex.Readded || n <= maxSet):
		v.out[pkg] = p
	}
}

// finder finds the packages a text names.
type finder interface{ Find(text string) []string }

// named are the packages an issue is about: what its form answer names when that is exactly one,
// else the one to three its title names.
func named(m finder, title, form string) []string {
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

// longestSpan is the longest a publish starting before a closing may span, polls being interval apart.
func longestSpan(interval time.Duration) time.Duration { return max(spanPolls*interval, minSpan) }

// holds reports whether what came out between since (zero: unknown) and at, seen after the closing, can
// have the closed issue's change, and whether it surely came later: it starts after the closing, or was
// seen long after it. What starts before the closing and spans over maxSpan may be older.
func holds(closed, since, at time.Time, maxSpan time.Duration) (can, later bool) {
	later = since.After(closed) || !at.Before(closed.Add(tieAfter))
	return later || !since.IsZero() && at.Sub(since) <= maxSpan, later
}

// newerVersion is the version listed now by in, a package's listings, when it came out after closed; false
// for one that didn't or may not have, for a package first listed since, whose issue asked for it, and for
// repositories that list different versions.
func newerVersion(in []extindex.Listing, closed time.Time, maxSpan time.Duration) (string, bool) {
	if !slices.ContainsFunc(in, func(l extindex.Listing) bool { return !l.Added.After(closed) }) {
		return "", false
	}
	for i := range in {
		l := &in[i]
		if l.Code != in[0].Code || l.Version != in[0].Version || !l.At.After(closed) {
			return "", false
		}
		if can, _ := holds(closed, l.Since, l.At, maxSpan); !can {
			return "", false
		}
	}
	return in[0].Version, true
}

// check moves f, waiting, past the set: published when the set ties it. The decision's time is the
// caller's.
func (v *setView) check(f *fix) {
	f.after = v.set.ID
	can, later := holds(f.closed, v.set.Since, v.set.At, v.maxSpan)
	if !can {
		return // it may hold anything since long before the closing
	}
	passed := slices.Contains(f.passed, v.set.URL)
	if later && !passed && v.publish {
		f.passed = append(f.passed, v.set.URL)
	}
	v.decide(f, passed)
}

// decide ties f to the set if it has f's change; passed: another publish since the closing didn't.
func (v *setView) decide(f *fix, passed bool) {
	var about []string
	switch {
	case len(f.packages) > 0: // taken back: its packages are known, and any newer version of them has the change
		if pkgs := v.returned(f); len(pkgs) > 0 {
			f.publish(FixStatusOut, pkgs, v.set.At)
			return
		}
		about = f.pkgs()
	case v.rebuild && passed:
		return // a rebuild fits every closing still waiting
	default:
		about = named(v.matcher, f.title, f.form)
	}
	reason, pkgs := v.tie(about)
	switch {
	case len(pkgs) > 0:
		f.publish(reason, pkgs, v.set.At)
	case slices.ContainsFunc(about, func(p string) bool { return v.several[p] }):
		f.reason = FixStatusSeveral
	}
}

// pkgs are the packages of f.
func (f *fix) pkgs() []string {
	out := make([]string, len(f.packages))
	for i := range f.packages {
		out[i] = f.packages[i].Pkg
	}
	return out
}

// publish ties f to the set logged at at.
func (f *fix) publish(reason FixStatus, pkgs []fixPackage, at time.Time) {
	f.state, f.reason, f.packages, f.published = fixPublished, reason, pkgs, at
}

// returned are the packages of f, taken back, that the set lists again as they were or later: after a bad
// index they come back at a version seen before, which has the change.
func (v *setView) returned(f *fix) []fixPackage {
	var out []fixPackage
	for i := range f.packages {
		p := &f.packages[i]
		if b, ok := v.back[p.Pkg]; ok && p.Kind != extindex.Removed && b.URL == p.URL && b.Code >= p.Code {
			out = append(out, b)
		}
	}
	return out
}

// tie is what the set did to pkgs: published some of them, or else removed them all.
func (v *setView) tie(pkgs []string) (FixStatus, []fixPackage) {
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
		return FixStatusOut, out
	case len(gone) > 0 && len(gone) == len(pkgs):
		return FixStatusRemoved, gone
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
		if f.reason == FixStatusRemoved && len(in) == 0 ||
			f.reason == FixStatusOut && len(in) == 1 && in[0].URL == p.URL && in[0].Code >= p.Code {
			out = append(out, *p)
		}
	}
	return out
}
