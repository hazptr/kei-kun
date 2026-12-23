package github

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordfmt"
)

// The index's schedule (ADR 0011 §5, §11).
const (
	syncEvery    = 30 * time.Second // how often the sync job runs
	runBudget    = 60 * time.Second // requests per run; what is left waits for the next run
	pollEvery    = 2 * time.Minute  // the incremental poll of a backfilled repository
	checkEvery   = 24 * time.Hour   // the check of a repository in ok or renamed
	recheckEvery = time.Hour        // the check of a repository in any other state
	keepFor      = 7 * 24 * time.Hour
	perPage      = 100
	maxPages     = 500 // the backfill's cap: 50 000 items
	minPerPage   = 10  // the smallest page a page over 16 MiB is asked for again with
	backoffBase  = 2 * time.Minute
	maxBackoff   = time.Hour
	jitter       = 0.1 // ± share of a backoff
	hintTTL      = 90 * 24 * time.Hour
	purgeEvery   = 24 * time.Hour
	maxLastError = 200            // runes of last_error
	resyncEvery  = 24 * time.Hour // the open resync, ± resyncJitter
	resyncJitter = time.Hour
	maxConfirms  = 100              // an open resync's confirmations per run, for the module
	probeEvery   = 15 * time.Minute // the token probe while the token is rejected
)

// errStop ends a run without counting anything against a repository: the run's budget or the
// job's context ran out, GitHub asked to wait (the client holds every request until then), or
// a request timed out behind a live lookup.
var errStop = errors.New("sync run stopped")

// pollMark is the in-memory part of a repository's incremental poll: none of it needs to survive
// a restart, which just polls at once, and keeping it out of the row lets a 304 write nothing.
type pollMark struct {
	due    time.Time // the next poll; zero: due now
	next   string    // a rel="next" link being followed through equal updated_at; "" none
	polled time.Time // the last poll that reached its end, for health
}

// target is a repository a run works on: its row and its settings record.
type target struct {
	row  *repoRow
	conf Repository
}

// sync is one run of the sync job: the stored repositories made the settings', the 7-day rule
// applied, then due repositories worked on round robin from settings order, one request each in
// turn, until the run's budget is spent or none has work left; then the daily hint purge. Only
// the database's errors are returned; a repository's failure is its row's state.
func (m *Module) sync(ctx context.Context) error {
	s := m.settings.Current()
	confs := configured(&s)
	keys := make([]string, len(confs))
	for i := range confs {
		keys[i] = confs[i].Repo
	}
	var gone []string
	var renamed map[string]string
	var rows []repoRow
	err := db.InTx(ctx, m.pool, func(tx pgx.Tx) error {
		var err error
		gone, renamed, rows, err = syncRepos(ctx, tx, m.guild, keys, m.now())
		return err
	})
	if err != nil {
		return err
	}
	for old, key := range renamed {
		m.log.InfoContext(ctx, "repository renamed in place", slog.String("repo", old), slog.String("to", key))
		m.rekey(old, key)
	}
	for _, r := range gone {
		m.log.InfoContext(ctx, "repository removed", slog.String("repo", r))
		m.forget(r)
	}
	if rows == nil {
		if rows, err = listRepos(ctx, m.pool, m.guild); err != nil {
			return err
		}
	}
	byRepo := make(map[string]*repoRow, len(rows))
	for i := range rows {
		byRepo[rows[i].Repo] = &rows[i]
	}
	targets := make([]target, 0, len(confs))
	for _, c := range confs {
		if r := byRepo[c.Repo]; r != nil {
			if err := m.expire(ctx, r); err != nil {
				return err
			}
			targets = append(targets, target{row: r, conf: c})
		}
	}
	if m.tokenOK(ctx) {
		if err := m.work(ctx, targets); err != nil {
			return err
		}
	}
	if ctx.Err() == nil { // not stopping
		return m.purge(ctx)
	}
	return nil
}

