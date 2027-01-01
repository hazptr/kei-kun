package github

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/githubapi"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/shadowlog/shadowlogtest"
)

// resyncs are the open resync's list requests among reqs.
func resyncs(reqs []string) []string {
	var out []string
	for _, u := range reqs {
		if strings.Contains(u, "state=open") {
			out = append(out, u)
		}
	}
	return out
}

// paged reports whether u follows a next link (has a page parameter).
func paged(u string) bool { return strings.Contains(u, "?page=") || strings.Contains(u, "&page=") }

// singles are the single-item requests among reqs.
func singles(reqs []string) []string {
	var out []string
	for _, u := range reqs {
		if strings.Contains(u, "/issues/") {
			out = append(out, u)
		}
	}
	return out
}

// synced backfills seven() and runs the first poll and open resync.
func (h *syncHarness) synced() {
	h.t.Helper()
	h.gh.put(appID, seven()...)
	h.run(0)
	h.run(syncEvery)
	if r := h.row(appRepo); r.ResyncedAt == nil || r.FormFields != "Extension name" || h.items(appRepo) != 7 {
		h.t.Fatalf("after the first resync: %+v, %d items", r, h.items(appRepo))
	}
}

// formFields sets the first repository's form_fields.
func (h *syncHarness) formFields(f string) {
	s := h.set.Current()
	s.Repositories = slices.Clone(s.Repositories)
	s.Repositories[0].FormFields = f
	h.set.Set(s)
}

func (h *syncHarness) form(number int) string {
	h.t.Helper()
	return h.str(`SELECT form_value FROM github_items WHERE number = $1`, number)
}

// cutAt cuts the run's budget when the first request match accepts arrives and never answers
// it, as a run whose budget runs out mid-request; later requests pass.
func (h *syncHarness) cutAt(match func(r *http.Request) bool) {
	var cancel atomic.Pointer[context.CancelFunc]
	h.m.budget = func(ctx context.Context) (context.Context, context.CancelFunc) {
		c, cl := context.WithCancel(ctx)
		cancel.Store(&cl)
		return c, cl
	}
	var done atomic.Bool
	h.setHook(func(_ http.ResponseWriter, r *http.Request) bool {
		if !match(r) || !done.CompareAndSwap(false, true) {
			return false
		}
		(*cancel.Load())()
		<-r.Context().Done()
		return true
	})
}

func TestResyncFirstAfterBackfill(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.gh.put(appID, seven()...)
	h.run(0)
	if reqs := resyncs(h.requestsSince(0)); len(reqs) != 0 {
		t.Errorf("resynced during the backfill: %v", reqs)
	}
	n := len(h.gh.requests())
	h.run(syncEvery)
	// 7 open items, 2 a page, listed by ID; nothing to confirm.
	reqs := h.requestsSince(n)
	if got := resyncs(reqs); len(got) != 4 || !strings.HasPrefix(got[0], "/repositories/5/issues?") {
		t.Errorf("resync requests = %v", got)
	}
	if got := singles(reqs); len(got) != 0 {
		t.Errorf("confirmations = %v", got)
	}
	r := h.row(appRepo)
	if r.ResyncedAt == nil || !r.ResyncedAt.Equal(h.clk.Now()) || r.FormFields != "Extension name" {
		t.Errorf("row = %+v", r)
	}
	// The next one is a day away, ± an hour.
	n = len(h.gh.requests())
	h.run(resyncEvery - resyncJitter - time.Minute)
	if got := resyncs(h.requestsSince(n)); len(got) != 0 {
		t.Errorf("resynced within the day: %v", got)
	}
	h.run(2*resyncJitter + 2*time.Minute)
	if got := resyncs(h.requestsSince(n)); len(got) != 4 {
		t.Errorf("daily resync requests = %v", got)
	}
}

func TestResyncConfirmations(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.synced()
	// 3 deleted (404), 5 closed without its update reaching since (200, closed), 6 left out of
	// the open list (200, still open), 7 left out too but updated after the resync started (as a
	// poll would store it meanwhile): not confirmed.
	h.gh.drop(appID, 3)
	h.gh.edit(appID, func(r *ghRepo) { r.items[5].state = "closed" })
	h.setHook(func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Query().Get("state") != "open" {
			return false
		}
		if _, err := h.m.pool.Exec(h.ctx, `UPDATE github_items SET updated_at = $1 WHERE number = 7`, h.clk.Now()); err != nil {
			t.Error(err)
		}
		h.gh.mu.Lock()
		repo := h.gh.repos[appID]
		out := []map[string]any{}
		for _, n := range []int{1, 2, 4} {
			out = append(out, wireOf(repo, repo.items[n]))
		}
		h.gh.reqs = append(h.gh.reqs, r.URL)
		h.gh.mu.Unlock()
		writeJSON(w, out)
		return true
	})
	n := len(h.gh.requests())
	h.run(resyncEvery + resyncJitter)
	// The first 404 is asked again once the issues list showed the repository is there.
	want := []string{"/repositories/5/issues/3", "/repositories/5/issues/3", "/repositories/5/issues/5", "/repositories/5/issues/6"}
	reqs := h.requestsSince(n)
	if got := singles(reqs); !slices.Equal(got, want) {
		t.Errorf("confirmations = %v, want %v", got, want)
	}
	if i := slices.Index(reqs, "/repositories/5/issues?per_page=1&state=open"); i < 0 || reqs[i-1] != want[0] || reqs[i+1] != want[1] {
		t.Errorf("no issues list between the 404 and its repeat: %v", reqs)
	}
	if got := h.numbers(appRepo); !slices.Equal(got, []int{1, 2, 4, 5, 6, 7}) {
		t.Errorf("items = %v, want 3 deleted", got)
	}
	if got := h.str(`SELECT state FROM github_items WHERE number = 5`); got != "closed" {
		t.Errorf("item 5 = %s, want closed", got)
	}
	if got := h.str(`SELECT state FROM github_items WHERE number = 6`); got != "open" {
		t.Errorf("item 6 = %s, want open", got)
	}
}

