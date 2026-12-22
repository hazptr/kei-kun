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
	"strings"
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
// /api/status.
type permissionsReport interface {
	Report() permissions.Report
}

// commandsState is the slash commands' registration (cmdsync's State, through main), for
// /api/status: pending while not registered; refused when Discord refused for want of access
// (not in the server, or without the applications.commands scope), which the invite link fixes.
type commandsState interface {
	CommandsState() (pending, refused bool)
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
	// Permissions is the bot's permissions report for /api/status and /api/setup
	// (permissions.Check); nil: none, and /api/setup reports the bot in the server.
	Permissions permissionsReport
	// Commands is the slash commands' registration for /api/status; nil: none.
	Commands commandsState
	// Modules gives /api/modules the feature modules' modes; nil: none listed.
	Modules modulesView
	// AccessPage serves the Access page's routes (/api/access...), each with its Cap, mounted as
	// own routes; nil: none.
	AccessPage routeSource
	// Restart restarts the process for /api/restart; nil: refused (409).
	Restart restarter
	// Silent names an inner switch a health row reports silent, by its setting key, as the
	// settings name its silent state ("Prefix: silent"); nil: the key itself.
	Silent func(key string) core.Msg
	// SelfCache (the client's Caches) and SelfREST (its Rest) are required: the bot's own user
	// for /api/brand and /favicon.png, from the cache, or over REST once before READY.
	SelfCache selfCache
	SelfREST  selfREST
	// People is required: names people and finds members for /api/members (people.Resolver).
	People directory
	// Departed is what the bot recorded about people who left, for /api/members; nil: none.
	Departed departed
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
	case deps.Health == nil:
		return errors.New("no health report")
	case deps.Gateway == nil:
		return errors.New("no gateway")
	case deps.SelfCache == nil || deps.SelfREST == nil:
		return errors.New("no self user source")
	case deps.People == nil:
		return errors.New("no people resolver")
	case deps.Locales == nil:
		return errors.New("no locales")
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
	cmds    commandsState
	modes   modulesView
	page    routeSource
	restart restarter
	silent  func(key string) core.Msg
	// people and departed serve the member search; unset on the setup variant.
	people   directory
	departed departed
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
	gates           []RouteGate // Routes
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
	lastErr         error     // why it isn't serving, if it failed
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

// New returns the dashboard for cfg (which must be on), with the providers' sections in
// navigation order. It fails, never panics, for a missing dependency, a bad or repeated section
// name, a malformed or repeated path, two handlers for one method and path, a registration
// outside a provider's API, a route without a capability (outside Need, or under core.Public)
// or under one nobody declared, a section Cap likewise, or a pattern http.ServeMux refuses or
// finds in conflict.
func New(cfg Config, deps Deps, providers ...webapi.Provider) (*Dashboard, error) {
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
	d.store = newStore(deps.DB, deps.GuildID)
	d.read, d.binding = deps.Read, deps.BindingLog
	d.access, d.caps, d.health, d.gateway = deps.Access, deps.Caps, deps.Health, deps.Gateway
	d.version, d.started = deps.Version, deps.Started
	d.perms, d.cmds = deps.Permissions, deps.Commands
	d.modes, d.restart, d.silent = deps.Modules, deps.Restart, deps.Silent
	d.page = deps.AccessPage
	d.clientID = deps.ClientID
	d.people, d.departed = deps.People, deps.Departed
	d.gate = d.signedIn
	api, err := d.mountAPI(d.ownRoutes(), providers, d.notFound)
	if err != nil {
		return nil, err
	}
	mux, err := d.routes(api, http.HandlerFunc(d.login), http.HandlerFunc(d.callback))
	if err != nil {
		return nil, fmt.Errorf("routes: %w", err)
	}
	d.handler = d.middleware(mux)
	return d, nil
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
	api, err := d.mountAPI(d.publicRoutes(), nil, d.unauthenticated)
	if err != nil {
		return nil, err
	}
	toRoot := http.HandlerFunc(d.toRoot)
	mux, err := d.routes(api, toRoot, toRoot)
	if err != nil {
		return nil, fmt.Errorf("routes: %w", err)
	}
	d.handler = d.middleware(mux)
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
	d.logProxies()
	return d, nil
}

// setupMode reports whether d is the setup variant (NewSetup).
func (d *Dashboard) setupMode() bool { return d.unbound != nil }

// Name implements core.Module.
func (d *Dashboard) Name() string { return "dashboard" }

// Jobs implements core.Worker: serve, sweep (expired sessions, hourly; not in setup mode) and
// self (the bot's user before READY, once).
func (d *Dashboard) Jobs() []core.Job {
	if d.setupMode() {
		return []core.Job{{Name: "serve", Run: d.serve}, {Name: "self", Run: d.fetchSelf}}
	}
	return []core.Job{
		{Name: "serve", Run: d.serve},
		core.Every("sweep", func() time.Duration { return sweepEvery }, d.sweep),
		{Name: "self", Run: d.fetchSelf},
	}
}

// problemWindow is how long a failed audit write or a failed access check on Discord's side
// keeps the row Degraded.
const problemWindow = 5 * time.Minute

// Health implements core.Reporter: Degraded while not serving (with the listen error), while
// the web directory isn't built, or within 5 minutes of a failed audit write or an access
// check Discord failed; never Down. Its fields are the listen address, the web directory and
// the live sessions (counted up to sessionCountCap; not in setup mode).
func (d *Dashboard) Health(ctx context.Context) core.Health {
	return d.healthReport(ctx, true)
}

// healthReport is Health; without full it leaves out what only Administrators see on the
// dashboard (the listen address, the web directory and the listen error), for /api/status.
func (d *Dashboard) healthReport(ctx context.Context, full bool) core.Health {
	d.mu.Lock()
	addr, lastErr, auditAt, discordAt, headerAt := d.addr, d.lastErr, d.auditFailedAt, d.discordFailedAt, d.headerFailedAt
	d.mu.Unlock()
	now := d.now()
	var problems []string
	listen := d.cfg.Listen
	switch {
	case addr != nil:
		listen = addr.String()
	case lastErr != nil && full:
		problems = append(problems, fmt.Sprintf(healthNotServingErr, lastErr))
	default:
		problems = append(problems, healthNotServing)
	}
	if root, ok := d.openWeb(); ok {
		_ = root.Close() // read-only
	} else if full {
		problems = append(problems, fmt.Sprintf(healthNotBuilt, d.cfg.WebDir, indexFile))
	} else {
		problems = append(problems, healthNotBuiltShort)
	}
	for _, p := range []struct {
		at     time.Time
		detail string
	}{{auditAt, healthAuditFailed}, {discordAt, healthDiscordFailed}, {headerAt, healthHeaderUnusable}} {
		if !p.at.IsZero() && now.Sub(p.at) < problemWindow {
			problems = append(problems, p.detail)
		}
	}
	if !d.cfg.backoffOn() {
		problems = append(problems, healthProxiesNotSet)
	}
	var h core.Health
	if full {
		h.Fields = append(h.Fields, core.Field{Name: healthFieldListen, Value: listen},
			core.Field{Name: healthFieldWebDir, Value: d.cfg.WebDir})
	}
	if !d.setupMode() {
		h.Fields = append(h.Fields, core.Field{Name: healthFieldSessions, Value: d.sessionCount(ctx, now)})
	}
	if len(problems) > 0 {
		h.State = core.StateDegraded
		h.Detail = strings.Join(problems, "; ")
	}
	return h
}

// noteProblem records when an audit write or a Discord check failed, for Health.
func (d *Dashboard) noteProblem(at *time.Time) {
	d.mu.Lock()
	*at = d.now()
	d.mu.Unlock()
}

// setServing records the serving state and wakes whoever waits for a change.
func (d *Dashboard) setServing(addr net.Addr, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.addr, d.lastErr = addr, err
	close(d.changed)
	d.changed = make(chan struct{})
}

// randomKey is 32 bytes from crypto/rand, for a key the process holds only in memory.
func randomKey() []byte {
	k := make([]byte, 32)
	_, _ = rand.Read(k) // crypto/rand.Read never fails
	return k
}