// configured are the settings' repositories in order; Validate keeps every key valid, lower case
// and unique, and a repeated one is skipped.
func configured(s *Settings) []Repository {
	out := make([]Repository, 0, len(s.Repositories))
	seen := make(map[string]bool, len(s.Repositories))
	for _, r := range s.Repositories {
		if !seen[r.Repo] {
			seen[r.Repo] = true
			out = append(out, r)
		}
	}
	return out
}

// work gives each due repository one step in turn, starting one further along settings order
// each run, until the run's budget is spent or no repository has work left.
func (m *Module) work(ctx context.Context, targets []target) error {
	if len(targets) == 0 {
		return nil
	}
	budget, cancel := m.budget(ctx)
	defer cancel()
	start := m.start % len(targets)
	m.start++
	m.runs++
	m.confirms = 0
	active := append(append([]target(nil), targets[start:]...), targets[:start]...)
	checked := make(map[string]bool, len(targets))
	for len(active) > 0 {
		next := active[:0]
		for _, t := range active {
			more, err := m.step(ctx, budget, t, checked)
			if errors.Is(err, errStop) {
				return nil
			}
			if err != nil {
				return err
			}
			if more {
				next = append(next, t)
			}
		}
		active = next
	}
	return nil
}

// step makes at most one request for t: its check when due, else a backfill page, else an
// incremental poll page when due. more reports whether t has another request to make this run.
// checked holds the repositories checked this run.
func (m *Module) step(ctx, budget context.Context, t target, checked map[string]bool) (more bool, err error) {
	now := m.now()
	r := t.row
	switch {
	case r.NextAt != nil && r.NextAt.After(now):
		return false, nil // backing off
	case checkDue(r, now):
		return m.check(ctx, budget, r, checked)
	case r.State == stateIssuesDisabled && checked[r.Repo]:
		// Checked this run: the issues list says whether issues are back.
	case r.State != stateOK && r.State != stateRenamed:
		return false, nil
	}
	if r.backfilling() {
		return m.backfill(ctx, budget, t, checked)
	}
	if m.pollDue(r.Repo, now) {
		more, err := m.poll(ctx, budget, t, checked)
		if err != nil {
			return false, err
		}
		return more || m.resyncDue(t, m.now()), nil
	}
	if m.resyncDue(t, now) {
		return m.resync(ctx, budget, t, checked)
	}
	return false, nil
}

// pollDue reports whether repo's incremental poll is due at now, or is following a rel="next"
// link.
func (m *Module) pollDue(repo string, now time.Time) bool {
	mark := m.mark(repo)
	return mark.next != "" || !now.Before(mark.due)
}

// checkDue reports whether r's check is due: never checked (or a check asked for), daily in ok
// or renamed, hourly in any other state.
func checkDue(r *repoRow, now time.Time) bool {
	if r.CheckedAt == nil {
		return true
	}
	every := checkEvery
	if r.State.failing() {
		every = recheckEvery
	}
	return now.Sub(*r.CheckedAt) >= every
}

// check requests GET /repos/{repo} and sets r's state from the outcome (ADR 0011 §5.1).
func (m *Module) check(ctx, budget context.Context, r *repoRow, checked map[string]bool) (bool, error) {
	got, err := m.client.Repo(budget, r.Repo, r.RepoID)
	now := m.now()
	if err != nil {
		var se *StatusError
		var me *MovedError
		switch {
		case errors.As(err, &se) && se.Code == 404:
			return false, m.checked(ctx, r, stateNotFound, now, checked)
		case errors.As(err, &me):
			return false, m.checked(ctx, r, stateMoved, now, checked)
		}
		return false, m.failed(ctx, budget, r, err, now)
	}
	if got.Private {
		return false, m.dropAll(ctx, r, statePrivate, now, checked)
	}
	if r.RepoID != 0 && got.ID != r.RepoID {
		// Another repository under the name: the stored rows are the old one's.
		r.RepoID, r.FullName = got.ID, got.FullName
		return true, m.dropAll(ctx, r, nameState(r), now, checked)
	}
	r.RepoID, r.FullName = got.ID, got.FullName
	state := nameState(r)
	if r.State == stateIssuesDisabled {
		state = stateIssuesDisabled // the issues list decides, right after this check
	}
	return true, m.checked(ctx, r, state, now, checked)
}