func TestResyncConfirmationsPerRun(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.synced()
	h.m.maxConfirms = 2
	h.gh.edit(appID, func(r *ghRepo) {
		for _, n := range []int{1, 2, 3} {
			r.items[n].state = "closed"
		}
	})
	n := len(h.gh.requests())
	h.run(resyncEvery + resyncJitter)
	if got := singles(h.requestsSince(n)); len(got) != 2 {
		t.Fatalf("confirmations in the first run = %v", got)
	}
	if r := h.row(appRepo); !r.ResyncedAt.Before(h.clk.Now()) {
		t.Errorf("resync recorded with confirmations left: %+v", r)
	}
	n = len(h.gh.requests())
	h.run(syncEvery)
	if got := singles(h.requestsSince(n)); len(got) != 1 || resyncs(h.requestsSince(n)) != nil {
		t.Errorf("second run = %v, want the last confirmation alone", h.requestsSince(n))
	}
	if r := h.row(appRepo); !r.ResyncedAt.Equal(h.clk.Now()) || h.count(`SELECT count(*) FROM github_items WHERE state = 'closed'`) != 3 {
		t.Errorf("after the confirmations: %+v, %d items", r, h.items(appRepo))
	}
}

func TestResyncFormFieldsChange(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	body := "### Extension name\n\nExample Scans\n\n### Source\n\nExample Source"
	h.gh.put(appID, ghItem{number: 1, title: "Open", body: body, updated: at(1)},
		ghItem{number: 2, title: "Closed", body: body, state: "closed", updated: at(2)})
	h.run(0)
	h.run(syncEvery)
	if h.form(1) != "Example Scans" || h.form(2) != "Example Scans" {
		t.Fatalf("form values %q, %q", h.form(1), h.form(2))
	}
	h.formFields("Source")
	n := len(h.gh.requests())
	h.run(syncEvery)
	if got := resyncs(h.requestsSince(n)); len(got) != 1 {
		t.Errorf("resync requests after the change = %v", got)
	}
	// Open items re-parsed; the closed one keeps its value, which no reader uses.
	if h.form(1) != "Example Source" || h.form(2) != "Example Scans" {
		t.Errorf("form values %q, %q", h.form(1), h.form(2))
	}
	if r := h.row(appRepo); r.FormFields != "Source" {
		t.Errorf("form_fields recorded = %q", r.FormFields)
	}
	n = len(h.gh.requests())
	h.run(syncEvery)
	if got := resyncs(h.requestsSince(n)); len(got) != 0 {
		t.Errorf("resynced again: %v", got)
	}
	// The language's fields are read from the forms, not from the issues.
	set := h.set.Current()
	set.Repositories = slices.Clone(set.Repositories)
	set.Repositories[0].LanguageFields = "Language"
	h.set.Set(set)
	n = len(h.gh.requests())
	h.run(syncEvery)
	if got := resyncs(h.requestsSince(n)); len(got) != 0 {
		t.Errorf("resynced for the language's fields: %v", got)
	}
}

func TestResyncInterrupted(t *testing.T) {
	t.Parallel()
	t.Run("failure", func(t *testing.T) {
		t.Parallel()
		h := newSyncHarness(t)
		h.synced()
		h.formFields("Source")
		var failed atomic.Bool
		h.setHook(func(w http.ResponseWriter, r *http.Request) bool {
			if r.URL.Query().Get("state") != "open" || r.URL.Query().Get("page") != "2" || !failed.CompareAndSwap(false, true) {
				return false
			}
			w.WriteHeader(http.StatusServiceUnavailable)
			return true
		})
		h.run(syncEvery)
		// The resync's failure, not the repository's: its own backoff.
		r := h.row(appRepo)
		next := h.m.resyncNext(appRepo)
		if r.FormFields != "Extension name" || r.Failures != 0 || next.IsZero() {
			t.Fatalf("after the failed page: %+v, next %v", r, next)
		}
		if got := h.m.Health(h.ctx); got.Worst() != core.StateOK || healthtest.Figure(&got, "Full check error") != "Server error (HTTP 503)" {
			t.Errorf("health = %+v", got)
		}
		n := len(h.gh.requests())
		h.run(next.Sub(h.clk.Now()) + time.Second)
		got := resyncs(h.requestsSince(n))
		if len(got) != 4 || paged(got[0]) {
			t.Errorf("resync after the failure = %v, want it again from page 1", got)
		}
		if r := h.row(appRepo); r.FormFields != "Source" || r.Failures != 0 || !h.m.resyncNext(appRepo).IsZero() {
			t.Errorf("after the resync: %+v", r)
		}
	})
	t.Run("restart", func(t *testing.T) {
		t.Parallel()
		h := newSyncHarness(t)
		h.synced()
		h.formFields("Source")
		h.cutAt(func(r *http.Request) bool {
			return r.URL.Query().Get("state") == "open" && r.URL.Query().Get("page") == "2"
		})
		h.run(syncEvery)
		if r := h.row(appRepo); r.FormFields != "Extension name" || r.Failures != 0 {
			t.Fatalf("after the cut run: %+v", r)
		}
		h.restart()
		n := len(h.gh.requests())
		h.run(syncEvery)
		got := resyncs(h.requestsSince(n))
		if len(got) != 4 || paged(got[0]) {
			t.Errorf("resync after the restart = %v, want it again from page 1", got)
		}
		if r := h.row(appRepo); r.FormFields != "Source" {
			t.Errorf("after the resync: %+v", r)
		}
	})
}

