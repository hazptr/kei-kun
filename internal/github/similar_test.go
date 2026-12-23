package github

import (
	"fmt"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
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
		if _, err := e.pool.Exec(t.Context(), `UPDATE github_items SET closed_at = $1 WHERE number = $2`, closed, n); err != nil {
			t.Fatal(err)
		}
	}
	s := NewSimilar(core.Fixed(searchSettings()), testGuild, "tok")
	for title, want := range map[string]string{
		"reader CRASHES on startup":             "[{4 Reader crashes on startup true} {1 Reader crashes on startup false} {2 Startup crashes false}]",
		"Reader settings lost":                  "[]", // one of three words
		"Reader lost":                           "[{4 Reader crashes on startup true} {3 Reader is slow false} {1 Reader crashes on startup false}]",
		"on is it":                              "[]", // no word long enough
		"!!!":                                   "[]",
		`it's' & | ! \ (startup:*) <-> crashes`: "[{4 Reader crashes on startup true} {2 Startup crashes false} {1 Reader crashes on startup false}]",
	} {
		got, searched, err := s.Similar(t.Context(), e.pool, appID, title, after, 3)
		if err != nil || !searched {
			t.Fatalf("%q: searched %t, %v", title, searched, err)
		}
		if fmt.Sprint(got) != want {
			t.Errorf("%q: %v, want %s", title, got, want)
		}
	}
}

func TestSimilarUnsearched(t *testing.T) {
	t.Parallel()
	e := newSearchEnv(t, "tok")
	e.repo(appRepo, appID, "Example-Org/App", stateOK)
	e.repo("example-org/extensions", extRepoID, "example-org/extensions", stateNotFound)
	e.repo("example-org/left", 77, "example-org/left", stateOK) // no longer in the settings
	set := core.Fixed(searchSettings())
	with := NewSimilar(set, testGuild, "tok")
	check := func(s *Similar, id int64, want core.Msg) {
		t.Helper()
		why, err := s.Unsearched(t.Context(), e.pool, id)
		if err != nil || fmt.Sprint(why) != fmt.Sprint(want) {
			t.Errorf("repository %d: %v, %v; want %v", id, why, err, want)
		}
		found, searched, err := s.Similar(t.Context(), e.pool, id, "crash", at(0), 3)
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
	check(NewSimilar(set, testGuild, ""), appID, msgUnsearchedToken())
}
