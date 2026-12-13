// Command kei-kun runs the Discord bot for one server, the stored binding (ADR 0012): it reads
// the process configuration, waits for a server to be bound if none is (setup mode, setup.go),
// loads the settings from the database (ADR 0004), builds the modules and runs them on the host
// (ADR 0003). `kei-kun healthcheck` probes a running bot instead (the
// container's healthcheck), `kei-kun settings` shows and changes the stored settings
// (settingscli.go), `kei-kun invite` prints the link that adds the bot with the permissions
// its modules need (invite.go), `kei-kun tags import` imports tags (tagscli.go), `kei-kun
// levels resync` queues role syncs (levelscli.go) and `kei-kun access check` explains a member's
// access (accesscli.go).
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"github.com/disgoorg/disgo"
	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/access"
	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/antispam"
	"github.com/hazptr/kei-kun/internal/binding"
	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/cmdsync"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/extannounce"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extlookup"
	"github.com/hazptr/kei-kun/internal/github"
	"github.com/hazptr/kei-kun/internal/gwext"
	"github.com/hazptr/kei-kun/internal/healthcheck"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/levels"
	"github.com/hazptr/kei-kun/internal/logpost"
	"github.com/hazptr/kei-kun/internal/mod"
	"github.com/hazptr/kei-kun/internal/modlog"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/permissions"
	"github.com/hazptr/kei-kun/internal/redact"
	"github.com/hazptr/kei-kun/internal/restlimit"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/settingsapi"
	"github.com/hazptr/kei-kun/internal/status"
	"github.com/hazptr/kei-kun/internal/tags"
	"github.com/hazptr/kei-kun/internal/webapi"
	"github.com/hazptr/kei-kun/locales"
)

// Intents: GuildMembers, MessageContent are privileged (portal toggles); GuildModeration
// carries bans and audit log entries.
const intents = gateway.IntentGuilds |
	gateway.IntentGuildMembers |
	gateway.IntentGuildMessages |
	gateway.IntentMessageContent |
	gateway.IntentGuildModeration

// Shutdown budgets (ADR 0014 §6): 22 s, inside compose's stop_grace_period (25 s). The host's
// drainTimeout covers its shards, interactions and jobs, then its modules' queues.
const (
	gatewayCloseTimeout = 5 * time.Second
	drainTimeout        = 10 * time.Second
	postsCloseTimeout   = 5 * time.Second
	restCloseTimeout    = 2 * time.Second
)

// Exit statuses of the subcommands; settingscli's are the same.
const (
	exitOK     = 0
	exitFailed = 1 // it ran and failed
	exitUsage  = 2 // the command line doesn't parse
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	if len(os.Args) > 1 {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		code := command(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr, time.Now())
		stop()
		os.Exit(code)
	}
	if err := run(); err != nil {
		// run installs the configured, redacting logger as the default before anything can
		// fail, config errors included, so the last line goes through it too.
		slog.Error("fatal", slog.Any("err", err)) //nolint:sloglint // see above

		os.Exit(1)
	}
}

// command runs the subcommand args name and returns the exit status: 0 done, 1 failed, 2 a
// command line that doesn't parse. healthcheck writes its result to out, failures included (the
// probe's output is what Docker keeps); settings and invite write failures to errOut.
func command(ctx context.Context, args []string, get func(string) string, out, errOut io.Writer, now time.Time,
) int {
	switch args[0] {
	case "access":
		return accessCommand(ctx, args[1:], get, out, errOut)
	case "settings":
		return settingsCommand(ctx, args[1:], get, locales.FS, out, errOut)
	case "invite":
		return inviteCommand(ctx, args[1:], get, out, errOut)
	case "tags":
		return tagsCommand(ctx, args[1:], get, out, errOut)
	case "levels":
		return levelsCommand(ctx, args[1:], get, out, errOut)
	case "healthcheck":
		r := &envReader{get: get}
		path := r.healthFile()
		if err := errors.Join(r.errs...); err != nil {
			_, _ = fmt.Fprintf(out, "unhealthy: %v\n", err) // the exit status is the result
			return exitFailed
		}
		if err := healthcheck.Check(path, now); err != nil {
			_, _ = fmt.Fprintf(out, "unhealthy: %v\n", err) // the exit status is the result
			return exitFailed
		}
		_, _ = fmt.Fprintln(out, "healthy") // the exit status is the result
		return exitOK
	default:
		_, _ = fmt.Fprintf(errOut, "unknown command %q (commands: access, healthcheck, invite, levels, settings, tags)\n", args[0]) // the exit status is the result
		return exitUsage
	}
}

