package extrepos

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/extmatch"
)

// Polling (ADR 0010 §4) and storage (§6) constants.
const (
	pollEvery     = 30 * time.Second // how often the poll job runs
	fetchBudget   = 90 * time.Second // fetching per run; what is left waits for the next run
	maxBackoff    = time.Hour        // the failure backoff's cap, or the interval when longer
	jitter        = 0.1              // ± share of a wait
	tombstoneTTL  = 365 * 24 * time.Hour
	sentPostTTL   = 30 * 24 * time.Hour // a sent outbox row is kept this long (§7)
	unsentPostTTL = 7 * 24 * time.Hour  // an unsent one is dropped past this (§10)
	droppedFor    = time.Hour           // health is Degraded this long after a drop
	purgeEvery    = 24 * time.Hour
	maxLastError  = 200 // runes of last_error
	degradedAfter = 3   // failures in a row before a server or connection failure degrades health
	badPercent    = 10  // bad entries over this share of the index degrade health
	maxFieldValue = 1024
	maxRepoName   = 100
	// hostStatsRoom is what /status adds after the module's fields: the host counters' line at
	// its longest (seven counters of 19 digits, " · " between them) and its line break.
	hostStatsRoom = 220
)

// errBudget is the run's fetch budget, or the job's context, ending during a fetch: not the
// repository's failure.
var errBudget = errors.New("fetch budget spent")

// fetcher fetches an index (Fetcher).
type fetcher interface {
	Fetch(ctx context.Context, rawURL string, v Validators) (Fetched, error)
}

// IssueFinder finds the open issues that name an extension (ADR 0011 §8, §10): the GitHub
// module, which main passes when it is built. /ext passes the extension's pkg alone: the
// module's map is keyed by pkg. ok is false when it has nothing to search.
type IssueFinder interface {
	OpenIssues(ctx context.Context, e extmatch.Extension) (extmatch.Issues, bool, error)
}

// Module polls the repositories of its settings, stores their indexes, writes one outbox row
// per changed index and sends the outbox (ADR 0010).
type Module struct {
	settings core.Source[Settings]
	pool     *pgxpool.Pool
	guild    snowflake.ID
	fetch    fetcher
	rest     poster
	chans    channelCache
	issues   IssueFinder // nil without the GitHub module
	now      func() time.Time
	log      *slog.Logger
	// budget is a run's fetching context: ctx bounded by fetchBudget.
	budget func(ctx context.Context) (context.Context, context.CancelFunc)
	// sendBudget is a run's sending context: ctx bounded by sendBudget.
	sendBudget func(ctx context.Context) (context.Context, context.CancelFunc)
	// callCtx is one message's context: the run's sending context bounded by sendTimeout.
	callCtx func(ctx context.Context) (context.Context, context.CancelFunc)
	// purged is the last purge; read and written by the poll job only.
	purged time.Time
	// dropped is the last drop of unsent posts, for health; nil before any.
	dropped atomic.Pointer[dropMark]
	// shows is /ext's channel limit on public answers.
	shows showLimit
}

// dropMark is a purge that dropped unsent posts.
type dropMark struct {
	at    time.Time
	posts int
}

var (
	_ core.Worker       = (*Module)(nil)
	_ core.Reporter     = (*Module)(nil)
	_ core.Permissioned = (*Module)(nil)
)

// New returns the module for guild. f fetches indexes (NewFetcher); r sends posts and chans
// finds channels (the client's REST API and caches); issues finds /ext's open issues, nil
// without the GitHub module (an untyped nil: a nil pointer in the interface would be called);
// now is the clock.
func New(settings core.Source[Settings], pool *pgxpool.Pool, guild snowflake.ID, f fetcher, r poster,
	chans channelCache, issues IssueFinder, now func() time.Time, log *slog.Logger,
) *Module {
	return &Module{
		settings: settings, pool: pool, guild: guild, fetch: f, rest: r, chans: chans, issues: issues, now: now,
		budget: func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(ctx, fetchBudget)
		},
		sendBudget: func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(ctx, sendBudget)
		},
		callCtx: func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(ctx, sendTimeout)
		},
		log: log.With(slog.String("module", "extrepos")),
	}
}

// Name implements core.Module.
func (*Module) Name() string { return "extrepos" }

