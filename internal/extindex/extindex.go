package extindex

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/failtext"
)

// Name is the service's module name and settings group (ADR 0017 §2).
const Name = "extensions"

// Polling (ADR 0010 §4) and storage (§6) constants.
const (
	pollEvery     = 30 * time.Second // how often the poll job runs
	fetchBudget   = 90 * time.Second // fetching per run; what is left waits for the next run
	maxBackoff    = time.Hour        // the failure backoff's cap, or the interval when longer
	jitter        = 0.1              // ± share of a wait
	tombstoneTTL  = 365 * 24 * time.Hour
	changeTTL     = 7 * 24 * time.Hour // change log rows are kept this long (ADR 0017 §5)
	purgeEvery    = 24 * time.Hour
	maxLastError  = 200 // runes of last_error
	degradedAfter = 3   // failures in a row before a server or connection failure degrades health
	badPercent    = 10  // bad entries over this share of the index degrade health
)

// errBudget is the run's fetch budget, or the job's context, ending during a fetch: not the
// repository's failure.
var errBudget = errors.New("fetch budget spent")

// fetcher fetches an index (Fetcher).
type fetcher interface {
	Fetch(ctx context.Context, rawURL string, v Validators) (Fetched, error)
}

// Service is the extension index (ADR 0017): it polls the repositories of the extensions group,
// stores their packages, logs each changed index and serves the catalog, /ext's reads and the
// change log. A shared service, registered as a module for its poll job and its health; it
// knows no feature.
type Service struct {
	settings core.Source[Settings] // nil while the stored group is invalid
	problems []core.Problem        // the stored group's problems while it is invalid
	pool     *pgxpool.Pool
	guild    snowflake.ID
	fetch    fetcher
	now      func() time.Time
	log      *slog.Logger
	// budget is a run's fetching context: ctx bounded by fetchBudget.
	budget func(ctx context.Context) (context.Context, context.CancelFunc)
	// mu makes polls one at a time: the change log's single writer (ADR 0017 §5). purged is
	// the last purge, under mu.
	mu     sync.Mutex
	purged time.Time
}

var (
	_ core.Worker   = (*Service)(nil)
	_ core.Reporter = (*Service)(nil)
)

// New returns the service for guild. src is the extensions group's live value; while the stored
// group is invalid main passes src nil and its problems, and the service keeps serving what it
// stored (ADR 0017 §3). f fetches indexes (NewFetcher); now is the clock.
func New(src core.Source[Settings], problems []core.Problem, pool *pgxpool.Pool, guild snowflake.ID, f fetcher,
	now func() time.Time, log *slog.Logger,
) *Service {
	return &Service{
		settings: src, problems: slices.Clone(problems), pool: pool, guild: guild, fetch: f, now: now,
		budget: func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(ctx, fetchBudget)
		},
		log: log.With(slog.String("module", Name)),
	}
}

// Name implements core.Module.
func (*Service) Name() string { return Name }

// Jobs implements core.Worker: the poll every 30 s.
func (s *Service) Jobs() []core.Job {
	return []core.Job{core.Every("poll", func() time.Duration { return pollEvery }, s.Poll)}
}

// Poll runs one poll, as the job does every 30 s. Polls run one at a time, so the change log
// has a single sequential writer and its IDs commit in order (ADR 0017 §5).
func (s *Service) Poll(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.poll(ctx)
}

// current is the group's value; false while it is invalid.
func (s *Service) current() (Settings, bool) {
	if s.settings == nil {
		return Settings{}, false
	}
	return s.settings.Current(), true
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
		u, ok := NormaliseURL(r.URL)
		if ok && !seen[u] {
			seen[u] = true
			out = append(out, repo{url: u, conf: r})
		}
	}
	return out
}

