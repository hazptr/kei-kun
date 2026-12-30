// Package github links the server to its public GitHub repositories (ADR 0011): an index of their
// issues and pull requests kept by polling, references to them in messages, a local issue search
// and support hints.
package github

import (
	"context"
	"log/slog"
	"maps"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/extstatus"
	"github.com/hazptr/kei-kun/internal/failtext"
	"github.com/hazptr/kei-kun/internal/github/filing"
	"github.com/hazptr/kei-kun/internal/github/internal/queries"
	"github.com/hazptr/kei-kun/internal/githubapi"
	"github.com/hazptr/kei-kun/internal/imagetext"
	"github.com/hazptr/kei-kun/internal/memsize"
	"github.com/hazptr/kei-kun/internal/posthere"
	"github.com/hazptr/kei-kun/internal/shadowlog"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// shadowLog keeps what the module would have done (shadowlog.Recorder). Record never waits.
type shadowLog interface {
	Record(ctx context.Context, e shadowlog.Entry)
}

// apiClient is what the module asks of GitHub's API (githubapi.Client). Its errors have fixed texts, which
// last_error and health show.
type apiClient interface {
	Repo(ctx context.Context, repo string, repoID int64) (githubapi.Repo, error)
	IssuesURL(repoID int64, q url.Values) string
	Issues(ctx context.Context, rawURL, etag string) (githubapi.Page, error)
	Issue(ctx context.Context, kind githubapi.Kind, repoID int64, number int) (githubapi.Item, error)
	Closings(ctx context.Context, repo string, repoID int64, numbers []int) (map[int]githubapi.Closing, error)
	Rate(resource string) (githubapi.Rate, bool)
	Allowed(kind githubapi.Kind) error
	TokenOK(ctx context.Context) bool
	TokenRejected() bool
}

// Module is the GitHub module (ADR 0011): the index of issues and pull requests, what answers from
// it, and filing issues (package filing).
type Module struct {
	settings core.Source[Settings]
	pool     *pgxpool.Pool
	guild    snowflake.ID
	client   apiClient
	// token is GITHUB_TOKEN (or GITHUB_TOKEN_FILE's content); "" none. Never logged.
	token string
	// catalogSrc is the extension catalog (§8); nil: no catalog job.
	catalogSrc Catalog
	would      shadowLog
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
	// lookupTimeout is a live lookup's whole time, githubapi.LiveTimeout; tests shrink it.
	lookupTimeout time.Duration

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

	// catalog is the catalog job's last build, nil before the first; issues is where its
	// snapshot is published and hints read it. openChanged is set by an item write that changed
	// an open issue, and cleared by the job when it rebuilds.
	catalog     atomic.Pointer[catalogBuild]
	issues      *extissues.Service
	updates     *extstatus.Service // the status updates hints tell of
	openChanged atomic.Bool

	limits *refLimits // the references' limits and the paused channels (§6)

	hintLimits *hintLimits  // the hints' in-memory limits (§9)
	hintsSent  atomic.Int64 // hints sent since the start
	// hintsFromImages counts those of them about an extension an image names.
	hintsFromImages atomic.Int64
	// wouldHints counts the hints trial or Shadow only logged since the start.
	wouldHints atomic.Int64
	// scopeMisses counts the authors the cache couldn't resolve for a scope since the start: they
	// are in no scope, so hints and the reference limit apply (ADR 0018 §9).
	scopeMisses atomic.Int64

	discord Discord
	// postHere puts /issue search's answers in the channel.
	postHere *posthere.Poster
	queue    *actionq.Queue    // the references' replies and the hints, off the chain, keyed by channel
	size     func(v any) int64 // estimates what a queued reply holds (a memsize.Sizer)
	// stepDB is what the chain step reads from (the repositories in use, a thread's stored
	// hints): the pool; tests hang it.
	stepDB queries.DBTX
	// resolve is a reply's lookup of one reference: Lookup; tests stub it.
	resolve func(ctx context.Context, repo string, number int) (Ref, bool, error)

	// inShadow: the module runs in Shadow (ADR 0020 §1), set by EnterShadow before it is
	// registered and fixed for the run: references and hints are logged, never sent (hints on
	// as trial); the sync job runs as On.
	inShadow bool
	// wouldReply counts the reference replies Shadow logged since the start.
	wouldReply atomic.Int64

	// Fixed replies (ADR 0027). mentionLimits is what a member's mentions may be; fixNames the
	// repositories' names on GitHub, lower case, to their keys, as the job last read them (nil before);
	// queryFails counts the closing query's failures in a row by repository, while it has closings to ask
	// about, under mu; fixedSent and wouldFix the replies sent, and in trial or Shadow only logged, since the
	// start. The job's alone: fixFailed is when a channel's last try came to nothing, while one is due
	// there, and tellFrom since when it waits for the member cache (zero: it doesn't).
	mentionLimits *refLimits
	fixNames      atomic.Pointer[map[string]string]
	queryFails    map[string]int
	fixFailed     map[snowflake.ID]time.Time
	tellFrom      time.Time
	fixedSent     atomic.Int64
	wouldFix      atomic.Int64

	// filed is where the fixes job's look at filed issues is (filed.go).
	filed filedRun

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
	_ imagetext.Taker   = (*Module)(nil)
)

// Permissions is what the module's replies need (§11): seeing the channel, sending in it and in
// its threads, embeds, and reading the history of the message it replies to; and what the posted
// answers of /issue search do. Fixed whatever the settings.
const Permissions = posthere.Permissions | discord.PermissionReadMessageHistory

// Deps are what the module works with.
type Deps struct {
	Settings core.Source[Settings]
	Pool     *pgxpool.Pool
	GuildID  snowflake.ID
	Client   apiClient // GitHub's API with Token (githubapi.Client)
	// Token is the GitHub token, "" when none is configured: the module then requests nothing (§3).
	Token string
	// Catalog lists the extensions hints match (§8; extindex.Service).
	Catalog Catalog
	// Issues is where the extensions' open issues are published, for the hints and for other features.
	Issues *extissues.Service
	// Updates are the status updates hints tell of; nil: none.
	Updates *extstatus.Service
	Discord Discord         // for the references' replies
	Filing  *filing.Service // the filing half (ADR 0026), nil in tests without it
	Would   shadowLog       // keeps what Shadow and the trials would send
	Now     func() time.Time
	Log     *slog.Logger
}

// New returns the module.
func New(d Deps) *Module {
	log := d.Log.With(slog.String("module", "github"))
	m := &Module{
		settings: d.Settings, pool: d.Pool, guild: d.GuildID, client: d.Client, token: d.Token, catalogSrc: d.Catalog,
		issues: d.Issues, updates: d.Updates,
		would: d.Would, now: d.Now, log: log, discord: d.Discord, queue: actionq.New(replyConfig(d.Discord.Global), d.Now, log), size: memsize.New().Of,
		postHere: d.Discord.PostHere.Poster("github", "/post", posthere.Options{}),
		limits:   newRefLimits(), mentionLimits: newRefLimits(), hintLimits: newHintLimits(), stepDB: d.Pool,
		budget: func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(ctx, runBudget)
		},
		perPage: perPage, maxPages: maxPages, minPerPage: minPerPage, maxConfirms: maxConfirms,
		catalogBudget: catalogBudget, lookupTimeout: githubapi.LiveTimeout,
		polls: map[string]pollMark{}, resyncs: map[string]*resyncRun{}, resyncFails: map[string]resyncFail{},
		live: newLookups(), queryFails: map[string]int{}, filed: filedRun{repos: map[int64]*filedRepo{}, aside: map[int64]time.Time{}},
		fixFailed: map[snowflake.ID]time.Time{}, filing: d.Filing,
	}
	m.resolve = m.Lookup
	d.Updates.Report(func() bool {
		s := m.settings.Current()
		return m.hinting(&s) && !m.trialHints(&s)
	})
	return m
}

