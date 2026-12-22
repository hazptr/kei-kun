package github

import (
	"context"
	"log/slog"
	"maps"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/github/filing"
	"github.com/hazptr/kei-kun/internal/github/internal/queries"
	"github.com/hazptr/kei-kun/internal/memsize"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// Module is the GitHub module (ADR 0011): so far its settings, its health, the index of issues
// and pull requests kept by the sync job, the live lookup past it, /issue search over it, the
// open issues by extension it publishes to extissues, references, and support hints
// with their Dismiss button.
type Module struct {
	settings core.Source[Settings]
	pool     *pgxpool.Pool
	guild    snowflake.ID
	client   *Client
	// token is GITHUB_TOKEN (or GITHUB_TOKEN_FILE's content); "" none. Never logged.
	token string
	// catalogSrc is the extension catalog (§8); nil: no catalog job.
	catalogSrc Catalog
	now        func() time.Time
	log        *slog.Logger
	// budget is a run's requesting context: ctx bounded by runBudget.
	budget func(ctx context.Context) (context.Context, context.CancelFunc)
	// perPage and maxPages are the constants of the same names; tests shrink them.
	perPage, maxPages int
	// minPerPage is the smallest per_page a page over 16 MiB is asked for again with.
	minPerPage int
	// maxConfirms is the constant of the same name; tests shrink it.
	maxConfirms int
	// catalogBudget is the constant of the same name; tests shrink it.
	catalogBudget time.Duration

	// start rotates the round robin; purged is the last hint purge; resyncs are the open resyncs
	// in progress by repository; confirms counts this run's confirmations. The sync job's only.
	start    int
	purged   time.Time
	resyncs  map[string]*resyncRun
	confirms int
	// runs counts the runs that worked on repositories.
	runs int

	// live is the live lookups' limits, negative cache and count of give-ups.
	live *lookups

	mu    sync.Mutex
	polls map[string]pollMark // by repository; read by health
	// resyncFails are the failing open resyncs by repository; read by health.
	resyncFails map[string]resyncFail
	// rejected is the module-wide token_rejected state (§3): set by any 401, cleared by the
	// probe's first 200, due at probeAt.
	rejected bool
	probeAt  time.Time

	replies replyLimit // each channel's reply limit (§6)

	// catalog is the catalog job's last build, nil before the first; issues is where its
	// snapshot is published and hints read it. openChanged is set by an item write that changed
	// an open issue, and cleared by the job when it rebuilds.
	catalog     atomic.Pointer[catalogBuild]
	issues      *extissues.Service
	openChanged atomic.Bool

	limits *refLimits // the references' own limits and the paused channels (§6)

	hintLimits *hintLimits  // the hints' in-memory limits (§9)
	trial      trialLog     // the last would-be hints in trial
	hintsSent  atomic.Int64 // hints sent since the start
	// hintsDismissed counts the hints Dismiss deleted since the start.
	hintsDismissed atomic.Int64
	// scopeMisses counts the authors the cache couldn't resolve for a scope since the start: they
	// are in no scope, so hints and the reference limit apply (ADR 0018 §9).
	scopeMisses atomic.Int64

	discord Discord
	queue   *actionq.Queue    // the references' replies and the hints, off the chain, keyed by channel
	size    func(v any) int64 // estimates what a queued reply holds (a memsize.Sizer)
	// stepDB is what the chain step reads from (the repositories in use, a thread's stored
	// hints) and Dismiss writes to (a thread's dismissal): the pool; tests hang it.
	stepDB queries.DBTX
	// resolve is a reply's lookup of one reference: Lookup; tests stub it.
	resolve func(ctx context.Context, repo string, number int) (Ref, bool, error)

	// inShadow: the module runs in Shadow (ADR 0020 §1), set by EnterShadow before it is
	// registered and fixed for the run: references and hints are logged, never sent (hints on
	// as trial); the sync job runs as On.
	inShadow bool
	// wouldReply counts the reference replies Shadow logged since the start.
	wouldReply atomic.Int64

	// filing is the account issues are filed as (ADR 0026); nil in tests without it.
	filing *filing.Service
}

var (
	_ core.Shadowable   = (*Module)(nil)
	_ core.Commander    = (*Module)(nil)
	_ core.Trigger      = (*Module)(nil)
	_ core.Worker       = (*Module)(nil)
	_ core.Drainer      = (*Module)(nil)
	_ core.Reporter     = (*Module)(nil)
	_ core.Permissioned = (*Module)(nil)
	_ core.Interactive  = (*Module)(nil)
	_ core.Capable      = (*Module)(nil)
	_ core.Scoped       = (*Module)(nil)
	_ webapi.Provider   = (*Module)(nil)
)

// Permissions is what the module's replies need (§11): seeing the channel, sending in it and in
// its threads, embeds, and reading the history of the message it replies to. Fixed whatever the
// settings.
const Permissions = discord.PermissionViewChannel | discord.PermissionSendMessages |
	discord.PermissionSendMessagesInThreads | discord.PermissionEmbedLinks | discord.PermissionReadMessageHistory

// New returns the module for guild. client is GitHub's API (NewClient with token); token is
// the GitHub token, "" when none is configured: the module then requests nothing (§3). catalog
// lists the extensions hints match (§8; extindex.Service), and issues is where their open
// issues are published, for the hints and for other features. dc is Discord, for
// the references' replies. fil is the filing half (ADR 0026), nil in tests without it. now is the
// clock.
func New(settings core.Source[Settings], pool *pgxpool.Pool, guild snowflake.ID, client *Client, token string,
	catalog Catalog, issues *extissues.Service, dc Discord, fil *filing.Service, now func() time.Time, log *slog.Logger,
) *Module {
	log = log.With(slog.String("module", "github"))
	m := &Module{
		settings: settings, pool: pool, guild: guild, client: client, token: token, catalogSrc: catalog, issues: issues, now: now,
		log: log, discord: dc, queue: actionq.New(replyConfig(dc.Global), now, log), size: memsize.New().Of,
		limits: newRefLimits(), hintLimits: newHintLimits(), stepDB: pool,
		budget: func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(ctx, runBudget)
		},
		perPage: perPage, maxPages: maxPages, minPerPage: minPerPage, maxConfirms: maxConfirms,
		catalogBudget: catalogBudget,
		polls:         map[string]pollMark{}, resyncs: map[string]*resyncRun{}, resyncFails: map[string]resyncFail{},
		live: newLookups(), filing: fil,
	}
	m.resolve = m.Lookup
	return m
}

