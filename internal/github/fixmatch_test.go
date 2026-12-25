package github

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extmatch"
)

const (
	extRepo  = "https://ext.example.org/index.json"
	extRepo2 = "https://other.example.org/index.json"
)

func pkg(id, name string, code int64) extindex.Package {
	return extindex.Package{Pkg: id, Name: name, Code: code, Version: fmt.Sprintf("1.6.%d", code)}
}

func updated(id, name string, code int64) extindex.Change {
	return extindex.Change{Kind: extindex.Updated, Old: pkg(id, name, code-1), New: pkg(id, name, code)}
}

func removed(id, name string) extindex.Change {
	return extindex.Change{Kind: extindex.Removed, Old: pkg(id, name, 1)}
}

func readded(id, name string, code int64) extindex.Change {
	return extindex.Change{Kind: extindex.Readded, Old: pkg(id, name, code), New: pkg(id, name, code)}
}

// fillers are n changes of other extensions.
func fillers(n int, change func(id, name string) extindex.Change) []extindex.Change {
	out := make([]extindex.Change, n)
	for i := range out {
		w := string(rune('A'+i/26)) + string(rune('a'+i%26))
		out[i] = change(fmt.Sprintf("filler.p%d", i), "Filler"+w+" Source"+w)
	}
	return out
}

func fillUpdated(id, name string) extindex.Change { return updated(id, name, 5) }
func fillReadded(id, name string) extindex.Change { return readded(id, name, 5) }

