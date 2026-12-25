package github

import (
	"context"
	"errors"
	"hash/fnv"
	"log/slog"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/githubapi"
)

// resyncRun is an open resync in progress (ADR 0011 §5.4). It lives in memory across runs, not
// across a restart or a failure, either of which starts it over: form_fields is recorded only
// when a resync completes, so an interrupted one runs again.
type resyncRun struct {
	started  time.Time // its first page's request: items updated since aren't confirmed
	fields   string    // the record's form_fields its pages are parsed with
	next     string    // the next page; "" before the first
	pages    int
	seen     []int // numbers listed
	listed   bool  // every page listed, or the cap reached
	capped   bool  // stopped at maxPages with pages left: nothing is confirmed
	confirm  []int // numbers left to confirm
	verified int   // the run (Module.runs) whose issues list showed a confirmation's 404 is the item's
	deleted  int   // confirmations that deleted an item
	skipped  int   // confirmations that failed for their item, left to the next resync
	skipRun  int   // confirmations skipped in a row
}

// maxSkips is the confirmations skipped in a row after which the resync backs off: that many
// items failing on their own reads as GitHub failing.
const maxSkips = 5

// resyncFail is a repository's open resync failing: n in a row, the last reason, the next try.
type resyncFail struct {
	n      int
	reason string
	next   time.Time
	since  time.Time // the first failure in a row
}

// resyncDue reports whether t's open resync has work at now: one in progress, or, once
// backfilled with rows in use, none complete yet, a form_fields change since the last, or a day
// (± an hour) since it.
func (m *Module) resyncDue(t target, now time.Time) bool {
	r := t.row
	switch {
	case !r.inUse() || r.backfilling() || now.Before(m.resyncNext(r.Repo)):
		return false
	case m.resyncs[r.Repo] != nil:
		run := m.resyncs[r.Repo]
		return !run.listed || len(run.confirm) == 0 || m.confirms < m.maxConfirms
	case r.ResyncedAt == nil || r.FormFields != t.conf.FormFields:
		return true
	}
	return !now.Before(r.ResyncedAt.Add(resyncEvery + resyncOffset(r.Repo, *r.ResyncedAt)))
}

// resyncNext is when repo's failing open resync may try again; zero when it isn't failing.
func (m *Module) resyncNext(repo string) time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.resyncFails[repo].next
}

// resyncOffset is repo's jitter for the resync after one completed at done: within ±resyncJitter,
// fixed by its inputs, so a restart keeps the schedule without storing it.
func resyncOffset(repo string, done time.Time) time.Duration {
	h := fnv.New64a()
	_, _ = h.Write([]byte(repo + "\x00" + strconv.FormatInt(done.Unix(), 10))) // a hash.Hash never fails
	span := uint64(2*resyncJitter) + 1
	return time.Duration(h.Sum64()%span) - resyncJitter
}

// resync makes one step of t's open resync, which resyncDue says has work: a page of
// state=open, every page upserted, then one confirmation of an open item it didn't list (at
// most maxConfirms a run for the module). It completes when nothing is left to confirm.
func (m *Module) resync(ctx, budget context.Context, t target, checked map[string]bool) (bool, error) {
	run := m.resyncs[t.row.Repo]
	if run == nil {
		run = &resyncRun{started: m.now(), fields: t.conf.FormFields}
		m.resyncs[t.row.Repo] = run
	}
	if !run.listed {
		return m.resyncPage(ctx, budget, t, run, checked)
	}
	if len(run.confirm) == 0 {
		return false, m.resynced(ctx, t.row, run)
	}
	if m.confirms >= m.maxConfirms {
		return false, nil
	}
	return m.confirm(ctx, budget, t, run, checked)
}

// resyncPage lists one page of the open resync and upserts its items. After the last page (or
// at the cap) the open items it didn't list become the confirmations.
func (m *Module) resyncPage(ctx, budget context.Context, t target, run *resyncRun, checked map[string]bool) (bool, error) {
	r := t.row
	before := *r
	u := run.next
	if u == "" {
		u = m.client.IssuesURL(r.RepoID, url.Values{"state": {"open"}, "per_page": {strconv.Itoa(m.perPage)}})
	}
	page, _, err := m.list(ctx, budget, r, u, "")
	now := m.now()
	if err != nil {
		return m.resyncListFailed(ctx, budget, r, err, checked)
	}
	items := m.stored(page.Items, (&Repository{FormFields: run.fields}).Labels())
	logListed := m.listed(r, now)
	if ok, serr := m.store(ctx, r, &before, items, *r != before, now); !ok {
		if serr != nil {
			return false, serr
		}
		m.resyncFailed(ctx, r, r.LastError, false)
		return false, nil
	}
	logListed(ctx)
	for i := range items {
		run.seen = append(run.seen, items[i].Number)
	}
	run.pages++
	switch {
	case page.Next == "":
		run.listed = true
	case run.pages >= m.maxPages:
		run.listed, run.capped = true, true
		m.log.InfoContext(ctx, "open resync capped", slog.String("repo", r.Repo), slog.Int("pages", run.pages))
	default:
		run.next = page.Next
		return true, nil
	}
	if !run.capped {
		if run.confirm, err = m.unlisted(ctx, r.Repo, run); err != nil {
			return false, err
		}
	}
	run.seen = nil
	return true, nil
}

