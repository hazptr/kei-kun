package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/binding"
	"github.com/hazptr/kei-kun/internal/botprofile"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/gwwatch"
	"github.com/hazptr/kei-kun/internal/healthcheck"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/modes"
	"github.com/hazptr/kei-kun/internal/permissions"
	"github.com/hazptr/kei-kun/internal/restlimit"
	"github.com/hazptr/kei-kun/internal/settings"
)

// errStopped ends the setup mode on a signal: a requested stop, not a failure.
var errStopped = errors.New("stopped in setup mode")

// The parts of the start the process sequence uses: a host (host.Host), the binding's wait
// (binding.Guard), the stored binding (binding.Store), the full bot's build.
type (
	runHost interface {
		Start(ctx context.Context) error
		drainer
	}
	bindingWaiter interface {
		Bound(ctx context.Context) (snowflake.ID, error)
	}
	bindingLoader interface {
		Load(ctx context.Context) (binding.Binding, bool, error)
	}
	// fullBot is the full host for the bound server, what its shutdown closes, and started,
	// run once the host has started (nil: nothing).
	fullBot struct {
		host    runHost
		posts   queueCloser
		shadow  queueCloser
		sync    commandSyncer
		started func(ctx context.Context)
	}
)

// process is the bot's start after the binding is read (ADR 0012 §3): unbound, the setup host
// runs until the guard binds a server; then the full bot for the bound server. One host is
// live at a time; the disgo client and its gateway outlive both.
type process struct {
	open    gatewayOpener // the client
	gateway gatewayCloser // the client's gateway
	rest    restCloser    // the client's REST client
	pool    poolCloser
	// setup is the setup host, guard its wait and store the binding read back once bound;
	// setup is nil when bound at start.
	setup runHost
	guard bindingWaiter
	store bindingLoader
	// build loads the settings and builds the full host for b, added to the client.
	build func(ctx context.Context, b binding.Binding) (fullBot, error)
	log   *slog.Logger
}

// run serves the bot until ctx ends, then stops (stop ends the signal context: a second
// signal kills the process). A signal while starting is a clean stop (nil); a failure is
// returned after closing what is open.
func (p process) run(ctx context.Context, b binding.Binding, stop func()) error {
	opened := false
	if p.setup != nil {
		var err error
		if b, err = p.awaitBinding(ctx, stop); err != nil {
			p.closeClient(ctx, false)
			if errors.Is(err, errStopped) {
				return nil
			}
			return err
		}
		opened = true
	}
	p.log.InfoContext(ctx, "binding: server", slog.Uint64("guild_id", uint64(b.Guild)))
	full, err := p.build(ctx, b)
	if err == nil {
		if err = full.host.Start(ctx); err != nil {
			err = fmt.Errorf("start host: %w", err)
		}
	}
	if err != nil { // no live host
		err = p.stopped(ctx, stop, err)
		p.closeClient(ctx, opened)
		return err
	}
	if full.started != nil {
		full.started(ctx)
	}
	defer shutdown(ctx, closers{
		gateway: p.gateway, host: full.host, posts: full.posts, shadow: full.shadow, rest: p.rest, pool: p.pool,
	}, p.log)

	if err := connect(ctx, full.sync, p.open, opened); err != nil {
		return p.stopped(ctx, stop, err)
	}
	p.log.InfoContext(ctx, "running")
	<-ctx.Done()
	stop() // from here a second signal kills the process
	p.log.InfoContext(ctx, "shutting down")
	return nil
}

// stopped is err, or nil when ctx ended (a requested stop: the step failed on it).
func (p process) stopped(ctx context.Context, stop func(), err error) error {
	if ctx.Err() == nil {
		return err
	}
	stop()
	p.log.InfoContext(ctx, "shutting down")
	return nil
}