// poll is one run: the repositories brought in line with the settings, then each due
// repository fetched in settings order until the fetch budget is spent, then the daily purge. While the group is
// invalid it does nothing: no feed is deleted, none fetched (ADR 0017 §3). Only the database's
// errors are returned; a repository's failure is its state, and so is a data error (SQLSTATE
// class 22) storing what a repository served.
func (s *Service) poll(ctx context.Context) error {
	cur, ok := s.current()
	if !ok {
		return nil
	}
	repos := repositories(&cur)
	urls := make([]string, len(repos))
	for i := range repos {
		urls[i] = repos[i].url
	}
	gone, err := syncFeeds(ctx, s.pool, s.guild, urls)
	if err != nil {
		return err
	}
	for _, u := range gone {
		s.log.InfoContext(ctx, "repository removed", slog.String("url", u))
	}
	feeds, err := listFeeds(ctx, s.pool, s.guild)
	if err != nil {
		return err
	}
	byURL := make(map[string]*feed, len(feeds))
	for i := range feeds {
		byURL[feeds[i].URL] = &feeds[i]
	}
	if err := s.fetchDue(ctx, repos, byURL, cur.Interval); err != nil {
		return err
	}
	if ctx.Err() == nil { // not stopping
		return s.purge(ctx)
	}
	return nil
}

// fetchDue fetches each due repository in settings order until the fetch budget is spent.
func (s *Service) fetchDue(ctx context.Context, repos []repo, byURL map[string]*feed, interval time.Duration) error {
	budget, cancel := s.budget(ctx)
	defer cancel()
	for i := range repos {
		f := byURL[repos[i].url]
		if f == nil || f.NextAt != nil && f.NextAt.After(s.now()) {
			continue
		}
		read := *f
		err := s.check(ctx, budget, repos[i], f, interval)
		if errors.Is(err, errBudget) {
			return nil
		}
		if code, ok := dataError(err); ok {
			// Nothing of the check was stored: its failure is recorded on the row as read.
			*f = read
			s.failed(ctx, f, failure{reason: unstorableReason + ": SQLSTATE " + code}, interval, s.now())
			err = updateFeed(ctx, s.pool, s.guild, f)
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
func (s *Service) check(ctx, budget context.Context, r repo, f *feed, interval time.Duration) error {
	got, err := s.fetch.Fetch(budget, r.url, f.Validators)
	now := s.now()
	if err != nil {
		if budget.Err() != nil {
			return errBudget
		}
		var se *StatusError
		status, wait := 0, time.Duration(0)
		if errors.As(err, &se) {
			status, wait = se.Code, se.RetryAfter
		}
		s.failed(ctx, f, failure{reason: err.Error(), status: status, wait: wait}, interval, now)
		return updateFeed(ctx, s.pool, s.guild, f)
	}
	switch {
	case got.NotModified:
		s.unchanged(ctx, f, nil, interval, now)
	case bytes.Equal(got.Hash[:], f.BodyHash):
		s.unchanged(ctx, f, &got.Validators, interval, now)
	default:
		return s.changed(ctx, r, f, &got, interval, now)
	}
	return updateFeed(ctx, s.pool, s.guild, f)
}

// unchanged records a 304, or a 200 whose body is the stored one (its validators v stored).
// While the stored body is invalid, the state, the failures and the backoff stay.
func (s *Service) unchanged(ctx context.Context, f *feed, v *Validators, interval time.Duration, now time.Time) {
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
	f.current = true
	s.recovered(ctx, f)
	f.NextAt = after(now, interval)
}

// changed handles a body other than the stored one: invalid, the seed, held for a downgrade,
// or applied.
func (s *Service) changed(ctx context.Context, r repo, f *feed, got *Fetched, interval time.Duration, now time.Time) error {
	var idx Index
	perr := ErrTooLarge
	if !got.TooLarge {
		idx, perr = Parse(bytes.NewReader(got.Body), r.url)
	}
	if perr != nil {
		f.Validators, f.BodyHash, f.State, f.CheckedAt = got.Validators, got.Hash[:], stateInvalid, &now
		s.failed(ctx, f, failure{reason: invalidReason + ": " + perr.Error(), newBody: true}, interval, now)
		return updateFeed(ctx, s.pool, s.guild, f)
	}
	if f.SeededAt == nil {
		return s.seed(ctx, f, &idx, got, interval, now)
	}
	stored, err := listPackages(ctx, s.pool, s.guild, f.URL)
	if err != nil {
		return err
	}
	d := Compare(stored, idx)
	if d.Wait && !bytes.Equal(f.DowngradeHash, got.Hash[:]) {
		// Held for one poll: the validators stay, so the next poll fetches the body again.
		s.log.InfoContext(ctx, "downgrade held", slog.String("url", f.URL))
		f.DowngradeHash, f.CheckedAt = got.Hash[:], &now
		if f.State == stateOK {
			s.recovered(ctx, f)
		}
		f.NextAt = after(now, interval)
		return updateFeed(ctx, s.pool, s.guild, f)
	}
	s.stored(ctx, f, &idx, got, interval, now)
	txErr := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		if err := storePackages(ctx, tx, s.guild, f.URL, d.Store, now, &now); err != nil {
			return err
		}
		if err := markRemoved(ctx, tx, s.guild, f.URL, d.Remove, now); err != nil {
			return err
		}
		if len(d.Changes) > 0 {
			if err := insertChange(ctx, tx, s.guild, f.URL, &d); err != nil {
				return err
			}
		}
		return updateFeed(ctx, tx, s.guild, f)
	})
	if txErr != nil {
		return fmt.Errorf("apply index %s: %w", f.URL, txErr)
	}
	if len(d.Changes) > 0 {
		s.log.InfoContext(ctx, "index changed", slog.String("url", f.URL), slog.Int("changes", len(d.Changes)))
	}
	return nil
}

// seed stores a repository's first valid index without a change log row (ADR 0010 §8); the
// feed's seeded_at is the database's clock (updateFeed).
func (s *Service) seed(ctx context.Context, f *feed, idx *Index, got *Fetched, interval time.Duration, now time.Time) error {
	s.stored(ctx, f, idx, got, interval, now)
	f.SeededAt, f.seed = &now, true
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		if err := storePackages(ctx, tx, s.guild, f.URL, idx.Packages, now, nil); err != nil {
			return err
		}
		return updateFeed(ctx, tx, s.guild, f)
	})
	if err != nil {
		return fmt.Errorf("seed %s: %w", f.URL, err)
	}
	s.log.InfoContext(ctx, "seeded", slog.String("url", f.URL), slog.Int("packages", len(idx.Packages)))
	return nil
}