func run() error {
	// The logger comes first, so even a config error is logged redacted: cfg holds the
	// secrets whether or not it loaded.
	cfg, err := loadConfigFromEnv()
	log := newLogger(cfg, os.Stdout)
	slog.SetDefault(log)
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	log.Info("starting", slog.String("version", version), slog.String("disgo", disgo.Version))
	// The catalogs are loaded once: the settings groups' text resolves from their English, and
	// the dashboard renders in each request's locale.
	catalog, err := i18n.Load(locales.FS)
	if err != nil {
		return fmt.Errorf("load message catalogs: %w", err)
	}
	// A report left by the previous run must not count while this one starts. Failing that only
	// costs the probe (the job can't write there either, so it reads stale); the bot runs on.
	if clearErr := healthcheck.Clear(cfg.HealthFile); clearErr != nil {
		log.Warn("clear health report", slog.Any("err", clearErr))
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	dbCtx, cancel := context.WithTimeout(ctx, time.Minute)
	pool, err := db.Open(dbCtx, cfg.DatabaseURL)
	cancel()
	if err != nil {
		return err
	}
	defer pool.Close()
	if migErr := db.Migrate(ctx, pool, log); migErr != nil {
		return migErr
	}
	store := binding.NewStore(pool)
	b, bound, err := adopt(ctx, store, os.Getenv, log)
	if err != nil {
		return err
	}
	limiter := newRateLimiter(log)
	client, guard, err := newBot(cfg, b.Guild, store, binding.NewAppCheck(cfg.Token, version), limiter, log)
	if err != nil {
		return err
	}
	p := process{
		open: client, gateway: client.Gateway, rest: client.Rest, pool: pool, guard: guard, store: store, log: log,
		build: fullBuilder(cfg, pool, catalog, client, guard, limiter, os.Getenv, log),
	}
	if !bound {
		sh, err := newSetupHost(cfg, setupHostDeps{
			guard: guard, gateway: client.Gateway, appID: client.ApplicationID, caches: client.Caches, rest: client.Rest,
			// Unbound: no settings, so no server locale; requests fall back to English.
			locales: i18n.NewLocales(catalog, core.Fixed(core.Shared{})),
		}, log)
		if err != nil {
			return err
		}
		p.setup = sh
	}
	return p.run(ctx, b, stop)
}

// The start's steps after the host: registering the commands (cmdsync.Module) and opening the
// gateway (the client).
type (
	commandSyncer interface {
		Sync(ctx context.Context) error
	}
	gatewayOpener interface {
		OpenGateway(ctx context.Context) error
	}
)

// connect registers the host's commands for the guild and opens the gateway, unless the setup
// mode opened it (opened). An access refusal isn't an error (cmdsync warns with the invite link
// and registers the commands on the server's GUILD_CREATE), so the gateway opens; any other
// registration failure is returned and ends the start. A gateway already connected counts as
// opened.
func connect(ctx context.Context, cs commandSyncer, gw gatewayOpener, opened bool) error {
	if err := cs.Sync(ctx); err != nil {
		return err //nolint:wrapcheck // Sync's error names the step
	}
	if opened {
		return nil
	}
	if err := gw.OpenGateway(ctx); err != nil && !errors.Is(err, discord.ErrGatewayAlreadyConnected) {
		return fmt.Errorf("open gateway: %w", err)
	}
	return nil
}

// repoModules builds the extension index and the modules that follow repositories: the index
// (extindex, a shared service registered as a module), extannounce, extlookup and github, in that
// order, and returns github's chain step (references and hints), nil when it isn't built. The
// index is always built, its group valid or not (ADR 0017 §3): github reads it as its catalog,
// extannounce and extlookup through their own interfaces. github is built before extlookup,
// which takes it as /ext's issue finder (ADR 0017 §1's known exception), a literal nil when it
// isn't built (never a nil pointer in the interface). github asks acc for dismissals and its
// scopes. A module whose group is invalid is settings.Unavailable.
func repoModules(cfg Config, guild snowflake.ID, set botSettings, pool *pgxpool.Pool, client *bot.Client,
	acc *access.Service, global actionq.GlobalLimit, log *slog.Logger,
) (mods []core.Module, step core.Trigger) {
	f := extindex.NewFetcher(extindex.NewHTTPClient(cfg.ExtreposAllowPrivate), version, time.Now)
	idx := extindex.New(set.extensions.src, set.extensions.problems, pool, guild, f, time.Now, log)
	mods = append(mods, idx)
	if p := set.extannounce.problems; len(p) > 0 {
		mods = append(mods, unavailable(extannounce.Name, p))
	} else {
		mods = append(mods, extannounce.New(set.extannounce.src, pool, guild, idx, client.Rest, client.Caches, time.Now, log))
	}
	var ghMod core.Module
	var issues extlookup.IssueFinder
	if p := set.github.problems; len(p) > 0 {
		ghMod = unavailable("github", p)
	} else {
		gc := github.NewClient(cfg.GitHubToken, version, time.Now)
		dc := github.Discord{Access: acc, REST: client.Rest, Caches: client.Caches, Global: global}
		gh := github.New(set.github.src, pool, guild, gc, cfg.GitHubToken, idx, dc, time.Now, log)
		ghMod, step, issues = gh, gh, gh
	}
	mods = append(mods, extlookup.New(idx, pool, issues, time.Now, log))
	return append(mods, ghMod), step
}

// tagsModule builds the tags module with its chain step and dashboard section, or
// settings.Unavailable alone while its group is invalid.
func tagsModule(guild snowflake.ID, set botSettings, pool *pgxpool.Pool, client *bot.Client, pick *i18n.Locales,
	ppl *people.Resolver, global actionq.GlobalLimit, log *slog.Logger,
) (core.Module, []core.Trigger, []webapi.Provider) {
	if p := set.tags.problems; len(p) > 0 {
		return unavailable("tags", p), nil, nil
	}
	t := tags.New(tags.Deps{
		Settings: set.tags.src, Pool: pool, GuildID: guild, REST: client.Rest,
		Locales: pick, People: ppl, Global: global, Now: time.Now, Log: log,
	})
	return t, []core.Trigger{t}, []webapi.Provider{t}
}

// levelsModule builds the levels module and returns it as its chain step too, which sees every
// message anti-spam lets through (ADR 0015 §1), and as its dashboard section; settings.Unavailable
// alone when its group or shared (the mod log its drop notices go to) is invalid. acc answers
// levels.no_xp; global pauses its announcements and role changes.
func levelsModule(guild snowflake.ID, set botSettings, pool *pgxpool.Pool, client *bot.Client, posts *logpost.Poster,
	pick *i18n.Locales, acc *access.Service, global actionq.GlobalLimit, log *slog.Logger,
) (core.Module, []core.Trigger, []webapi.Provider) {
	if p := slices.Concat(set.shared.problems, set.levels.problems); len(p) > 0 {
		return unavailable("levels", p), nil, nil
	}
	lv := levels.New(set.levels.src, set.shared.src, acc, pool, guild, client.Caches, client.Rest, client, posts, pick, global,
		time.Now, log)
	return lv, []core.Trigger{lv}, []webapi.Provider{lv}
}

// gatewayState is what status and healthcheck read from the client's gateway.
type gatewayState interface {
	Latency() time.Duration
	Status() gateway.Status
}

// buildHost builds the services and modules for guild, the bound server, and registers them
// with the guard on a host, which run then adds as the client's listener after the guard. A
// module whose settings (its own group or shared) are invalid in the database isn't built:
// settings.Unavailable stands in for it, Down with the problems, and it is left out of the chain.
// global, the client's restlimit.Limiter, pauses every action queue while its reset is pending.
func buildHost(cfg Config, guild snowflake.ID, set botSettings, pool *pgxpool.Pool, catalog *i18n.Catalog,
	client *bot.Client, gw gatewayState, guard *binding.Guard, global actionq.GlobalLimit, log *slog.Logger,
) (*host.Host, *logpost.Poster, *cmdsync.Module, error) {
	posts := logpost.New(client.Rest, time.Now, log)
	acc, err := newAccess(catalog, guild, set, log)
	if err != nil {
		return nil, nil, nil, err
	}
	mods := []core.Module{guard, posts, acc}
	var chain []core.Trigger
	// With shared invalid the modules that open or show cases are down, so cs posts nothing.
	cs := cases.NewService(pool, orEmpty(set.shared.src), posts, client.Rest, time.Now, log)
	// One resolver names people for the dashboard and its sections; the member search finds
	// people who left through modlog's recorded names (Departed), kept while modlog is down. It
	// asks Discord nothing until a page needs a name.
	ppl, err := people.New(people.Deps{Log: log, Now: time.Now, GuildID: guild, Members: client.Caches, REST: client.Rest})
	if err != nil {
		return nil, nil, nil, fmt.Errorf("people: %w", err)
	}
	read := func(ctx context.Context, fn func(q db.DBTX) error) error { return db.Read(ctx, pool, fn) }
	// The modules that implement webapi.Provider, in navigation order (ADR 0013 §2), settings last.
	var pages []webapi.Provider
	if p := slices.Concat(set.shared.problems, set.modlog.problems); len(p) > 0 {
		mods = append(mods, unavailable("modlog", p))
	} else {
		ml := modlog.New(set.modlog.src, set.shared.src, pool, posts, client.Caches, client, time.Now,
			modlog.Pages{GuildID: guild, Read: read, People: ppl, Cases: cs}, log)
		mods, pages = append(mods, ml), append(pages, ml)
	}
	if p := slices.Concat(set.shared.problems, set.antispam.problems); len(p) > 0 {
		mods = append(mods, unavailable("antispam", p))
	} else {
		as := antispam.New(set.antispam.src, set.shared.src, acc, pool, cs, client.Rest, client.Caches,
			client, posts, global, time.Now, log)
		mods = append(mods, as)
		chain = append(chain, as)
	}
	// One picker for every reader: the server locale is shared.locale, read per output (English
	// while shared is invalid).
	pick := i18n.NewLocales(catalog, orEmpty(set.shared.src))
	// Tags answer prefix calls after anti-spam, before references (ADR 0016).
	tagsMod, tagsStep, tagsPages := tagsModule(guild, set, pool, client, pick, ppl, global, log)
	mods, chain = append(mods, tagsMod), append(chain, tagsStep...)
	repoMods, refs := repoModules(cfg, guild, set, pool, client, acc, global, log)
	mods = append(mods, repoMods...)
	if refs != nil { // references and hints: after every step that answers messages (ADR 0011 §6, §9)
		chain = append(chain, refs)
	}
	lvMod, lvStep, lvPages := levelsModule(guild, set, pool, client, posts, pick, acc, global, log) // the chain's last step (ADR 0015 §1)
	mods, chain = append(mods, lvMod), append(chain, lvStep...)
	modMod, modPages := modModule(set, pool, cs, client, acc, mod.Section{GuildID: guild, People: ppl, Read: read}, log)
	mods, pages = append(mods, modMod), slices.Concat(pages, modPages, tagsPages, lvPages)

	h := host.New(host.Config{GuildID: guild, Intents: intents, Locales: pick, Access: acc, Members: client.Caches}, log)
	started := time.Now()
	st := status.New(version, started, h, gw, pick)
	hc := healthcheck.New(cfg.HealthFile, h, gw, time.Now, log)
	pc := permissions.NewCheck(client.ApplicationID, guild, h, client.Caches, client)
	sync := cmdsync.New(client.Rest, client.ApplicationID, guild, h, acc, log)
	mods = append(mods, st, hc, pc, sync)
	if cfg.Dashboard.On() {
		// The dashboard's sections, in navigation order: modules and editors that implement
		// webapi.Provider. A module replaced by settings.Unavailable isn't listed.
		sapi, err := settingsSection(guild, set, pick, client.Caches, acc)
		if err != nil {
			return nil, nil, nil, err
		}
		pages = append(pages, sapi)
		// The access check reads the member and the guild over REST; acc decides what they hold.
		d, err := dashboard.New(cfg.Dashboard, dashboard.Deps{
			Log: log, Now: time.Now, DB: pool, GuildID: guild, ClientID: client.ApplicationID,
			Read:       read,
			BindingLog: bindingLogView{binding.NewStore(pool)},
			Access:     dashboard.NewAccess(client.Rest, guild),
			Caps:       acc,
			SelfCache:  client.Caches,
			SelfREST:   client.Rest,
			Health:     h, Gateway: gw, Version: version, Started: started,
			Permissions: pc, Commands: commandsView{sync},
			People: ppl, Departed: modlog.NewDeparted(guild, read), Locales: pick,
		}, pages...)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("dashboard: %w", err)
		}
		mods = append(mods, d)
	}
	if err := h.Register(mods...); err != nil {
		return nil, nil, nil, fmt.Errorf("register modules: %w", err)
	}
	if err := h.Chain(chain...); err != nil {
		return nil, nil, nil, fmt.Errorf("chain: %w", err)
	}
	return h, posts, sync, nil
}

