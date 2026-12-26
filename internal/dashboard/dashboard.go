// Package dashboard is the staff dashboard's server (ADR 0006): a module whose job serves
// HTTP from the bot's process, with the security headers, host check, request log, timeouts
// and body limits of every response, the built single-page app from a directory, Discord
// sign-in under /auth (OAuth2 with PKCE, golang.org/x/oauth2), sessions, and the JSON API under
// /api, where each section a webapi.Provider contributes is mounted behind the access gate; the
// access check reads the member and guild through disgo's REST client (NewAccess). While no
// server is bound, NewSetup's variant serves the SPA and the public routes only. It is an
// Editor: of this module it imports shared packages only (core, db, i18n, people, permissions,
// webapi), besides disgo, pgx, golang.org/x/oauth2 and golang.org/x/sync, and only cmd/kei-kun
// imports it.
//
// Health is OK or Degraded, never Down: the dashboard never takes the bot's health (or the
// container's probe) down, and moderation never depends on it.
package dashboard

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/snowflake/v2"
	"golang.org/x/sync/singleflight"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/permissions"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// healthReader is the host's health report (host.Host), for /api/status.
type healthReader interface {
	Health(ctx context.Context) []core.ModuleHealth
}

// permissionsReport is the bot's permissions against its required set (permissions.Check), for
// /api/setup.
type permissionsReport interface {
	Report() permissions.Report
}

// nameCache names what a health report is about (the client's Caches).
type nameCache interface {
	Channel(id snowflake.ID) (discord.GuildChannel, bool)
	Role(guildID, roleID snowflake.ID) (discord.Role, bool)
	Member(guildID, userID snowflake.ID) (discord.Member, bool)
}

// gatewayState is the gateway's state and latency (the client's gateway), for /api/status.
type gatewayState interface {
	Latency() time.Duration
	Status() gateway.Status
}

// setupState is the binding's state while unbound (binding.Guard, through main), for the setup
// variant's /api/setup: known once a READY was seen and an application check answered;
// publicBot the last answer.
type setupState interface {
	SetupState() (known, publicBot bool)
}

// bindingLog is the binding's log (binding.Store, through main), for /api/binding: up to limit
// of guild's rows with an id below before (0: the newest), newest first, read inside db.Read.
type bindingLog interface {
	BindingLog(ctx context.Context, guild snowflake.ID, before int64, limit int) ([]BindingEntry, error)
}

// locales picks the printer of a request (i18n.Locales): its Accept-Language, then the server
// locale, then English; and the server's, for audit summaries.
type locales interface {
	ForRequest(r *http.Request) *i18n.Printer
	ForServer() *i18n.Printer
}

// Deps are what the dashboard uses from the rest of the process.
type Deps struct {
	Log *slog.Logger     // required
	Now func() time.Time // nil: time.Now
	DB  db.DBTX          // required: the pool, for sessions and the audit trail
	// Read is required: db.Read on the pool, which every list's queries run inside.
	Read func(ctx context.Context, fn func(q db.DBTX) error) error
	// BindingLog is required: the binding's log, for /api/binding.
	BindingLog bindingLog
	GuildID    snowflake.ID // required: the bound server; sessions belong to it
	// ClientID is required: the bot's application ID, the OAuth2 client ID.
	ClientID snowflake.ID
	Access   Access // required: the access check (ADR 0006 §7)
	// Caps is required: the access service, which every request's capabilities come from.
	Caps    capChecker
	Health  healthReader // required: the host's health report
	Gateway gatewayState // required: the client's gateway
	Version string       // the bot's version, for /api/status
	Started time.Time    // when the process started, for /api/status
	// Permissions is the bot's permissions report for /api/setup (permissions.Check); nil: none,
	// the bot counts as in the server.
	Permissions permissionsReport
	// Modules gives the feature modules and their modes; nil: none, and no /api/modules.
	Modules modulesView
	// AccessPage serves the Access page's routes (/api/access...), each with its Cap, mounted as
	// own routes; nil: none.
	AccessPage routeSource
	// Policy is the bot's privacy page for /privacy (privacy.Service); nil: none.
	Policy policyPage
	// Restart restarts the process for /api/restart; nil: refused (409).
	Restart restarter
	// Silent names an inner switch a health row reports silent, by its setting key, as the
	// settings name it and its silent state ("Issue hints", "Issue hints: Shadow"); nil: the key
	// itself.
	Silent func(key string) (name, state core.Msg)
	// Names and Titles are required: they name the channels, roles and members, and the settings
	// groups, that health is about.
	Names  nameCache
	Titles func(group string) core.Msg
	// SelfCache (the client's Caches) and SelfREST (its Rest) are required: the bot's own user
	// for /api/brand and /favicon.png, from the cache, or over REST once before READY.
	SelfCache selfCache
	SelfREST  selfREST
	// People is required: names people and finds members for /api/members (people.Resolver).
	People directory
	// Listed says whether the member cache is complete (the guard's MembersListed); nil: it is.
	Listed func() bool
	// Departed is what the bot recorded about people who left, for /api/members; nil: none.
	Departed departed
	// MemberData deletes what the bot keeps about a member; nil: none, and no route for it.
	MemberData memberData
	// Emoji is required: lists the server's emoji for /api/emoji (the client's Rest).
	Emoji emojiREST
	// Socket is the CLI's Unix socket (ADR 0043 §1), an absolute path; "": none. Install, required
	// with it, puts a settings group's stored value in use.
	Socket  string
	Install installer
	// Locales is required: it picks the printer of each request, which renders its error
	// envelope, plain-text page and section titles, and the server's, which renders the
	// dashboard's own audit summaries (i18n.NewLocales).
	Locales locales
}