// Name implements core.Module.
func (*Module) Name() string { return "github" }

// Title implements webapi.Provider.
func (*Module) Title() core.Msg { return msgSectionTitle() }

// Cap implements webapi.Provider.
func (*Module) Cap() core.CapID { return webapi.CapUse }

// API implements webapi.Provider: the Fixes page (ADR 0027 §6), the labels its settings offer and the filing half's routes (ADR 0026 §13).
func (m *Module) API(r *webapi.Router) {
	webapi.Get(r.Need(capSettingsView), PathFixes, m.listFixes)
	webapi.Get(r.Need(capSettingsView), PathLabels, m.listLabels)
	if m.filing != nil {
		m.filing.API(r)
	}
}

// Components implements core.Interactive: Post here (ADR 0033) and filing's components.
func (m *Module) Components(r handler.Router) {
	m.postHere.Mount(r)
	if m.filing != nil {
		m.filing.Components(r)
	}
}

// ComponentCaps implements core.Interactive.
func (m *Module) ComponentCaps() map[string]core.CapID {
	caps := map[string]core.CapID{}
	m.postHere.Caps(caps)
	if m.filing != nil {
		maps.Copy(caps, m.filing.ComponentCaps())
	}
	return caps
}

// EnterShadow implements core.Shadowable: from here references and hints are logged as would-be
// replies and none is sent (the host registers no /issue). Called once,
// before the host starts it.
func (m *Module) EnterShadow() {
	m.inShadow = true
	if m.filing != nil {
		m.filing.EnterShadow()
	}
}