// accessCatalog is every declarer's static declarations (ADR 0018 §1, §11), in the catalog's
// order: the dashboard, the feature modules (staticModules), the settings API over every
// settings group (described, the access group left out) and the access service. The host fails
// a registered module whose declarations aren't here.
func accessCatalog(catalog *i18n.Catalog, guild snowflake.ID) (*access.Catalog, error) {
	groups, err := describedGroups(settings.NewRegistry(nil, guild, catalog.English, slog.New(slog.DiscardHandler)),
		localeChoices(catalog))
	if err != nil {
		return nil, err
	}
	ds := []access.Declarer{{Name: "dashboard", Caps: dashboard.Capabilities()}}
	for _, m := range staticModules() {
		if len(m.st.Capabilities)+len(m.st.Scopes) > 0 {
			ds = append(ds, access.Declarer{Name: m.name, Caps: m.st.Capabilities, Scopes: m.st.Scopes})
		}
	}
	ds = append(ds,
		access.Declarer{Name: "settings", Caps: settingsapi.Capabilities(groups)},
		access.Declarer{Name: access.Name, Caps: access.Capabilities()},
	)
	cat, err := access.NewCatalog(ds...)
	if err != nil {
		return nil, fmt.Errorf("access catalog: %w", err)
	}
	return cat, nil
}