// resyncListFailed handles a failed list request of the open resync (a page, or the check a
// confirmation's 404 asks for): the run's budget, GitHub's limit or a rejected token end the run
// with the resync kept; a 404, 410 or unfollowed 301 is the repository's (its state, or a
// check); anything else is the resync's failure, with its own backoff, and it starts over.
func (m *Module) resyncListFailed(ctx, budget context.Context, r *repoRow, err error, checked map[string]bool) (bool, error) {
	var se *githubapi.StatusError
	var me *githubapi.MovedError
	switch {
	case stopped(budget, err) || errors.Is(err, githubapi.ErrTokenRejected):
		return false, m.failed(ctx, budget, r, err, m.now())
	case errors.As(err, &se) && (se.Code == 404 || se.Code == 410), errors.As(err, &me):
		delete(m.resyncs, r.Repo)
		return m.listFailed(ctx, budget, r, err, m.now(), checked)
	}
	m.resyncFailed(ctx, r, err.Error(), false)
	return false, nil
}

// resyncFailed records a failure of r's open resync, apart from the repository's own failures:
// the poll's successes don't clear it, so a resync that keeps failing backs off (§4's 2 min ×
// 2^(n−1), at most 1 h) instead of starting over every poll. keep keeps the run in progress to
// go on after the wait (confirmations); otherwise it starts over.
func (m *Module) resyncFailed(ctx context.Context, r *repoRow, reason string, keep bool) {
	if !keep {
		delete(m.resyncs, r.Repo)
	}
	reason = discordfmt.Truncate(reason, maxLastError)
	m.mu.Lock()
	f := m.resyncFails[r.Repo]
	first := f.n == 0 || failureKind(reason) != failureKind(f.reason)
	if f.n == 0 {
		f.since = m.now()
	}
	f.n++
	f.reason, f.next = reason, *after(m.now(), backoff(f.n))
	m.resyncFails[r.Repo] = f
	m.mu.Unlock()
	if first {
		m.log.WarnContext(ctx, "open resync failing", slog.String("repo", r.Repo), slog.String("err", reason),
			slog.Int("failures", f.n))
	}
}

// unlisted are the items stored as open, not updated since run started, that run didn't list:
// deleted, transferred, or closed and missed.
func (m *Module) unlisted(ctx context.Context, repo string, run *resyncRun) ([]int, error) {
	open, err := staleOpenItems(ctx, m.pool, m.guild, repo, run.started)
	if err != nil {
		return nil, err
	}
	slices.Sort(run.seen)
	return slices.DeleteFunc(open, func(n int) bool {
		_, found := slices.BinarySearch(run.seen, n)
		return found
	}), nil
}

// confirmResult is what a confirmation's answer does.
type confirmResult int

const (
	confirmUpsert  confirmResult = iota // 200: closed in between, or missed by the list
	confirmVerify                       // a first 404 or 410 this run: the issues list decides first
	confirmDelete                       // gone
	confirmStop                         // the run ends, the resync kept: the budget, a limit, the token
	confirmBackoff                      // not the item's failure: the resync waits, kept
	confirmSkip                         // the item's own failure: left to the next resync
)

// confirmOutcome classifies a confirmation's err; verified reports whether this run's issues
// list already showed the repository is there.
func confirmOutcome(budget context.Context, err error, verified bool) confirmResult {
	var se *githubapi.StatusError
	var me *githubapi.MovedError
	gone := errors.As(err, &se) && (se.Code == 404 || se.Code == 410)
	switch {
	case err == nil:
		return confirmUpsert
	case gone && !verified:
		return confirmVerify
	case gone, errors.As(err, &me):
		return confirmDelete
	case stopped(budget, err), errors.Is(err, githubapi.ErrTokenRejected):
		return confirmStop
	case errors.Is(err, githubapi.ErrConnect), errors.Is(err, githubapi.ErrTimeout), errors.Is(err, githubapi.ErrURL):
		return confirmBackoff
	}
	return confirmSkip
}

