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
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/duration"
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
	maxFieldValue = 1024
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

// Service is the extension index (ADR 0017): it polls the repositories of the extensions group,
// stores their packages, logs each changed index and serves the catalog, /ext's reads and the
// change log. A shared service, registered as a module for its poll job and its health; it
// knows no feature.
type Service struct {
	settings core.Source[Settings] // nil while the stored group is invalid
	problems []core.FieldError     // the stored group's problems while it is invalid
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
func New(src core.Source[Settings], problems []core.FieldError, pool *pgxpool.Pool, guild snowflake.ID, f fetcher,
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
			if err := insertChange(ctx, tx, s.guild, f.URL, d.Changes); err != nil {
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
// group is invalid (the stored data still served); otherwise failing repositories get a field
// each, in settings order, and the rest are collapsed into one. No repositories is OK.
func (s *Service) Health(ctx context.Context) core.Health {
	cur, ok := s.current()
	if !ok {
		return invalidHealth(s.problems)
	}
	repos := repositories(&cur)
	if len(repos) == 0 {
		return core.Health{Detail: "No repositories"}
	}
	feeds, err := listFeeds(ctx, s.pool, s.guild)
	if err != nil {
		return core.Health{State: core.StateDegraded, Detail: err.Error()}
	}
	counts, err := countListed(ctx, s.pool, s.guild)
	if err != nil {
		return core.Health{State: core.StateDegraded, Detail: err.Error()}
	}
	return health(repos, feeds, counts, s.now())
}

// invalidHealth is Down naming each problem, as settings.Unavailable reports a module that
// isn't built.
func invalidHealth(problems []core.FieldError) core.Health {
	msgs := make([]string, len(problems))
	fields := make([]core.Field, len(problems))
	for i, p := range problems {
		msgs[i] = p.Error()
		name := p.Field()
		if name == "" {
			name = "settings"
		}
		fields[i] = core.Field{Name: name, Value: fieldValue(p.English())}
	}
	return core.Health{State: core.StateDown, Detail: "invalid settings: " + strings.Join(msgs, "; "), Fields: fields}
}

// health is the service's health: a field per failing repository while the row /status shows
// stays within 1024 runes (the rest counted in an "and N more" on the last one shown), then the
// OK repositories collapsed into one field.
func health(repos []repo, feeds []feed, counts map[string]int, now time.Time) core.Health {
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
	var fixed []core.Field
	if okRepos > 0 {
		v := plural(okRepos, "repository", "repositories") + ", " + plural(okPkgs, "extension", "extensions")
		if okBad > 0 {
			v += ", " + plural(okBad, "bad entry", "bad entries")
		}
		fixed = append(fixed, core.Field{Name: "OK", Value: v})
	}
	if degraded > 0 {
		h.State = core.StateDegraded
		h.Detail = strconv.Itoa(degraded) + " of " + plural(len(repos), "repository", "repositories") + " failing"
	}
	// /status's row: "Degraded: <detail>", a line break, the fields, then the host counters.
	room := maxFieldValue - hostStatsRoom - utf8.RuneCountInString("Degraded: "+discordfmt.Escape(h.Detail)) - 1
	h.Fields = append(BoundFields(failing, fixed, room), fixed...)
	return h
}

// fieldSep is what /status puts between a module's fields; each is shown as "name: value".
const fieldSep = " · "

// fieldSepLen is fieldSep's length in runes.
const fieldSepLen = 3

func fieldLen(f core.Field) int {
	return utf8.RuneCountInString(f.Name) + len(": ") + utf8.RuneCountInString(f.Value)
}

// BoundFields is as many of fields as fit room runes of a /status row with fixed after them,
// the last one kept ending with "and N more" for the rest. The first is kept whatever its
// length, its value cut to fit. extannounce bounds its health row the same way.
func BoundFields(fields, fixed []core.Field, room int) []core.Field {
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
// otherwise; degraded reports whether it degrades the service.
func problem(f *feed, now time.Time) (value string, degraded bool) {
	parts, degraded := failing(f, now)
	overBad := f.Bad.Entries > 0 && f.Bad.badEntries()*100 > f.Bad.Entries*badPercent
	if f.Bad.any() && (len(parts) > 0 || overBad) {
		parts = append(parts, plural(f.Bad.badEntries(), "bad entry", "bad entries")+" of "+strconv.Itoa(f.Bad.Entries))
	}
	return strings.Join(parts, ", "), degraded || overBad
}

// failing is f's failure, its reason and next try, when it is failing or invalid; degraded
// reports whether it degrades the service: an invalid index, a 4xx or a Retry-After wait at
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

// repoName is how health names a repository: the index's name, else its URL's host and path,
// cut to 100 runes.
func repoName(f *feed) string { return ShownRepo(Repo{Name: f.RepoName, URL: f.URL}) }

// fieldValue keeps a health value within Discord's 1024 runes.
func fieldValue(s string) string { return discordfmt.Truncate(s, maxFieldValue) }

func plural(n int, one, other string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + other
}