// nameState is ok when the repository's full_name is its configured key, renamed otherwise.
func nameState(r *repoRow) repoState {
	if r.FullName != "" && !strings.EqualFold(r.FullName, r.Repo) {
		return stateRenamed
	}
	return stateOK
}

// checked stores a check's outcome: state, the check's time, the failures cleared.
func (m *Module) checked(ctx context.Context, r *repoRow, state repoState, now time.Time, checked map[string]bool) error {
	checked[r.Repo] = true
	r.CheckedAt = &now
	m.setState(ctx, r, state, now)
	m.recovered(ctx, r)
	return updateRepo(ctx, m.pool, m.guild, r)
}

// dropAll stores a check whose outcome drops the repository's rows (private, or another
// repository under the name).
func (m *Module) dropAll(ctx context.Context, r *repoRow, state repoState, now time.Time, checked map[string]bool) error {
	checked[r.Repo] = true
	r.CheckedAt = &now
	m.setState(ctx, r, state, now)
	m.recovered(ctx, r)
	return m.dropIndex(ctx, r)
}

// expire applies the 7-day rule: a repository in not_found, issues_disabled or moved for 7 days
// loses its items, hint rows and sync progress, so a return after that backfills.
func (m *Module) expire(ctx context.Context, r *repoRow) error {
	kept := r.State == stateNotFound || r.State == stateIssuesDisabled || r.State == stateMoved
	if !kept || r.StateSince == nil || r.Since == nil ||
		m.now().Sub(*r.StateSince) < keepFor {
		return nil
	}
	return m.dropIndex(ctx, r)
}

// dropIndex deletes r's items, the hint rows of its issues, their mentions and fixes, and resets its sync progress,
// storing r with them in one transaction.
func (m *Module) dropIndex(ctx context.Context, r *repoRow) error {
	r.resetSync()
	m.forget(r.Repo)
	var n int64
	err := db.InTx(ctx, m.pool, func(tx pgx.Tx) error {
		var err error
		if n, err = dropRows(ctx, tx, m.guild, r.Repo); err != nil {
			return err
		}
		if _, err = dropFixes(ctx, tx, m.guild, r.Repo); err != nil {
			return err
		}
		return updateRepo(ctx, tx, m.guild, r)
	})
	if err != nil {
		return err
	}
	if n > 0 {
		m.openChanged.Store(true)
		m.log.InfoContext(ctx, "repository rows dropped", slog.String("repo", r.Repo), slog.String("state", string(r.State)),
			slog.Int64("items", n))
	}
	return nil
}

// backfill requests one backfill page (§5.2): newest updated first, following the stored cursor,
// at most maxPages pages. The first page's highest updated_at becomes since. A cursor GitHub
// refuses restarts the backfill from page 1 once, then ends it as capped.
func (m *Module) backfill(ctx, budget context.Context, t target, checked map[string]bool) (bool, error) {
	r := t.row
	before := *r
	u := r.Cursor
	if u == "" {
		var err error
		if u, err = m.issuesURL(r, m.listQuery("desc", nil)); err != nil {
			return false, m.failed(ctx, budget, r, err, m.now())
		}
	}
	page, _, err := m.list(ctx, budget, r, u, "")
	now := m.now()
	if err != nil {
		if budget.Err() == nil && refusedCursor(err, r, checked) {
			return m.restartBackfill(ctx, r, err, now)
		}
		return m.listFailed(ctx, budget, r, err, now, checked)
	}
	items := m.stored(page.Items, t.conf.Labels())
	if r.Since == nil {
		since := time.Unix(0, 0).UTC() // an empty repository: everything from now on is new
		for i := range items {
			if items[i].Updated.After(since) {
				since = items[i].Updated
			}
		}
		r.Since = &since
	}
	r.Pages++
	switch {
	case page.Next == "":
		r.Cursor, r.Restarted = "", false
	case r.Pages >= m.maxPages:
		r.Cursor, r.Capped, r.Restarted = "", true, false
		m.log.InfoContext(ctx, "backfill capped", slog.String("repo", r.Repo), slog.Int("pages", r.Pages))
	default:
		r.Cursor = page.Next
	}
	logListed := m.listed(r, now)
	ok, err := m.store(ctx, r, &before, items, true, now)
	if ok {
		logListed(ctx)
	}
	return ok && r.backfilling(), err
}