func TestResyncDeferredDuringBackfill(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	body := func(v string) string { return "### Extension name\n\nA " + v + "\n\n### Source\n\nB " + v }
	items := seven()
	for i := range items {
		items[i].body = body(strconv.Itoa(i + 1))
	}
	h.gh.put(appID, items...)
	h.stopAfter(1)
	h.run(0)
	if r := h.row(appRepo); r.Cursor == "" || h.form(7) != "A 7" {
		t.Fatalf("after the first page: %+v, %q", r, h.form(7))
	}
	h.formFields("Source")
	h.restart()
	h.run(syncEvery)
	if r := h.row(appRepo); r.backfilling() || r.FormFields != "" || resyncs(h.requestsSince(0)) != nil {
		t.Fatalf("after the backfill: %+v", r)
	}
	h.run(syncEvery)
	reqs := h.requestsSince(0)
	backfillEnd := -1
	firstResync := -1
	for i, u := range reqs {
		if strings.Contains(u, "direction=desc") {
			backfillEnd = i
		}
		if firstResync < 0 && strings.Contains(u, "state=open") {
			firstResync = i
		}
	}
	if firstResync < 0 || firstResync < backfillEnd {
		t.Errorf("resync at request %d, backfill until %d: %v", firstResync, backfillEnd, reqs)
	}
	// Item 7 was stored on the first page with the old label; the resync re-parsed it.
	if h.form(7) != "B 7" || h.form(1) != "B 1" {
		t.Errorf("form values %q, %q", h.form(7), h.form(1))
	}
	if r := h.row(appRepo); r.FormFields != "Source" || r.backfilling() {
		t.Errorf("row = %+v", r)
	}
}

func TestLookupAboveHighest(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.synced()
	h.gh.put(appID, ghItem{number: 9, title: "Newer", pr: true, updated: at(9)})
	n := len(h.gh.requests())
	ref, ok, err := h.m.Lookup(h.ctx, appRepo, 9)
	if err != nil || !ok || ref.Item.Title != "Newer" || ref.Item.URL != "https://github.com/example-org/app/pull/9" {
		t.Fatalf("lookup = %+v, %v, %v", ref, ok, err)
	}
	if got := h.requestsSince(n); !slices.Equal(got, []string{"/repositories/5/issues/9"}) {
		t.Errorf("requests = %v", got)
	}
	// Upserted: the next one reads the index.
	n = len(h.gh.requests())
	if _, ok, _ := h.m.Lookup(h.ctx, appRepo, 9); !ok || len(h.requestsSince(n)) != 0 {
		t.Errorf("second lookup: %v, requests %v", ok, h.requestsSince(n))
	}
	// Held numbers never go to GitHub.
	if ref, ok, _ := h.m.Lookup(h.ctx, appRepo, 4); !ok || ref.Item.Number != 4 || len(h.requestsSince(n)) != 0 {
		t.Errorf("held item: %+v, %v, requests %v", ref, ok, h.requestsSince(n))
	}
}

func TestLookupBelowHighest(t *testing.T) {
	t.Parallel()
	t.Run("uncapped: absent", func(t *testing.T) {
		t.Parallel()
		h := newSyncHarness(t)
		h.synced()
		if _, err := h.m.pool.Exec(h.ctx, `DELETE FROM github_items WHERE number = 3`); err != nil {
			t.Fatal(err)
		}
		n := len(h.gh.requests())
		if _, ok, err := h.m.Lookup(h.ctx, appRepo, 3); ok || err != nil {
			t.Errorf("lookup = %v, %v", ok, err)
		}
		if got := h.requestsSince(n); len(got) != 0 {
			t.Errorf("requests = %v", got)
		}
	})
	t.Run("capped: live", func(t *testing.T) {
		t.Parallel()
		h := newSyncHarness(t)
		h.m.maxPages = 3
		h.gh.put(appID, seven()...)
		h.gh.put(appID, ghItem{number: 1, title: "Oldest", state: "closed", updated: at(1)})
		h.run(0)
		if r := h.row(appRepo); !r.Capped || slices.Contains(h.numbers(appRepo), 1) {
			t.Fatalf("row = %+v, items %v", r, h.numbers(appRepo))
		}
		n := len(h.gh.requests())
		ref, ok, err := h.m.Lookup(h.ctx, appRepo, 1)
		if err != nil || !ok || ref.Item.Title != "Oldest" || ref.Item.State != "closed" {
			t.Errorf("lookup = %+v, %v, %v", ref, ok, err)
		}
		if got := h.requestsSince(n); !slices.Equal(got, []string{"/repositories/5/issues/1"}) {
			t.Errorf("requests = %v", got)
		}
	})
}

func TestLookupRefused(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.gh.put(appID, seven()...)
	h.gh.add(6, "example-org/other")
	s := h.set.Current()
	s.Repositories = append(s.Repositories, Repository{Repo: "example-org/other", Match: MatchOff})
	h.set.Set(s)
	for _, tt := range []struct {
		name, repo string
		number     int
	}{
		{"never checked", appRepo, 9},
		{"not configured", "example-org/unknown", 9},
		{"number out of range", appRepo, 1 << 31},
		{"number zero", appRepo, 0},
	} {
		if _, ok, err := h.m.Lookup(h.ctx, tt.repo, tt.number); ok || err != nil {
			t.Errorf("%s: %v, %v", tt.name, ok, err)
		}
	}
	h.run(0)
	h.gh.mu.Lock()
	h.gh.repos[6].private = true
	h.gh.mu.Unlock()
	h.run(checkEvery)
	if r := h.row("example-org/other"); r.State != statePrivate {
		t.Fatalf("other = %+v", r)
	}
	n := len(h.gh.requests())
	if _, ok, err := h.m.Lookup(h.ctx, "example-org/other", 9); ok || err != nil || len(h.requestsSince(n)) != 0 {
		t.Errorf("rows not in use: %v, %v, requests %v", ok, err, h.requestsSince(n))
	}
	noToken := New(Deps{
		Settings: h.set, Pool: h.pool, GuildID: testGuild, Client: h.c, Issues: extissues.New(), Would: &shadowlogtest.Log{},
		Now: h.clk.Now, Log: h.m.log,
	})
	if _, ok, err := noToken.Lookup(h.ctx, appRepo, 9); ok || err != nil || len(h.requestsSince(n)) != 0 {
		t.Errorf("no token: %v, %v, requests %v", ok, err, h.requestsSince(n))
	}
}