// Name implements core.Module.
func (*Module) Name() string { return "github" }

// Title implements webapi.Provider.
func (*Module) Title() core.Msg { return msgSectionTitle() }

// Cap implements webapi.Provider.
func (*Module) Cap() core.CapID { return webapi.CapUse }

// API implements webapi.Provider: the filing half's routes (ADR 0026 §13).
func (m *Module) API(r *webapi.Router) {
	if m.filing != nil {
		m.filing.API(r)
	}
}

// EnterShadow implements core.Shadowable: from here references and hints are logged as would-be
// replies and none is sent (the host registers neither /issue nor the Dismiss button). Called
// once, before the host starts it.
func (m *Module) EnterShadow() { m.inShadow = true }

// trialHints reports whether hints that run are logged instead of sent: hints trial, or any
// hints that run while the module is in Shadow (on behaves as trial).
func (m *Module) trialHints(s *Settings) bool {
	return s.Hints == HintsTrial || (m.inShadow && s.Hints != HintsOff)
}

// Permissions implements core.Permissioned.
func (*Module) Permissions() discord.Permissions { return Permissions }

// Jobs implements core.Worker: filing's job, which has its own credential, and with a token
// (without one the module requests nothing for the index and answers as if it were empty, §3) the
// sync job every 30 s, the reply queue's workers
// (references and hints; `actions`, which outlive it until Drain), and with a catalog the catalog job (§8), which
// looks every 10 s for a reason to rebuild the map. With no repositories a sync run requests
// nothing either.
func (m *Module) Jobs() []core.Job {
	var jobs []core.Job
	if m.filing != nil {
		jobs = append(jobs, m.filing.Job())
	}
	if m.token == "" {
		return jobs
	}
	jobs = append(jobs, core.Every("sync", func() time.Duration { return syncEvery }, m.sync), m.queue.Job())
	if m.catalogSrc != nil {
		jobs = append(jobs, core.Every("catalog", func() time.Duration { return catalogTick }, m.catalogRun))
	}
	return jobs
}