// TestFixTies is ADR 0027 §1's rules for a waiting row and the sets it meets in order.
func TestFixTies(t *testing.T) {
	t.Parallel()
	closed := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	after := func(n int) time.Time { return closed.Add(time.Duration(n) * time.Minute) }
	set := func(since, at int, changes ...extindex.Change) extindex.ChangeSet {
		return extindex.ChangeSet{URL: extRepo, Since: after(since), At: after(at), Changes: changes}
	}
	scans := updated(scansPkg, "Example Scans", 9)
	other := updated(readerPkg, "Other Reader", 9)
	catalog := []extmatch.Extension{ext(scansPkg, "Example Scans"), ext(readerPkg, "Other Reader"), ext(thirdPkg, "Third Source"), ext(fourthPkg, "Fourth Source")}
	rebuild := append(fillers(25, fillUpdated), scans)
	unknown := set(0, 30, scans)
	unknown.Since = time.Time{}
	unknownLate := set(0, 60, scans)
	unknownLate.Since = time.Time{}
	elsewhere := set(1, 6, updated("else.where", "Else Where", 3))
	elsewhere.URL = extRepo2
	omitted := set(1, 6, scans)
	omitted.Omitted = map[extindex.ChangeKind]int{extindex.Updated: 25}
	down := scans
	down.Downgrade = true

	seen := scans
	seen.Seen = true
	seenAgain := readded(scansPkg, "Example Scans", 4)
	seenAgain.Seen = true
	restored := fillers(30, fillUpdated)
	for i := range restored {
		restored[i].Seen = true
	}

	tests := []struct {
		name     string
		title    string // "": "Example Scans: no pages"
		form     string
		ignore   string
		interval time.Duration // 0: 5 minutes
		shared   bool          // another repository lists Example Scans too
		sets     []extindex.ChangeSet
		want     string // reason and packages; "" waiting
	}{
		{name: "the first publish after it", sets: []extindex.ChangeSet{set(1, 6, scans)}, want: "out example.scans@1.6.9"},
		{name: "another extension", sets: []extindex.ChangeSet{set(1, 6, other)}},
		{name: "a small later publish", sets: []extindex.ChangeSet{set(1, 6, other), set(6, 11, scans)}, want: "out example.scans@1.6.9"},
		{name: "the span holds the closing", sets: []extindex.ChangeSet{set(-2, 3, scans)}, want: "out example.scans@1.6.9"},
		{name: "a span of 15 minutes", sets: []extindex.ChangeSet{set(-10, 5, scans)}, want: "out example.scans@1.6.9"},
		{name: "downtime, closed 10 minutes before the set", sets: []extindex.ChangeSet{set(-300, 10, scans)}},
		{name: "downtime, closed 2 hours before the set", sets: []extindex.ChangeSet{set(-180, 120, scans)}, want: "out example.scans@1.6.9"},
		{name: "a span over 3 polls is skipped", sets: []extindex.ChangeSet{set(-11, 5, scans)}},
		{name: "polls of 1 hour", interval: time.Hour, sets: []extindex.ChangeSet{set(-50, 10, scans)}, want: "out example.scans@1.6.9"},
		{name: "over 3 polls of 1 hour", interval: time.Hour, sets: []extindex.ChangeSet{set(-131, 50, scans)}},
		{name: "an unknown start", sets: []extindex.ChangeSet{unknown}},
		{name: "an unknown start, an hour after", sets: []extindex.ChangeSet{unknownLate}, want: "out example.scans@1.6.9"},
		{name: "a rebuild as the first publish", sets: []extindex.ChangeSet{set(1, 6, rebuild...)}, want: "out example.scans@1.6.9"},
		{name: "a rebuild after another publish", sets: []extindex.ChangeSet{set(1, 6, other), set(6, 11, rebuild...)}},
		{name: "25 updates aren't a rebuild", sets: []extindex.ChangeSet{set(1, 6, other), set(6, 11, rebuild[1:]...)}, want: "out example.scans@1.6.9"},
		{name: "updates past the cap count", sets: []extindex.ChangeSet{set(1, 6, other), omitted}},
		{name: "a rebuild after another repository's publish", sets: []extindex.ChangeSet{elsewhere, set(6, 11, rebuild...)}, want: "out example.scans@1.6.9"},
		{name: "a set holding the closing isn't a publish after it", sets: []extindex.ChangeSet{set(-1, 4, other), set(4, 9, rebuild...)}, want: "out example.scans@1.6.9"},
		{name: "a downgrade", sets: []extindex.ChangeSet{set(1, 6, down)}},
		{name: "added", sets: []extindex.ChangeSet{set(1, 6, extindex.Change{Kind: extindex.Added, New: pkg("new.one", "Example Scans", 1)})}, title: "Add Example Scans", want: "out new.one@1.6.1"},
		{name: "readded", sets: []extindex.ChangeSet{set(1, 6, readded(scansPkg, "Example Scans", 4))}, want: "out example.scans@1.6.4"},
		{name: "readded as it was", sets: []extindex.ChangeSet{set(1, 6, seenAgain)}},
		{name: "restored after a rollback", sets: []extindex.ChangeSet{set(1, 6, seen)}},
		{name: "the next version after a restored index", sets: []extindex.ChangeSet{set(1, 6, append(restored, seen)...), set(6, 11, rebuild...)}, want: "out example.scans@1.6.9"},
		{name: "one update among the restored", sets: []extindex.ChangeSet{set(1, 6, other), set(6, 11, append(restored, scans)...)}, want: "out example.scans@1.6.9"},
		{name: "two repositories list it", shared: true, sets: []extindex.ChangeSet{set(1, 6, scans)}},
		{name: "26 re-adds", sets: []extindex.ChangeSet{set(1, 6, append(fillers(25, fillReadded), readded(scansPkg, "Example Scans", 4))...)}},
		{name: "removed", title: "Old Comics is down", sets: []extindex.ChangeSet{set(1, 6, removed("old.comics", "Old Comics"))}, want: "removed old.comics@1.6.1"},
		{name: "removed but listed", sets: []extindex.ChangeSet{set(1, 6, removed(scansPkg, "Example Scans"))}},
		{name: "26 removals", title: "Old Comics is down", sets: []extindex.ChangeSet{set(1, 6, append(fillers(25, removed), removed("old.comics", "Old Comics"))...)}},
		{name: "25 removals", title: "Old Comics is down", sets: []extindex.ChangeSet{set(1, 6, append(fillers(24, removed), removed("old.comics", "Old Comics"))...)}, want: "removed old.comics@1.6.1"},
		{name: "one of two removed", title: "Old Comics and Third Source are down", sets: []extindex.ChangeSet{set(1, 6, removed("old.comics", "Old Comics"))}},
		{name: "one removed, one out", title: "Old Comics and Example Scans", sets: []extindex.ChangeSet{set(1, 6, removed("old.comics", "Old Comics"), scans)}, want: "out example.scans@1.6.9"},
		{name: "a former name", title: "Former Scans: no pages", sets: []extindex.ChangeSet{set(1, 6, extindex.Change{Kind: extindex.Updated, Old: pkg(scansPkg, "Former Scans", 8), New: pkg(scansPkg, "Example Scans", 9)})}, want: "out example.scans@1.6.9"},
		{name: "renamed", title: "Former Scans: no pages", sets: []extindex.ChangeSet{set(1, 6, extindex.Change{Kind: extindex.Renamed, Old: pkg("former.scans", "Former Scans", 8), New: pkg(scansPkg, "Example Scans", 9)})}, want: "out example.scans@1.6.9"},
		{name: "the form decides", title: "Other Reader: no pages", form: "Example Scans", sets: []extindex.ChangeSet{set(1, 6, scans)}, want: "out example.scans@1.6.9"},
		{name: "the form names another", form: "Other Reader", sets: []extindex.ChangeSet{set(1, 6, scans)}},
		{name: "a form with two falls back to the title", form: "Other Reader, Third Source", sets: []extindex.ChangeSet{set(1, 6, scans)}, want: "out example.scans@1.6.9"},
		{name: "three in the title", title: "Example Scans, Other Reader, Third Source", sets: []extindex.ChangeSet{set(1, 6, scans, other)}, want: "out example.scans@1.6.9 example.reader@1.6.9"},
		{name: "four in the title", title: "Example Scans, Other Reader, Third Source, Fourth Source", sets: []extindex.ChangeSet{set(1, 6, scans)}},
		{name: "ignored", ignore: "Example Scans", sets: []extindex.ChangeSet{set(1, 6, scans)}},
		{name: "the first tie stays", sets: []extindex.ChangeSet{set(1, 6, scans), set(6, 11, updated(scansPkg, "Example Scans", 10))}, want: "out example.scans@1.6.9"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := fix{closed: closed, state: fixWaiting, title: tt.title, form: tt.form}
			if f.title == "" {
				f.title = "Example Scans: no pages"
			}
			var ignore []string
			listed := map[string][]extindex.Listing{}
			for i := range catalog {
				listed[catalog[i].Pkg] = []extindex.Listing{{URL: extRepo}}
			}
			if tt.shared {
				listed[scansPkg] = append(listed[scansPkg], extindex.Listing{URL: extRepo2})
			}
			if tt.ignore != "" {
				ignore = []string{tt.ignore}
			}
			interval := tt.interval
			if interval == 0 {
				interval = 5 * time.Minute
			}
			for i := range tt.sets {
				if f.state != fixWaiting {
					break
				}
				s := tt.sets[i]
				s.ID = int64(i + 1)
				newSetView(&s, catalog, listed, ignore, interval).check(&f)
				if f.after != s.ID {
					t.Errorf("after set %d the row is at %d", s.ID, f.after)
				}
			}
			var got string
			if f.state == fixPublished {
				got = string(f.reason)
				for _, p := range f.packages {
					got += " " + p.Pkg + "@" + p.Version
				}
				if !f.published.Equal(tt.sets[f.after-1].At) {
					t.Errorf("published = %v, want its set's time", f.published)
				}
			}
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

// TestStillThere: what a fix says is checked against what is listed now.
func TestStillThere(t *testing.T) {
	t.Parallel()
	a, b := fixPackage{URL: extRepo, Pkg: "a", Code: 5}, fixPackage{URL: extRepo, Pkg: "b", Code: 5}
	at := func(url string, code int64) extindex.Listing { return extindex.Listing{URL: url, Code: code} }
	listed := func(a, b []extindex.Listing) map[string][]extindex.Listing {
		return map[string][]extindex.Listing{"a": a, "b": b}
	}
	type l = []extindex.Listing
	for _, tt := range []struct {
		name   string
		reason FixStatus
		listed map[string][]extindex.Listing
		want   string
	}{
		{"both listed", FixStatusOut, listed(l{at(extRepo, 5)}, l{at(extRepo, 6)}), "a b"},
		{"one gone", FixStatusOut, listed(l{at(extRepo, 5)}, nil), "a"},
		{"one rolled back", FixStatusOut, listed(l{at(extRepo, 4)}, l{at(extRepo, 5)}), "b"},
		{"both gone", FixStatusOut, listed(nil, nil), ""},
		{"removed", FixStatusRemoved, listed(nil, nil), "a b"},
		{"one listed by another repository too", FixStatusOut, listed(l{at(extRepo, 5), at(extRepo2, 5)}, l{at(extRepo, 5)}), "b"},
		{"one listed by another repository instead", FixStatusOut, listed(l{at(extRepo2, 5)}, l{at(extRepo, 5)}), "b"},
		{"one listed again", FixStatusRemoved, listed(l{at(extRepo, 5)}, nil), "b"},
	} {
		f := fix{reason: tt.reason, packages: []fixPackage{a, b}}
		var got []string
		for _, p := range stillThere(&f, tt.listed) {
			got = append(got, p.Pkg)
		}
		if s := strings.Join(got, " "); s != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, s, tt.want)
		}
	}
}