// IssueFinder is the finder /ext asks for open issues, as New was given it: nil without one.
// main's wiring is checked through it.
func (m *Module) IssueFinder() IssueFinder { return m.issues }

// Jobs implements core.Worker: the poll every 30 s.
func (m *Module) Jobs() []core.Job {
	return []core.Job{core.Every("poll", func() time.Duration { return pollEvery }, m.poll)}
}

// repo is a repository of the settings, its URL normalised.
type repo struct {
	url  string
	conf Repository
}

// repositories are the settings' repositories in order, by normalised URL. Validate keeps every
// URL valid and unique; one that isn't is skipped.
func repositories(s *Settings) []repo {
	out := make([]repo, 0, len(s.Repositories))
	seen := make(map[string]bool, len(s.Repositories))
	for _, r := range s.Repositories {
		u, ok := normaliseURL(r.URL)
		if ok && !seen[u] {
			seen[u] = true
			out = append(out, repo{url: u, conf: r})
		}
	}
	return out
}

// poll is one run: the repositories brought in line with the settings, the outbox sent, then
// each due repository fetched in settings order until the fetch budget is spent, then the search
// columns of packages stored without them filled (fillSearch), then the daily purge. Only the
// database's errors are returned; a repository's or a post's failure is its state, and so is a
// data error (SQLSTATE class 22) storing what a repository served.
func (m *Module) poll(ctx context.Context) error {
	s := m.settings.Current()
	repos := repositories(&s)
	urls := make([]string, len(repos))
	for i := range repos {
		urls[i] = repos[i].url
	}
	gone, err := syncFeeds(ctx, m.pool, m.guild, urls)
	if err != nil {
		return err
	}
	for _, u := range gone {
		m.log.InfoContext(ctx, "repository removed", slog.String("url", u))
	}
	feeds, err := listFeeds(ctx, m.pool, m.guild)
	if err != nil {
		return err
	}
	byURL := make(map[string]*feed, len(feeds))
	for i := range feeds {
		byURL[feeds[i].URL] = &feeds[i]
	}
	if err := m.send(ctx, &s, repos, byURL); err != nil {
		return err // after the job's context ended too: the host ignores it then
	}
	if err := m.fetchDue(ctx, repos, byURL, s.Interval); err != nil {
		return err
	}
	if ctx.Err() == nil { // not stopping
		if err := m.fillSearch(ctx); err != nil {
			return err
		}
		return m.purge(ctx)
	}
	return nil
}