// Drain implements core.Drainer: it sends the queued replies within ctx and stops the reply
// queue's workers. If ctx ends first it cancels the running replies, drops what is still queued
// (counted and logged) and returns an error.
func (m *Module) Drain(ctx context.Context) error {
	return m.queue.Drain(ctx) //nolint:wrapcheck // the host names the module
}

// Health implements core.Reporter: Off with no repositories; Degraded, No token, with
// repositories and no token (§3); otherwise a field per repository, the rate limit, the live
// lookups given up and a cut catalog, Degraded while the token is rejected, hints run without a
// catalog to match (invalid extension settings, no repositories, no extensions yet: each naming
// Settings → Extensions), or a repository is in any state but ok or is failing. Never Down.
// github.hints is silent while trial keeps the hints silent in a module On with repositories
// (ADR 0020 §1; in Shadow the host shows the mode, and with no repositories Health reads Off).
// Filing's fields and problems come after the index's; with an account connected the module isn't
// Off without repositories.
func (m *Module) Health(ctx context.Context) core.Health {
	s := m.settings.Current()
	h := m.baseHealth(ctx, &s)
	if s.Hints == HintsTrial && !m.inShadow && len(s.Repositories) > 0 {
		h.Silent = []string{"github.hints"}
	}
	if m.filing != nil {
		withFiling(&h, m.filing.Health(ctx), len(s.Repositories) == 0)
	}
	return h
}

// withFiling adds filing's health to the index's; idle: no repositories are indexed.
func withFiling(h *core.Health, f filing.Health, idle bool) {
	h.Fields = append(h.Fields, f.Fields...)
	if idle && (f.Connected || len(f.Problems) > 0) {
		h.Detail = "" // Off
	}
	if len(f.Problems) == 0 {
		return
	}
	problems := f.Problems
	if h.Detail != "" {
		problems = append([]string{h.Detail}, problems...)
	}
	h.State = core.StateDegraded
	h.Detail = discordfmt.Truncate(strings.Join(problems, ", "), maxDetail)
}

// baseHealth is Health without the silent switches.
func (m *Module) baseHealth(ctx context.Context, sp *Settings) core.Health {
	s := *sp
	switch {
	case len(s.Repositories) == 0:
		return core.Health{Detail: "Off"}
	case m.token == "":
		return core.Health{State: core.StateDegraded, Detail: "No token"}
	}
	rows, err := listRepos(ctx, m.pool, m.guild)
	if err != nil {
		return core.Health{State: core.StateDegraded, Detail: err.Error()}
	}
	counts, err := countItems(ctx, m.pool, m.guild)
	if err != nil {
		return core.Health{State: core.StateDegraded, Detail: err.Error()}
	}
	m.mu.Lock()
	polled := make(map[string]time.Time, len(m.polls))
	for repo, p := range m.polls {
		polled[repo] = p.polled
	}
	rejected := m.rejected
	fails := maps.Clone(m.resyncFails)
	m.mu.Unlock()
	var rate *Rate
	if r, ok := m.client.Rate(coreResource); ok {
		rate = &r
	}
	now := m.now()
	h := health(configured(&s), rows, counts, polled, fails, rate, now)
	if n := m.live.givenUpCount(); n > 0 {
		h.Fields = append(h.Fields, core.Field{Name: "Live lookups given up", Value: strconv.Itoa(n)})
	}
	var problems []string
	if rejected {
		problems = append(problems, "Token rejected")
	}
	n, valid := m.catalogConfigured()
	if p := catalogHealth(m.catalog.Load(), n, valid, s.Hints, &h); p != "" {
		problems = append(problems, p)
	}
	if h.Detail != "" {
		problems = append(problems, h.Detail)
	}
	if s.Hints != HintsOff {
		m.hintsHealth(&s, &h)
	}
	if s.References || s.Hints != HintsOff {
		h.Fields = append(h.Fields, core.Field{Name: "Scope cache misses", Value: strconv.FormatInt(m.scopeMisses.Load(), 10)})
		problems = m.repliesHealth(ctx, &s, now, &h, problems)
	}
	if len(problems) > 0 {
		h.State = core.StateDegraded
		h.Detail = discordfmt.Truncate(strings.Join(problems, ", "), maxDetail)
	}
	return h
}