// trialHints reports whether hints that run are logged instead of sent: hints trial, or any
// hints that run while the module is in Shadow (on behaves as trial).
func (m *Module) trialHints(s *Settings) bool {
	return s.Hints == HintsTrial || (m.inShadow && s.Hints != HintsOff)
}

// Permissions implements core.Permissioned.
func (*Module) Permissions() discord.Permissions { return Permissions }

// Jobs implements core.Worker: filing's jobs, which have their own credential (in Shadow without the
// one that sends), and with a token
// (without one the module requests nothing for the index and answers as if it were empty, §3) the
// sync job every 30 s, the reply queue's workers
// (references and hints; `actions`, which outlive it until Drain), and with a catalog the catalog job (§8), which
// looks every 10 s for a reason to rebuild the map, and the fixes job every 30 s (ADR 0027), which
// looks up what closed the issues members filed too. With no repositories a sync run requests
// nothing either.
func (m *Module) Jobs() []core.Job {
	var jobs []core.Job
	if m.filing != nil {
		jobs = append(jobs, m.filing.Job())
		if !m.inShadow {
			jobs = append(jobs, m.filing.SendJob())
		}
	}
	if m.token == "" {
		return jobs
	}
	jobs = append(jobs, core.Every("sync", func() time.Duration { return syncEvery }, m.sync), m.queue.Job())
	if m.catalogSrc != nil {
		jobs = append(jobs, core.Every("catalog", func() time.Duration { return catalogTick }, m.catalogRun),
			core.Every("fixes", func() time.Duration { return fixesTick }, m.fixesJob))
	}
	return jobs
}

// Drain implements core.Drainer: it sends the queued replies within ctx and stops the reply
// queue's workers. If ctx ends first it cancels the running replies, drops what is still queued
// (counted and logged) and returns an error.
func (m *Module) Drain(ctx context.Context) error {
	return m.queue.Drain(ctx) //nolint:wrapcheck // the host names the module
}

// Health implements core.Reporter: no repositories; a problem with repositories and no token (§3);
// otherwise the items, the oldest sync, the rate limit, the live lookups given up, a cut catalog
// and a group per repository, with a problem while the token is rejected, hints run without a
// catalog to match (invalid extension settings, no repositories, no extensions yet), and per
// repository in any state but ok or failing. Hints on without a repository that has extension issues
// are a problem too: nothing would get one. Never Down. github.hints and github.fixed are silent while trial keeps
// the hints and the fixed replies silent in a module On with repositories (ADR 0020 §1; in Shadow the host shows the
// mode). Filing's figures and problems come after the index's.
func (m *Module) Health(ctx context.Context) core.Health {
	s := m.settings.Current()
	var h core.Health
	if s.Hints == HintsTrial && !m.inShadow && len(s.Repositories) > 0 {
		h.Silent = []string{"github.hints"}
	}
	if s.Fixed == FixedTrial && !m.inShadow && len(s.Repositories) > 0 {
		h.Silent = append(h.Silent, "github.fixed")
	}
	switch {
	case len(s.Repositories) == 0:
		h.Headline(msgHealthRepositories(), msgHealthNone())
	case m.token == "":
		h.Add(core.Problem{State: core.StateDegraded, Text: msgHealthNoToken()})
	default:
		m.indexHealth(ctx, &s, &h)
	}
	if s.Hints != HintsOff && !matches(&s) {
		h.Add(core.Problem{
			State: core.StateDegraded, Subject: msgHealthHints(), Text: msgHealthFixedNoMatch(),
			Fix: core.FixSetting("github", "repositories"), Part: "github.hints",
		})
	}
	if m.filing != nil {
		m.filing.Health(ctx, &h)
	}
	return h
}