func TestLookupGivesUpOn429(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.synced()
	var limited atomic.Int32
	h.setHook(func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.Contains(r.URL.Path, "/issues/") {
			return false
		}
		limited.Add(1)
		w.Header().Set("Retry-After", "600")
		w.WriteHeader(http.StatusTooManyRequests)
		return true
	})
	start := h.clk.Now()
	if _, ok, err := h.m.Lookup(h.ctx, appRepo, 9); ok || err != nil {
		t.Errorf("lookup = %v, %v", ok, err)
	}
	// In the window GitHub asked for, the next gives up without a request.
	if _, ok, err := h.m.Lookup(h.ctx, appRepo, 10); ok || err != nil || limited.Load() != 1 {
		t.Errorf("lookup in the window = %v, %v, %d requests", ok, err, limited.Load())
	}
	if !h.clk.Now().Equal(start) {
		t.Errorf("clock moved")
	}
	got := h.m.Health(h.ctx)
	if healthtest.Figure(&got, "Lookups without answer") != "2" {
		t.Errorf("health = %+v", got)
	}
	// Never the repository's backoff.
	if r := h.row(appRepo); r.Failures != 0 || r.NextAt != nil {
		t.Errorf("row = %+v", r)
	}
}

func TestLookupPerMinute(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.synced()
	n := len(h.gh.requests())
	for i := range liveLimit + 1 {
		if _, ok, err := h.m.Lookup(h.ctx, appRepo, 100+i); ok || err != nil {
			t.Fatalf("lookup %d = %v, %v", i, ok, err)
		}
	}
	if got := h.requestsSince(n); len(got) != liveLimit {
		t.Errorf("%d requests, want %d", len(got), liveLimit)
	}
	if got := h.m.live.givenUpCount(); got != 1 {
		t.Errorf("given up %d", got)
	}
	h.clk.Advance(liveWindow)
	n = len(h.gh.requests())
	if _, _, err := h.m.Lookup(h.ctx, appRepo, 200); err != nil || len(h.requestsSince(n)) != 1 {
		t.Errorf("a minute later: %v, requests %v", err, h.requestsSince(n))
	}
}

func TestLookupNegativeCache(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.synced()
	h.gh.setFail("/repositories/5/issues/10", http.StatusGone)
	h.gh.setFail("/repositories/5/issues/11", http.StatusMovedPermanently)
	n := len(h.gh.requests())
	for _, number := range []int{9, 10, 11} {
		if _, ok, err := h.m.Lookup(h.ctx, appRepo, number); ok || err != nil {
			t.Errorf("lookup %d = %v, %v", number, ok, err)
		}
	}
	if got := h.requestsSince(n); len(got) != 3 {
		t.Fatalf("requests = %v", got)
	}
	n = len(h.gh.requests())
	h.clk.Advance(negDuration - time.Second)
	for _, number := range []int{9, 10, 11} {
		_, _, _ = h.m.Lookup(h.ctx, appRepo, number)
	}
	if got := h.requestsSince(n); len(got) != 0 {
		t.Errorf("cached numbers requested: %v", got)
	}
	if got := h.m.live.givenUpCount(); got != 0 {
		t.Errorf("absent numbers counted as given up: %d", got)
	}
	h.clk.Advance(time.Second)
	if _, _, err := h.m.Lookup(h.ctx, appRepo, 9); err != nil || len(h.requestsSince(n)) != 1 {
		t.Errorf("after 10 minutes: %v, requests %v", err, h.requestsSince(n))
	}
}

func TestNegativeCacheBound(t *testing.T) {
	t.Parallel()
	l := newLookups()
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	key := func(n int) refKey { return refKey{repo: appRepo, number: n} }
	for i := range negSize {
		l.absent(key(i), now)
	}
	// 0 used again: 1 is now the least recently used, and goes first.
	if !l.isAbsent(key(0), now) {
		t.Fatal("cached entry not found")
	}
	l.absent(key(negSize), now)
	if len(l.neg) != negSize || l.order.Len() != negSize {
		t.Errorf("%d entries, %d in order, want %d", len(l.neg), l.order.Len(), negSize)
	}
	if _, ok := l.neg[key(1)]; ok {
		t.Errorf("least recently used entry kept")
	}
	for _, n := range []int{0, 2, negSize} {
		if _, ok := l.neg[key(n)]; !ok {
			t.Errorf("entry %d dropped", n)
		}
	}
}