// check reports the first missing dependency.
func (deps Deps) check() error {
	switch {
	case deps.Log == nil:
		return errors.New("no logger")
	case deps.DB == nil || deps.Read == nil:
		return errors.New("no database")
	case deps.BindingLog == nil:
		return errors.New("no binding log")
	case deps.GuildID == 0:
		return errors.New("no guild ID")
	case deps.ClientID == 0:
		return errors.New("no application ID")
	case deps.Access == nil:
		return errors.New("no access check")
	case deps.Caps == nil:
		return errors.New("no access service")
	case deps.Gateway == nil:
		return errors.New("no gateway")
	case deps.SelfCache == nil || deps.SelfREST == nil:
		return errors.New("no self user source")
	case deps.People == nil:
		return errors.New("no people resolver")
	case deps.Emoji == nil:
		return errors.New("no emoji source")
	case deps.Locales == nil:
		return errors.New("no locales")
	}
	return deps.checkRest()
}

// checkRest is check for what the health report and the CLI's socket need.
func (deps Deps) checkRest() error {
	if deps.Health == nil {
		return errors.New("no health report")
	}
	if deps.Names == nil || deps.Titles == nil {
		return errors.New("no names for the health report")
	}
	if deps.Socket != "" && deps.Install == nil {
		return errors.New("no settings installer")
	}
	return nil
}

// SetupDeps are what the setup variant uses from the rest of the process.
type SetupDeps struct {
	Log   *slog.Logger     // required
	Now   func() time.Time // nil: time.Now
	State setupState       // required: the binding's state
	// InviteURL is required: the setup link (permissions.SetupInviteURL).
	InviteURL string
	// SelfCache and SelfREST are required: the bot's own user, as in Deps.
	SelfCache selfCache
	SelfREST  selfREST
	Locales   locales // required, as in Deps
}

// check reports the first missing dependency.
func (deps SetupDeps) check() error {
	switch {
	case deps.Log == nil:
		return errors.New("no logger")
	case deps.State == nil:
		return errors.New("no setup state")
	case deps.InviteURL == "":
		return errors.New("no invite URL")
	case deps.SelfCache == nil || deps.SelfREST == nil:
		return errors.New("no self user source")
	case deps.Locales == nil:
		return errors.New("no locales")
	}
	return nil
}

