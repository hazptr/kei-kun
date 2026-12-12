package extrepos

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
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

func TestHealth(t *testing.T) {
	t.Parallel()
	const a, b, c = "https://a.example/index.json", "https://b.example/x/index.min.json", "https://c.example/i.json"
	cases := []struct {
		name    string
		feeds   []feed
		dropped *dropMark
		want    core.Health
	}{
		{"all ok", []feed{
			{URL: a, RepoName: "A", Bad: storedBad{Entries: 100, Code: 2}},
			{URL: b},
		}, nil, core.Health{Fields: []core.Field{{Name: "OK", Value: "3 repositories, 15 extensions, 2 bad entries"}}}},
		{"counts of repositories with a row only", []feed{
			{URL: a, Failures: 1, LastError: "connection failed", NextAt: at(90 * time.Second)},
			{URL: b},
		}, nil, core.Health{Fields: []core.Field{
			{Name: "a.example/index.json", Value: "connection failed, next 2m"},
			{Name: "OK", Value: "2 repositories, 10 extensions"},
		}}},
		{"one 503", []feed{
			{URL: a, RepoName: "A", Failures: 1, LastError: "HTTP 503", LastStatus: 503, NextAt: at(5 * time.Minute)},
		}, nil, core.Health{Fields: []core.Field{
			{Name: "A", Value: "HTTP 503, next 5m"},
			{Name: "OK", Value: "2 repositories, 0 extensions"},
		}}},
		{"three 503s", []feed{
			{URL: a, RepoName: "A", Failures: 3, LastError: "HTTP 503", LastStatus: 503, NextAt: at(20 * time.Minute)},
		}, nil, core.Health{State: core.StateDegraded, Detail: "1 of 3 repositories failing", Fields: []core.Field{
			{Name: "A", Value: "HTTP 503 (3×), next 20m"},
			{Name: "OK", Value: "2 repositories, 0 extensions"},
		}}},
		{"404 at once", []feed{
			{URL: b, Failures: 1, LastError: "HTTP 404", LastStatus: 404, NextAt: at(5 * time.Minute)},
		}, nil, core.Health{State: core.StateDegraded, Detail: "1 of 3 repositories failing", Fields: []core.Field{
			{Name: "b.example/x/index.min.json", Value: "HTTP 404, next 5m"},
			{Name: "OK", Value: "2 repositories, 0 extensions"},
		}}},
		{"retry-after at once", []feed{
			{URL: a, RepoName: "A", Failures: 1, LastError: "HTTP 503", LastStatus: 503, RetryAfter: true, NextAt: at(time.Hour)},
		}, nil, core.Health{State: core.StateDegraded, Detail: "1 of 3 repositories failing", Fields: []core.Field{
			{Name: "A", Value: "HTTP 503, next 1h"},
			{Name: "OK", Value: "2 repositories, 0 extensions"},
		}}},
		{"invalid, bad entries over 10 %", []feed{
			{URL: a, RepoName: "A_*", State: stateInvalid, Failures: 1, LastError: "Invalid index: unsupported format", NextAt: at(-time.Minute)},
			{URL: b, Bad: storedBad{Entries: 20, Pkg: 3}},
		}, nil, core.Health{State: core.StateDegraded, Detail: "2 of 3 repositories failing", Fields: []core.Field{
			{Name: `A\_\*`, Value: "Invalid index: unsupported format, due"},
			{Name: "b.example/x/index.min.json", Value: "3 bad entries of 20"},
			{Name: "OK", Value: "1 repository, 0 extensions"},
		}}},
		{"under 30 s left is due", []feed{
			{URL: a, RepoName: "A", Failures: 1, LastError: "HTTP 503", LastStatus: 503, NextAt: at(20 * time.Second)},
		}, nil, core.Health{Fields: []core.Field{
			{Name: "A", Value: "HTTP 503, due"},
			{Name: "OK", Value: "2 repositories, 0 extensions"},
		}}},
		{"not storable at once", []feed{
			{URL: a, RepoName: "A", Failures: 1, LastError: "Not storable: SQLSTATE 22021", NextAt: at(5 * time.Minute)},
		}, nil, core.Health{State: core.StateDegraded, Detail: "1 of 3 repositories failing", Fields: []core.Field{
			{Name: "A", Value: "Not storable: SQLSTATE 22021, next 5m"},
			{Name: "OK", Value: "2 repositories, 0 extensions"},
		}}},
		{
			"posts dropped within the hour", nil, &dropMark{at: healthNow().Add(-59 * time.Minute), posts: 2},
			core.Health{State: core.StateDegraded, Fields: []core.Field{
				{Name: "Outbox", Value: "2 unsent posts dropped"},
				{Name: "OK", Value: "3 repositories, 0 extensions"},
			}},
		},
		{
			"posts dropped an hour ago", nil, &dropMark{at: healthNow().Add(-time.Hour), posts: 2},
			core.Health{Fields: []core.Field{{Name: "OK", Value: "3 repositories, 0 extensions"}}},
		},
	}
	counts := map[string]int{a: 5, b: 10, c: 0}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := health(repoList(a, b, c), tc.feeds, counts, nil, tc.dropped, healthNow()); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("health =\n %+v\nwant\n %+v", got, tc.want)
			}
		})
	}
}