// refusedCursor reports whether err is GitHub refusing the backfill's paging rather than the
// repository failing: a rel="next" link the client refused, or a 400 or 422 to a stored cursor,
// or a 404 to one after this run's check found the repository.
func refusedCursor(err error, r *repoRow, checked map[string]bool) bool {
	if errors.Is(err, ErrNext) {
		return true
	}
	var se *StatusError
	if r.Cursor == "" || !errors.As(err, &se) {
		return false
	}
	return se.Code == 400 || se.Code == 422 || se.Code == 404 && checked[r.Repo]
}

// restartBackfill handles a refused cursor (err): the first time, the backfill starts over from
// page 1 (since and the stored items kept); with the marker already set, it ends as capped, so
// the incremental poll runs. A backfill that never listed a page has no since to poll from: it
// stays, and the refusal is an ordinary failure with its backoff. more reports whether the
// repository has another request to make this run.
func (m *Module) restartBackfill(ctx context.Context, r *repoRow, err error, now time.Time) (bool, error) {
	switch {
	case !r.Restarted:
		m.log.InfoContext(ctx, "backfill restarted", slog.String("repo", r.Repo), slog.Int("pages", r.Pages))
		r.Cursor, r.Pages, r.Restarted = "", 0, true
	case r.Since == nil:
		return false, m.record(ctx, r, err.Error(), now)
	default:
		m.log.WarnContext(ctx, "backfill ended early", slog.String("repo", r.Repo), slog.Int("pages", r.Pages))
		r.Cursor, r.Capped, r.Restarted = "", true, false
	}
	return true, updateRepo(ctx, m.pool, m.guild, r)
}

// poll requests one page of the incremental poll (§5.3), which pollDue says is due: keyset
// paging on since, the first page conditional on its stored ETag, rel="next" followed while a
// full page ends on the since it was asked with.
func (m *Module) poll(ctx, budget context.Context, t target, checked map[string]bool) (bool, error) {
	r := t.row
	mark := m.mark(r.Repo)
	now := m.now()
	before := *r
	since := *r.Since
	first := mark.next == ""
	u, etag := mark.next, ""
	if first {
		var err error
		if u, err = m.issuesURL(r, m.listQuery("asc", &since)); err != nil {
			return false, m.failed(ctx, budget, r, err, now)
		}
		etag = r.ETag
	}
	page, size, err := m.list(ctx, budget, r, u, etag)
	now = m.now()
	if err != nil {
		m.setMark(r.Repo, func(p *pollMark) { p.next = "" })
		return m.listFailed(ctx, budget, r, err, now, checked)
	}
	if page.NotModified {
		m.pollDone(r.Repo, now)
		return false, m.listedOnly(ctx, r, &before, now)
	}
	items := m.stored(page.Items, t.conf.Labels())
	more, next := advance(r, &page, since, first, size)
	logListed := m.listed(r, now)
	if ok, err := m.store(ctx, r, &before, items, *r != before, now); !ok {
		return false, err
	}
	logListed(ctx)
	if more {
		m.setMark(r.Repo, func(p *pollMark) { p.next = next })
	} else {
		m.pollDone(r.Repo, now)
	}
	return more, nil
}