// stored sets f to an applied body: its validators, hash and index fields, the state ok.
func (s *Service) stored(ctx context.Context, f *feed, idx *Index, got *Fetched, interval time.Duration, now time.Time) {
	f.Validators, f.BodyHash, f.State = got.Validators, got.Hash[:], stateOK
	f.CheckedAt, f.ChangedAt = &now, &now
	f.RepoName, f.Bad, f.DowngradeHash = idx.Name, newStoredBad(idx), nil
	f.current = true
	s.recovered(ctx, f)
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
func (s *Service) failed(ctx context.Context, f *feed, x failure, interval time.Duration, now time.Time) {
	reason := discordfmt.Truncate(x.reason, maxLastError)
	if f.Failures == 0 || failureKind(reason) != failureKind(f.LastError) || x.newBody {
		s.log.WarnContext(ctx, "repository failing", slog.String("url", f.URL), slog.String("err", reason),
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
func (s *Service) recovered(ctx context.Context, f *feed) {
	if f.Failures > 0 {
		s.log.InfoContext(ctx, "repository recovered", slog.String("url", f.URL), slog.Int("failures", f.Failures))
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

// purge runs once a day: tombstones older than a year and change log rows older than 7 days
// deleted, the highest such row's ID recorded for Changes' expired.
func (s *Service) purge(ctx context.Context) error {
	now := s.now()
	if now.Sub(s.purged) < purgeEvery {
		return nil
	}
	n, err := purgeTombstones(ctx, s.pool, s.guild, now.Add(-tombstoneTTL))
	if err != nil {
		return err
	}
	if n > 0 {
		s.log.InfoContext(ctx, "tombstones purged", slog.Int64("packages", n))
	}
	if err := purgeChanges(ctx, s.pool, s.guild, changeTTL); err != nil {
		return err
	}
	s.purged = now
	return nil
}

// Health implements core.Reporter (ADR 0010 §10, ADR 0017 §7): Down with the problems while the
// group is invalid (the stored data still served); otherwise how many repositories and extensions
// there are, and a group per failing repository, in settings order. No repositories is OK.
func (s *Service) Health(ctx context.Context) core.Health {
	var h core.Health
	cur, ok := s.current()
	if !ok {
		h.AddAll(s.problems)
		return h
	}
	repos := repositories(&cur)
	feeds, err := listFeeds(ctx, s.pool, s.guild)
	var counts map[string]int
	if err == nil {
		counts, err = countListed(ctx, s.pool, s.guild)
	}
	if err != nil {
		s.log.WarnContext(ctx, "read repositories for health", slog.Any("err", err))
		h.Add(core.NoStatus())
		return h
	}
	reposHealth(&h, repos, feeds, counts)
	return h
}

// reposHealth adds the repositories to h: how many there are, their listed extensions and bad
// entries, and a group and, when it degrades the service, a problem per failing one.
func reposHealth(h *core.Health, repos []repo, feeds []feed, counts map[string]int) {
	byURL := make(map[string]*feed, len(feeds))
	for i := range feeds {
		byURL[feeds[i].URL] = &feeds[i]
	}
	var groups []core.Group
	var problems []core.Problem
	pkgs, bad := 0, 0
	for _, r := range repos {
		f := byURL[r.url]
		if f == nil { // added on the next run
			continue
		}
		pkgs += counts[r.url]
		bad += f.Bad.badEntries()
		g, p := failing(f)
		if g != nil {
			groups = append(groups, *g)
		}
		if p != nil {
			problems = append(problems, *p)
		}
	}
	h.Headline(msgHealthRepositories(), core.Count(len(repos)))
	h.Headline(msgHealthExtensions(), core.Count(pkgs))
	if bad > 0 {
		h.Headline(msgHealthBad(), core.Count(bad))
	}
	h.AddGroups(groups)
	h.AddAll(problems)
}

// failing is f's group when it is failing, invalid or over the bad-entry share, nil otherwise, and
// its problem when that degrades the service: an invalid index, a 4xx, a Retry-After wait or too
// many bad entries at once, other failures from the third in a row.
func failing(f *feed) (*core.Group, *core.Problem) {
	name := core.Literal(repoName(f))
	overBad := f.Bad.Entries > 0 && f.Bad.badEntries()*100 > f.Bad.Entries*badPercent
	failed := f.Failures > 0 || f.State == stateInvalid
	if !failed && !overBad {
		return nil, nil
	}
	g := &core.Group{Title: name, State: core.StateDegraded}
	add := func(label core.Msg, v core.Value) { g.Figures = append(g.Figures, core.Figure{Label: label, Value: v}) }
	p := &core.Problem{State: core.StateDegraded, Subject: name, Fix: core.FixSetting(Name, "repositories")}
	if failed {
		p.Text = failtext.Msg(cmp.Or(f.LastError, invalidReason))
		if f.NextAt != nil {
			p.Retry = *f.NextAt
		}
		add(msgHealthError(), p.Text)
		add(msgHealthFailures(), core.Count(f.Failures))
		add(msgHealthNext(), core.At(p.Retry))
	}
	if f.Bad.any() {
		add(msgHealthBad(), core.Ratio{N: int64(f.Bad.badEntries()), Of: int64(f.Bad.Entries)})
	}
	switch {
	case failed && degrades(f):
	case overBad:
		p.Text, p.Retry = msgHealthManyBad(f.Bad.badEntries(), f.Bad.Entries), time.Time{}
	default:
		return g, nil
	}
	return g, p
}

// degrades reports whether a failing f degrades the service: every failure of its own at once, the
// server's or the network's from the third in a row.
func degrades(f *feed) bool {
	return f.State == stateInvalid || f.RetryAfter || f.LastStatus >= 400 && f.LastStatus < 500 ||
		failureKind(f.LastError) == unstorableReason || f.Failures >= degradedAfter
}

// repoName is how health names a repository: the index's name, else its URL's host and path,
// cut to 100 runes.
func repoName(f *feed) string { return ShownRepo(Repo{Name: f.RepoName, URL: f.URL}) }