// indexHealth adds the index's part to h, and the references' and hints' while they run.
func (m *Module) indexHealth(ctx context.Context, s *Settings, h *core.Health) {
	rows, err := listRepos(ctx, m.pool, m.guild)
	var counts map[string]int
	if err == nil {
		counts, err = countItems(ctx, m.pool, m.guild)
	}
	if err != nil {
		m.log.WarnContext(ctx, "read index for health", slog.Any("err", err))
		h.Add(core.NoStatus())
		return
	}
	in := indexState{rows: rows, counts: counts, polled: map[string]time.Time{}}
	m.mu.Lock()
	for repo, p := range m.polls {
		in.polled[repo] = p.polled
	}
	in.resyncs = maps.Clone(m.resyncFails)
	m.mu.Unlock()
	if r, ok := m.client.Rate(githubapi.CoreResource); ok {
		in.rate = &r
	}
	now := m.now()
	if m.client.TokenRejected() {
		h.Add(core.Problem{State: core.StateDegraded, Text: msgHealthTokenRejected()})
	}
	n, valid := m.catalogConfigured()
	catalogHealth(m.catalog.Load(), n, valid, s.Hints, h)
	reposHealth(h, s.Repositories, &in, now)
	h.Technical(msgHealthGivenUp(), int64(m.live.givenUpCount()))
	m.fixesHealth(ctx, s, h)
	m.filedHealth(h)
	if !s.References && s.Hints == HintsOff && !m.fixing(s) {
		return
	}
	h.Technical(msgHealthScopeMisses(), m.scopeMisses.Load())
	m.repliesHealth(ctx, s, now, h)
}

// catalogConfigured is the catalog source's repository count and validity; with no source (no
// catalog job) there is nothing to say of it.
func (m *Module) catalogConfigured() (n int, valid bool) {
	if m.catalogSrc == nil {
		return 1, true
	}
	return m.catalogSrc.Configured()
}

// repliesHealth adds the hints' figures (sent and from images since the start), what was only logged
// (in Shadow the reference replies, in trial or Shadow the hints), a problem per
// paused channel picked for references, hints or fixed replies, and the reply queue.
func (m *Module) repliesHealth(ctx context.Context, s *Settings, now time.Time, h *core.Health) {
	if s.Hints != HintsOff {
		h.Groups = append(h.Groups, core.Group{Title: msgHealthHints(), Figures: []core.Figure{
			{Label: msgHealthSent(), Value: core.Count(m.hintsSent.Load())},
			{Label: msgHealthFromImages(), Value: core.Count(m.hintsFromImages.Load())},
		}})
	}
	shadow := core.Group{Title: msgHealthShadow()}
	if s.References && m.inShadow {
		shadow.Figures = append(shadow.Figures, core.Figure{Label: msgHealthWouldReply(), Value: core.Count(m.wouldReply.Load())})
	}
	if s.Hints != HintsOff && m.trialHints(s) {
		shadow.Figures = append(shadow.Figures, core.Figure{Label: msgHealthWouldHint(), Value: core.Count(m.wouldHints.Load())})
	}
	if len(shadow.Figures) > 0 {
		h.Groups = append(h.Groups, shadow)
	}
	var paused []core.Problem
	for _, ch := range m.limits.pausedChannels(now) {
		// A channel where none runs any more has nothing to fix, nor one nobody picked: with
		// reference_scope all, a channel closed to the bot is no problem of the references'.
		if (s.References && s.ReferenceScope != ReferencesAll && m.referenceChannel(s, ch)) || (s.Hints != HintsOff && m.listedForHints(s, ch)) || m.listedForFixed(s, ch) {
			paused = append(paused, core.Problem{
				State: core.StateDegraded, Subject: core.ChannelID(ch), Text: core.MsgHealthMissingPermissions(),
			})
		}
	}
	h.AddAll(paused)
	m.queue.Report(ctx, h, msgHealthReplies())
}

// listedForHints reports whether ch is one of hint_channels or a thread under one.
func (m *Module) listedForHints(s *Settings, ch snowflake.ID) bool {
	_, ok := m.under(s.HintChannels, ch)
	return ok
}

// listedForFixed reports whether fixed replies go to ch.
func (m *Module) listedForFixed(s *Settings, ch snowflake.ID) bool {
	_, ok := m.under(s.FixedChannels, ch)
	return ok && m.fixing(s)
}

// indexState is what health shows of the index: the stored rows and item counts, each
// repository's last whole poll and failing resync, and the rate limit.
type indexState struct {
	rows    []repoRow
	counts  map[string]int
	polled  map[string]time.Time
	resyncs map[string]resyncFail
	rate    *githubapi.Rate // nil: not known yet
}