// TestHealthChannels: a channel whose next post waits after a failed attempt gets a field after
// the failing repositories; its own problem degrades at once, other failures from the third.
func TestHealthChannels(t *testing.T) {
	t.Parallel()
	const a = "https://a.example/index.json"
	feeds := []feed{{URL: a, RepoName: "A", Failures: 3, LastError: "HTTP 503", NextAt: at(20 * time.Minute)}}
	ch := func(id snowflake.ID, attempts int, reason string) chanHead {
		return chanHead{channel: id, pending: 2, head: head{Attempts: attempts, LastError: reason, NextAt: healthNow().Add(2 * time.Minute)}}
	}
	cases := []struct {
		name   string
		chans  []chanHead
		state  core.State
		detail string
		fields []core.Field
	}{
		{"none waiting", []chanHead{ch(5, 0, "")}, core.StateDegraded, "1 of 1 repository failing", nil},
		{
			"own problem",
			[]chanHead{ch(5, 1, reasonMissingAccess)},
			core.StateDegraded, "1 of 1 repository failing, 1 channel waiting",
			[]core.Field{{Name: "<#5>", Value: "2 pending, missing access, next 2m"}},
		},
		{
			"transient",
			[]chanHead{ch(5, 2, "HTTP 502")},
			core.StateDegraded, "1 of 1 repository failing",
			[]core.Field{{Name: "<#5>", Value: "2 pending, HTTP 502 (2×), next 2m"}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := health(repoList(a), feeds, nil, tc.chans, nil, healthNow())
			want := append([]core.Field{{Name: "A", Value: "HTTP 503 (3×), next 20m"}}, tc.fields...)
			if got.State != tc.state || got.Detail != tc.detail || !reflect.DeepEqual(got.Fields, want) {
				t.Errorf("health = %+v", got)
			}
		})
	}
	// A transient failure alone doesn't degrade.
	if got := health(nil, nil, nil, []chanHead{ch(5, 1, "HTTP 502")}, nil, healthNow()); got.State != core.StateOK || len(got.Fields) != 1 {
		t.Errorf("transient alone = %+v", got)
	}
}