// awaitBinding runs the setup host and opens the gateway, waits for the guard to bind a server,
// shuts the setup host down (the handover) and reads the binding back from the store; the
// gateway stays open. On a signal it stops: errStopped. A failed start, gateway open or
// handover closes what it opened and is returned: the full host is never built beside a setup
// host still running.
func (p process) awaitBinding(ctx context.Context, stop func()) (binding.Binding, error) {
	if err := p.setup.Start(ctx); err != nil {
		return binding.Binding{}, fmt.Errorf("start setup host: %w", err)
	}
	if err := p.open.OpenGateway(ctx); err != nil {
		if ctx.Err() != nil {
			p.stopSetup(ctx, stop)
			return binding.Binding{}, errStopped
		}
		if derr := p.drainSetup(ctx); derr != nil {
			err = errors.Join(err, derr)
		}
		return binding.Binding{}, fmt.Errorf("open gateway: %w", err)
	}
	guild, err := p.guard.Bound(ctx)
	if err != nil {
		p.stopSetup(ctx, stop)
		return binding.Binding{}, errStopped
	}
	if err = p.drainSetup(ctx); err != nil {
		p.closeGateway(ctx)
		return binding.Binding{}, err
	}
	b, bound, err := p.store.Load(ctx)
	switch {
	case err != nil:
		err = fmt.Errorf("load binding: %w", err)
	case !bound || b.Guild != guild:
		err = fmt.Errorf("load binding: stored %d, bound %d", b.Guild, guild)
	}
	if err != nil {
		p.closeGateway(ctx)
		if ctx.Err() != nil {
			stop()
			p.log.InfoContext(ctx, "shutting down")
			return binding.Binding{}, errStopped
		}
		return binding.Binding{}, err
	}
	return b, nil
}

// stopSetup stops the signal context (a second signal kills the process), closes the gateway,
// then shuts the setup host down: a signal in setup mode.
func (p process) stopSetup(ctx context.Context, stop func()) {
	stop()
	p.log.InfoContext(ctx, "shutting down")
	p.closeGateway(ctx)
	if err := p.drainSetup(ctx); err != nil {
		p.log.ErrorContext(ctx, "shut down setup host", slog.Any("err", err))
	}
}

// closeGateway closes the gateway within gatewayCloseTimeout, whether or not ctx ended.
func (p process) closeGateway(ctx context.Context) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), gatewayCloseTimeout)
	defer cancel()
	p.gateway.Close(ctx)
}

// drainSetup shuts the setup host down within drainTimeout, whether or not ctx ended.
func (p process) drainSetup(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), drainTimeout)
	defer cancel()
	if err := p.setup.Shutdown(ctx); err != nil {
		return fmt.Errorf("shut down setup host: %w", err)
	}
	return nil
}

// closeClient closes the gateway if it was opened, then the REST client and the pool: the
// stop with no live host. Each step has its own budget, whether or not ctx ended.
func (p process) closeClient(ctx context.Context, gatewayOpen bool) {
	if gatewayOpen {
		p.closeGateway(ctx)
	}
	ctx = context.WithoutCancel(ctx)
	rctx, cancel := context.WithTimeout(ctx, restCloseTimeout)
	p.rest.Close(rctx)
	cancel()
	p.pool.Close()
	p.log.InfoContext(ctx, "stopped")
}

// setupHostDeps is what newSetupHost needs from the client.
type setupHostDeps struct {
	guard   *binding.Guard
	gateway gatewayState
	appID   snowflake.ID
	// caches and rest give the setup dashboard the bot's own user.
	caches cache.Caches
	rest   rest.Rest
	// locales renders the setup dashboard's error envelopes per request.
	locales *i18n.Locales
}

// newSetupHost is the setup host (guild 0): the guard, healthcheck and, with the dashboard on,
// its setup variant; no feature module. Without the dashboard it logs the setup link, the one
// way to the invite screen then.
func newSetupHost(cfg Config, d setupHostDeps, log *slog.Logger) (*host.Host, error) {
	h := host.New(host.Config{Intents: intents, Modules: host.Services()}, log)
	mods := []core.Module{d.guard, healthcheck.New(cfg.HealthFile, h, d.gateway, time.Now, log)}
	invite := permissions.SetupInviteURL(d.appID, requiredPermissions())
	if cfg.Dashboard.On() {
		sd, err := dashboard.NewSetup(cfg.Dashboard, dashboard.SetupDeps{
			Log: log, Now: time.Now, State: setupView{d.guard}, InviteURL: invite, SelfCache: d.caches, SelfREST: d.rest,
			Locales: d.locales,
		})
		if err != nil {
			return nil, fmt.Errorf("dashboard: %w", err)
		}
		mods = append(mods, sd)
	}
	if err := h.Register(mods...); err != nil {
		return nil, fmt.Errorf("register setup modules: %w", err)
	}
	if !cfg.Dashboard.On() {
		log.Warn("binding: not bound", slog.String("invite_url", invite))
	}
	return h, nil
}