// fetchDue fetches each due repository in settings order until the fetch budget is spent.
func (m *Module) fetchDue(ctx context.Context, repos []repo, byURL map[string]*feed, interval time.Duration) error {
	budget, cancel := m.budget(ctx)
	defer cancel()
	for i := range repos {
		f := byURL[repos[i].url]
		if f == nil || f.NextAt != nil && f.NextAt.After(m.now()) {
			continue
		}
		read := *f
		err := m.check(ctx, budget, repos[i], f, interval)
		if errors.Is(err, errBudget) {
			return nil
		}
		if code, ok := dataError(err); ok {
			// Nothing of the check was stored: its failure is recorded on the row as read.
			*f = read
			m.failed(ctx, f, failure{reason: unstorableReason + ": SQLSTATE " + code}, interval, m.now())
			err = updateFeed(ctx, m.pool, m.guild, f)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// check fetches one repository and stores the outcome. Fetching runs under budget; storing
// under ctx, so a fetch cut by the budget stores nothing and counts nothing against the
// repository.
func (m *Module) check(ctx, budget context.Context, r repo, f *feed, interval time.Duration) error {
	got, err := m.fetch.Fetch(budget, r.url, f.Validators)
	now := m.now()
	if err != nil {
		if budget.Err() != nil {
			return errBudget
		}
		var se *StatusError
		status, wait := 0, time.Duration(0)
		if errors.As(err, &se) {
			status, wait = se.Code, se.RetryAfter
		}
		m.failed(ctx, f, failure{reason: err.Error(), status: status, wait: wait}, interval, now)
		return updateFeed(ctx, m.pool, m.guild, f)
	}
	switch {
	case got.NotModified:
		m.unchanged(ctx, f, nil, interval, now)
	case bytes.Equal(got.Hash[:], f.BodyHash):
		m.unchanged(ctx, f, &got.Validators, interval, now)
	default:
		return m.changed(ctx, r, f, &got, interval, now)
	}
	return updateFeed(ctx, m.pool, m.guild, f)
}

// unchanged records a 304, or a 200 whose body is the stored one (its validators v stored).
// While the stored body is invalid, the state, the failures and the backoff stay.
func (m *Module) unchanged(ctx context.Context, f *feed, v *Validators, interval time.Duration, now time.Time) {
	f.CheckedAt = &now
	f.DowngradeHash = nil
	if v != nil {
		f.Validators = *v
	}
	if f.State == stateInvalid {
		// Back to the invalid body: its reason again, not the failure in between.
		f.LastStatus, f.RetryAfter = 0, false
		if !strings.HasPrefix(f.LastError, invalidReason) {
			f.LastError = invalidReason
		}
		f.NextAt = after(now, backoff(f.Failures, interval))
		return
	}
	m.recovered(ctx, f)
	f.NextAt = after(now, interval)
}

// changed handles a body other than the stored one: invalid, the seed, held for a downgrade,
// or applied.
func (m *Module) changed(ctx context.Context, r repo, f *feed, got *Fetched, interval time.Duration, now time.Time) error {
	var idx Index
	perr := ErrTooLarge
	if !got.TooLarge {
		idx, perr = Parse(bytes.NewReader(got.Body), r.url)
	}
	if perr != nil {
		f.Validators, f.BodyHash, f.State, f.CheckedAt = got.Validators, got.Hash[:], stateInvalid, &now
		m.failed(ctx, f, failure{reason: invalidReason + ": " + perr.Error(), newBody: true}, interval, now)
		return updateFeed(ctx, m.pool, m.guild, f)
	}
	if f.SeededAt == nil {
		return m.seed(ctx, f, &idx, got, interval, now)
	}
	stored, err := listPackages(ctx, m.pool, m.guild, f.URL)
	if err != nil {
		return err
	}
	d := Compare(stored, idx)
	if d.Wait && !bytes.Equal(f.DowngradeHash, got.Hash[:]) {
		// Held for one poll: the validators stay, so the next poll fetches the body again.
		m.log.InfoContext(ctx, "downgrade held", slog.String("url", f.URL))
		f.DowngradeHash, f.CheckedAt = got.Hash[:], &now
		if f.State == stateOK {
			m.recovered(ctx, f)
		}
		f.NextAt = after(now, interval)
		return updateFeed(ctx, m.pool, m.guild, f)
	}
	m.stored(ctx, f, &idx, got, interval, now)
	txErr := db.InTx(ctx, m.pool, func(tx pgx.Tx) error {
		if err := storePackages(ctx, tx, m.guild, f.URL, d.Store, now, &now); err != nil {
			return err
		}
		if err := markRemoved(ctx, tx, m.guild, f.URL, d.Remove, now); err != nil {
			return err
		}
		if len(d.Changes) > 0 {
			if err := insertPost(ctx, tx, m.guild, f.URL, d.Changes, now); err != nil {
				return err
			}
		}
		return updateFeed(ctx, tx, m.guild, f)
	})
	if txErr != nil {
		return fmt.Errorf("apply index %s: %w", f.URL, txErr)
	}
	if len(d.Changes) > 0 {
		m.log.InfoContext(ctx, "index changed", slog.String("url", f.URL), slog.Int("changes", len(d.Changes)))
	}
	return nil
}

// seed stores a repository's first valid index without a post (ADR 0010 §8).
func (m *Module) seed(ctx context.Context, f *feed, idx *Index, got *Fetched, interval time.Duration, now time.Time) error {
	m.stored(ctx, f, idx, got, interval, now)
	f.SeededAt = &now
	err := db.InTx(ctx, m.pool, func(tx pgx.Tx) error {
		if err := storePackages(ctx, tx, m.guild, f.URL, idx.Packages, now, nil); err != nil {
			return err
		}
		return updateFeed(ctx, tx, m.guild, f)
	})
	if err != nil {
		return fmt.Errorf("seed %s: %w", f.URL, err)
	}
	m.log.InfoContext(ctx, "seeded", slog.String("url", f.URL), slog.Int("packages", len(idx.Packages)))
	return nil
}

// stored sets f to an applied body: its validators, hash and index fields, the state ok.
func (m *Module) stored(ctx context.Context, f *feed, idx *Index, got *Fetched, interval time.Duration, now time.Time) {
	f.Validators, f.BodyHash, f.State = got.Validators, got.Hash[:], stateOK
	f.CheckedAt, f.ChangedAt = &now, &now
	f.RepoName, f.Bad, f.DowngradeHash = idx.Name, newStoredBad(idx), nil
	m.recovered(ctx, f)
	f.NextAt = after(now, interval)
}

// failure is one failed check.
type failure struct {
	reason  string
	status  int           // the HTTP status; 0 for none
	wait    time.Duration // the server's Retry-After; 0 for none
	newBody bool          // an invalid body not seen before
}

// dataError reports whether err is Postgres refusing a value (SQLSTATE class 22: bad encoding,
// a NUL, out of range), with its code.
func dataError(err error) (string, bool) {
	if pe, ok := errors.AsType[*pgconn.PgError](err); ok && strings.HasPrefix(pe.Code, "22") {
		return pe.Code, true
	}
	return "", false
}

// failed records a failure: the backoff, or the server's Retry-After wait when it gave one (at
// least the interval).
// It is logged on the first failure, when the kind of failure changes and for each new invalid
// body.
func (m *Module) failed(ctx context.Context, f *feed, x failure, interval time.Duration, now time.Time) {
	reason := discordfmt.Truncate(x.reason, maxLastError)
	if f.Failures == 0 || failureKind(reason) != failureKind(f.LastError) || x.newBody {
		m.log.WarnContext(ctx, "repository failing", slog.String("url", f.URL), slog.String("err", reason),
			slog.Int("failures", f.Failures+1))
	}
	f.Failures++
	f.LastError, f.LastStatus, f.RetryAfter = reason, x.status, x.wait > 0
	f.DowngradeHash = nil
	if x.wait > 0 {
		next := now.Add(max(x.wait, interval))
		f.NextAt = &next
		return
	}
	f.NextAt = after(now, backoff(f.Failures, interval))
}

// Reasons that start a failure's text.
const (
	invalidReason    = "Invalid index"
	unstorableReason = "Not storable" // a data error storing what the repository served
)

// failureKind is a failure reason without its details: the text before the first colon
// ("HTTP 503", "connection failed", "address not allowed", "Invalid index").
func failureKind(reason string) string {
	kind, _, _ := strings.Cut(reason, ":")
	return kind
}

// recovered clears f's failures, logging the recovery.
func (m *Module) recovered(ctx context.Context, f *feed) {
	if f.Failures > 0 {
		m.log.InfoContext(ctx, "repository recovered", slog.String("url", f.URL), slog.Int("failures", f.Failures))
	}
	f.Failures, f.LastError, f.LastStatus, f.RetryAfter = 0, "", 0, false
}

// backoff is the wait after the n-th failure in a row: interval × 2^(n−1), capped at an hour or
// the interval when longer.
func backoff(n int, interval time.Duration) time.Duration {
	limit := max(maxBackoff, interval)
	d := interval
	for i := 1; i < n && d < limit; i++ {
		d *= 2
	}
	return min(d, limit)
}

// after is now plus d with ±10 % jitter.
func after(now time.Time, d time.Duration) *time.Time {
	t := now.Add(time.Duration(float64(d) * (1 - jitter + 2*jitter*rand.Float64()))) //nolint:gosec // jitter, not a secret
	return &t
}

// purge runs once a day: tombstones older than a year and sent posts older than 30 days deleted.
// Unsent posts past 7 days are dropped by every run's send.
func (m *Module) purge(ctx context.Context) error {
	now := m.now()
	if now.Sub(m.purged) < purgeEvery {
		return nil
	}
	n, err := purgeTombstones(ctx, m.pool, m.guild, now.Add(-tombstoneTTL))
	if err != nil {
		return err
	}
	if n > 0 {
		m.log.InfoContext(ctx, "tombstones purged", slog.Int64("packages", n))
	}
	if _, err = deleteSentPosts(ctx, m.pool, m.guild, now.Add(-sentPostTTL)); err != nil {
		return err
	}
	m.purged = now
	return nil
}

// Health implements core.Reporter (ADR 0010 §10): never Down. Failing repositories get a field
// each, in settings order; the rest are collapsed into one.
func (m *Module) Health(ctx context.Context) core.Health {
	s := m.settings.Current()
	repos := repositories(&s)
	if len(repos) == 0 {
		return core.Health{Detail: "No repositories"}
	}
	feeds, err := listFeeds(ctx, m.pool, m.guild)
	if err != nil {
		return core.Health{State: core.StateDegraded, Detail: err.Error()}
	}
	counts, err := countListed(ctx, m.pool, m.guild)
	if err != nil {
		return core.Health{State: core.StateDegraded, Detail: err.Error()}
	}
	heads, err := unsentHeads(ctx, m.pool, m.guild)
	if err != nil {
		return core.Health{State: core.StateDegraded, Detail: err.Error()}
	}
	waiting := channelHeads(heads, channelOf(repos, s.Channel))
	return health(repos, feeds, counts, waiting, m.dropped.Load(), m.now())
}

// health is the module's health: a field per failing repository, then one per channel whose
// next post is waiting after a failed attempt, while the row /status shows stays within 1024
// runes (the rest counted in an "and N more" on the last one shown), then a recent drop of
// unsent posts, then the OK repositories collapsed into one field.
func health(repos []repo, feeds []feed, counts map[string]int, chans []chanHead, dropped *dropMark,
	now time.Time,
) core.Health {
	byURL := make(map[string]*feed, len(feeds))
	for i := range feeds {
		byURL[feeds[i].URL] = &feeds[i]
	}
	var h core.Health
	var failing []core.Field
	okRepos, okPkgs, okBad, degraded := 0, 0, 0, 0
	for _, r := range repos {
		f := byURL[r.url]
		if f == nil { // added on the next run
			okRepos++
			continue
		}
		value, bad := problem(f, now)
		if value == "" {
			okRepos++
			okPkgs += counts[r.url]
			okBad += f.Bad.badEntries()
			continue
		}
		if bad {
			degraded++
		}
		failing = append(failing, core.Field{Name: discordfmt.Escape(repoName(f)), Value: fieldValue(value)})
	}
	chanFields, waiting := channelFields(chans, now)
	failing = append(failing, chanFields...)
	var fixed []core.Field
	if dropped != nil && now.Sub(dropped.at) < droppedFor {
		fixed = append(fixed, core.Field{Name: "Outbox", Value: plural(dropped.posts, "unsent post", "unsent posts") + " dropped"})
		h.State = core.StateDegraded
	}
	if okRepos > 0 {
		v := plural(okRepos, "repository", "repositories") + ", " + plural(okPkgs, "extension", "extensions")
		if okBad > 0 {
			v += ", " + plural(okBad, "bad entry", "bad entries")
		}
		fixed = append(fixed, core.Field{Name: "OK", Value: v})
	}
	var detail []string
	if degraded > 0 {
		detail = append(detail, strconv.Itoa(degraded)+" of "+plural(len(repos), "repository", "repositories")+" failing")
	}
	if waiting > 0 {
		detail = append(detail, plural(waiting, "channel", "channels")+" waiting")
	}
	if len(detail) > 0 {
		h.State = core.StateDegraded
		h.Detail = strings.Join(detail, ", ")
	}
	// /status's row: "Degraded: <detail>", a line break, the fields, then the host counters.
	room := maxFieldValue - hostStatsRoom - utf8.RuneCountInString("Degraded: "+discordfmt.Escape(h.Detail)) - 1
	h.Fields = append(bound(failing, fixed, room), fixed...)
	return h
}

// fieldSep is what /status puts between a module's fields; each is shown as "name: value".
const fieldSep = " · "

// fieldSepLen is fieldSep's length in runes.
const fieldSepLen = 3

func fieldLen(f core.Field) int {
	return utf8.RuneCountInString(f.Name) + len(": ") + utf8.RuneCountInString(f.Value)
}

// bound is as many of fields as fit room runes with fixed after them, the last one kept ending
// with "and N more" for the rest. The first is kept whatever its length, its value cut to fit.
func bound(fields, fixed []core.Field, room int) []core.Field {
	for _, f := range fixed {
		room -= fieldLen(f) + fieldSepLen
	}
	more := func(n int) string { return fieldSep + "and " + strconv.Itoa(n) + " more" }
	used := 0
	for i, f := range fields {
		need := fieldLen(f) + fieldSepLen
		if i < len(fields)-1 {
			need += utf8.RuneCountInString(more(len(fields))) // room for the line if the next is cut
		}
		if used+need <= room {
			used += fieldLen(f) + fieldSepLen
			continue
		}
		out := slices.Clone(fields[:max(i, 1)])
		last := &out[len(out)-1]
		tail := more(len(fields) - len(out))
		if i == 0 {
			fit := room - utf8.RuneCountInString(last.Name) - len(": ") - utf8.RuneCountInString(fieldSep+tail)
			last.Value = discordfmt.Truncate(last.Value, max(fit, 1))
		}
		last.Value += tail
		return out
	}
	return fields
}

// problem is f's health value when it is failing, invalid or over the bad-entry share, ""
// otherwise; degraded reports whether it degrades the module.
func problem(f *feed, now time.Time) (value string, degraded bool) {
	parts, degraded := failing(f, now)
	overBad := f.Bad.Entries > 0 && f.Bad.badEntries()*100 > f.Bad.Entries*badPercent
	if f.Bad.any() && (len(parts) > 0 || overBad) {
		parts = append(parts, plural(f.Bad.badEntries(), "bad entry", "bad entries")+" of "+strconv.Itoa(f.Bad.Entries))
	}
	return strings.Join(parts, ", "), degraded || overBad
}

// failing is f's failure, its reason and next try, when it is failing or invalid; degraded
// reports whether it degrades the module: an invalid index, a 4xx or a Retry-After wait at
// once, other failures from the third in a row.
func failing(f *feed, now time.Time) (parts []string, degraded bool) {
	if f.Failures == 0 && f.State != stateInvalid {
		return nil, false
	}
	reason := discordfmt.Escape(cmp.Or(f.LastError, invalidReason))
	if f.Failures > 1 {
		reason += " (" + strconv.Itoa(f.Failures) + "×)"
	}
	next := "due"
	if f.NextAt != nil {
		if d := f.NextAt.Sub(now).Round(time.Minute); d > 0 {
			next = "next " + duration.Format(d)
		}
	}
	degraded = f.State == stateInvalid || f.RetryAfter || f.LastStatus >= 400 && f.LastStatus < 500 ||
		failureKind(f.LastError) == unstorableReason || f.Failures >= degradedAfter
	return []string{reason, next}, degraded
}

// channelFields are the fields of the channels whose next post waits after a failed attempt;
// waiting counts those that degrade the module.
func channelFields(chans []chanHead, now time.Time) (fields []core.Field, waiting int) {
	for _, c := range chans {
		if c.head.Attempts == 0 {
			continue
		}
		value, bad := channelProblem(c, now)
		if bad {
			waiting++
		}
		ch := c.channel
		if c.head.WaitChannel != 0 {
			ch = c.head.WaitChannel // the channel that failed, when the repository has moved since
		}
		fields = append(fields, core.Field{Name: discord.ChannelMention(ch), Value: fieldValue(value)})
	}
	return fields, waiting
}

// channelProblem is a waiting channel's health value: its unsent posts, the reason and the next
// try; degraded reports whether it degrades the module: the channel's own problem at once,
// other failures from the third attempt.
func channelProblem(c chanHead, now time.Time) (value string, degraded bool) {
	next := "due"
	switch d := c.head.NextAt.Sub(now); {
	case d >= time.Minute:
		next = "next " + duration.Format(d.Round(time.Minute))
	case d >= time.Second:
		next = "next " + duration.Format(d.Round(time.Second))
	}
	reason := discordfmt.Escape(c.head.LastError)
	if c.head.Attempts > 1 {
		reason += " (" + strconv.Itoa(c.head.Attempts) + "×)"
	}
	value = strconv.Itoa(c.pending) + " pending, " + reason + ", " + next
	return value, channelReason(c.head.LastError) || c.head.Attempts >= degradedAfter
}

// repoName is how health names a repository: the index's name, else its URL's host and path,
// cut to 100 runes.
func repoName(f *feed) string {
	name := f.RepoName
	if name == "" {
		if u, err := url.Parse(f.URL); err == nil {
			name = u.Host + u.Path
		} else {
			name = f.URL
		}
	}
	return discordfmt.Truncate(name, maxRepoName)
}

// fieldValue keeps a health value within Discord's 1024 runes.
func fieldValue(s string) string { return discordfmt.Truncate(s, maxFieldValue) }

func plural(n int, one, other string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + other
}
