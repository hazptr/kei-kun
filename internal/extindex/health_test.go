package extindex

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/healthtest"
)

func healthNow() time.Time { return time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC) }

func at(d time.Duration) *time.Time {
	t := healthNow().Add(d)
	return &t
}

func repoList(urls ...string) []repo {
	out := make([]repo, len(urls))
	for i, u := range urls {
		out[i] = repo{url: u}
	}
	return out
}

// TestHealth: repositories and extensions are counted; a failing repository is a group at once, and
// a problem at once when waiting won't fix it (404, an invalid or unstorable index, too many bad
// entries) or the server named a time, else from its third failure in a row.
func TestHealth(t *testing.T) {
	t.Parallel()
	const a, b, c = "https://a.example/index.json", "https://b.example/x/index.min.json", "https://c.example/i.json"
	repos := repoList(a, b, c)
	counts := map[string]int{a: 5, b: 10, c: 0}
	report := func(feeds ...feed) core.Health {
		var h core.Health
		reposHealth(&h, repos, feeds, counts)
		return h
	}
	many := make([]repo, maxRepositories+1)
	manyFeeds := make([]feed, len(many))
	for i := range many {
		u := fmt.Sprintf("https://r%02d.example/index.json", i)
		many[i], manyFeeds[i] = repo{url: u}, feed{URL: u, State: stateInvalid, Failures: 1, LastError: "Invalid index: no extensions"}
	}
	var all core.Health
	reposHealth(&all, many, manyFeeds, nil)
	h := newHarness(t)
	h.serve(testURL, v2Body("Repo", pkgAlpha5(), pkgBeta3()))
	h.poll(0)
	polled := h.m.Health(h.ctx)
	h.set.set(DefaultSettings())
	none := h.m.Health(h.ctx)
	h.invalid()
	healthtest.Golden(t, []healthtest.Case{
		{Name: "polled", Health: polled},
		{Name: "no repositories", Health: none},
		{Name: "settings invalid", Health: h.m.Health(h.ctx)},
		{Name: "all well, bad entries", Health: report(
			feed{URL: a, RepoName: "A", Bad: storedBad{Entries: 100, Code: 2}}, feed{URL: b},
		)},
		{Name: "unreachable once", Health: report(
			feed{URL: a, Failures: 1, LastError: "connection failed", NextAt: at(90 * time.Second)}, feed{URL: b},
		)},
		{Name: "503 for the third time", Health: report(
			feed{URL: a, RepoName: "A", Failures: 3, LastError: "HTTP 503", LastStatus: 503, NextAt: at(20 * time.Minute)},
		)},
		{Name: "404 at once", Health: report(
			feed{URL: b, Failures: 1, LastError: "HTTP 404", LastStatus: 404, NextAt: at(5 * time.Minute)},
		)},
		{Name: "retry-after at once", Health: report(
			feed{URL: a, RepoName: "A", Failures: 1, LastError: "HTTP 503", LastStatus: 503, RetryAfter: true, NextAt: at(time.Hour)},
		)},
		{Name: "invalid, and bad entries over 10 %", Health: report(
			feed{URL: a, RepoName: "A_*", State: stateInvalid, Failures: 1, LastError: "Invalid index: unsupported format", NextAt: at(time.Minute)},
			feed{URL: b, Bad: storedBad{Entries: 20, Pkg: 3}},
		)},
		{Name: "not storable at once", Health: report(
			feed{URL: a, RepoName: "A", Failures: 1, LastError: "Not storable: SQLSTATE 22021", NextAt: at(5 * time.Minute)},
		)},
		{Name: "every repository of a full list", Health: all},
	})
}

func TestBackoff(t *testing.T) {
	t.Parallel()
	cases := []struct {
		n        int
		interval time.Duration
		want     time.Duration
	}{
		{1, 5 * time.Minute, 5 * time.Minute},
		{2, 5 * time.Minute, 10 * time.Minute},
		{4, 5 * time.Minute, 40 * time.Minute},
		{5, 5 * time.Minute, time.Hour},
		{1 << 30, 5 * time.Minute, time.Hour},
		{1, 2 * time.Hour, 2 * time.Hour},
		{3, 2 * time.Hour, 2 * time.Hour},
		{1 << 30, 24 * time.Hour, 24 * time.Hour},
	}
	for _, tc := range cases {
		if got := backoff(tc.n, tc.interval); got != tc.want {
			t.Errorf("backoff(%d, %v) = %v, want %v", tc.n, tc.interval, got, tc.want)
		}
	}
	for range 100 {
		checkWait(t, healthNow(), after(healthNow(), time.Hour), time.Hour)
	}
}

func TestDiffRoundTrip(t *testing.T) {
	t.Parallel()
	changes := []Change{
		{Kind: Added, New: Package{Pkg: "a", Name: "A", Code: 1<<62 + 1, Version: "1.0", Langs: []string{"en"}, Content: ContentNSFW, APK: "https://x/a.apk"}},
		{Kind: Updated, Old: Package{Pkg: "b", Code: 3, Content: ContentSafe}, New: Package{Pkg: "b", Code: 2, Content: ContentSafe}, Downgrade: true},
		{Kind: Removed, Old: Package{Pkg: "c", Name: "C", Code: 1, Content: ContentMixed}},
	}
	raw, err := encodeDiff(changes, 12)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeChanges(raw)
	if err != nil || got.Omitted != nil || got.Listed != 12 || !reflect.DeepEqual(got.Changes, changes) {
		t.Errorf("DecodeChanges = %+v, %v\nwant %+v", got, err, changes)
	}
}

// TestDiffCapped: changes past maxDiff are counted by kind, the first ones kept in order.
func TestDiffCapped(t *testing.T) {
	t.Parallel()
	apk := "https://repo.example.org/" + strings.Repeat("a", 480) + ".apk"
	changes := make([]Change, 0, 6000)
	for i := range 6000 {
		kind := Added
		if i%2 == 1 {
			kind = Removed
		}
		p := Package{Pkg: fmt.Sprintf("org.example.p%d", i), Name: "P", Code: 1, Version: "1", Content: ContentSafe, APK: apk}
		c := Change{Kind: kind, New: p}
		if kind == Removed {
			c = Change{Kind: kind, Old: p}
		}
		changes = append(changes, c)
	}
	raw, err := encodeDiff(changes, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > maxDiff+1024 {
		t.Errorf("encoded %d bytes, over %d", len(raw), maxDiff)
	}
	got, err := DecodeChanges(raw)
	if err != nil {
		t.Fatal(err)
	}
	kept := len(got.Changes)
	if kept == 0 || kept == len(changes) || !reflect.DeepEqual(got.Changes, changes[:kept]) {
		t.Fatalf("kept %d of %d", kept, len(changes))
	}
	if got.Omitted[Added]+got.Omitted[Removed] != len(changes)-kept || got.Omitted[Added] == 0 || got.Omitted[Removed] == 0 {
		t.Errorf("omitted = %v, want %d", got.Omitted, len(changes)-kept)
	}
}