func TestSyncTokenRejected(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.synced()
	var rejecting atomic.Bool
	rejecting.Store(true)
	var seen atomic.Int32
	h.setHook(func(w http.ResponseWriter, _ *http.Request) bool {
		if !rejecting.Load() {
			return false
		}
		seen.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
		return true
	})
	h.gh.put(appID, ghItem{number: 8, title: "New", updated: at(8)})
	h.run(pollEvery)
	if seen.Load() != 1 {
		t.Fatalf("%d requests, want the one refused", seen.Load())
	}
	got := h.m.Health(h.ctx)
	if got.Worst() != core.StateDegraded || healthtest.Problems(&got) != "GitHub token rejected. Set a new GITHUB_TOKEN" {
		t.Errorf("health = %+v", got)
	}
	if r := h.row(appRepo); r.Failures != 0 || r.NextAt != nil {
		t.Errorf("a 401 counted against the repository: %+v", r)
	}
	// Syncs and live lookups stop; reads go on.
	h.run(pollEvery)
	h.run(checkEvery / 2)
	if _, ok, err := h.m.Lookup(h.ctx, appRepo, 9); ok || err != nil {
		t.Errorf("live lookup = %v, %v", ok, err)
	}
	if ref, ok, err := h.m.Lookup(h.ctx, appRepo, 3); !ok || err != nil || ref.Item.Number != 3 {
		t.Errorf("indexed item = %+v, %v, %v", ref, ok, err)
	}
	if ref, ok, err := h.ref(appRepo, 7); !ok || err != nil || ref.Item.Number != 7 {
		t.Errorf("stored item = %+v, %v, %v", ref, ok, err)
	}
	// The run 2 minutes in found no probe due; the one 12 hours in sent it, refused.
	if seen.Load() != 2 {
		t.Errorf("%d requests while rejected, want the first and one probe", seen.Load())
	}
	// A refused probe re-arms for 15 minutes.
	h.run(githubapi.ProbeEvery - time.Second)
	if seen.Load() != 2 {
		t.Errorf("probed again before 15 minutes: %d requests", seen.Load())
	}
	h.run(time.Second)
	if seen.Load() != 3 {
		t.Errorf("%d requests, want the second probe", seen.Load())
	}
	n := len(h.gh.requests())
	rejecting.Store(false)
	h.run(githubapi.ProbeEvery - time.Second)
	if got := h.requestsSince(n); len(got) != 0 {
		t.Errorf("requested before the probe was due: %v", got)
	}
	h.run(time.Second)
	reqs := h.requestsSince(n)
	if len(reqs) < 2 || reqs[0] != "/rate_limit" {
		t.Fatalf("requests after the probe = %v", reqs)
	}
	// Resumed where it left off: the poll from since, no backfill.
	if slices.ContainsFunc(reqs, func(u string) bool { return strings.Contains(u, "direction=desc") }) {
		t.Errorf("backfilled after the probe: %v", reqs)
	}
	if !slices.Contains(h.numbers(appRepo), 8) {
		t.Errorf("items after the probe = %v", h.numbers(appRepo))
	}
	if got := h.m.Health(h.ctx); got.Worst() != core.StateOK {
		t.Errorf("health after the probe = %+v", got)
	}
}

func TestSyncTokenRejectedByLookup(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.synced()
	h.setHook(func(w http.ResponseWriter, _ *http.Request) bool {
		w.WriteHeader(http.StatusUnauthorized)
		return true
	})
	if _, ok, err := h.m.Lookup(h.ctx, appRepo, 9); ok || err != nil {
		t.Errorf("lookup = %v, %v", ok, err)
	}
	if !h.c.TokenRejected() {
		t.Errorf("a 401 to a live lookup left the token accepted")
	}
	if got := h.m.live.givenUpCount(); got != 0 {
		t.Errorf("given up %d", got)
	}
}

func TestRenameInPlace(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.synced()
	h.gh.rename(appID, "Example-Org/App-Two")
	// Past the daily check and the daily resync, so neither is due when the key changes.
	h.run(checkEvery + resyncJitter)
	if r := h.row(appRepo); r.State != stateRenamed {
		t.Fatalf("row = %+v", r)
	}
	if _, err := h.m.pool.Exec(h.ctx, `INSERT INTO github_hint_threads (guild_id, thread_id, pkg, hinted_at, message_id, repo)
		VALUES ($1, 1, 'org.example.a', now(), 2, $2)`, testGuild, appRepo); err != nil {
		t.Fatal(err)
	}
	before := h.row(appRepo)
	s := h.set.Current()
	s.Repositories = []Repository{{Repo: "example-org/app-two", Match: MatchOn, FormFields: "Extension name"}}
	h.set.Set(s)
	n := len(h.gh.requests())
	h.run(syncEvery)
	// The new key's check, and nothing for its items.
	if got := h.requestsSince(n); !slices.Equal(got, []string{"/repos/example-org/app-two"}) {
		t.Errorf("requests after the rename = %v", got)
	}
	if n := h.count(`SELECT count(*) FROM github_repos WHERE repo = $1`, appRepo); n != 0 {
		t.Errorf("old key kept")
	}
	r := h.row("example-org/app-two")
	if r.State != stateOK || r.RepoID != appID || r.FullName != "Example-Org/App-Two" || !r.Since.Equal(*before.Since) ||
		r.ResyncedAt == nil || !r.CheckedAt.Equal(h.clk.Now()) {
		t.Errorf("row = %+v", r)
	}
	if got := h.items("example-org/app-two"); got != 7 {
		t.Errorf("%d items under the new key", got)
	}
	if got := h.str(`SELECT repo FROM github_hint_threads`); got != "example-org/app-two" {
		t.Errorf("hint row repo = %s", got)
	}
	if got := h.m.Health(h.ctx); got.Worst() != core.StateOK {
		t.Errorf("health = %+v", got)
	}
	// Syncing goes on from since.
	h.gh.put(appID, ghItem{number: 8, title: "New", updated: at(8)})
	h.run(pollEvery)
	if got := h.items("example-org/app-two"); got != 8 {
		t.Errorf("%d items after the poll", got)
	}
}

func TestRenameInPlaceOnlyRenamed(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.synced()
	// An ok repository replaced by another key: a removal and an addition.
	h.gh.add(6, "example-org/app-two")
	s := h.set.Current()
	s.Repositories = []Repository{{Repo: "example-org/app-two", Match: MatchOn}}
	h.set.Set(s)
	h.run(syncEvery)
	if n := h.count(`SELECT count(*) FROM github_repos WHERE repo = $1`, appRepo); n != 0 || h.items(appRepo) != 0 {
		t.Errorf("old key kept: %d rows, %d items", n, h.items(appRepo))
	}
	if r := h.row("example-org/app-two"); r.RepoID != 6 {
		t.Errorf("row = %+v", r)
	}
}

// A live lookup behind a sync request in flight gives up at its own limit (5 s, shortened here)
// while that request is still held: it never waits for the sync job.
func TestLookupBudget(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.synced()
	h.m.lookupTimeout = 50 * time.Millisecond
	release := make(chan struct{})
	inFlight := make(chan struct{})
	var once sync.Once
	h.setHook(func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Query().Get("state") != "all" {
			return false
		}
		once.Do(func() { close(inFlight) })
		select {
		case <-release:
		case <-r.Context().Done():
		}
		w.WriteHeader(http.StatusServiceUnavailable)
		return true
	})
	h.clk.Advance(pollEvery)
	done := make(chan error, 1)
	go func() { done <- h.m.sync(h.ctx) }()
	<-inFlight
	_, ok, err := h.m.Lookup(h.ctx, appRepo, 9)
	close(release)
	if serr := <-done; serr != nil {
		t.Fatal(serr)
	}
	if ok || err != nil {
		t.Errorf("lookup = %v, %v", ok, err)
	}
	if got := h.m.live.givenUpCount(); got != 1 {
		t.Errorf("given up %d", got)
	}
}