// staticModule is a module's static declarations: its permissions and access.
type staticModule struct {
	name string
	st   settings.Static
}

// modModule is the mod module and its dashboard section, or its stand-in while shared is
// invalid (it opens cases).
func modModule(set botSettings, pool *pgxpool.Pool, cs *cases.Service, client *bot.Client,
	acc *access.Service, sec mod.Section, log *slog.Logger,
) (core.Module, []webapi.Provider) {
	if p := set.shared.problems; len(p) > 0 {
		return unavailable("mod", p), nil
	}
	m := mod.New(pool, cs, client.Rest, acc, client.Caches, client, sec, time.Now, log)
	return m, []webapi.Provider{m}
}

// staticModules are the feature modules' static declarations, in the catalog's order: the
// catalog's, and what settings.Unavailable keeps while a module is down.
func staticModules() []staticModule {
	return []staticModule{
		{status.Name, settings.Static{Capabilities: status.Capabilities()}},
		{"mod", settings.Static{Permissions: mod.Permissions, Capabilities: mod.Capabilities(), Scopes: mod.Scopes()}},
		{"modlog", settings.Static{Permissions: modlog.Permissions, Capabilities: modlog.Capabilities()}},
		{"antispam", settings.Static{
			Permissions: antispam.Permissions, Capabilities: antispam.Capabilities(), Scopes: antispam.Scopes(),
		}},
		{"tags", settings.Static{Permissions: tags.Permissions, Capabilities: tags.Capabilities()}},
		{"levels", settings.Static{Permissions: levels.Permissions, Capabilities: levels.Capabilities(), Scopes: levels.Scopes()}},
		{"github", settings.Static{Permissions: github.Permissions, Capabilities: github.Capabilities(), Scopes: github.Scopes()}},
		{extannounce.Name, settings.Static{Permissions: extannounce.Permissions}},
	}
}