// reposHealth adds the index to h: the items of all repositories, the oldest of their last syncs, the
// rate limit, and a group per configured repository in settings order; a problem for each in any
// state but ok, failing with a 4xx, failing for the third time in a row, or whose open resync has
// failed for a day.
func reposHealth(h *core.Health, confs []Repository, in *indexState, now time.Time) {
	byRepo := make(map[string]*repoRow, len(in.rows))
	for i := range in.rows {
		byRepo[in.rows[i].Repo] = &in.rows[i]
	}
	var problems []core.Problem
	groups := make([]core.Group, 0, len(confs))
	items := 0
	var oldest time.Time
	for i, c := range confs {
		r := byRepo[c.Repo]
		if r == nil { // added on the next run
			r = &repoRow{Repo: c.Repo, State: stateOK}
		}
		polled := in.polled[c.Repo]
		items += in.counts[c.Repo]
		if i == 0 || polled.Before(oldest) {
			oldest = polled
		}
		g, p := repoHealth(r, in.counts[c.Repo], polled, in.resyncs[c.Repo], now)
		groups = append(groups, g)
		if p != nil {
			problems = append(problems, *p)
		}
	}
	h.Headline(msgHealthItems(), core.Count(items))
	h.Headline(msgHealthSynced(), core.At(oldest))
	if r := in.rate; r != nil {
		h.Headline(msgHealthRate(), core.Ratio{N: int64(r.Remaining), Of: int64(r.Limit)})
		h.Figure(msgHealthRateReset(), core.At(r.Reset))
	}
	h.AddGroups(groups)
	h.AddAll(problems)
}

// healthName is how health names a repository: GitHub's casing while the name is the
// configured one, the configured key otherwise (a renamed repository's new name is its state).
func healthName(r *repoRow) string {
	if r.FullName != "" && strings.EqualFold(r.FullName, r.Repo) {
		return r.FullName
	}
	return r.Repo
}

// repoHealth is r's group, Degraded while anything of it fails, and its problem, nil when it has
// none.
func repoHealth(r *repoRow, items int, polled time.Time, resync resyncFail, now time.Time) (core.Group, *core.Problem) {
	name := core.Literal(healthName(r))
	g := core.Group{Title: name}
	add := func(label core.Msg, v core.Value) { g.Figures = append(g.Figures, core.Figure{Label: label, Value: v}) }
	problem := func(text core.Msg, retry time.Time) *core.Problem {
		return &core.Problem{
			State: core.StateDegraded, Subject: name, Text: text, Retry: retry, Fix: core.FixSetting("github", "repositories"),
		}
	}
	add(msgHealthItems(), core.Count(items))
	add(msgHealthSynced(), core.At(polled))
	switch {
	case r.Since != nil && r.Cursor != "":
		add(msgHealthBackfillPage(), core.Count(r.Pages+1))
	case r.Capped:
		add(msgHealthBackfill(), msgHealthCapped())
	}
	var p *core.Problem
	if r.State != stateOK {
		g.State = core.StateDegraded
		p = problem(msgHealthRepoState(string(r.State), r.FullName), time.Time{})
	}
	if r.Failures > 0 {
		g.State = core.StateDegraded
		var next time.Time
		if r.NextAt != nil {
			next = *r.NextAt
		}
		reason := failtext.Msg(r.LastError)
		add(msgHealthError(), reason)
		add(msgHealthFailures(), core.Count(r.Failures))
		add(msgHealthNext(), core.At(next))
		if p == nil && (strings.HasPrefix(r.LastError, "HTTP 4") || failureKind(r.LastError) == unstorableReason ||
			r.Failures >= degradedAfter) {
			p = problem(reason, next)
		}
	}
	if resync.n > 0 {
		g.State = core.StateDegraded
		reason := failtext.Msg(resync.reason)
		add(msgHealthResyncError(), reason)
		add(msgHealthResyncFailures(), core.Count(resync.n))
		add(msgHealthResyncNext(), core.At(resync.next))
		if p == nil && now.Sub(resync.since) > resyncStale {
			p = problem(msgHealthResyncFailing(reason), resync.next)
		}
	}
	return g, p
}

// resyncStale is how long an open resync may fail before health degrades: the index is served
// and polled meanwhile, but deletions and form_fields changes wait.
const resyncStale = 24 * time.Hour

// degradedAfter is the failures in a row from which a server or connection failure degrades
// health; a 4xx or a page the database refused degrades it at once. A 401 is no repository's
// failure: it is the module's token_rejected state.
const degradedAfter = 3