// advance moves r's since to the last item of page, an incremental page of at most size items
// asked with since (and conditional when first). more reports whether the poll goes on: next is
// the rel="next" link to follow through a burst of one updated_at, "" to ask again from the new
// since. A full page ending on since without a next link ends the poll. The page's ETag is kept
// only for a first page that is also the last with since unchanged: any other ETag would let a
// later 304 hide pages after the first.
func advance(r *repoRow, page *Page, since time.Time, first bool, size int) (more bool, next string) {
	n := len(page.Items)
	full := n >= size
	switch {
	case full && page.Items[n-1].Updated.Equal(since):
		if page.Next != "" {
			more, next = true, page.Next // a burst of one updated_at: page through it
		}
	case full:
		more = true // ask again from the new since
	}
	if n > 0 && page.Items[n-1].Updated.After(since) {
		last := page.Items[n-1].Updated
		r.Since = &last
	}
	r.ETag = ""
	if first && !full && r.Since.Equal(since) {
		r.ETag = page.ETag
	}
	return more, next
}

// issuesURL is the URL of r's issues list with q: by the stored repository ID once the check
// stored one, by name before (§4).
func (m *Module) issuesURL(r *repoRow, q url.Values) (string, error) {
	if r.RepoID > 0 {
		return m.client.IDIssuesURL(r.RepoID, q)
	}
	return m.client.IssuesURL(r.Repo, q)
}

// list requests one issues page at u, conditional on etag. A page over 16 MiB is asked for again
// with per_page halved, down to minPerPage, before it counts as a failure. size is the per_page
// of the page returned.
func (m *Module) list(ctx, budget context.Context, r *repoRow, u, etag string) (Page, int, error) {
	size := perPageOf(u, m.perPage)
	for {
		page, err := m.client.Issues(budget, u, etag, r.RepoID)
		if !errors.Is(err, ErrTooLarge) || size <= m.minPerPage {
			return page, size, err
		}
		size = max(size/2, m.minPerPage)
		m.log.InfoContext(ctx, "page too large", slog.String("repo", r.Repo), slog.Int("per_page", size))
		u, etag = withPerPage(u, size), ""
	}
}

// perPageOf is u's per_page, def when it has none.
func perPageOf(u string, def int) int {
	p, err := url.Parse(u)
	if err != nil {
		return def
	}
	n, err := strconv.Atoi(p.Query().Get("per_page"))
	if err != nil || n <= 0 {
		return def
	}
	return n
}

// withPerPage is u with per_page set to n; u itself when it doesn't parse (the client refuses it).
func withPerPage(u string, n int) string {
	p, err := url.Parse(u)
	if err != nil {
		return u
	}
	q := p.Query()
	q.Set("per_page", strconv.Itoa(n))
	p.RawQuery = q.Encode()
	return p.String()
}

// listQuery is the issues list's query: every state, by update in direction, a page of perPage,
// from since when set.
func (m *Module) listQuery(direction string, since *time.Time) url.Values {
	q := url.Values{
		"state": {"all"}, "sort": {"updated"}, "direction": {direction}, "per_page": {strconv.Itoa(m.perPage)},
	}
	if since != nil {
		q.Set("since", since.UTC().Format(time.RFC3339))
	}
	return q
}

// stored are page items as stored, form fields parsed with labels, one per number (the latest
// updated, a page listing one twice); items the table can't hold are left out.
func (m *Module) stored(items []Item, labels []string) []storedItem {
	out := make([]storedItem, 0, len(items))
	at := make(map[int]int, len(items))
	for i := range items {
		s, ok := toStored(&items[i], labels)
		if !ok {
			continue
		}
		if j, seen := at[s.Number]; seen {
			if !s.Updated.Before(out[j].Updated) {
				out[j] = s
			}
			continue
		}
		at[s.Number] = len(out)
		out = append(out, s)
	}
	return out
}

// listed records a successful issues list in r: issues are enabled again and the failures
// cleared. It returns the logging of those changes, for once r is stored: a page the database
// then refuses is a failure, not a recovery.
func (m *Module) listed(r *repoRow, now time.Time) func(ctx context.Context) {
	var state repoState
	if r.State == stateIssuesDisabled {
		state = nameState(r)
		r.State, r.StateSince = state, &now
	}
	failures := r.Failures
	r.Failures, r.LastError, r.NextAt = 0, "", nil
	return func(ctx context.Context) {
		if state != "" {
			m.log.InfoContext(ctx, "repository state", slog.String("repo", r.Repo), slog.String("state", string(state)))
		}
		if failures > 0 {
			m.log.InfoContext(ctx, "repository recovered", slog.String("repo", r.Repo), slog.Int("failures", failures))
		}
	}
}