// Dashboard is the dashboard module. Create it with New, or NewSetup while unbound.
type Dashboard struct {
	cfg     Config
	log     *slog.Logger
	now     func() time.Time
	store   *store
	read    func(ctx context.Context, fn func(q db.DBTX) error) error
	binding bindingLog
	access  Access
	caps    capChecker // nil on the setup variant
	health  healthReader
	gateway gatewayState
	version string
	started time.Time
	perms   permissionsReport
	names   nameCache
	titles  func(group string) core.Msg
	modes   modulesView
	data    memberData // nil: none
	page    routeSource
	policy  policyPage // nil: none, as on the setup variant
	restart restarter
	silent  func(key string) (name, state core.Msg)
	// people, listed and departed serve the member search and the CLI; unset on the setup variant.
	people   directory
	listed   func() bool
	departed departed
	// emojis is the server's emoji, for /api/emoji; nil on the setup variant.
	emojis *emojiList
	// selfCache and selfREST give the bot's own user (self); selfTimeout bounds the one fetch
	// (tests shorten it).
	selfCache   selfCache
	selfREST    selfREST
	selfTimeout time.Duration
	// locales picks each request's printer, for its error envelope, plain-text page and section
	// titles, and the server's, for audit summaries.
	locales locales
	// gate decides each /api request; tests replace it (SetGate) to reach routes without a
	// session.
	gate gate
	// checks singleflights access checks per user (§7).
	checks      singleflight.Group
	crossOrigin *http.CrossOriginProtection
	// shutdownTimeout is what requests in flight get once the job ends; tests shorten it.
	shutdownTimeout time.Duration
	handler         http.Handler
	sections        []*webapi.Section
	// local is the CLI's handler and socket where it is served (serveLocal), "" for nowhere; install
	// puts a stored settings group in use for it.
	local   http.Handler
	socket  string
	install installer
	// Sign-in (§6): the client ID, Discord's endpoints (tests replace them), the dashboard's own
	// HTTP client for them, and the login state's per-process seal.
	clientID   snowflake.ID
	endpoints  endpoints
	httpClient *http.Client
	seal       *sealer
	// unbound is the binding's setup state and setupInvite the setup link: set only on the
	// setup variant (NewSetup), which has no store, access, health report or gateway.
	unbound     setupState
	setupInvite string

	mu              sync.Mutex
	addr            net.Addr  // while serving
	localOn         bool      // while serving the socket
	auditFailedAt   time.Time // the last failed audit write
	discordFailedAt time.Time // the last access check Discord failed
	// headerFailedAt is the last unusable client address header from a trusted peer;
	// headerWarnedAt the last one logged at warn.
	headerFailedAt time.Time
	headerWarnedAt time.Time
	// discordFailed is when each user's last access check failed on Discord's side, for the
	// backoff; an entry goes at the user's next check that works or once it is old.
	discordFailed map[snowflake.ID]time.Time
	changed       chan struct{}
	exchanges     fixedWindow          // token exchanges (§6)
	logins        fixedWindow          // sign-ins started
	loginsByAddr  map[string]int       // sign-ins started per client address, in logins' window
	setups        addrWindow           // GET /api/setup per client address
	brands        addrWindow           // GET /api/brand per client address
	usedStates    map[string]time.Time // login states a callback used, until they expire
	fetchedSelf   *discord.User        // the bot's user from GET /users/@me, before READY
	// backoff blocks client addresses with too many failed sign-ins; addrHashKey keys their
	// hashes in logs.
	backoff     *backoff
	addrHashKey []byte
	// limiter counts signed-in requests per user (ADR 0013 §3).
	limiter *userLimiter
}

var (
	_ core.Worker   = (*Dashboard)(nil)
	_ core.Reporter = (*Dashboard)(nil)
	_ core.Capable  = (*Dashboard)(nil)
)