// A resync page that keeps failing backs off, 2 min × 2^(n−1) up to an hour, though the poll
// keeps succeeding in between.
func TestResyncBacksOff(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.synced()
	h.formFields("Source")
	h.setHook(func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Query().Get("state") != "open" || r.URL.Query().Get("page") != "2" {
			return false
		}
		w.WriteHeader(http.StatusServiceUnavailable)
		return true
	})
	n := len(h.gh.requests())
	for range 6 * 60 {
		h.run(time.Minute)
	}
	starts := 0
	for _, u := range resyncs(h.requestsSince(n)) {
		if !paged(u) {
			starts++
		}
	}
	// 2, 4, 8, 16, 32, then hourly: about 10 tries in 6 hours, ±10 %.
	if starts < 8 || starts > 12 {
		t.Errorf("%d resync starts in 6 hours", starts)
	}
	h.m.mu.Lock()
	f := h.m.resyncFails[appRepo]
	h.m.mu.Unlock()
	if f.n != starts {
		t.Errorf("resync failures %d, starts %d", f.n, starts)
	}
	if r := h.row(appRepo); r.Failures != 0 || r.FormFields != "Extension name" {
		t.Errorf("row = %+v", r)
	}
}

// A confirmation failing for its item is skipped: the resync completes and isn't run again.
func TestResyncConfirmationSkipped(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.synced()
	h.gh.drop(appID, 3, 4)
	h.gh.setFail("/repositories/5/issues/3", http.StatusInternalServerError)
	n := len(h.gh.requests())
	h.run(resyncEvery + resyncJitter)
	if got := singles(h.requestsSince(n)); !slices.Equal(got, []string{"/repositories/5/issues/3", "/repositories/5/issues/4", "/repositories/5/issues/4"}) {
		t.Errorf("confirmations = %v", got)
	}
	if got := h.numbers(appRepo); !slices.Equal(got, []int{1, 2, 3, 5, 6, 7}) {
		t.Errorf("items = %v, want 3 kept and 4 deleted", got)
	}
	if r := h.row(appRepo); !r.ResyncedAt.Equal(h.clk.Now()) {
		t.Errorf("resync not completed: %+v", r)
	}
	n = len(h.gh.requests())
	h.run(time.Hour)
	if got := resyncs(h.requestsSince(n)); len(got) != 0 {
		t.Errorf("resynced again: %v", got)
	}
}

// A confirmation's 404 when the repository itself went away: the check runs before anything is
// deleted, and the rows stay.
func TestResyncRepositoryGoneBeforeConfirmations(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.synced()
	h.gh.drop(appID, 3)
	h.m.maxConfirms = 0
	h.run(resyncEvery + resyncJitter)
	if run := h.m.resyncs[appRepo]; run == nil || !slices.Equal(run.confirm, []int{3}) {
		t.Fatalf("resync = %+v", run)
	}
	h.gh.remove(appID)
	h.m.maxConfirms = maxConfirms
	h.run(syncEvery)
	if r := h.row(appRepo); r.State != stateNotFound {
		t.Errorf("row = %+v", r)
	}
	if got := h.items(appRepo); got != 7 {
		t.Errorf("%d items, want all kept", got)
	}
}

func TestResyncCapConfirmsNothing(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.synced()
	h.m.maxPages = 2
	h.gh.drop(appID, 1)
	n := len(h.gh.requests())
	h.run(resyncEvery + resyncJitter)
	reqs := h.requestsSince(n)
	if got := resyncs(reqs); len(got) != 2 {
		t.Errorf("resync pages = %v", got)
	}
	if got := singles(reqs); len(got) != 0 {
		t.Errorf("confirmations after the cap = %v", got)
	}
	if r := h.row(appRepo); !r.ResyncedAt.Equal(h.clk.Now()) || h.items(appRepo) != 7 {
		t.Errorf("row = %+v, %d items", r, h.items(appRepo))
	}
}

func TestResyncConfirmationMoved(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.synced()
	h.gh.drop(appID, 3)
	h.gh.setFail("/repositories/5/issues/3", http.StatusMovedPermanently)
	n := len(h.gh.requests())
	h.run(resyncEvery + resyncJitter)
	if got := singles(h.requestsSince(n)); !slices.Equal(got, []string{"/repositories/5/issues/3"}) {
		t.Errorf("confirmations = %v", got)
	}
	if slices.Contains(h.numbers(appRepo), 3) {
		t.Errorf("transferred item kept")
	}
}

// A rejected token or the run's budget running out mid-confirmation keeps the resync: the next
// run goes on with the confirmations, without listing again.
func TestResyncConfirmationInterrupted(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		cut  func(h *syncHarness)
		next time.Duration
	}{
		{"token rejected", func(h *syncHarness) {
			var once atomic.Bool
			h.setHook(func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path != "/repositories/5/issues/3" || !once.CompareAndSwap(false, true) {
					return false
				}
				w.WriteHeader(http.StatusUnauthorized)
				return true
			})
		}, githubapi.ProbeEvery},
		{"budget", func(h *syncHarness) {
			h.cutAt(func(r *http.Request) bool { return r.URL.Path == "/repositories/5/issues/3" })
		}, syncEvery},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newSyncHarness(t)
			h.synced()
			h.gh.edit(appID, func(r *ghRepo) { r.items[3].state = "closed" })
			tt.cut(h)
			h.run(resyncEvery + resyncJitter)
			if run := h.m.resyncs[appRepo]; run == nil || !slices.Equal(run.confirm, []int{3}) {
				t.Fatalf("resync = %+v", run)
			}
			n := len(h.gh.requests())
			h.run(tt.next)
			reqs := h.requestsSince(n)
			if got := resyncs(reqs); len(got) != 0 {
				t.Errorf("listed again: %v", got)
			}
			if got := singles(reqs); !slices.Equal(got, []string{"/repositories/5/issues/3"}) {
				t.Errorf("confirmations = %v", got)
			}
			if r := h.row(appRepo); !r.ResyncedAt.Equal(h.clk.Now()) || h.str(`SELECT state FROM github_items WHERE number = 3`) != "closed" {
				t.Errorf("row = %+v", r)
			}
		})
	}
}