// catalogConfigured is the catalog source's repository count and validity; with no source (no
// catalog job) there is nothing to say of it.
func (m *Module) catalogConfigured() (n int, valid bool) {
	if m.catalogSrc == nil {
		return 1, true
	}
	return m.catalogSrc.Configured()
}

// repliesHealth adds the reply queue's fields to h (and in Shadow the reference replies it
// logged) and returns problems with each paused channel where references or hints run and the
// queue's problem appended.
func (m *Module) repliesHealth(ctx context.Context, s *Settings, now time.Time, h *core.Health,
	problems []string,
) []string {
	if s.References && m.inShadow {
		h.Fields = append(h.Fields, core.Field{Name: "Would reply", Value: strconv.FormatInt(m.wouldReply.Load(), 10)})
	}
	for _, ch := range m.limits.pausedChannels(now) {
		// A channel where neither runs any more has nothing to fix.
		if (s.References && m.referenceChannel(s, ch)) || (s.Hints != HintsOff && m.listedForHints(s, ch)) {
			problems = append(problems, "<#"+ch.String()+">: missing permissions")
		}
	}
	state, detail, fields := m.queue.Health(ctx)
	h.Fields = append(h.Fields, fields...)
	if state != core.StateOK {
		problems = append(problems, detail)
	}
	return problems
}

// hintsHealth adds the hints' fields to h: the hints sent and dismissed since the start and, in
// trial (or in Shadow), the last would-be hints, newest first, separated by semicolons (a row of
// fields is one line) and cut to maxDetail.
func (m *Module) hintsHealth(s *Settings, h *core.Health) {
	h.Fields = append(h.Fields, core.Field{Name: "Hints sent", Value: strconv.FormatInt(m.hintsSent.Load(), 10)},
		core.Field{Name: "Hints dismissed", Value: strconv.FormatInt(m.hintsDismissed.Load(), 10)})
	if !m.trialHints(s) {
		return
	}
	v := "None yet"
	if lines := m.trial.lines(); len(lines) > 0 {
		v = discordfmt.Truncate(strings.Join(lines, "; "), maxDetail)
	}
	h.Fields = append(h.Fields, core.Field{Name: "Would hint", Value: v})
}

// listedForHints reports whether ch is one of hint_channels or a thread under one.
func (m *Module) listedForHints(s *Settings, ch snowflake.ID) bool {
	ok, _, _ := m.hintChannel(s, ch)
	return ok
}

// maxDetail bounds the Degraded line: at most 10 repositories' problems.
const maxDetail = 500

// health is the module's health: a field per configured repository in settings order (its
// state, items indexed, the backfill while it runs, the last poll, a failure and its next try),
// then the rate limit; Degraded, naming each repository's problem, while one is in any state but
// ok, failing with a 4xx, or failing for the third time in a row.
func health(confs []Repository, rows []repoRow, counts map[string]int, polled map[string]time.Time,
	fails map[string]resyncFail, rate *Rate, now time.Time,
) core.Health {
	byRepo := make(map[string]*repoRow, len(rows))
	for i := range rows {
		byRepo[rows[i].Repo] = &rows[i]
	}
	var h core.Health
	var problems []string
	for _, c := range confs {
		r := byRepo[c.Repo]
		if r == nil { // added on the next run
			h.Fields = append(h.Fields, core.Field{Name: c.Repo, Value: "Not checked"})
			continue
		}
		name := discordfmt.Escape(healthName(r))
		value, problem := repoHealth(r, counts[r.Repo], polled[r.Repo], now)
		if f, ok := fails[r.Repo]; ok {
			value += ", " + resyncFailText(f, now)
			if problem == "" && now.Sub(f.since) > resyncStale {
				problem = "resync failing"
			}
		}
		h.Fields = append(h.Fields, core.Field{Name: name, Value: value})
		if problem != "" {
			problems = append(problems, name+": "+problem)
		}
	}
	if rate != nil {
		v := strconv.Itoa(rate.Remaining) + "/" + strconv.Itoa(rate.Limit)
		if d := rate.Reset.Sub(now).Round(time.Minute); d > 0 {
			v += ", resets in " + duration.Format(d)
		}
		h.Fields = append(h.Fields, core.Field{Name: "Rate limit", Value: v})
	}
	if len(problems) > 0 {
		h.State = core.StateDegraded
		h.Detail = discordfmt.Truncate(strings.Join(problems, ", "), maxDetail)
	}
	return h
}