// New returns the dashboard for cfg, with the providers' sections in navigation order: the web server
// when cfg is on, and the CLI's API on deps.Socket either way (ADR 0043 §3). It fails, never panics, for a missing dependency, a bad or repeated section
// name, a malformed or repeated path, two handlers for one method and path, a registration
// outside a provider's API, a route without a capability (outside Need, or under core.Public)
// or under one nobody declared, a section Cap likewise, or a pattern http.ServeMux refuses or
// finds in conflict.
func New(cfg Config, deps Deps, providers ...webapi.Provider) (*Dashboard, error) {
	if err := deps.check(); err != nil {
		return nil, err
	}
	d, err := newDashboard(cfg, deps.Log, deps.Now, deps.SelfCache, deps.SelfREST, deps.Locales)
	if err != nil {
		return nil, err
	}
	d.store = newStore(deps.DB, deps.GuildID)
	d.read, d.binding = deps.Read, deps.BindingLog
	d.access, d.caps, d.health, d.gateway = deps.Access, deps.Caps, deps.Health, deps.Gateway
	d.version, d.started = deps.Version, deps.Started
	d.perms, d.names, d.titles = deps.Permissions, deps.Names, deps.Titles
	d.modes, d.data = deps.Modules, deps.MemberData
	d.restart, d.silent = deps.Restart, deps.Silent
	d.page, d.policy = deps.AccessPage, deps.Policy
	d.clientID = deps.ClientID
	d.people, d.departed, d.listed = deps.People, deps.Departed, deps.Listed
	if d.listed == nil {
		d.listed = func() bool { return true }
	}
	d.emojis = newEmojiList(deps.Emoji, deps.GuildID, d.now, deps.Log)
	d.socket, d.install = deps.Socket, deps.Install
	d.gate = d.signedIn
	if d.sections, err = collectSections(providers); err != nil {
		return nil, err
	}
	if d.local, err = d.mountLocal(d.sections); err != nil {
		return nil, err
	}
	if !cfg.On() {
		return d, nil
	}
	api, err := d.mountAPI(d.ownRoutes(), d.sections, d.ownGate, d.currentGate, d.notFound)
	if err != nil {
		return nil, err
	}
	if err := d.mountWeb(api, http.HandlerFunc(d.login), http.HandlerFunc(d.callback)); err != nil {
		return nil, err
	}
	return d, nil
}

// mountWeb sets the web server's handler: api, login and callback, the static files and the public pages
// behind the middleware.
func (d *Dashboard) mountWeb(api, login, callback http.Handler) error {
	mux, err := d.routes(api, login, callback)
	if err != nil {
		return fmt.Errorf("routes: %w", err)
	}
	d.handler = d.middleware(mux)
	return nil
}

// NewSetup returns the setup variant for cfg (which must be on), served while no server is bound
// (ADR 0012 §4): the module dashboard with the static files, /favicon.png, /api/setup and
// /api/brand, and the same middleware. Every other /api route is 401 unauthenticated and
// /auth/login and /auth/callback redirect to /. No sessions, no sweep, no access check, no
// token exchange.
func NewSetup(cfg Config, deps SetupDeps) (*Dashboard, error) {
	if !cfg.On() {
		return nil, errors.New("no base URL")
	}
	if err := deps.check(); err != nil {
		return nil, err
	}
	d, err := newDashboard(cfg, deps.Log, deps.Now, deps.SelfCache, deps.SelfREST, deps.Locales)
	if err != nil {
		return nil, err
	}
	d.unbound, d.setupInvite = deps.State, deps.InviteURL
	api, err := d.mountAPI(d.publicRoutes(), nil, d.ownGate, d.currentGate, d.unauthenticated)
	if err != nil {
		return nil, err
	}
	toRoot := http.HandlerFunc(d.toRoot)
	if err := d.mountWeb(api, toRoot, toRoot); err != nil {
		return nil, err
	}
	return d, nil
}

// newDashboard is what both variants share: the clock (nil: time.Now), the bot's own user, the
// locales, the limits and the sign-in's seal.
func newDashboard(cfg Config, log *slog.Logger, now func() time.Time, sc selfCache, sr selfREST, l locales,
) (*Dashboard, error) {
	if now == nil {
		now = time.Now
	}
	seal, err := newSealer()
	if err != nil {
		return nil, err
	}
	d := &Dashboard{
		cfg:             cfg,
		log:             log.With(slog.String("module", "dashboard")),
		now:             now,
		selfCache:       sc,
		selfREST:        sr,
		locales:         l,
		selfTimeout:     discordTimeout,
		crossOrigin:     http.NewCrossOriginProtection(),
		shutdownTimeout: shutdownTimeout,
		changed:         make(chan struct{}),
		discordFailed:   map[snowflake.ID]time.Time{},
		loginsByAddr:    map[string]int{},
		setups:          addrWindow{byAddr: map[string]int{}},
		brands:          addrWindow{byAddr: map[string]int{}},
		usedStates:      map[string]time.Time{},
		backoff:         newBackoff(),
		limiter:         newUserLimiter(),
		addrHashKey:     randomKey(),
		endpoints:       discordEndpoints(discordBase),
		httpClient:      &http.Client{Timeout: discordTimeout},
		seal:            seal,
	}
	if cfg.On() {
		d.logProxies()
	}
	return d, nil
}