// listedOnly records a 304: the row is written only when that changed it (a recovery), so a
// quiet poll writes nothing.
func (m *Module) listedOnly(ctx context.Context, r, before *repoRow, now time.Time) error {
	logListed := m.listed(r, now)
	if *r == *before {
		return nil
	}
	if err := updateRepo(ctx, m.pool, m.guild, r); err != nil {
		return err
	}
	logListed(ctx)
	return nil
}

// store writes a page's items and, when row is set, r, in one transaction; ok reports whether
// they were written. A page the database refuses for its data (SQLSTATE classes 21 to 23) is the
// repository's failure, r restored to before with the failure recorded, so other repositories
// go on.
func (m *Module) store(ctx context.Context, r, before *repoRow, items []storedItem, row bool, now time.Time) (bool, error) {
	if len(items) == 0 && !row {
		return true, nil
	}
	var changed bool
	err := db.InTx(ctx, m.pool, func(tx pgx.Tx) error {
		var err error
		if changed, err = upsertItems(ctx, tx, m.guild, r.Repo, r.RepoID, items); err != nil {
			return err
		}
		if !row {
			return nil
		}
		return updateRepo(ctx, tx, m.guild, r)
	})
	if err == nil {
		if changed {
			m.openChanged.Store(true)
		}
		return true, nil
	}
	code, ok := dataError(err)
	if !ok {
		return false, err
	}
	*r = *before
	m.setMark(r.Repo, func(p *pollMark) { p.next = "" })
	return false, m.record(ctx, r, unstorableReason+": SQLSTATE "+code, now)
}

// unstorableReason starts the failure of a page the database refused.
const unstorableReason = "Not storable"

// dataError reports whether err is Postgres refusing what was stored (SQLSTATE class 21
// cardinality, 22 data, 23 integrity), with its code.
func dataError(err error) (string, bool) {
	pe, ok := errors.AsType[*pgconn.PgError](err)
	if !ok || len(pe.Code) < 2 {
		return "", false
	}
	switch pe.Code[:2] {
	case "21", "22", "23":
		return pe.Code, true
	}
	return "", false
}

// listFailed handles a failed issues list: 410 is issues_disabled; a 404 or an unfollowed 301
// asks for the check (once a run), which tells not found, private and moved apart; anything else
// is a failure.
func (m *Module) listFailed(ctx, budget context.Context, r *repoRow, err error, now time.Time,
	checked map[string]bool,
) (bool, error) {
	var se *StatusError
	var me *MovedError
	switch {
	case errors.As(err, &se) && se.Code == 410:
		m.setState(ctx, r, stateIssuesDisabled, now)
		m.recovered(ctx, r)
		m.forget(r.Repo)
		return false, updateRepo(ctx, m.pool, m.guild, r)
	case (errors.As(err, &se) && se.Code == 404 || errors.As(err, &me)) && !checked[r.Repo]:
		r.CheckedAt = nil
		return true, nil
	}
	return false, m.failed(ctx, budget, r, err, now)
}

// setState moves r to state, logging the change.
func (m *Module) setState(ctx context.Context, r *repoRow, state repoState, now time.Time) {
	if r.State == state && r.StateSince != nil {
		return
	}
	if r.State != state {
		m.log.InfoContext(ctx, "repository state", slog.String("repo", r.Repo), slog.String("state", string(state)))
	}
	r.State, r.StateSince = state, &now
}

// failed records a failed request (§4): the backoff, logged on the first failure and when the
// kind of failure changes. A request cut by the run's budget or the job's context, GitHub's
// rate limit or a timeout behind a live lookup is no failure of the repository: errStop. Nor is
// a 401: the token is rejected, which stops every sync (§3).
func (m *Module) failed(ctx, budget context.Context, r *repoRow, err error, now time.Time) error {
	if errors.Is(err, ErrTokenRejected) {
		m.reject(ctx)
		return errStop
	}
	if stopped(budget, err) {
		return errStop
	}
	return m.record(ctx, r, err.Error(), now)
}