// unavailable is settings.Unavailable for the feature module name, with its static
// declarations (none for a name staticModules lacks: TestBuildHostSharedDown's permissions and
// TestEveryRouteGated's catalog check catch it).
func unavailable(name string, problems []core.FieldError) core.Module {
	var st settings.Static
	if i := slices.IndexFunc(staticModules(), func(m staticModule) bool { return m.name == name }); i >= 0 {
		st = staticModules()[i].st
	}
	return settings.Unavailable(name, st, problems)
}

// newAccess is the access service over the static catalog and the access group (ADR 0018); with
// its group invalid only the owner and Administrators pass.
func newAccess(catalog *i18n.Catalog, guild snowflake.ID, set botSettings, log *slog.Logger) (*access.Service, error) {
	cat, err := accessCatalog(catalog, guild)
	if err != nil {
		return nil, err
	}
	return access.New(cat, set.access.src, set.access.problems, log), nil
}

// bindingLogView gives the dashboard the binding's log.
type bindingLogView struct{ s *binding.Store }

// BindingLog implements the dashboard's bindingLog from binding.Store.Log.
func (v bindingLogView) BindingLog(ctx context.Context, guild snowflake.ID, before int64, limit int) ([]dashboard.BindingEntry, error) {
	rows, err := v.s.Log(ctx, guild, before, limit)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store's error, wrapped already
	}
	out := make([]dashboard.BindingEntry, 0, len(rows))
	for _, r := range rows {
		out = append(out, dashboard.BindingEntry{ID: r.ID, At: r.At, Action: r.Action, GuildID: r.Guild})
	}
	return out, nil
}

