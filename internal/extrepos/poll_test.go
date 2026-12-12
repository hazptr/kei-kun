package extrepos

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
)

// Two packages most tests start from.
const (
	alpha5Code = 5
	beta3Code  = 3
)

func pkgAlpha5() tpkg { return tpkg{id: "alpha", name: "Alpha", code: alpha5Code} }
func pkgBeta3() tpkg  { return tpkg{id: "beta", name: "Beta", code: beta3Code} }

func TestPollSeed(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.serve(testURL, v2Body("Repo", pkgAlpha5(), pkgBeta3()))
	h.poll(0)
	f := h.feed(testURL)
	if f.SeededAt == nil || f.State != stateOK || f.RepoName != "Repo" || f.Validators.ETag == "" ||
		len(f.BodyHash) != 32 || f.Bad.Entries != 2 {
		t.Errorf("feed after seed = %+v", f)
	}
	if n := h.count(`SELECT count(*) FROM extrepo_posts`); n != 0 {
		t.Errorf("seed wrote %d posts", n)
	}
	pkgs := h.packages(testURL)
	if len(pkgs) != 2 || pkgs["org.example.alpha"].Code != 5 || pkgs["org.example.alpha"].Lib != "1.6" {
		t.Errorf("packages = %+v", pkgs)
	}
	got := h.packages(testURL)["org.example.alpha"].Package
	want := Package{
		Pkg: "org.example.alpha", Name: "Alpha", Code: 5, Version: "1.6.5", Langs: []string{"en"}, Content: ContentSafe,
		APK: "https://repo.example.org/apk/alpha.apk", Icon: "https://repo.example.org/icon/alpha.png", Lib: "1.6",
		Sources: []Source{{ID: 5065, Name: "Alpha", Lang: "en"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("stored package = %+v, want %+v", got, want)
	}
	if n := h.count(`SELECT count(*) FROM extrepo_packages WHERE version_at IS NOT NULL`); n != 0 {
		t.Errorf("%d seeded packages have a version_at", n)
	}
	// Not due yet: no fetch.
	calls := len(h.srv.calls)
	h.poll(time.Minute)
	if len(h.srv.calls) != calls {
		t.Errorf("fetched before next_at")
	}
}

func TestPollFirstFetchFails(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.srv.err[testURL] = &StatusError{Code: 503}
	h.poll(0)
	if f := h.feed(testURL); f.SeededAt != nil || f.Failures != 1 || f.LastError != "HTTP 503" || f.LastStatus != 503 {
		t.Errorf("feed = %+v", f)
	}
	delete(h.srv.err, testURL)
	h.serve(testURL, v2Body("Repo", pkgAlpha5()))
	h.due()
	if f := h.feed(testURL); f.SeededAt == nil || f.Failures != 0 || f.LastError != "" || f.LastStatus != 0 {
		t.Errorf("feed after recovery = %+v", f)
	}
	if n := h.count(`SELECT count(*) FROM extrepo_posts`); n != 0 {
		t.Errorf("seed after failures wrote %d posts", n)
	}
}

// One outbox row per changed index, written with the packages and whatever the filters: the
// filters apply at send.
func TestPollOutboxRow(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.set.Current()
	s.Content, s.Languages = ContentSafeOnly, "xx"
	h.set.set(s)
	h.serve(testURL, v2Body("Repo", pkgAlpha5(), pkgBeta3()))
	h.poll(0)
	h.serve(testURL, v2Body("Repo",
		tpkg{id: "alpha", name: "Alpha", code: 6, nsfw: true}, pkgBeta3(), tpkg{id: "gamma", name: "Gamma", code: 1}))
	h.due()
	posts := h.posts()
	if len(posts) != 1 || kinds(posts[0]) != "added gamma, updated alpha" {
		t.Fatalf("posts = %v", posts)
	}
	if c := posts[0][1]; c.Old.Code != 5 || c.New.Code != 6 || c.New.Content != ContentNSFW || c.New.APK == "" {
		t.Errorf("update = %+v", c)
	}
	// The row, the packages and the feed are written together, at the poll's time.
	f := h.feed(testURL)
	if n := h.count(`SELECT count(*) FROM extrepo_posts WHERE created_at = $1 AND next_at = $1 AND sent_at IS NULL`,
		*f.ChangedAt); n != 1 {
		t.Errorf("post not written at the change (%v)", f.ChangedAt)
	}
	if n := h.count(`SELECT count(*) FROM extrepo_packages WHERE version_at = $1`, *f.ChangedAt); n != 2 {
		t.Errorf("version_at set on %d packages, want the updated and the added one", n)
	}
	// A name change without a new code is stored without a post.
	h.serve(testURL, v2Body("Repo",
		tpkg{id: "alpha", name: "Alpha 2", code: 6, nsfw: true}, pkgBeta3(), tpkg{id: "gamma", name: "Gamma", code: 1}))
	h.due()
	if n := len(h.posts()); n != 1 {
		t.Errorf("%d posts after a name change, want 1", n)
	}
	if p := h.packages(testURL)["org.example.alpha"]; p.Name != "Alpha 2" {
		t.Errorf("name not stored: %+v", p)
	}
	if n := h.count(`SELECT count(*) FROM extrepo_packages WHERE version_at = $1`, *f.ChangedAt); n != 2 {
		t.Errorf("a stored-only change moved version_at")
	}
}

func TestPollEqualHashIsNotModified(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.srv.ignoreETag = true
	h.serve(testURL, v2Body("Repo", pkgAlpha5()))
	h.poll(0)
	before := h.feed(testURL)
	h.due()
	after := h.feed(testURL)
	if after.Validators.ETag == before.Validators.ETag {
		t.Errorf("validators not stored: %q", after.Validators.ETag)
	}
	if !after.ChangedAt.Equal(*before.ChangedAt) || !after.CheckedAt.After(*before.CheckedAt) {
		t.Errorf("an equal body counted as a change: before %+v after %+v", before, after)
	}
	if n := h.count(`SELECT count(*) FROM extrepo_posts`); n != 0 {
		t.Errorf("%d posts", n)
	}
}

func TestPollInvalidKeepsBackoff(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.serve(testURL, v2Body("Repo", pkgAlpha5()))
	h.poll(0)
	h.serve(testURL, []byte(`{"error": "not found"}`))
	h.due()
	f := h.feed(testURL)
	if f.State != stateInvalid || f.Failures != 1 || f.LastError != "Invalid index: unsupported format" {
		t.Fatalf("feed = %+v", f)
	}
	if len(h.packages(testURL)) != 1 {
		t.Errorf("an invalid body changed the packages")
	}
	h.srv.err[testURL] = &StatusError{Code: 502}
	h.due()
	delete(h.srv.err, testURL)
	// The server now answers 304 to the invalid body's ETag: the state, the failures and the
	// backoff stay.
	h.due()
	f = h.feed(testURL)
	if !h.srv.lastNotModified(t) || f.State != stateInvalid || f.Failures != 2 {
		t.Fatalf("feed after 304 = %+v", f)
	}
	interval := h.set.Current().Interval
	checkWait(t, h.clock.t, f.NextAt, backoff(2, interval))
	// The next different body replaces it.
	h.serve(testURL, v2Body("Repo", pkgAlpha5(), pkgBeta3()))
	h.due()
	if f = h.feed(testURL); f.State != stateOK || f.Failures != 0 || f.LastError != "" {
		t.Errorf("feed after a valid body = %+v", f)
	}
	if posts := h.posts(); len(posts) != 1 || kinds(posts[0]) != "added beta" {
		t.Errorf("posts = %v", posts)
	}
}

func (s *fakeServer) lastNotModified(t *testing.T) bool {
	t.Helper()
	v := s.calls[len(s.calls)-1]
	for _, body := range s.bodies {
		if etagOf(body) == v.ETag {
			return true
		}
	}
	return false
}

func checkWait(t *testing.T, now time.Time, next *time.Time, want time.Duration) {
	t.Helper()
	if next == nil {
		t.Fatalf("next_at unset, want %v", want)
	}
	got := next.Sub(now)
	if lo, hi := time.Duration(float64(want)*0.9), time.Duration(float64(want)*1.1); got < lo || got > hi {
		t.Errorf("wait %v, want %v ±10%%", got, want)
	}
}

func TestPollRestartKeepsBackoff(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.srv.err[testURL] = &StatusError{Code: 503}
	h.poll(0)
	h.due()
	h.due()
	f := h.feed(testURL)
	if f.Failures != 3 {
		t.Fatalf("failures = %d", f.Failures)
	}
	interval := h.set.Current().Interval
	checkWait(t, h.clock.t, f.NextAt, 4*interval)
	h.restart()
	calls := len(h.srv.calls)
	h.poll(time.Minute)
	if len(h.srv.calls) != calls {
		t.Errorf("fetched in backoff after a restart")
	}
	h.due()
	if len(h.srv.calls) != calls+1 || h.feed(testURL).Failures != 4 {
		t.Errorf("calls %d, feed %+v", len(h.srv.calls)-calls, h.feed(testURL))
	}
}

func TestPollRetryAfter(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.srv.err[testURL] = &StatusError{Code: 429, RetryAfter: 2 * time.Hour}
	h.poll(0)
	f := h.feed(testURL)
	if !f.RetryAfter || f.NextAt == nil || !f.NextAt.Equal(h.clock.t.Add(2*time.Hour)) {
		t.Errorf("feed = %+v", f)
	}
}

// A Retry-After shorter than the interval waits the interval.
func TestPollRetryAfterFloor(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.srv.err[testURL] = &StatusError{Code: 503, RetryAfter: time.Second}
	h.poll(0)
	f := h.feed(testURL)
	if !f.RetryAfter || f.NextAt == nil || !f.NextAt.Equal(h.clock.t.Add(h.set.Current().Interval)) {
		t.Errorf("feed = %+v", f)
	}
}

func TestPollTombstonesAndReadds(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.serve(testURL, v2Body("Repo", pkgAlpha5(), pkgBeta3()))
	h.poll(0)
	h.serve(testURL, v2Body("Repo", pkgAlpha5()))
	h.due()
	if p := h.packages(testURL)["org.example.beta"]; !p.Removed || p.Code != 3 {
		t.Fatalf("beta = %+v", p)
	}
	h.serve(testURL, v2Body("Repo", pkgAlpha5(), tpkg{id: "beta", name: "Beta", code: 4}))
	h.due()
	posts := h.posts()
	if len(posts) != 2 || kinds(posts[0]) != "removed beta" || kinds(posts[1]) != "readded beta" {
		t.Fatalf("posts = %v", posts)
	}
	if c := posts[1][0]; c.Old.Code != 3 || c.New.Code != 4 {
		t.Errorf("re-add = %+v", c)
	}
	if p := h.packages(testURL)["org.example.beta"]; p.Removed || p.Code != 4 {
		t.Errorf("beta = %+v", p)
	}
	if n := h.count(`SELECT count(*) FROM extrepo_packages WHERE pkg = 'org.example.beta' AND version_at = $1`,
		h.clock.t); n != 1 {
		t.Errorf("re-added package without the poll time as version_at")
	}

	// A tombstone over a year old is purged by the daily run.
	h.serve(testURL, v2Body("Repo", pkgAlpha5()))
	h.due()
	h.poll(366 * 24 * time.Hour)
	if _, ok := h.packages(testURL)["org.example.beta"]; ok {
		t.Errorf("year-old tombstone kept")
	}
}

func TestPollDowngradeHeldOnce(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.serve(testURL, v2Body("Repo", pkgAlpha5(), pkgBeta3()))
	h.poll(0)
	seeded := h.feed(testURL)
	down := v2Body("Repo", tpkg{id: "alpha", name: "Alpha", code: 4}, tpkg{id: "beta", name: "Beta", code: 4})
	h.serve(testURL, down)
	h.due()
	f := h.feed(testURL)
	if len(f.DowngradeHash) != 32 || f.Validators != seeded.Validators || !bytes.Equal(f.BodyHash, seeded.BodyHash) {
		t.Fatalf("held feed = %+v", f)
	}
	if h.packages(testURL)["org.example.alpha"].Code != 5 || len(h.posts()) != 0 {
		t.Fatalf("held body applied")
	}
	h.due()
	posts := h.posts()
	if len(posts) != 1 || kinds(posts[0]) != "updated alpha downgrade, updated beta" {
		t.Fatalf("posts = %v", posts)
	}
	if f = h.feed(testURL); f.DowngradeHash != nil || h.packages(testURL)["org.example.alpha"].Code != 4 {
		t.Errorf("feed after the second sighting = %+v", f)
	}
}

// A, B (held), 304 (cleared), B (held again) posts nothing; so does a failure between two
// sightings.
func TestPollDowngradeCleared(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	a := v2Body("Repo", pkgAlpha5())
	b := v2Body("Repo", tpkg{id: "alpha", name: "Alpha", code: 4})
	h.serve(testURL, a)
	h.poll(0)
	h.serve(testURL, b)
	h.due()
	h.serve(testURL, a) // 304: the stored validators are A's
	h.due()
	if f := h.feed(testURL); f.DowngradeHash != nil {
		t.Fatalf("304 kept the hold")
	}
	h.serve(testURL, b)
	h.due()
	h.srv.err[testURL] = &StatusError{Code: 500}
	h.due()
	if f := h.feed(testURL); f.DowngradeHash != nil {
		t.Fatalf("a failure kept the hold")
	}
	delete(h.srv.err, testURL)
	h.due()
	if len(h.posts()) != 0 || h.packages(testURL)["org.example.alpha"].Code != 5 {
		t.Errorf("posts %v", h.posts())
	}
	if f := h.feed(testURL); len(f.DowngradeHash) != 32 {
		t.Errorf("B not held again: %+v", f)
	}
}

func TestPollURLChangeReseeds(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.serve(testURL, v2Body("Repo", pkgAlpha5()))
	h.poll(0)
	h.serve(testURL, v2Body("Repo", pkgAlpha5(), pkgBeta3()))
	h.due()
	if len(h.posts()) != 1 {
		t.Fatal("no post to delete")
	}
	const moved = "HTTPS://Repo.Example.org:443/v2/index.json"
	const norm = "https://repo.example.org/v2/index.json"
	h.serve(norm, v2Body("Repo", pkgAlpha5(), pkgBeta3(), tpkg{id: "gamma", name: "Gamma", code: 1}))
	s := h.set.Current()
	s.Repositories = []Repository{{URL: moved, Link: LinkAPK}}
	h.set.set(s)
	h.poll(time.Second)
	if h.feedCount() != 1 || h.feed(norm).SeededAt == nil {
		t.Fatalf("new URL not seeded")
	}
	if len(h.packages(testURL)) != 0 || len(h.posts()) != 0 {
		t.Errorf("old repository's rows kept: %v posts", len(h.posts()))
	}
	if len(h.packages(norm)) != 3 {
		t.Errorf("packages = %v", h.packages(norm))
	}
}

func TestPollRepositoryRemoved(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	const other = "https://other.example.org/index.min.json"
	s := h.set.Current()
	s.Repositories = append(s.Repositories, Repository{URL: other, Link: LinkNone})
	h.set.set(s)
	h.serve(testURL, v2Body("Repo", pkgAlpha5()))
	h.serve(other, []byte(`[]`))
	h.poll(0)
	h.serve(testURL, v2Body("Repo", pkgAlpha5(), pkgBeta3()))
	h.due()
	s.Repositories = s.Repositories[1:]
	h.set.set(s)
	h.poll(time.Second)
	if h.feedCount() != 1 || h.feed(other).SeededAt == nil {
		t.Errorf("feeds = %d", h.feedCount())
	}
	for _, table := range []string{"extrepo_packages", "extrepo_posts"} {
		if n := h.count(`SELECT count(*) FROM `+table+` WHERE url = $1`, testURL); n != 0 {
			t.Errorf("%s: %d rows of the removed repository", table, n)
		}
	}
	s.Repositories = nil
	h.set.set(s)
	h.poll(time.Second)
	if h.feedCount() != 0 {
		t.Errorf("feeds = %d with no repositories", h.feedCount())
	}
}

// A fetch cut by the run's budget counts nothing against the repository, and the repositories
// after it wait for the next run.
func TestPollBudgetNotCounted(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	const other = "https://other.example.org/index.json"
	s := h.set.Current()
	s.Repositories = append(s.Repositories, Repository{URL: other, Link: LinkNone})
	h.set.set(s)
	h.srv.err[testURL] = &StatusError{Code: 503}
	h.serve(other, v2Body("Other", pkgAlpha5()))
	h.poll(0)
	before := h.feed(testURL)
	h.srv.block[testURL] = true
	h.m.budget = func(ctx context.Context) (context.Context, context.CancelFunc) {
		budget, cancel := context.WithCancel(ctx)
		h.srv.onBlock = func() { // the fetch outlasts the budget
			h.clock.t = h.clock.t.Add(fetchBudget)
			cancel()
		}
		return budget, cancel
	}
	h.srv.fetched = nil
	h.due()
	if len(h.srv.fetched) != 1 || h.srv.fetched[0] != testURL {
		t.Errorf("fetched %v, want the cut repository alone", h.srv.fetched)
	}
	if after := h.feed(testURL); after.Failures != before.Failures || !after.NextAt.Equal(*before.NextAt) ||
		after.LastError != before.LastError {
		t.Errorf("cut fetch counted: %+v → %+v", before, after)
	}
	if f := h.feed(other); f.SeededAt == nil || f.Failures != 0 {
		t.Errorf("other = %+v", f)
	}
}

// An invalid body served again with new validators keeps the state, the failures and the
// backoff, and posts nothing.
func TestPollEqualHashWhileInvalid(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.srv.ignoreETag = true
	h.serve(testURL, v2Body("Repo", pkgAlpha5()))
	h.poll(0)
	h.serve(testURL, []byte(`{}`))
	h.due()
	h.due()
	f := h.feed(testURL)
	if f.State != stateInvalid || f.Failures != 1 || f.LastError != "Invalid index: unsupported format" {
		t.Fatalf("feed = %+v", f)
	}
	checkWait(t, h.clock.t, f.NextAt, backoff(1, h.set.Current().Interval))
	if len(h.posts()) != 0 {
		t.Errorf("posts = %v", h.posts())
	}
}

// Back to an invalid body after a failure in between, health names the invalid index again.
func TestPollInvalidReasonRestored(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.serve(testURL, []byte(`{}`))
	h.poll(0)
	h.srv.err[testURL] = &StatusError{Code: 503, RetryAfter: time.Minute}
	h.due()
	delete(h.srv.err, testURL)
	h.due() // 304 to the invalid body's ETag
	f := h.feed(testURL)
	if f.State != stateInvalid || f.LastStatus != 0 || f.RetryAfter || f.LastError != invalidReason {
		t.Errorf("feed = %+v", f)
	}
}

// A downgrade held while the stored body is invalid keeps the failure.
func TestPollHoldWhileInvalid(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.serve(testURL, v2Body("Repo", pkgAlpha5()))
	h.poll(0)
	h.serve(testURL, []byte(`{}`))
	h.due()
	h.serve(testURL, v2Body("Repo", tpkg{id: "alpha", name: "Alpha", code: 4}))
	h.due()
	f := h.feed(testURL)
	if len(f.DowngradeHash) != 32 || f.State != stateInvalid || f.Failures != 1 || f.LastError == "" {
		t.Errorf("feed = %+v", f)
	}
}

func TestPollHealth(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.serve(testURL, v2Body("Repo", pkgAlpha5(), pkgBeta3()))
	h.poll(0)
	want := core.Health{Fields: []core.Field{{Name: "OK", Value: "1 repository, 2 extensions"}}}
	if got := h.m.Health(h.ctx); !reflect.DeepEqual(got, want) {
		t.Errorf("Health = %+v, want %+v", got, want)
	}
	h.set.set(DefaultSettings())
	if got := h.m.Health(h.ctx); got.State != core.StateOK || got.Detail != "No repositories" {
		t.Errorf("Health without repositories = %+v", got)
	}
}

// The job's context ending mid-fetch stores nothing, counts nothing and skips the purge.
func TestPollContextEndsMidFetch(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.serve(testURL, v2Body("Repo", pkgAlpha5()))
	h.srv.block[testURL] = true
	ctx, cancel := context.WithCancel(h.ctx)
	defer cancel()
	h.srv.onBlock = cancel
	if err := h.m.poll(ctx); err != nil {
		t.Fatalf("poll = %v", err)
	}
	if f := h.feed(testURL); f.Failures != 0 || f.CheckedAt != nil || f.NextAt != nil || f.LastError != "" {
		t.Errorf("feed = %+v", f)
	}
	if !h.m.purged.IsZero() {
		t.Errorf("purged at %v", h.m.purged)
	}
}

// A body over the size limit is an invalid index, the stored packages kept.
func TestPollTooLarge(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.serve(testURL, v2Body("Repo", pkgAlpha5()))
	h.poll(0)
	h.serve(testURL, v2Body("Repo", pkgAlpha5(), pkgBeta3()))
	h.srv.tooLarge[testURL] = true
	h.due()
	f := h.feed(testURL)
	if f.State != stateInvalid || f.Failures != 1 || f.LastError != invalidReason+": "+ErrTooLarge.Error() {
		t.Errorf("feed = %+v", f)
	}
	if pkgs := h.packages(testURL); len(pkgs) != 1 || len(h.posts()) != 0 {
		t.Errorf("packages %v, posts %v", pkgs, h.posts())
	}
}

// A value Postgres refuses (a validator that isn't UTF-8, past the fetcher's own filter) is the
// repository's failure, Degraded at once; the later repositories and the purge still run.
func TestPollDataErrorIsRepositoryFailure(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	const other = "https://other.example.org/index.json"
	s := h.set.Current()
	s.Repositories = append(s.Repositories, Repository{URL: other, Link: LinkNone})
	h.set.set(s)
	h.serve(testURL, v2Body("Repo", pkgAlpha5()))
	h.serve(other, v2Body("Other", pkgAlpha5()))
	h.srv.etag[testURL] = "W/\"caf\xe9\""
	h.poll(0)
	f := h.feed(testURL)
	if f.SeededAt != nil || f.Failures != 1 || f.LastError != "Not storable: SQLSTATE 22021" || f.Validators.ETag != "" ||
		f.BodyHash != nil {
		t.Errorf("feed = %+v", f)
	}
	if len(h.packages(testURL)) != 0 {
		t.Errorf("packages stored")
	}
	if o := h.feed(other); o.SeededAt == nil {
		t.Errorf("other not polled: %+v", o)
	}
	if h.m.purged.IsZero() {
		t.Errorf("purge skipped")
	}
	if hl := h.m.Health(h.ctx); hl.State != core.StateDegraded {
		t.Errorf("health = %+v", hl)
	}
	// Once the server sends a storable validator, the next try seeds.
	delete(h.srv.etag, testURL)
	h.due()
	if f := h.feed(testURL); f.SeededAt == nil || f.Failures != 0 {
		t.Errorf("feed after fix = %+v", f)
	}
}

// The packages, the feed and the outbox row are one transaction: a failing post insert leaves
// all of it as it was, and the next poll writes the one row.
func TestPollApplyIsOneTransaction(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.serve(testURL, v2Body("Repo", pkgAlpha5()))
	h.poll(0)
	before, pkgs := h.feed(testURL), h.packages(testURL)
	exec := func(sql string) {
		t.Helper()
		if _, err := h.m.pool.Exec(h.ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE FUNCTION refuse_post() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'refused'; END $$`)
	exec(`CREATE TRIGGER refuse_post BEFORE INSERT ON extrepo_posts FOR EACH ROW EXECUTE FUNCTION refuse_post()`)
	h.serve(testURL, v2Body("Repo", tpkg{id: "alpha", name: "Alpha", code: 6}, pkgBeta3()))
	h.clock.t = before.NextAt.Add(time.Second)
	if err := h.m.poll(h.ctx); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("poll = %v, want the trigger's error", err)
	}
	after := h.feed(testURL)
	if !bytes.Equal(after.BodyHash, before.BodyHash) || after.Validators != before.Validators ||
		!after.ChangedAt.Equal(*before.ChangedAt) || !reflect.DeepEqual(h.packages(testURL), pkgs) {
		t.Errorf("partly applied: feed %+v → %+v, packages %v", before, after, h.packages(testURL))
	}
	exec(`DROP TRIGGER refuse_post ON extrepo_posts`)
	h.poll(0)
	if posts := h.posts(); len(posts) != 1 || kinds(posts[0]) != "added beta, updated alpha" {
		t.Errorf("posts = %v", posts)
	}
}

// updateFeed writes nothing over a body_hash other than the one read.
func TestUpdateFeedGuarded(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.serve(testURL, v2Body("Repo", pkgAlpha5()))
	h.poll(0)
	f := h.feed(testURL)
	if _, err := h.m.pool.Exec(h.ctx, `UPDATE extrepo_feeds SET body_hash = NULL`); err != nil {
		t.Fatal(err)
	}
	f.Failures = 9
	if err := updateFeed(h.ctx, h.m.pool, testGuild, &f); !errors.Is(err, errFeedMoved) {
		t.Errorf("updateFeed = %v, want errFeedMoved", err)
	}
}

// The purge runs once a day: tombstones past a year, sent posts past 30 days, unsent ones past
// 7 days (health Degraded for an hour after).
func TestPollPurgeDaily(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.serve(testURL, v2Body("Repo", pkgAlpha5(), pkgBeta3()))
	h.poll(0)
	plant := func() {
		t.Helper()
		now := h.clock.t
		for _, q := range []struct {
			sql  string
			args []any
		}{
			{`UPDATE extrepo_packages SET removed_at = $1 WHERE pkg = 'org.example.beta'`, []any{now.Add(-tombstoneTTL - time.Hour)}},
			{`INSERT INTO extrepo_posts (guild_id, url, created_at, diff, next_at, sent_at)
				VALUES ($1, $2, $3, '{"changes":[{}]}', $3, $3)`, []any{testGuild, testURL, now.Add(-sentPostTTL - time.Hour)}},
			{`INSERT INTO extrepo_posts (guild_id, url, created_at, diff, next_at, sent_at)
				VALUES ($1, $2, $3, '{"changes":[]}', $3, $3)`, []any{testGuild, testURL, now.Add(-sentPostTTL + 48*time.Hour)}},
			{`INSERT INTO extrepo_posts (guild_id, url, created_at, diff, next_at)
				VALUES ($1, $2, $3, '{"changes":[{},{}],"omitted":{"added":3}}', $3)`, []any{testGuild, testURL, now.Add(-unsentPostTTL - time.Hour)}},
			{`INSERT INTO extrepo_posts (guild_id, url, created_at, diff, next_at)
				VALUES ($1, $2, $3, '{"changes":[]}', $3)`, []any{testGuild, testURL, now.Add(-unsentPostTTL + 48*time.Hour)}},
		} {
			if _, err := h.m.pool.Exec(h.ctx, q.sql, q.args...); err != nil {
				t.Fatal(err)
			}
		}
	}
	counts := func() (tombstones, posts int) {
		return h.count(`SELECT count(*) FROM extrepo_packages WHERE removed_at IS NOT NULL`),
			h.count(`SELECT count(*) FROM extrepo_posts`)
	}
	plant()
	h.poll(time.Hour) // within a day of the first run's purge: nothing deleted
	if tb, p := counts(); tb != 1 || p != 4 {
		t.Fatalf("before the day: %d tombstones, %d posts", tb, p)
	}
	h.poll(purgeEvery)
	if tb, p := counts(); tb != 0 || p != 2 {
		t.Errorf("after the purge: %d tombstones, %d posts, want 0 and 2", tb, p)
	}
	if hl := h.m.Health(h.ctx); hl.State != core.StateDegraded || hl.Fields[0] != (core.Field{Name: "Outbox", Value: "1 unsent post dropped"}) {
		t.Errorf("health after a drop = %+v", hl)
	}
	h.clock.t = h.clock.t.Add(droppedFor)
	if hl := h.m.Health(h.ctx); hl.State != core.StateOK {
		t.Errorf("health an hour after = %+v", hl)
	}
}