func TestLookupMidBackfill(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.gh.put(appID, seven()...)
	h.stopAfter(1)
	h.run(0)
	if r := h.row(appRepo); !r.backfilling() || slices.Contains(h.numbers(appRepo), 1) {
		t.Fatalf("row = %+v, items %v", r, h.numbers(appRepo))
	}
	n := len(h.gh.requests())
	ref, ok, err := h.m.Lookup(h.ctx, appRepo, 1)
	if err != nil || !ok || ref.Item.Number != 1 {
		t.Errorf("lookup = %+v, %v, %v", ref, ok, err)
	}
	if got := h.requestsSince(n); !slices.Equal(got, []string{"/repositories/5/issues/1"}) {
		t.Errorf("requests = %v", got)
	}
}

// The lookup's own limit running out is a give-up; the caller's context ending isn't.
func TestLookupContexts(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.synced()
	cancelled, cancel := context.WithCancel(h.ctx)
	cancel()
	if _, ok, err := h.m.Lookup(cancelled, appRepo, 9); ok || err != nil {
		t.Errorf("cancelled lookup = %v, %v", ok, err)
	}
	if got := h.m.live.givenUpCount(); got != 0 {
		t.Errorf("a cancelled caller counted as given up: %d", got)
	}
	h.m.lookupTimeout = time.Nanosecond
	if _, ok, err := h.m.Lookup(h.ctx, appRepo, 9); ok || err != nil {
		t.Errorf("timed-out lookup = %v, %v", ok, err)
	}
	if got := h.m.live.givenUpCount(); got != 1 {
		t.Errorf("given up %d", got)
	}
}

// Upserts never move an item back to an older update, and write nothing for a repository whose
// ID is no longer the stored one.
func TestUpsertGuards(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.synced()
	item := func(title string, updated time.Time) []storedItem {
		return []storedItem{{Number: 1, Title: title, State: "open", Labels: []string{}, Created: at(0), Updated: updated}}
	}
	title := func() string { return h.str(`SELECT title FROM github_items WHERE number = 1`) }
	if _, err := upsertItems(h.ctx, h.pool, testGuild, appRepo, appID, item("Older", at(0))); err != nil || title() != "Issue A" {
		t.Errorf("older update: %v, title %q", err, title())
	}
	if _, err := upsertItems(h.ctx, h.pool, testGuild, appRepo, appID, item("Same time", at(1))); err != nil || title() != "Same time" {
		t.Errorf("equal update: %v, title %q", err, title())
	}
	if _, err := upsertItems(h.ctx, h.pool, testGuild, appRepo, 99, item("Other repository", at(50))); err != nil || title() != "Same time" {
		t.Errorf("another repository ID: %v, title %q", err, title())
	}
	if _, err := upsertItems(h.ctx, h.pool, testGuild, appRepo, appID, item("Newer", at(50))); err != nil || title() != "Newer" {
		t.Errorf("newer update: %v, title %q", err, title())
	}
}

// The new key already stored, or the old key still configured: no rename in place.
func TestRenameInPlaceNot(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		repos []string
	}{
		{"new key already stored", []string{"example-org/app-two"}},
		{"old key still configured", []string{appRepo, "example-org/app-two"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newSyncHarness(t)
			h.synced()
			h.gh.rename(appID, "Example-Org/App-Two")
			h.run(checkEvery + resyncJitter)
			if r := h.row(appRepo); r.State != stateRenamed {
				t.Fatalf("row = %+v", r)
			}
			s := h.set.Current()
			if tt.name == "new key already stored" {
				// Both configured for a run: the new key gets its own row.
				s.Repositories = []Repository{{Repo: appRepo, Match: MatchOn}, {Repo: "example-org/app-two", Match: MatchOn}}
				h.set.Set(s)
				h.run(syncEvery)
				if _, err := h.m.pool.Exec(h.ctx, `INSERT INTO github_hint_threads (guild_id, thread_id, pkg, hinted_at, message_id, repo)
					VALUES ($1, 1, 'p', now(), 2, $2)`, testGuild, "example-org/app-two"); err != nil {
					t.Fatal(err)
				}
			}
			s.Repositories = nil
			for _, r := range tt.repos {
				s.Repositories = append(s.Repositories, Repository{Repo: r, Match: MatchOn})
			}
			h.set.Set(s)
			h.run(syncEvery)
			stored := h.count(`SELECT count(*) FROM github_repos WHERE repo = $1`, appRepo)
			if tt.name == "new key already stored" {
				if stored != 0 || h.items(appRepo) != 0 || h.count(`SELECT count(*) FROM github_hint_threads`) != 1 {
					t.Errorf("old key: %d rows, %d items; hint rows %d", stored, h.items(appRepo), h.count(`SELECT count(*) FROM github_hint_threads`))
				}
				return
			}
			if stored != 1 || h.items(appRepo) != 7 {
				t.Errorf("old key: %d rows, %d items", stored, h.items(appRepo))
			}
			if r := h.row("example-org/app-two"); r.State == stateRenamed {
				t.Errorf("new key = %+v", r)
			}
		})
	}
}