// commandsView gives the dashboard cmdsync's registration state.
type commandsView struct{ m *cmdsync.Module }

// CommandsState implements the dashboard's commandsState from one cmdsync.State: pending only
// once a registration has a result (the zero state before the first one is neither).
func (v commandsView) CommandsState() (pending, refused bool) {
	st := v.m.State()
	return !st.Registered && (st.NotInServer || st.Cause != ""), st.NotInServer
}

// settingsSection is the dashboard's settings section over the registered groups (every
// group stays editable, a down module's too), their text and field errors rendered in each
// request's locale (pick), their scope lines named by acc.
func settingsSection(guild snowflake.ID, set botSettings, pick *i18n.Locales, c settingsapi.Cache, acc settingsapi.Scopes,
) (*settingsapi.API, error) {
	eds := make([]settingsapi.Editor, len(set.groups))
	for i, g := range set.groups {
		eds[i] = g
	}
	api, err := settingsapi.New(settingsapi.Deps{
		Groups: eds, Cache: c, GuildID: guild, Locales: pick, Scopes: acc,
	})
	if err != nil {
		return nil, fmt.Errorf("dashboard: %w", err)
	}
	return api, nil
}

// orEmpty is src, or the empty shared group (every log off, English) when shared is
// invalid and src is nil.
func orEmpty(src core.Source[core.Shared]) core.Source[core.Shared] {
	if src == nil {
		return core.Fixed(core.Shared{})
	}
	return src
}

// The closers shutdown needs, in the order it calls them.
type (
	gatewayCloser interface{ Close(ctx context.Context) }
	drainer       interface {
		Shutdown(ctx context.Context) error
	}
	postsCloser interface {
		Close(ctx context.Context) error
	}
	restCloser interface{ Close(ctx context.Context) }
	poolCloser interface{ Close() }
)

