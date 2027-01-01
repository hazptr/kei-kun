package github

import (
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/extmatch"
	"github.com/hazptr/kei-kun/internal/github/filing"
	"github.com/hazptr/kei-kun/internal/settings/settingstest"
	"github.com/hazptr/kei-kun/internal/shadowlog/shadowlogtest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// synced marks repo's first sync as done.
func (e *searchEnv) synced(repo string) {
	e.t.Helper()
	if _, err := e.pool.Exec(e.t.Context(), `UPDATE github_repos SET since = now() WHERE repo = $1`, repo); err != nil {
		e.t.Fatal(err)
	}
}

func TestSimilar(t *testing.T) {
	t.Parallel()
	e := newSearchEnv(t, "tok")
	e.repo(appRepo, appID, "Example-Org/App", stateOK)
	e.synced(appRepo)
	e.items(appRepo,
		item{n: 1, title: "Reader crashes on startup", updated: 10},
		item{n: 2, title: "Startup crashes", updated: 20},
		item{n: 3, title: "Reader is slow", updated: 30},
		item{n: 4, title: "Reader crashes on startup", state: stateClosed, updated: 40},
		item{n: 5, title: "Reader crashes on startup again", state: stateClosed, updated: 50},
		item{n: 6, title: "Fix: reader crashes on startup", updated: 60, pr: true},
		item{n: 7, title: "It is on", updated: 70},
	)
	after := at(0).AddDate(0, 0, -90)
	for n, closed := range map[int]time.Time{4: after.Add(time.Hour), 5: after.Add(-time.Hour)} {
		if _, err := e.pool.Exec(t.Context(), `UPDATE github_items SET closed_at = $1, state_reason = 'completed' WHERE number = $2`, closed, n); err != nil {
			t.Fatal(err)
		}
	}
	s := NewSimilar(core.Fixed(searchSettings()), extissues.New(), testGuild, "tok")
	for _, tt := range []struct {
		title  string
		closed *time.Time
		want   string
	}{
		{"reader CRASHES on startup", &after, "1 2 4-completed"}, // open ones first, whatever matches better
		{"reader CRASHES on startup", nil, "1 2"},
		{"Reader settings lost", &after, ""}, // one of three words
		{"Reader lost", &after, "3 1 4-completed"},
		{"on is it", &after, ""}, // no word long enough
		{"!!!", &after, ""},
		{`it's' & | ! \ (startup:*) <-> crashes`, &after, "2 1 4-completed"},
	} {
		if got := similar(t, s, e.pool, &filing.Look{Repo: appID, Title: tt.title, ClosedAfter: tt.closed, Limit: 3}); got != tt.want {
			t.Errorf("%q, closed %v: %q, want %q", tt.title, tt.closed != nil, got, tt.want)
		}
	}
}

// similar is what s finds for l: the numbers, a closed one's with its reason.
func similar(t *testing.T, s *Similar, q db.DBTX, l *filing.Look) string {
	t.Helper()
	found, searched, err := s.Similar(t.Context(), q, l)
	if err != nil || !searched {
		t.Fatalf("%q: searched %t, %v", l.Title, searched, err)
	}
	out := make([]string, len(found))
	for i, f := range found {
		out[i] = strconv.Itoa(f.Number)
		if f.Closed {
			out[i] += "-" + f.Reason
		}
	}
	return strings.Join(out, " ")
}

// TestSimilarExtension: the open issues about the extension a report names come first, those whose
// title matches before the others, as the hints' map ties them.
func TestSimilarExtension(t *testing.T) {
	t.Parallel()
	const otherRepo = "example-org/extensions"
	pool, issues, set := testdb.Pool(t), extissues.New(), &settingstest.Live[Settings]{}
	e := &searchEnv{t: t, pool: pool}
	e.repo(appRepo, appID, "Example-Org/App", stateOK)
	e.repo(otherRepo, extRepoID, otherRepo, stateOK)
	e.synced(appRepo)
	e.synced(otherRepo)
	e.items(appRepo,
		item{n: 1, title: "Example Scans (EN): Chapter lists fail to load", updated: 10},
		item{n: 2, title: "Example Scans: login", updated: 20},
		item{n: 3, title: "Wrong covers", updated: 30}, // by its form field
		item{n: 4, title: "Example Scans: search", updated: 40},
		item{n: 5, title: "Example Scans: filters", updated: 50},
		item{n: 6, title: "Example Scans: broken", updated: 60}, // with a skipped label
		item{n: 7, title: "Other Reader: chapters don't load", updated: 70},
		item{n: 8, title: "Example Scans: chapters don't load", state: stateClosed, updated: 80},
	)
	e.items(otherRepo, item{n: 9, title: "Example Scans: chapters don't load", updated: 90})
	for _, q := range []string{
		`UPDATE github_items SET form_value = 'Example Scans 1.4.2' WHERE number = 3`,
		`UPDATE github_items SET labels = '{Meta}' WHERE number = 6`,
		`UPDATE github_items SET closed_at = updated_at, state_reason = 'completed' WHERE state = 'closed'`,
	} {
		if _, err := pool.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	conf := func(match MatchMode) Settings {
		s := validSettings()
		s.Repositories = []Repository{
			{Repo: appRepo, Match: match, FormFields: "Source|Extension", SkipLabels: "meta"},
			{Repo: otherRepo, Match: MatchOn},
		}
		return s
	}
	set.Set(conf(MatchOn))
	m := New(Deps{
		Settings: set, Pool: pool, GuildID: testGuild, Token: "tok",
		Catalog: &fakeCatalog{exts: []extmatch.Extension{
			{Pkg: "example.scans", Names: []string{"Example Scans"}},
			{Pkg: "example.reader", Names: []string{"Other Reader"}},
			{Pkg: "example.third", Names: []string{"Third Site"}},
		}},
		Issues: issues, Would: &shadowlogtest.Log{}, Now: newClock().Now, Log: slog.New(slog.DiscardHandler),
	})
	s := NewSimilar(set, issues, testGuild, "tok")
	const title = "chapters don't load"
	scans := "### Extension\n\nExample Scans\n\n### Steps\n\nOther Reader works"
	look := func(name, title, body, want string) {
		t.Helper()
		l := filing.Look{Repo: appID, Title: title, Body: body, ClosedAfter: new(at(0)), Limit: 5}
		if got := similar(t, s, pool, &l); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	look("before the map is built", title, scans, "7 8-completed")
	if err := m.catalogRun(t.Context()); err != nil {
		t.Fatal(err)
	}
	// 1 shares a word with the title; 2 is the oldest of the others and still before 7, the title's match.
	look("form field", title, scans, "1 5 4 3 2")
	// The extension picked before anything was written: all of its open issues, the newest first.
	picked := func(name, pkg, want string) {
		t.Helper()
		if got := similar(t, s, pool, &filing.Look{Repo: appID, Pkg: pkg, Limit: 5}); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	picked("picked", "example.scans", "5 4 3 2 1")
	picked("picked, without issues", "example.third", "")
	picked("picked, not in the catalog", "example.unknown", "")
	// Named only in the title: the title's matches first, 7 of another extension among them.
	look("title", "Example Scans "+title, "", "7 1 5 4 2")
	look("two extensions", title, "### Extension\n\nExample Scans, Other Reader", "7 1 5 4 3")
	look("form field before title", "Other Reader "+title, scans, "1 5 4 3 2")
	look("no words in the title", "???", "### Extension\n\nOther Reader", "7")
	look("extension without issues", title, "### Extension\n\nThird Site", "7 8-completed")
	look("a list of extensions", title, "### Extension\n\nExample Scans, Other Reader, Third Site", "7 8-completed")
	look("named elsewhere", title, "### Steps\n\nExample Scans", "7 8-completed")
	look("none", title, "", "7 8-completed")

	// Closed since the map was built: only its title counts.
	if _, err := pool.Exec(t.Context(), `UPDATE github_items SET state = 'closed', closed_at = updated_at WHERE number = 5`); err != nil {
		t.Fatal(err)
	}
	look("closed meanwhile", title, scans, "1 4 3 2 7")
	set.Set(conf(MatchOff))
	look("extension issues off", title, scans, "7 8-completed")
	picked("picked, extension issues off", "example.scans", "")
}

// TestFields: the headings filing fills in are those of the repository's record, whether or not its issues can
// be searched.
func TestFields(t *testing.T) {
	t.Parallel()
	e := newSearchEnv(t, "tok")
	e.repo(appRepo, appID, "Example-Org/App", stateNotFound)
	e.repo("example-org/left", 77, "example-org/left", stateOK) // no longer in the settings
	conf := validSettings()
	conf.Repositories = []Repository{{Repo: appRepo, Match: MatchOn, FormFields: "Source|Extension", LanguageFields: "Language"}}
	off := validSettings()
	off.Repositories = []Repository{{Repo: appRepo, Match: MatchOff, FormFields: "Extension", LanguageFields: "Language"}}
	headings := []string{"", "What", "language", " EXTENSION ", "Extension"}
	for _, tt := range []struct {
		name      string
		set       Settings
		repo      int64
		ext, lang int
	}{
		{"tied", conf, appID, 3, 2},
		{"extension issues off", off, appID, -1, -1},
		{"not in the settings", conf, 77, -1, -1},
		{"unknown", conf, 12345, -1, -1},
	} {
		ext, lang, err := NewSimilar(core.Fixed(tt.set), extissues.New(), testGuild, "tok").Fields(t.Context(), e.pool, tt.repo, headings)
		if err != nil || ext != tt.ext || lang != tt.lang {
			t.Errorf("%s: %d, %d, %v; want %d, %d", tt.name, ext, lang, err, tt.ext, tt.lang)
		}
	}
}

// TestFieldAmong: the field filled in is the one the answer is read from.
func TestFieldAmong(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		headings, labels []string
		want             int
	}{
		{[]string{"A", "Source", "Extension"}, []string{"Extension", "Source"}, 2},
		{[]string{"Extension", "extension"}, []string{"EXTENSION"}, 0},
		{[]string{"A", "Ｓｏｕｒｃｅ"}, []string{"Source"}, 1},
		{[]string{"A", "Source name"}, []string{"Source"}, -1},
		{[]string{"A"}, nil, -1},
	} {
		var body strings.Builder
		for i, h := range tt.headings {
			fmt.Fprintf(&body, "### %s\n\n%d\n\n", h, i)
		}
		got, want := fieldAmong(tt.headings, tt.labels), ""
		if tt.want >= 0 {
			want = strconv.Itoa(tt.want)
		}
		if read := formValue(body.String(), tt.labels); got != tt.want || read != want {
			t.Errorf("%q in %q: %d, want %d; the answer read is %q", tt.labels, tt.headings, got, tt.want, read)
		}
	}
}

// TestExtensionName: the name to put before a title is the one extension's that the form's field names,
// unless the title names it already.
func TestExtensionName(t *testing.T) {
	t.Parallel()
	e := newSearchEnv(t, "tok")
	e.repo(appRepo, appID, "Example-Org/App", stateOK)
	long := "Example " + strings.Repeat("Long ", 12) + "Name"
	issues, set := extissues.New(), &settingstest.Live[Settings]{}
	conf := func(match MatchMode) Settings {
		s := validSettings()
		s.Repositories = []Repository{{Repo: appRepo, Match: match, FormFields: "Source|Extension"}}
		return s
	}
	set.Set(conf(MatchOn))
	s := NewSimilar(set, issues, testGuild, "tok")
	const title = "Http 403 error"
	check := func(what string, s *Similar, title, field, want string) {
		t.Helper()
		got, err := s.Extension(t.Context(), e.pool, &filing.Look{Repo: appID, Title: title, Body: "### Extension\n\n" + field + "\n\n### Steps\n\nOther Reader works"})
		if err != nil || got != want {
			t.Errorf("%s: %q, %v; want %q", what, got, err, want)
		}
	}
	e.synced(appRepo)
	check("no catalog", s, title, "Example Scans", "")
	issues.Publish(extissues.NewSnapshot(extissues.NewCatalog([]extmatch.Extension{
		{Pkg: "example.scans", Names: []string{"Example Scans"}},
		{Pkg: "example.reader", Names: []string{"Other Reader", "Reader Mirror"}},
		{Pkg: "example.twin.one", Names: []string{"Twin Site", "First Site"}},
		{Pkg: "example.twin.two", Names: []string{"Twin Site"}},
		{Pkg: "example.short", Names: []string{"ABC", "ABC Comics"}},
		{Pkg: "example.ignored", Names: []string{"Ignored Site"}},
		{Pkg: "example.long", Names: []string{long}},
	}, []string{"Ignored Site"}), true))
	for _, tt := range []struct{ name, title, field, want string }{
		{"one", title, "example scans 1.4.2", "Example Scans"},
		{"by another of its names", title, "Reader Mirror", "Other Reader"},
		{"two", title, "Example Scans, Other Reader", ""},
		{"none", title, "my phone", ""},
		{"no answer", title, "_No response_", ""},
		{"ignored", title, "Ignored Site", ""},
		{"twins", title, "Twin Site", "Twin Site"},
		{"twins, in the title", "Twin Site: 403", "First Site", ""},
		{"in the title", "Chapters of Example Scans missing", "Example Scans", ""},
		{"in the title, another spelling", "examplescans is down", "Example Scans", ""},
		{"in the title, by another name", "Reader Mirror is down", "Other Reader", ""},
		{"the title names another", "Other Reader is down", "Example Scans", "Example Scans"},
		{"part of the name in the title", "Example is down", "Example Scans", "Example Scans"},
		{"short, first in the title", "abc: no pages", "ABC Comics", ""},
		{"short, all of the title", "ABC", "ABC Comics", ""},
		{"short, start of a word", "Abcess", "ABC Comics", "ABC"},
		{"longer than is kept", title, long, ""},
	} {
		check(tt.name, s, tt.title, tt.field, tt.want)
	}
	check("no token", NewSimilar(set, issues, testGuild, ""), title, "Example Scans", "")
	set.Set(conf(MatchOff))
	check("extension issues off", s, title, "Example Scans", "")
	set.Set(conf(MatchOn))
	if _, err := e.pool.Exec(t.Context(), `UPDATE github_repos SET since = NULL WHERE repo = $1`, appRepo); err != nil {
		t.Fatal(err)
	}
	check("first sync", s, title, "Example Scans", "")
}

func TestSimilarUnsearched(t *testing.T) {
	t.Parallel()
	e := newSearchEnv(t, "tok")
	e.repo(appRepo, appID, "Example-Org/App", stateOK)
	e.repo("example-org/extensions", extRepoID, "example-org/extensions", stateNotFound)
	e.repo("example-org/left", 77, "example-org/left", stateOK) // no longer in the settings
	set := core.Fixed(searchSettings())
	with := NewSimilar(set, extissues.New(), testGuild, "tok")
	check := func(s *Similar, id int64, want core.Msg) {
		t.Helper()
		why, err := s.Unsearched(t.Context(), e.pool, id)
		if err != nil || fmt.Sprint(why) != fmt.Sprint(want) {
			t.Errorf("repository %d: %v, %v; want %v", id, why, err, want)
		}
		found, searched, err := s.Similar(t.Context(), e.pool, &filing.Look{Repo: id, Title: "crash", Limit: 3})
		if err != nil || searched != (want.ID == "") || len(found) != 0 {
			t.Errorf("repository %d: found %v, searched %t, %v", id, found, searched, err)
		}
	}
	check(with, appID, msgUnsearchedIndexing())
	e.synced(appRepo)
	check(with, appID, core.Msg{})
	check(with, extRepoID, msgUnsearchedFailing())
	check(with, 77, msgUnsearchedMissing())
	check(with, 12345, msgUnsearchedMissing())
	check(NewSimilar(set, extissues.New(), testGuild, ""), appID, msgUnsearchedToken())
}