// appChecker is the guard's application check (binding.AppCheck).
type appChecker interface {
	Check(ctx context.Context) (binding.Answer, error)
}

// guardState is the guard's state (binding.Guard).
type guardState interface {
	State() binding.State
}

// setupView gives the setup dashboard the guard's state. Once bound, until the setup server
// closes at the handover, it reports not known: the app shows the bot connecting and no setup
// link.
type setupView struct{ g guardState }

// SetupState implements the dashboard's setupState.
func (v setupView) SetupState() (known, publicBot bool) {
	st := v.g.State()
	if st.Bound != 0 {
		return false, false
	}
	return st.Known, st.PublicBot
}

// newBot is the disgo client, its REST through limiter and its gateway watched by watch, the binding
// guard, bound to guild unless it is 0, and the presence the gateway identifies with. The guard is
// the client's first listener, the presence the second; the client chunks only the bound server's
// members. extra goes to newClient (tests point REST at a fake).
func newBot(cfg Config, guild snowflake.ID, store *binding.Store, check appChecker, limiter *restlimit.Limiter,
	watch *gwwatch.Watch, log *slog.Logger,
	extra ...bot.ConfigOpt,
) (*bot.Client, *binding.Guard, *botprofile.Presence, error) {
	var guard *binding.Guard
	presence := botprofile.NewPresence()
	opts := append(watch.ConfigOpts(), bot.WithGatewayConfigOpts(presence.GatewayOpts(watch.Logins())...))
	opts = append(opts, extra...)
	// disgo calls the filter on GuildReady, once the gateway is open: guard is set by then.
	client, err := newClient(cfg, func(id snowflake.ID) bool { return guard.Chunk(id) }, limiter, log, opts...)
	if err != nil {
		return nil, nil, nil, err
	}
	guard, err = binding.NewGuard(binding.GuardDeps{
		Log: log, Bound: guild, Store: store, Check: check,
		Rest: client.Rest, Caches: client.Caches, Members: client.MemberChunkingManager,
	})
	if err != nil {
		return nil, nil, nil, fmt.Errorf("binding: %w", err)
	}
	client.AddEventListeners(guard, presence)
	return client, guard, presence, nil
}

// fullBuilder is process.build over the client: the settings for the bound server (seeded from
// get only for an adopted binding, their text from catalog's English) and the feature modules'
// last runs, the full host with the guard, added to the client as its listener after the guard.
// restart is the dashboard's way to restart the process.
func fullBuilder(cfg Config, pool *pgxpool.Pool, catalog *i18n.Catalog, client *bot.Client, guard *binding.Guard,
	global actionq.GlobalLimit, get func(string) string, restart *restarter, log *slog.Logger, noRetry rest.Rest,
	presence *botprofile.Presence,
) func(ctx context.Context, b binding.Binding) (fullBot, error) {
	return func(ctx context.Context, b binding.Binding) (fullBot, error) {
		set, err := loadSettings(ctx, settings.NewRegistry(pool, b.Guild, catalog.English, log), localeChoices(catalog),
			seedEnv(ctx, b, get, log), log)
		if err != nil {
			return fullBot{}, err
		}
		runs, err := modes.Runs(ctx, pool, b.Guild)
		if err != nil {
			return fullBot{}, err //nolint:wrapcheck // Runs names the step
		}
		built, err := buildHost(ctx, cfg, b.Guild, set, pool, catalog, client, client.Gateway, guard, global, log,
			hostOps{runs: runs, restart: restart, noRetry: noRetry, presence: presence})
		if err != nil {
			return fullBot{}, err
		}
		client.AddEventListeners(built.host)
		return fullBot{host: built.host, posts: built.posts, shadow: built.shadow, sync: built.sync, started: built.started}, nil
	}
}