type closers struct {
	gateway gatewayCloser // the client's gateway
	host    drainer       // host.Host
	posts   postsCloser   // logpost.Poster
	rest    restCloser    // the client's REST client
	pool    poolCloser    // the database pool
}

// shutdown stops in order: the gateway (no new events), the host, which drains its modules'
// queues last (anti-spam's actions, github's replies), within drainTimeout, the log posts the
// modules left (including those posted while draining), the REST client they went out on, then
// the pool.
// Each step has its own budget: the signal context (ctx) has already ended.
func shutdown(ctx context.Context, c closers, log *slog.Logger) {
	base := context.WithoutCancel(ctx)
	ctx, cancel := context.WithTimeout(base, gatewayCloseTimeout)
	c.gateway.Close(ctx)
	cancel()

	ctx, cancel = context.WithTimeout(base, drainTimeout)
	if err := c.host.Shutdown(ctx); err != nil {
		log.ErrorContext(ctx, "shut down host", slog.Any("err", err))
	}
	cancel()

	ctx, cancel = context.WithTimeout(base, postsCloseTimeout)
	if err := c.posts.Close(ctx); err != nil {
		log.ErrorContext(ctx, "close log posts", slog.Any("err", err))
	}
	cancel()

	ctx, cancel = context.WithTimeout(base, restCloseTimeout)
	c.rest.Close(ctx)
	cancel()
	c.pool.Close() // run's deferred Close, for the paths before the host started, is then a no-op
	log.InfoContext(base, "stopped")
}

// newClient builds the disgo client with our intents, caches and gateway handlers and REST
// through limiter, chunking the members of the servers chunk admits, then extra (tests point the gateway
// and REST at fakes). Events run synchronously on the gateway loop: the guard and the host, its
// listeners, queue them without blocking.
func newClient(cfg Config, chunk bot.MemberChunkingFilter, limiter *restlimit.Limiter, log *slog.Logger,
	extra ...bot.ConfigOpt,
) (*bot.Client, error) {
	opts := append([]bot.ConfigOpt{
		bot.WithLogger(log),
		bot.WithRestClientConfigOpts(rest.WithRateLimiter(limiter)),
		bot.WithGatewayConfigOpts(gateway.WithIntents(intents)),
		// Members are chunked so leave and nick/role logs have the old state. Messages use
		// our own Postgres cache instead of disgo's.
		bot.WithCacheConfigOpts(cache.WithCaches(cache.FlagGuilds, cache.FlagChannels, cache.FlagRoles, cache.FlagMembers)),
		bot.WithMemberChunkingFilter(chunk),
		bot.WithEventManagerConfigOpts(bot.WithGatewayHandlers(gwext.Handlers())),
	}, extra...)
	client, err := disgo.New(cfg.Token, opts...)
	if err != nil {
		return nil, fmt.Errorf("build client: %w", err)
	}
	if client.Gateway == nil {
		return nil, errors.New("build client: no gateway")
	}
	return client, nil
}

// newRateLimiter is disgo's rate limiter with opts, wrapped in restlimit's global reset so that
// no call is sent while Discord or Cloudflare has said to stop (ADR 0014 §3a).
func newRateLimiter(log *slog.Logger, opts ...rest.RateLimiterConfigOpt) *restlimit.Limiter {
	opts = append([]rest.RateLimiterConfigOpt{rest.WithRateLimiterLogger(log)}, opts...)
	return restlimit.New(rest.NewRateLimiter(opts...), time.Now, log)
}

// newLogger is the process's logger, writing to w in the configured format and level with
// cfg.Secrets redacted from every record (disgo logs the gateway's Identify at debug).
func newLogger(cfg Config, w io.Writer) *slog.Logger {
	opts := &slog.HandlerOptions{Level: cfg.LogLevel}
	var h slog.Handler = slog.NewJSONHandler(w, opts)
	if cfg.LogFormat == "text" {
		h = slog.NewTextHandler(w, opts)
	}
	return slog.New(redact.NewHandler(h, cfg.Secrets...))
}