// confirm requests GET …/issues/{n} for the next number run didn't list: a 200 upserts it
// (closed in between, or missed by the list); a 301 deletes it; a 404 or 410 deletes it once
// the repository's issues list answered this run, since the repository itself gone or its issues
// disabled answer the same. A failure of the item's own (a 5xx, a bad body) skips it until the
// next resync; a lost connection or a timeout waits out the resync's backoff with the run kept.
func (m *Module) confirm(ctx, budget context.Context, t target, run *resyncRun, checked map[string]bool) (bool, error) {
	r := t.row
	n := run.confirm[0]
	m.confirms++
	it, err := m.client.Issue(budget, githubapi.Sync, r.RepoID, n)
	now := m.now()
	outcome := confirmOutcome(budget, err, run.verified == m.runs)
	switch outcome {
	case confirmUpsert:
		before := *r
		items := m.stored([]githubapi.Item{it}, (&Repository{FormFields: run.fields}).Labels())
		if ok, serr := m.store(ctx, r, &before, items, false, now); !ok {
			if serr != nil {
				return false, serr
			}
			m.resyncFailed(ctx, r, r.LastError, false)
			return false, nil
		}
	case confirmVerify:
		return m.verify(ctx, budget, r, run, checked)
	case confirmDelete:
		if derr := deleteItem(ctx, m.pool, m.guild, r.Repo, n); derr != nil {
			return false, derr
		}
		m.openChanged.Store(true) // stored as open: StaleOpenItems
		run.deleted++
	case confirmStop:
		return false, m.failed(ctx, budget, r, err, now)
	case confirmBackoff:
		m.resyncFailed(ctx, r, err.Error(), true)
		return false, nil
	case confirmSkip:
		run.skipped++
		run.skipRun++
	}
	if outcome != confirmSkip {
		run.skipRun = 0
	}
	run.confirm = run.confirm[1:]
	if len(run.confirm) == 0 {
		return false, m.resynced(ctx, r, run)
	}
	if run.skipRun >= maxSkips {
		run.skipRun = 0
		m.resyncFailed(ctx, r, err.Error(), true)
		return false, nil
	}
	return m.confirms < m.maxConfirms, nil
}

// verify lists one open item of r before a confirmation's 404 or 410 deletes anything: a 200
// shows the repository and its issues are there, so the item alone is gone (the confirmation is
// asked again); a 404 asks for the check, a 410 is issues_disabled, and the rows stay.
func (m *Module) verify(ctx, budget context.Context, r *repoRow, run *resyncRun, checked map[string]bool) (bool, error) {
	u := m.client.IssuesURL(r.RepoID, url.Values{"state": {"open"}, "per_page": {"1"}})
	if _, err := m.client.Issues(budget, u, ""); err != nil {
		var se *githubapi.StatusError
		var me *githubapi.MovedError
		switch {
		case stopped(budget, err) || errors.Is(err, githubapi.ErrTokenRejected):
			return false, m.failed(ctx, budget, r, err, m.now())
		case errors.As(err, &se) && (se.Code == 404 || se.Code == 410), errors.As(err, &me):
			return m.listFailed(ctx, budget, r, err, m.now(), checked)
		}
		m.resyncFailed(ctx, r, err.Error(), true)
		return false, nil
	}
	run.verified = m.runs
	return true, nil
}

// resynced completes run: the record's form_fields it parsed with and the time are stored, so
// the next resync is a day away unless form_fields changes again.
func (m *Module) resynced(ctx context.Context, r *repoRow, run *resyncRun) error {
	now := m.now()
	r.FormFields, r.ResyncedAt = run.fields, &now
	delete(m.resyncs, r.Repo)
	if err := updateRepo(ctx, m.pool, m.guild, r); err != nil {
		return err
	}
	m.log.InfoContext(ctx, "open resync done", slog.String("repo", r.Repo), slog.Int("pages", run.pages),
		slog.Int("deleted", run.deleted), slog.Int("skipped", run.skipped), slog.Bool("capped", run.capped))
	m.mu.Lock()
	f := m.resyncFails[r.Repo]
	delete(m.resyncFails, r.Repo)
	m.mu.Unlock()
	if f.n > 0 {
		m.log.InfoContext(ctx, "open resync recovered", slog.String("repo", r.Repo), slog.Int("failures", f.n))
	}
	return nil
}