// setupMode reports whether d is the setup variant (NewSetup).
func (d *Dashboard) setupMode() bool { return d.unbound != nil }

// Name implements core.Module.
func (d *Dashboard) Name() string { return "dashboard" }

// Jobs implements core.Worker: with a web server, serve, sweep (expired sessions, hourly; not in setup
// mode) and self (the bot's user before READY, once); with a socket, cli.
func (d *Dashboard) Jobs() []core.Job {
	var jobs []core.Job
	if d.cfg.On() {
		jobs = append(jobs, core.Job{Name: "serve", Run: d.serve})
		if !d.setupMode() {
			jobs = append(jobs, core.Every("sweep", func() time.Duration { return sweepEvery }, d.sweep))
		}
		jobs = append(jobs, core.Job{Name: "self", Run: d.fetchSelf})
	}
	if d.socket != "" {
		jobs = append(jobs, core.Job{Name: "cli", Run: d.serveLocal})
	}
	return jobs
}

// problemWindow is how long a failed audit write or a failed access check on Discord's side
// keeps the row Degraded.
const problemWindow = 5 * time.Minute

// Health implements core.Reporter: Degraded within 5 minutes of a failed audit write, while the CLI's
// socket isn't served, and for what webHealth finds with a web server; never Down. The causes are in
// the log.
func (d *Dashboard) Health(ctx context.Context) core.Health {
	d.mu.Lock()
	auditAt, cliDown := d.auditFailedAt, d.socket != "" && !d.localOn
	d.mu.Unlock()
	now := d.now()
	var h core.Health
	if d.cfg.On() {
		d.webHealth(ctx, &h, now)
	}
	if recent(auditAt, now) {
		h.Add(core.Problem{State: core.StateDegraded, Text: msgHealthAuditFailed()})
	}
	if cliDown {
		h.Add(core.Problem{State: core.StateDegraded, Text: msgHealthCli()})
	}
	return h
}

// webHealth adds the web server's problems to h: not serving, the web directory not built, within 5
// minutes of an access check Discord failed or an unusable client address, no trusted proxies. It
// counts the live sessions, up to sessionCountCap; not in setup mode.
func (d *Dashboard) webHealth(ctx context.Context, h *core.Health, now time.Time) {
	d.mu.Lock()
	addr, discordAt, headerAt := d.addr, d.discordFailedAt, d.headerFailedAt
	d.mu.Unlock()
	problem := func(text core.Msg) { h.Add(core.Problem{State: core.StateDegraded, Text: text}) }
	if addr == nil {
		problem(msgHealthNotServing())
	}
	if root, ok := d.openWeb(); ok {
		_ = root.Close() // read-only
	} else {
		problem(msgHealthWebMissing())
	}
	if recent(discordAt, now) {
		problem(msgHealthDiscordFailed())
	}
	if recent(headerAt, now) {
		problem(msgHealthHeader())
	}
	if !d.cfg.backoffOn() {
		problem(msgHealthProxies())
	}
	if !d.setupMode() {
		h.Headline(msgHealthSessions(), d.sessionCount(ctx, now))
	}
}

// recent reports whether at, zero for never, is less than problemWindow before now.
func recent(at, now time.Time) bool { return !at.IsZero() && now.Sub(at) < problemWindow }

// noteProblem records when an audit write or a Discord check failed, for Health.
func (d *Dashboard) noteProblem(at *time.Time) {
	d.mu.Lock()
	*at = d.now()
	d.mu.Unlock()
}

// setServing records the address served on, nil for none, and wakes whoever waits for a change.
func (d *Dashboard) setServing(addr net.Addr) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.addr = addr
	d.wake()
}

// wake tells whoever waits that what is served changed; d.mu is held.
func (d *Dashboard) wake() {
	close(d.changed)
	d.changed = make(chan struct{})
}

// randomKey is 32 bytes from crypto/rand, for a key the process holds only in memory.
func randomKey() []byte {
	k := make([]byte, 32)
	_, _ = rand.Read(k) // crypto/rand.Read never fails
	return k
}