// stopped reports whether err ends the run rather than failing its repository: the run's budget
// or the job's context ran out, GitHub's rate limit or a reserve holds requests, or a request
// timed out waiting behind a live lookup.
func stopped(budget context.Context, err error) bool {
	var rl *RateLimitError
	return budget.Err() != nil || errors.As(err, &rl) || errors.Is(err, ErrQueued)
}

// record stores a failure of r with reason and its backoff.
func (m *Module) record(ctx context.Context, r *repoRow, reason string, now time.Time) error {
	reason = discordfmt.Truncate(reason, maxLastError)
	if r.Failures == 0 || failureKind(reason) != failureKind(r.LastError) {
		m.log.WarnContext(ctx, "repository failing", slog.String("repo", r.Repo), slog.String("err", reason),
			slog.Int("failures", r.Failures+1))
	}
	r.Failures++
	r.LastError = reason
	r.NextAt = after(now, backoff(r.Failures))
	m.setMark(r.Repo, func(p *pollMark) { p.next = "" })
	return updateRepo(ctx, m.pool, m.guild, r)
}

// failureKind is a failure reason without its details: the text before the first colon.
func failureKind(reason string) string {
	kind, _, _ := strings.Cut(reason, ":")
	return kind
}

// recovered clears r's failures, logging the recovery.
func (m *Module) recovered(ctx context.Context, r *repoRow) {
	if r.Failures > 0 {
		m.log.InfoContext(ctx, "repository recovered", slog.String("repo", r.Repo), slog.Int("failures", r.Failures))
	}
	r.Failures, r.LastError, r.NextAt = 0, "", nil
}

// backoff is the wait after the n-th failure in a row: 2 min × 2^(n−1), capped at an hour.
func backoff(n int) time.Duration {
	d := backoffBase
	for i := 1; i < n && d < maxBackoff; i++ {
		d *= 2
	}
	return min(d, maxBackoff)
}

// after is now plus d with ±10 % jitter.
func after(now time.Time, d time.Duration) *time.Time {
	t := now.Add(time.Duration(float64(d) * (1 - jitter + 2*jitter*rand.Float64()))) //nolint:gosec // jitter, not a secret
	return &t
}

// purge deletes hint and dismissal rows older than 90 days, once a day.
func (m *Module) purge(ctx context.Context) error {
	now := m.now()
	if now.Sub(m.purged) < purgeEvery {
		return nil
	}
	if err := purgeHints(ctx, m.pool, m.guild, now.Add(-hintTTL)); err != nil {
		return err
	}
	m.purged = now
	return nil
}

// mark is repo's poll mark.
func (m *Module) mark(repo string) pollMark {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.polls[repo]
}

// setMark changes repo's poll mark with fn.
func (m *Module) setMark(repo string, fn func(*pollMark)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.polls[repo]
	fn(&p)
	m.polls[repo] = p
}

// pollDone ends repo's poll at now: the next is due pollEvery later.
func (m *Module) pollDone(repo string, now time.Time) {
	m.setMark(repo, func(p *pollMark) { *p = pollMark{due: now.Add(pollEvery), polled: now} })
}

// forget drops repo's poll mark, its open resync in progress and its resync failures: its next
// poll, if any, starts afresh, and so does its resync, at once.
func (m *Module) forget(repo string) {
	delete(m.resyncs, repo)
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.polls, repo)
	delete(m.resyncFails, repo)
}

// rekey moves the in-memory state of a repository renamed in place from its old key to key.
func (m *Module) rekey(old, key string) {
	if run := m.resyncs[old]; run != nil {
		m.resyncs[key] = run
		delete(m.resyncs, old)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if p, ok := m.polls[old]; ok {
		m.polls[key] = p
		delete(m.polls, old)
	}
	if f, ok := m.resyncFails[old]; ok {
		m.resyncFails[key] = f
		delete(m.resyncFails, old)
	}
}