// TestHealthLimits: ten failing repositories with the longest names and errors, every character
// one escaping doubles, stay within Discord's field limits, and the row /status joins them into
// leaves room for the host counters, ending with "and N more".
func TestHealthLimits(t *testing.T) {
	t.Parallel()
	repos := make([]repo, 0, maxRepositories+1)
	feeds := make([]feed, 0, maxRepositories)
	for i := range maxRepositories {
		u := fmt.Sprintf("https://r%d.example/index.json", i)
		repos = append(repos, repo{url: u})
		feeds = append(feeds, feed{
			URL: u, RepoName: strings.Repeat("*", maxRepoName), State: stateInvalid, Failures: 1 << 30,
			LastError: strings.Repeat("_", maxLastError), NextAt: at(6 * time.Hour),
			Bad: storedBad{Entries: 20000, Pkg: 20000, Code: 20000, Duplicate: 20000, Content: 20000, Source: 1 << 30},
		})
	}
	repos = append(repos, repo{url: "https://ok.example/index.json"})
	chans := make([]chanHead, 0, maxRepositories)
	for i := range maxRepositories {
		chans = append(chans, chanHead{
			channel: snowflake.ID(1<<63 - 1 - i), pending: 1 << 30,
			head: head{ID: int64(i), Attempts: 1 << 30, LastError: reasonNotText, NextAt: healthNow().Add(time.Hour)},
		})
	}
	h := health(repos, feeds, map[string]int{}, chans, &dropMark{at: healthNow(), posts: 1 << 30}, healthNow())
	if h.State != core.StateDegraded || len(h.Fields) < 3 {
		t.Fatalf("health = %+v", h)
	}
	row := "Degraded: " + h.Detail + "\n"
	for i, f := range h.Fields {
		if n := utf8.RuneCountInString(f.Value); n > 1024 {
			t.Errorf("%s: value of %d runes", f.Name, n)
		}
		if n := utf8.RuneCountInString(f.Name); n > 256 {
			t.Errorf("name of %d runes", n)
		}
		if i > 0 {
			row += fieldSep
		}
		row += f.Name + ": " + f.Value
	}
	if n := utf8.RuneCountInString(row); n > maxFieldValue-hostStatsRoom {
		t.Errorf("row of %d runes, over %d", n, maxFieldValue-hostStatsRoom)
	}
	shown := len(h.Fields) - 2 // Outbox and OK follow the failing ones
	if last := h.Fields[shown-1].Value; !strings.HasSuffix(last, fmt.Sprintf(" · and %d more", 2*maxRepositories-shown)) {
		t.Errorf("last failing field = %q", last)
	}
	if h.Fields[shown].Name != "Outbox" || h.Fields[shown+1].Name != "OK" {
		t.Errorf("fields = %+v", h.Fields)
	}
	if n := utf8.RuneCountInString(h.Detail); n > 100 {
		t.Errorf("detail of %d runes", n)
	}
}

// TestBound: fields kept while they fit, the room for "and N more" reserved; a first field too
// long alone is cut.
func TestBound(t *testing.T) {
	t.Parallel()
	if utf8.RuneCountInString(fieldSep) != fieldSepLen {
		t.Fatalf("fieldSepLen = %d, want %d", fieldSepLen, utf8.RuneCountInString(fieldSep))
	}
	f := func(name string, n int) core.Field { return core.Field{Name: name, Value: strings.Repeat("x", n)} }
	fields := []core.Field{f("a", 10), f("b", 10), f("c", 10)}
	if got := bound(fields, nil, 100); !reflect.DeepEqual(got, fields) {
		t.Errorf("all fit: %+v", got)
	}
	// Each costs 16 with its separator; b also needs the 13 of " · and 3 more" in case c is cut.
	got := bound(fields, nil, 45)
	if len(got) != 2 || got[1].Value != strings.Repeat("x", 10)+" · and 1 more" {
		t.Errorf("cut = %+v", got)
	}
	got = bound([]core.Field{f("a", 500), f("b", 1)}, nil, 100)
	if len(got) != 1 || !strings.HasSuffix(got[0].Value, " · and 1 more") || fieldLen(got[0])+fieldSepLen > 100 {
		t.Errorf("first cut = %+v (%d)", got, fieldLen(got[0]))
	}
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
	raw, err := encodeDiff(changes)
	if err != nil {
		t.Fatal(err)
	}
	got, err := decodeDiff(raw)
	if err != nil || got.Omitted != nil || !reflect.DeepEqual(got.Changes, changes) {
		t.Errorf("decodeDiff = %+v, %v\nwant %+v", got, err, changes)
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
	raw, err := encodeDiff(changes)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > maxDiff+1024 {
		t.Errorf("encoded %d bytes, over %d", len(raw), maxDiff)
	}
	got, err := decodeDiff(raw)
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