// healthName is how health names a repository: GitHub's casing while the name is the
// configured one, the configured key otherwise (a renamed repository's new name is its state).
func healthName(r *repoRow) string {
	if r.FullName != "" && strings.EqualFold(r.FullName, r.Repo) {
		return r.FullName
	}
	return r.Repo
}

// repoHealth is r's health value and its problem for the Degraded line, "" when it has none.
func repoHealth(r *repoRow, items int, polled, now time.Time) (value, problem string) {
	word := stateWord(r)
	parts := []string{word, plural(items, "item", "items")}
	if r.State != stateOK || r.CheckedAt == nil {
		parts[0] = strings.ToUpper(word[:1]) + word[1:]
	}
	if r.State != stateOK {
		problem = word
	}
	switch {
	case r.Since != nil && r.Cursor != "":
		parts = append(parts, "backfill page "+strconv.Itoa(r.Pages+1))
	case r.Capped:
		parts = append(parts, "backfill capped")
	}
	if !polled.IsZero() {
		parts = append(parts, "synced "+ago(now.Sub(polled)))
	}
	if r.Failures > 0 {
		parts = append(parts, failureText(r, now)...)
		if problem == "" && (strings.HasPrefix(r.LastError, "HTTP 4") || failureKind(r.LastError) == unstorableReason ||
			r.Failures >= degradedAfter) {
			problem = "failing"
		}
	}
	return strings.Join(parts, ", "), problem
}

// resyncStale is how long an open resync may fail before health degrades: the index is served
// and polled meanwhile, but deletions and form_fields changes wait.
const resyncStale = 24 * time.Hour

// resyncFailText is a failing open resync as health shows it: its last error, how many in a row
// and its next try.
func resyncFailText(f resyncFail, now time.Time) string {
	v := "resync failing: " + discordfmt.Escape(f.reason)
	if f.n > 1 {
		v += " (" + strconv.Itoa(f.n) + "×)"
	}
	if d := f.next.Sub(now).Round(time.Minute); d > 0 {
		v += ", next " + duration.Format(d)
	}
	return v
}

// failureText is a failing repository's last error, how many in a row, and its next try.
func failureText(r *repoRow, now time.Time) []string {
	reason := discordfmt.Escape(r.LastError)
	if r.Failures > 1 {
		reason += " (" + strconv.Itoa(r.Failures) + "×)"
	}
	next := "due"
	if r.NextAt != nil {
		if d := r.NextAt.Sub(now).Round(time.Minute); d > 0 {
			next = "next " + duration.Format(d)
		}
	}
	return []string{reason, next}
}

// degradedAfter is the failures in a row from which a server or connection failure degrades
// health; a 4xx or a page the database refused degrades it at once. A 401 is no repository's
// failure: it is the module's token_rejected state.
const degradedAfter = 3

// stateWord is r's state as health shows it.
func stateWord(r *repoRow) string {
	switch {
	case r.CheckedAt == nil && r.RepoID == 0:
		return "not checked"
	case r.State == stateRenamed:
		return "renamed to " + discordfmt.Escape(r.FullName)
	case r.State == stateNotFound:
		return "not found"
	case r.State == stateIssuesDisabled:
		return "issues disabled"
	case r.State == stateOK:
		return "OK"
	}
	return string(r.State) // private, moved
}

// ago is d as health shows a past time: under a minute "just now", else rounded to minutes.
func ago(d time.Duration) string {
	if d < time.Minute {
		return "just now"
	}
	return duration.Format(d.Round(time.Minute)) + " ago"
}

func plural(n int, one, other string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + other
}