// A removed repository's resync failures go with it: re-added, it resyncs right after its
// backfill, not after the old backoff.
func TestResyncFailureForgotten(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.synced()
	h.formFields("Source")
	h.setHook(func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Query().Get("state") != "open" || r.URL.Query().Get("page") != "2" {
			return false
		}
		w.WriteHeader(http.StatusServiceUnavailable)
		return true
	})
	// Failures at about 0, 2, 6, 14 and 30 minutes, each wait jittered ±10 %: run until the fifth,
	// so the next try is about half an hour away whatever the jitter.
	for i := 0; h.resyncFailures(appRepo) < 5; i++ {
		if i == 60 {
			t.Fatalf("%d resync failures after an hour", h.resyncFailures(appRepo))
		}
		h.run(time.Minute)
	}
	if next := h.m.resyncNext(appRepo); !next.After(h.clk.Now().Add(5 * time.Minute)) {
		t.Fatalf("resync next try %v, want a long backoff", next)
	}
	s := h.set.Current()
	h.set.Set(Settings{Search: s.Search, Hints: s.Hints})
	h.run(syncEvery)
	if !h.m.resyncNext(appRepo).IsZero() {
		t.Errorf("resync failure kept after the removal")
	}
	h.setHook(nil)
	h.set.Set(s)
	h.run(syncEvery) // check and backfill
	if got := h.m.Health(h.ctx); healthtest.Figure(&got, "Full check error") != "" {
		t.Errorf("health = %+v", got)
	}
	n := len(h.gh.requests())
	h.run(syncEvery)
	if got := resyncs(h.requestsSince(n)); len(got) != 4 {
		t.Errorf("resync after the re-add = %v", got)
	}
	if r := h.row(appRepo); r.FormFields != "Source" {
		t.Errorf("row = %+v", r)
	}
}

// Confirmations failing for their items maxSkips times in a row read as GitHub failing: the
// resync backs off with the rest kept.
func TestResyncSkipsBackOff(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.synced()
	h.gh.drop(appID, 1, 2, 3, 4, 5, 6)
	for n := 1; n <= 6; n++ {
		h.gh.setFail("/repositories/5/issues/"+strconv.Itoa(n), http.StatusInternalServerError)
	}
	n := len(h.gh.requests())
	h.run(resyncEvery + resyncJitter)
	if got := singles(h.requestsSince(n)); len(got) != maxSkips {
		t.Errorf("confirmations = %v", got)
	}
	if run := h.m.resyncs[appRepo]; run == nil || !slices.Equal(run.confirm, []int{6}) || h.m.resyncNext(appRepo).IsZero() {
		t.Errorf("resync = %+v, next %v", run, h.m.resyncNext(appRepo))
	}
}

func TestHealthResyncStale(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	checked := now.Add(-time.Hour)
	confs := []Repository{{Repo: appRepo, Match: MatchOn}}
	rows := []repoRow{{Repo: appRepo, FullName: "example-org/app", State: stateOK, CheckedAt: &checked}}
	for _, tt := range []struct {
		name  string
		since time.Duration
		state core.State
	}{{"an hour", time.Hour, core.StateOK}, {"over a day", 25 * time.Hour, core.StateDegraded}} {
		fails := map[string]resyncFail{appRepo: {n: 3, reason: "HTTP 503", next: now.Add(time.Hour), since: now.Add(-tt.since)}}
		var got core.Health
		reposHealth(&got, confs, &indexState{rows: rows, resyncs: fails}, now)
		if got.Worst() != tt.state || healthtest.Figure(&got, "Full check failures in a row") != "3" ||
			healthtest.Figure(&got, "Full check next try") != "2026-12-12T13:00:00Z" {
			t.Errorf("%s: health = %+v", tt.name, got)
		}
		if tt.state == core.StateDegraded && healthtest.Problems(&got) != "example-org/app: Full check failing: Server error (HTTP 503)" {
			t.Errorf("%s: detail = %q", tt.name, healthtest.Problems(&got))
		}
	}
}

// Concurrent lookups of one number send one request; when the leader's caller goes away, one
// waiter takes over and the rest wait for it.
func TestLookupDedupe(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.synced()
	h.gh.put(appID, ghItem{number: 9, title: "Newer", updated: at(9)})
	const waiters = 7
	round1, round2 := make(chan struct{}), make(chan struct{})
	var joins atomic.Int32
	h.m.live.joined = func() {
		switch joins.Add(1) {
		case waiters:
			close(round1)
		case 2*waiters - 1:
			close(round2)
		}
	}
	first := make(chan struct{})
	var sent atomic.Int32
	h.setHook(func(_ http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/repositories/5/issues/9" {
			return false
		}
		switch sent.Add(1) {
		case 1: // the leader's: held until its caller goes away
			close(first)
			<-r.Context().Done()
			return true
		case 2: // the new leader's: answered once the others wait on it
			<-round2
		}
		return false
	})
	leaderCtx, cancel := context.WithCancel(h.ctx)
	leader := make(chan bool, 1)
	go func() {
		_, ok, _ := h.m.Lookup(leaderCtx, appRepo, 9)
		leader <- ok
	}()
	<-first
	type res struct {
		ref Ref
		ok  bool
		err error
	}
	results := make(chan res, waiters)
	for range waiters {
		go func() {
			ref, ok, err := h.m.Lookup(h.ctx, appRepo, 9)
			results <- res{ref, ok, err}
		}()
	}
	<-round1
	cancel()
	if <-leader {
		t.Errorf("the cancelled leader found the item")
	}
	for range waiters {
		if r := <-results; !r.ok || r.err != nil || r.ref.Item.Title != "Newer" {
			t.Errorf("waiter = %+v", r)
		}
	}
	if got := sent.Load(); got != 2 {
		t.Errorf("%d requests, want the leader's and its successor's", got)
	}
	if got := h.m.live.givenUpCount(); got != 0 {
		t.Errorf("given up %d", got)
	}
}

// resyncFailures is how many times in a row repo's open resync failed.
func (h *syncHarness) resyncFailures(repo string) int {
	h.m.mu.Lock()
	defer h.m.mu.Unlock()
	return h.m.resyncFails[repo].n
}
