// Command kei-kun runs the Discord bot for one server, the stored binding (ADR 0012): it reads
// the process configuration, waits for a server to be bound if none is (setup mode, setup.go),
// loads the settings from the database (ADR 0004), builds the modules and runs them on the host
// (ADR 0003). `kei-kun healthcheck` probes a running bot instead (the
// container's healthcheck), `kei-kun settings` shows and changes the stored settings
// (settingscli.go), `kei-kun invite` prints the link that adds the bot with the permissions
// its modules need (invite.go), `kei-kun tags import` imports tags (tagscli.go), `kei-kun
// levels resync` queues role syncs and `kei-kun levels import-amari` imports Amari's XP
// (levelscli.go), and `kei-kun access check` explains a member's
// access (accesscli.go).
package main

import (
	"cmp"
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
	"github.com/hazptr/kei-kun/internal/autoresp"
	"github.com/hazptr/kei-kun/internal/banlock"
	"github.com/hazptr/kei-kun/internal/binding"
	"github.com/hazptr/kei-kun/internal/botprofile"
	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/cdnfetch"
	"github.com/hazptr/kei-kun/internal/cmdsync"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/emoji"
	"github.com/hazptr/kei-kun/internal/extannounce"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/extlookup"
	"github.com/hazptr/kei-kun/internal/github"
	"github.com/hazptr/kei-kun/internal/github/filing"
	"github.com/hazptr/kei-kun/internal/gwext"
	"github.com/hazptr/kei-kun/internal/gwwatch"
	"github.com/hazptr/kei-kun/internal/healthcheck"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/imagetext"
	"github.com/hazptr/kei-kun/internal/levels"
	"github.com/hazptr/kei-kun/internal/logpost"
	"github.com/hazptr/kei-kun/internal/mod"
	"github.com/hazptr/kei-kun/internal/modlog"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/permissions"
	"github.com/hazptr/kei-kun/internal/posthere"
	"github.com/hazptr/kei-kun/internal/redact"
	"github.com/hazptr/kei-kun/internal/reports"
	"github.com/hazptr/kei-kun/internal/restlimit"
	"github.com/hazptr/kei-kun/internal/secrets"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/settingsapi"
	"github.com/hazptr/kei-kun/internal/shadowlog"
	"github.com/hazptr/kei-kun/internal/status"
	"github.com/hazptr/kei-kun/internal/sticky"
	"github.com/hazptr/kei-kun/internal/tags"
	"github.com/hazptr/kei-kun/internal/tagtext"
	"github.com/hazptr/kei-kun/internal/webapi"
	"github.com/hazptr/kei-kun/internal/welcome"
	"github.com/hazptr/kei-kun/locales"
)

// Intents: GuildMembers, MessageContent are privileged (portal toggles); GuildModeration
// carries bans and audit log entries, GuildExpressions the server's emoji.
const intents = gateway.IntentGuilds |
	gateway.IntentGuildMembers |
	gateway.IntentGuildMessages |
	gateway.IntentMessageContent |
	gateway.IntentGuildModeration |
	gateway.IntentGuildExpressions

// Shutdown budgets (ADR 0014 §6): 22 s, inside compose's stop_grace_period (25 s). The host's
// drainTimeout covers its shards, interactions and jobs, then its modules' queues.
const (
	gatewayCloseTimeout = 5 * time.Second
	drainTimeout        = 10 * time.Second
	postsCloseTimeout   = 5 * time.Second
	shadowCloseTimeout  = time.Second // of postsCloseTimeout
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
		if errors.Is(err, errRestart) {
			os.Exit(exitRestart) // the container's restart policy starts it again (ADR 0020 §4)
		}
		// run installs the configured, redacting logger as the default before anything can
		// fail, config errors included, so the last line goes through it too.
		slog.Error("fatal", slog.Any("err", err)) //nolint:sloglint // see above

		os.Exit(1)
	}
}

// command runs the subcommand args name and returns the exit status: 0 done, 1 failed, 2 a
// command line that doesn't parse. healthcheck writes its result to out, failures included (the
// probe's output is what Docker keeps); the others write failures to errOut.
func command(ctx context.Context, args []string, get func(string) string, out, errOut io.Writer, now time.Time,
) int {
	switch args[0] {
	case "access":
		return accessCommand(ctx, args[1:], get, out, errOut)
	case "bind":
		return bindCommand(ctx, args[1:], get, out, errOut)
	case "unbind":
		return unbindCommand(ctx, args[1:], get, out, errOut)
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
		_, _ = fmt.Fprintf(errOut, "unknown command %q (commands: access, bind, healthcheck, invite, levels, settings, tags, unbind)\n", args[0]) // the exit status is the result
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
	b, bound, err := startBinding(ctx, store, os.Getenv, log)
	if err != nil {
		return err
	}
	limiter, watch := newRateLimiter(log), gwwatch.New(log)
	client, guard, presence, err := newBot(cfg, b.Guild, store, binding.NewAppCheck(cfg.Token, version), limiter, watch, log)
	if err != nil {
		return err
	}
	restart := newRestarter(ctx, stop, cfg.RestartPolicy, func() {
		log.Error("shutdown hangs, exiting", slog.Int("exit_status", exitRestart))
		os.Exit(exitRestart)
	})
	open := watch.Opener(client, restart)
	defer open.Close()
	p := process{
		open: open, gateway: client.Gateway, rest: client.Rest, pool: pool, guard: guard, store: store, log: log,
		build: fullBuilder(cfg, pool, catalog, client, guard, limiter, restart, log,
			noRetryREST(cfg.Token, client.Rest, limiter, log), presence),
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
	return restart.after(p.run(ctx, b, stop), log)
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

// newIndex is the extension index (extindex), a shared service: always built, its group valid or not,
// whatever its consumers' modes (ADR 0017 §3, ADR 0020 §2).
func newIndex(cfg Config, guild snowflake.ID, set botSettings, text fieldText, pool *pgxpool.Pool, log *slog.Logger) *extindex.Service {
	f := extindex.NewFetcher(extindex.NewHTTPClient(cfg.ExtreposAllowPrivate), version, time.Now)
	return extindex.New(set.extensions.src, text.problems(core.StateDown, set.extensions.problems), pool, guild, f, time.Now, log)
}

// repoModules builds the modules that follow repositories, in this order: the extension index
// (newIndex, a shared service registered as a module), extannounce, extlookup and github, each
// feature module in its mode (fb), and returns github's chain step (references and hints), nil when
// it isn't built, and its dashboard section. github reads the index as its catalog, extannounce and
// extlookup through their own interfaces. github publishes the open issues by extension to d.issues,
// where extlookup reads them: empty while github isn't built. github asks acc for dismissals and
// its scopes.
func repoModules(fb *featureBuild, d featureDeps) (mods []core.Module, step []core.Trigger, pages []webapi.Provider) {
	set, pool, guild, client, log, idx, issues := d.set, d.pool, d.guild, d.client, d.log, d.idx, d.issues
	mods = append(mods, idx)
	ann, _ := fb.feature(extannounce.Name, set.extannounce.problems, func(out discordOut) core.Module {
		return extannounce.New(set.extannounce.src, pool, guild, idx, out.rest, client.Caches, d.pick, d.shadow.For(extannounce.Name), time.Now, log)
	})
	lookup, _ := fb.feature(extlookup.Name, set.extlookup.problems, func(discordOut) core.Module {
		return extlookup.New(set.extlookup.src, idx, pool, issues, d.postHere)
	})
	mods = append(mods, ann, lookup)
	var gh *github.Module
	ghMod, ghBuilt := fb.feature("github", set.github.problems, func(out discordOut) core.Module {
		gc := github.NewClient(d.cfg.GitHubToken, version, time.Now)
		dc := github.Discord{Access: d.acc, REST: out.rest, Caches: client.Caches, Global: d.global, Self: botSelf{client}, PostHere: d.postHere}
		gh = github.New(set.github.src, pool, guild, gc, d.cfg.GitHubToken, idx, issues, dc, filingService(fb, d, out),
			d.shadow.For("github"), time.Now, log)
		return gh
	})
	if ghBuilt {
		step, pages = []core.Trigger{gh}, []webapi.Provider{gh}
	}
	return append(mods, ghMod), step, pages
}

// filingService is the github module's filing half (ADR 0026), its token sealed under a key derived
// from the bot's own; an empty one fails the build.
func filingService(fb *featureBuild, d featureDeps, out discordOut) *filing.Service {
	store, err := secrets.New(d.guild, d.cfg.Token)
	if err != nil {
		fb.err = errors.Join(fb.err, err)
	}
	return filing.New(filing.Deps{
		Pool: d.pool, GuildID: d.guild, Settings: d.set.filing.src, Problems: fb.text.problems(core.StateDegraded, d.set.filing.problems),
		Shared: orEmpty(d.set.shared.src), Secrets: store, Client: filing.NewClient(version, time.Now),
		Avatars: filing.NewAvatarClient(), IndexToken: d.cfg.GitHubToken, Posts: out.posts, Locales: d.pick, People: d.ppl,
		Access: d.acc, Caches: d.client.Caches, DMs: d.cs, REST: out.rest,
		Index: github.NewSimilar(d.set.github.src, d.issues, d.guild, d.cfg.GitHubToken), Now: time.Now, Log: d.log.With(slog.String("module", "github")),
	})
}

// copyDownload bounds one try at downloading an attachment to copy, and copyRetryWait is the pause
// before its one retry.
const (
	copyDownload  = 30 * time.Second
	copyRetryWait = 5 * time.Second
)

// postDownload bounds one download of a posted answer's file.
const postDownload = 10 * time.Second

// newPostHere is the one poster behind every feature's Post here buttons.
func newPostHere(client *bot.Client, pick *i18n.Locales, log *slog.Logger) *posthere.Service {
	files := cdnfetch.New(cdnfetch.NewClient(), version, cdnfetch.Options{Timeout: postDownload})
	return posthere.New(posthere.Deps{REST: client.Rest, Files: files, Locales: pick, Now: time.Now, Log: log})
}

// tagsModule builds the tags module in its mode with its chain step and dashboard section, or
// its stand-in, with the section alone while Off. acc answers tags.manage for the members a
// restricted tag's roles don't open. The tags are what auto responses answer with, none when the
// module isn't built.
func tagsModule(fb *featureBuild, guild snowflake.ID, set botSettings, pool *pgxpool.Pool, client *bot.Client,
	pick *i18n.Locales, acc *access.Service, ppl *people.Resolver, global actionq.GlobalLimit, shadow *shadowlog.Service, postHere *posthere.Service, log *slog.Logger,
) (core.Module, []core.Trigger, []webapi.Provider, tagtext.Source) {
	build := func(out discordOut) *tags.Module {
		return tags.New(tags.Deps{
			Settings: set.tags.src, Pool: pool, GuildID: guild, REST: out.rest, Access: acc, Caches: client.Caches,
			Locales: pick, People: ppl, Global: global, PostHere: postHere, Would: shadow.For("tags"), Now: time.Now, Log: log,
			Taken: set.savedCommandNames(), TakenFix: core.FixSetting("mod", mod.KeySavedCommands),
		})
	}
	var t *tags.Module
	m, built := fb.feature("tags", set.tags.problems, func(out discordOut) core.Module { t = build(out); return t })
	if !built {
		return m, nil, fb.offPages("tags", set.tags.problems, func(out discordOut) offFeature { return build(out) }), tagtext.Off{}
	}
	src := t.Source()
	return t, []core.Trigger{t}, []webapi.Provider{t}, src
}

// autorespModule builds the auto responses module in its mode with its chain step and dashboard
// section, or its stand-in, with the section alone while Off, over the tags' texts. It has no
// settings group of its own.
func autorespModule(fb *featureBuild, d featureDeps, texts tagtext.Source) (core.Module, []core.Trigger, []webapi.Provider) {
	build := func(out discordOut) *autoresp.Module {
		return autoresp.New(autoresp.Deps{
			Pool: d.pool, GuildID: d.guild, REST: out.rest, Access: d.acc, Caches: d.client.Caches, Locales: d.pick,
			People: d.ppl, Images: d.images, Issues: d.issues, Index: d.idx, Tags: texts, Global: d.global,
			Would: d.shadow.For(autoresp.Name), Now: time.Now, Log: d.log,
		})
	}
	var a *autoresp.Module
	m, built := fb.feature(autoresp.Name, nil, func(out discordOut) core.Module { a = build(out); return a })
	if !built {
		return m, nil, fb.offPages(autoresp.Name, nil, func(out discordOut) offFeature { return build(out) })
	}
	return a, []core.Trigger{a}, []webapi.Provider{a}
}

// stickyModule builds the sticky messages module in its mode with its dashboard section, or its
// stand-in, with the section alone while Off. It has no settings group of its own.
func stickyModule(fb *featureBuild, d featureDeps) (core.Module, []webapi.Provider) {
	build := func(out discordOut) *sticky.Module {
		return sticky.New(sticky.Deps{
			Pool: d.pool, GuildID: d.guild, REST: out.rest, Caches: d.client.Caches, Self: botSelf{d.client}, Locales: d.pick,
			People: d.ppl, Global: d.global, Would: d.shadow.For(sticky.Name), Now: time.Now, Log: d.log,
		})
	}
	var s *sticky.Module
	m, built := fb.feature(sticky.Name, nil, func(out discordOut) core.Module { s = build(out); return s })
	if !built {
		return m, fb.offPages(sticky.Name, nil, func(out discordOut) offFeature { return build(out) })
	}
	return s, []webapi.Provider{s}
}

// welcomeModule builds the welcome module in its mode over the tags' texts, or its stand-in.
func welcomeModule(fb *featureBuild, d featureDeps, texts tagtext.Source) core.Module {
	m, _ := fb.feature(welcome.Name, d.set.welcome.problems, func(out discordOut) core.Module {
		return welcome.New(welcome.Deps{
			Settings: d.set.welcome.src, GuildID: d.guild, REST: out.rest, Caches: d.client.Caches, Self: botSelf{d.client},
			Tags: texts, Global: d.global, Would: d.shadow.For(welcome.Name), Now: time.Now, Log: d.log,
		})
	})
	return m
}

// levelsModule builds the levels module in its mode and returns it as its chain step too, which
// sees every message anti-spam lets through (ADR 0015 §1), and as its dashboard section; its
// stand-in with the section alone when Off, its stand-in alone when its group or shared (the mod log
// its drop notices go to) is invalid. acc answers levels.no_xp; global pauses its announcements and
// role changes; ppl names the members on its cards.
func levelsModule(fb *featureBuild, guild snowflake.ID, set botSettings, pool *pgxpool.Pool, client *bot.Client,
	pick *i18n.Locales, acc *access.Service, global actionq.GlobalLimit, ppl *people.Resolver, shadow *shadowlog.Service, postHere *posthere.Service, log *slog.Logger,
) (core.Module, []core.Trigger, []webapi.Provider) {
	problems := slices.Concat(set.shared.problems, set.levels.problems)
	build := func(out discordOut) *levels.Module {
		return levels.New(levels.Deps{
			Settings: set.levels.src, Shared: set.shared.src, Access: acc, Pool: pool, GuildID: guild, Caches: client.Caches,
			REST: out.rest, Self: botSelf{client}, Posts: out.posts, Locales: pick, Global: global, Would: shadow.For("levels"),
			People: ppl, PostHere: postHere, HTTP: levels.NewHTTPClient(), Version: version, Now: time.Now, Log: log,
		})
	}
	var lv *levels.Module
	m, built := fb.feature("levels", problems, func(out discordOut) core.Module { lv = build(out); return lv })
	if !built {
		return m, nil, fb.offPages("levels", problems, func(out discordOut) offFeature { return build(out) })
	}
	return lv, []core.Trigger{lv}, []webapi.Provider{lv}
}

// botSelf is the bot's own user ID from the client, and nothing else of it: a feature module gets
// its Discord writes only through discordOut, so the client's REST client, which Shadow's wrapper
// guards, can't be reached through its identity.
type botSelf struct{ c *bot.Client }

// ID is the bot's user ID (bot.Client.ID).
func (s botSelf) ID() snowflake.ID { return s.c.ID() }

// gatewayState is what status and healthcheck read from the client's gateway.
type gatewayState interface {
	Latency() time.Duration
	Status() gateway.Status
}

// builtHost is what buildHost builds: the host, the poster, the shadow log and cmdsync the shutdown and
// the start use, the orders and the deletion tests check, and started, which saves the feature modules' runs and posts the
// changed modes once the host has started (featureBuild.afterStart).
type builtHost struct {
	host    *host.Host
	posts   *logpost.Poster
	shadow  *shadowlog.Service
	sync    *cmdsync.Module
	chain   []core.Trigger    // the message steps, in order
	takers  []imagetext.Taker // who may want an image's text, in order
	data    *memberData
	started func(ctx context.Context)
}

// newPosts is the log posts' sender, waiting out global's resets, its health about the channels logs gives.
func newPosts(client *bot.Client, global actionq.GlobalLimit, logs func() []snowflake.ID, log *slog.Logger) *logpost.Poster {
	posts := logpost.New(client.Rest, time.Now, log)
	posts.HoldBy(global)
	posts.LogChannels(logs)
	return posts
}

// buildHost builds the services and modules for guild, the bound server, and registers them
// with the guard on a host, which run then adds as the client's listener after the guard. Each
// feature module is built in its mode (set.modes, ADR 0020): Off, or On or Shadow with its
// settings (its own group or shared) invalid in the database, isn't built: a stand-in keeps its
// static declarations (settings.StandIn), Down with the problems unless Off, and it is left out of
// the chain and the dashboard; of tags, autoresp, sticky and levels Off, the dashboard section is there
// (featureBuild.offPages). A Shadow module is built on the write-refusing REST client and
// poster, EnterShadow is called, and the host registers no command or component of it; a module
// whose last run (ops.runs) was Off, Down or absent is Resumed first. ctx, which ends
// with the bot, is for Resume and EnterOff.
// global, the client's restlimit.Limiter, pauses every action queue while its reset is pending.
func buildHost(ctx context.Context, cfg Config, guild snowflake.ID, set botSettings, pool *pgxpool.Pool,
	catalog *i18n.Catalog, client *bot.Client, gw gatewayState, guard *binding.Guard, global actionq.GlobalLimit,
	log *slog.Logger, ops hostOps,
) (builtHost, error) {
	started := time.Now()
	posts := newPosts(client, global, set.logChannels(), log)
	acc, err := newAccess(catalog, guild, set, log)
	if err != nil {
		return builtHost{}, err
	}
	text, err := newFieldText(catalog, guild)
	if err != nil {
		return builtHost{}, err
	}
	fb := newFeatureBuild(ctx, set, ops.runs, discordOut{rest: client.Rest, posts: posts}, started, text, log)
	images := imagetext.New(imagetext.Deps{Socket: cfg.OCRSocket, Version: version, Now: time.Now, Log: log})
	// With shared invalid the modules that open or show cases are down, so cs posts nothing.
	cs := cases.NewService(pool, orEmpty(set.shared.src), posts, client.Rest, time.Now, log)
	// One resolver names people for the dashboard and its sections; the member search finds
	// people who left through modlog's recorded names (Departed), kept while modlog is down. It
	// asks Discord nothing until a page needs a name.
	ppl, err := people.New(people.Deps{Log: log, Now: time.Now, GuildID: guild, Members: client.Caches, REST: client.Rest})
	if err != nil {
		return builtHost{}, fmt.Errorf("people: %w", err)
	}
	read := func(ctx context.Context, fn func(q db.DBTX) error) error { return db.Read(ctx, pool, fn) }
	// One picker for every reader: the server locale is shared.locale, read per output (English
	// while shared is invalid).
	pick := i18n.NewLocales(catalog, orEmpty(set.shared.src))
	shadow := newShadowLog(guild, pool, client, ppl, pick, text, log)
	mods := []core.Module{guard, posts, acc, images, shadow}
	// ctx is Resume's (fb); the modules' own jobs and handlers start from the host's contexts.
	// The emoji module's calls and the bot profile's go through the no-retry client; tests' hosts
	// have none and use the client's (a fake).
	noRetry := cmp.Or(ops.noRetry, client.Rest)
	features, chain, takers, pages := featureModules(fb, featureDeps{ //nolint:contextcheck // see above
		cfg: cfg, guild: guild, set: set, pool: pool, client: client, acc: acc, cs: cs, ppl: ppl,
		read: read, pick: pick, global: global, emojiREST: noRetry, log: log,
		images: images, shadow: shadow, idx: newIndex(cfg, guild, set, text, pool, log), issues: extissues.New(), postHere: newPostHere(client, pick, log),
	})
	mods = append(mods, features...)
	if fb.err != nil {
		return builtHost{}, fb.err
	}

	h := host.New(host.Config{
		GuildID: guild, Intents: intents, Locales: pick, Access: acc, Members: client.Caches,
		Modules: moduleInfo(text, fb.running),
	}, log)
	st := status.New(version, started, h, gw, pick, text.silentLabel)
	pc := permissions.NewCheck(client.ApplicationID, guild, h, client.Caches, client)
	sync := cmdsync.New(client.Rest, client.ApplicationID, guild, h, acc, pc, log)
	if ops.presence == nil { // the status would be missing without a sign
		return builtHost{}, errors.New("bot profile: no presence")
	}
	profile, data := newBotProfile(set, ops.presence, client, noRetry, log), newMemberData(pool, mods)
	mods = append(mods, profile, st, healthcheck.New(cfg.HealthFile, h, gw, time.Now, log), pc, sync)
	if cfg.Dashboard.On() {
		// The dashboard's sections, in navigation order: modules and editors that implement
		// webapi.Provider. A stand-in's is listed only while Off, where it has one (offPages).
		sapi, page, err := ownPages(guild, set, pick, acc, fb, client, ppl, posts, sync, profile.Description, log)
		if err != nil {
			return builtHost{}, err
		}
		// Anti-spam's page shows hits and previews settings in every mode: it doesn't hang on the module.
		spam := antispam.PageDeps{GuildID: guild, Read: read, Locales: pick, Cases: cs, People: ppl, Now: time.Now}
		pages = append(pages, antispam.NewPage(spam), shadow, sapi)
		deps := dashboard.Deps{
			Log: log, Now: time.Now, DB: pool, GuildID: guild, ClientID: client.ApplicationID,
			Read: read, Emoji: client.Rest,
			BindingLog: bindingLogView{binding.NewStore(pool)},
			// The access check reads the member and the guild over REST; acc decides what they hold.
			Access:    dashboard.NewAccess(client.Rest, guild),
			Caps:      acc,
			SelfCache: client.Caches, SelfREST: client.Rest,
			Health: h, Gateway: gw, Version: version, Started: started,
			Permissions: pc, Names: client.Caches, Titles: text.title, Modules: newModesView(fb, set, text), Silent: text.silentSwitch,
			People: ppl, Departed: modlog.NewDeparted(guild, read), Locales: pick, AccessPage: page,
			Policy: newPrivacy(cfg, set, fb, pool), MemberData: data,
		}
		if ops.restart != nil { // never a nil pointer in the interface
			deps.Restart = ops.restart
		}
		d, err := dashboard.New(cfg.Dashboard, deps, pages...)
		if err != nil {
			return builtHost{}, fmt.Errorf("dashboard: %w", err)
		}
		mods = append(mods, d)
	}
	if err := h.Register(mods...); err != nil { //nolint:contextcheck // handlers run on the host's contexts, not buildHost's
		return builtHost{}, fmt.Errorf("register modules: %w", err)
	}
	if err := h.Chain(chain...); err != nil {
		return builtHost{}, fmt.Errorf("chain: %w", err)
	}
	return builtHost{host: h, posts: posts, shadow: shadow, sync: sync, chain: chain, takers: takers, data: data, started: func(ctx context.Context) {
		fb.afterStart(ctx, pool, guild, posts, pick)
	}}, nil
}

// featureDeps are what the feature modules are built over.
type featureDeps struct {
	cfg    Config
	guild  snowflake.ID
	set    botSettings
	pool   *pgxpool.Pool
	client *bot.Client
	acc    *access.Service
	cs     *cases.Service
	ppl    *people.Resolver
	read   func(ctx context.Context, fn func(q db.DBTX) error) error
	pick   *i18n.Locales
	global actionq.GlobalLimit
	images *imagetext.Service
	idx    *extindex.Service
	shadow *shadowlog.Service
	// postHere is the one cooldown and the one poster of every feature's Post here buttons. Its REST
	// client isn't Shadow's: only a press reaches it, and a module in Shadow registers no button.
	postHere *posthere.Service
	issues   *extissues.Service // github publishes to it; extlookup and autoresp read it
	// emojiREST is the no-retry client (noRetryREST) the emoji module calls Discord through.
	emojiREST rest.Rest
	log       *slog.Logger
}

// featureModules builds the feature modules in their modes through fb (or their stand-ins), in
// the order they register, and hands the image reader its takers; chain is their message steps and the
// image reader's in chain order, takers who may want an image's text in the order they get it, pages
// their dashboard sections in navigation order (a stand-in has none of these, but for the sections of
// what is prepared while Off).
func featureModules(fb *featureBuild, d featureDeps) (mods []core.Module, chain []core.Trigger, takers []imagetext.Taker, pages []webapi.Provider) {
	// Built before modlog, which asks it who posts what is done outside the bot; registered further down.
	bans := banlock.New() // mod's and anti-spam's
	modMod, modStep, modPages, native := modModule(fb, d.set, d.pool, d.cs, d.client, d.acc, d.guild, d.pick,
		mod.Section{People: d.ppl, Read: d.read}, d.global, bans, d.log)
	// The modules that implement webapi.Provider, in navigation order (ADR 0013 §2).
	var ml *modlog.Module
	mlMod, mlBuilt := fb.feature("modlog", slices.Concat(d.set.shared.problems, d.set.modlog.problems), func(out discordOut) core.Module {
		ml = modlog.New(d.set.modlog.src, d.set.shared.src, d.pool, out.posts, d.client.Caches, botSelf{d.client}, native, time.Now,
			modlog.Pages{GuildID: d.guild, Read: d.read, People: d.ppl, Cases: d.cs, Locales: d.pick}, modlog.CopyConfig{
				DB: d.pool, Dashboard: d.cfg.Dashboard.BaseURL,
				OnSince: func(ctx context.Context) (time.Time, error) {
					return d.set.registry.Since(ctx, "modlog", modlog.KeyAttachmentCopies)
				},
				Fetch: cdnfetch.New(cdnfetch.NewClient(), version, cdnfetch.Options{Timeout: copyDownload, RetryWait: copyRetryWait}),
			}, d.log)
		return ml
	})
	mods = append(mods, mlMod)
	if mlBuilt {
		pages = append(pages, ml)
	}
	var as *antispam.Module
	asMod, asBuilt := fb.feature("antispam", slices.Concat(d.set.shared.problems, d.set.antispam.problems), func(out discordOut) core.Module {
		as = antispam.New(antispam.Deps{
			GuildID: d.guild, Settings: d.set.antispam.src, Shared: d.set.shared.src, LogChannels: d.set.logChannels(), Locales: d.pick,
			Access: d.acc, DB: d.pool, Cases: d.cs, REST: out.rest, Caches: d.client.Caches, Self: botSelf{d.client}, BanLocks: bans,
			Posts: out.posts, Would: d.shadow.For("antispam"), Global: d.global, Now: time.Now, Log: d.log,
		})
		return as
	})
	mods = append(mods, asMod)
	if asBuilt {
		chain = append(chain, as)
	}
	// Saved commands, before the tags, which leave their names to them (ADR 0034).
	chain = append(chain, modStep...)
	// Tags answer prefix calls after anti-spam, before references (ADR 0016).
	tagsMod, tagsStep, tagsPages, texts := tagsModule(fb, d.guild, d.set, d.pool, d.client, d.pick, d.acc, d.ppl, d.global, d.shadow, d.postHere, d.log)
	mods, chain = append(mods, tagsMod), append(chain, tagsStep...)
	// Auto responses skip what tags claimed (ADR 0023).
	arMod, arStep, arPages := autorespModule(fb, d, texts)
	mods, chain = append(mods, arMod), append(chain, arStep...)
	// Stickies aren't in the chain: they see every message, claimed or dropped (ADR 0024 §1).
	stMod, stPages := stickyModule(fb, d)
	mods = append(mods, stMod, welcomeModule(fb, d, texts))
	// References and hints: after every step that answers messages (ADR 0011 §6, §9).
	repoMods, refs, ghPages := repoModules(fb, d)
	mods, chain = append(mods, repoMods...), append(chain, refs...)
	// The image reader's step, after those that read a message's text (ADR 0028 §3).
	chain = append(chain, d.images)
	lvMod, lvStep, lvPages := levelsModule(fb, d.guild, d.set, d.pool, d.client, d.pick, d.acc, d.global, d.ppl, d.shadow, d.postHere, d.log) // the chain's last step (ADR 0015 §1)
	mods, chain = append(mods, lvMod), append(chain, lvStep...)
	emMod, emPages := emojiModule(fb, d)
	mods, pages = append(mods, modMod, emMod, reportsModule(fb, d)), slices.Concat(pages, modPages, tagsPages, arPages, stPages, ghPages, lvPages, emPages)
	// An image's text goes to the rules, then to the hints.
	takers = imageTakers(arStep, refs)
	d.images.SetTakers(takers...)
	return mods, chain, takers, pages
}

// imageTakers are those of steps, in order, that may want the text in a message's image; a module that
// isn't built has no step.
func imageTakers(steps ...[]core.Trigger) []imagetext.Taker {
	var out []imagetext.Taker
	for _, s := range slices.Concat(steps...) {
		if t, ok := s.(imagetext.Taker); ok {
			out = append(out, t)
		}
	}
	return out
}

// emojiModule is the emoji module in its mode and its dashboard section, or its stand-in while
// Off or shared (its mod-log channel and language) or its own group (the sources) is invalid. It has no Shadow: its Discord
// calls go through the no-retry client (d.emojiREST), its mod-log line through the poster.
func emojiModule(fb *featureBuild, d featureDeps) (core.Module, []webapi.Provider) {
	var e *emoji.Module
	m, built := fb.feature(emoji.Name, slices.Concat(d.set.shared.problems, d.set.emoji.problems), func(out discordOut) core.Module {
		e = emoji.New(emoji.Deps{
			GuildID: d.guild, REST: d.emojiREST, Caches: d.client.Caches, Self: botSelf{d.client}, Posts: out.posts,
			Shared: d.set.shared.src, Settings: d.set.emoji.src, Locales: d.pick, HTTP: emoji.NewHTTPClient(),
			Version: version, Now: time.Now, Log: d.log,
		})
		return e
	})
	if !built {
		return m, nil
	}
	return e, []webapi.Provider{e}
}

// reportsModule is the reports module in its mode, or its stand-in while Off or its group is invalid. It
// has no Shadow and no page of its own.
func reportsModule(fb *featureBuild, d featureDeps) core.Module {
	m, _ := fb.feature(reports.Name, d.set.reports.problems, func(out discordOut) core.Module {
		return reports.New(reports.Deps{
			GuildID: d.guild, Settings: d.set.reports.src, REST: out.rest, Caches: d.client.Caches, Self: botSelf{d.client},
			Locales: d.pick, Dashboard: d.cfg.Dashboard.BaseURL, Now: time.Now, Log: d.log,
		})
	})
	return m
}

// newBotProfile is the bot profile's service over the shared group (its defaults while that is
// invalid) and presence, the one the client's gateway was built with (newBot).
func newBotProfile(set botSettings, presence *botprofile.Presence, client *bot.Client, noRetry rest.Rest, log *slog.Logger) *botprofile.Module {
	return botprofile.New(botprofile.Deps{
		Settings: orEmpty(set.shared.src), Revision: sharedRevision(set), Presence: presence, Gateway: gatewaySender{client},
		REST: noRetry, Now: time.Now, Log: log,
	})
}

// sharedRevision is the shared group's revision, which each save raises; 0 without the group
// (tests that build settings by hand).
func sharedRevision(set botSettings) func() int64 {
	i := slices.IndexFunc(set.groups, func(g *settings.Group) bool { return g.Name() == "shared" })
	if i < 0 {
		return func() int64 { return 0 }
	}
	return func() int64 { return set.groups[i].Snapshot().Version }
}

// gatewaySender sends gateway commands through the client's gateway; tests' clients have none.
type gatewaySender struct{ c *bot.Client }

// Send is gateway.Gateway's.
func (s gatewaySender) Send(ctx context.Context, op gateway.Opcode, d gateway.MessageData) error {
	if !s.c.HasGateway() {
		return discord.ErrNoGateway
	}
	return s.c.Gateway.Send(ctx, op, d) //nolint:wrapcheck // the gateway's own error, which the service reads
}

// noRetryREST is the REST client the emoji module (ADR 0022 §3) and the bot profile call
// Discord through: the token, HTTP client and rate limiter of the bot's, the limiter behind restlimit.NoRetry,
// so a 429 comes back at once, neither waited out nor retried.
func noRetryREST(token string, c rest.Client, limiter *restlimit.Limiter, log *slog.Logger) rest.Rest {
	return rest.New(rest.NewClient(token, rest.WithHTTPClient(c.HTTPClient()),
		rest.WithRateLimiter(restlimit.NoRetry(limiter)), rest.WithLogger(redact.Payloads(log))))
}

// accessCatalog is every declarer's static declarations (ADR 0018 §1, §11), in the catalog's
// order: the dashboard, the shadow log, status and the feature modules (staticModules), the settings
// API over every settings group (described, the access group left out) and the access service. The host
// fails a registered module whose declarations aren't here.
func accessCatalog(catalog *i18n.Catalog, guild snowflake.ID) (*access.Catalog, error) {
	groups, err := describedGroups(settings.NewRegistry(nil, guild, catalog.English, slog.New(slog.DiscardHandler)),
		localeChoices(catalog))
	if err != nil {
		return nil, err
	}
	ds := []access.Declarer{{Name: "dashboard", Caps: dashboard.Capabilities()}}
	mods := staticModules()
	for i := range mods {
		// A feature without declarations has its settings capability shown with it.
		if m := &mods[i]; m.declares() || m.feature {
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

// staticModule is a module's static declarations: its permissions and access, whether it is a
// feature module the modules group sets the mode of (ADR 0020 §2), whether it offers Shadow
// (a built one implements core.Shadowable exactly then), and the notes its mode control shows
// under Off and On (zero: none).
type staticModule struct {
	name    string
	st      settings.Static
	feature bool
	shadow  bool
	offNote core.Msg
	onNote  core.Msg
}

// declares reports whether m declares a capability or a scope, so the Access page has a card for it.
func (m *staticModule) declares() bool { return len(m.st.Capabilities)+len(m.st.Scopes) > 0 }

// noNativeCases is core.NativeCases while the mod module isn't built.
type noNativeCases struct{}

func (noNativeCases) Active() bool { return false }

// modModule is the mod module in its mode, its chain step, its dashboard section and whether it opens native cases, or
// its stand-in while Off or its own group or shared is invalid (it opens cases and posts to the mod log).
func modModule(fb *featureBuild, set botSettings, pool *pgxpool.Pool, cs *cases.Service, client *bot.Client,
	acc *access.Service, guild snowflake.ID, pick *i18n.Locales, sec mod.Section, global actionq.GlobalLimit,
	bans *banlock.Locks, log *slog.Logger,
) (core.Module, []core.Trigger, []webapi.Provider, core.NativeCases) {
	var m *mod.Module
	sm, built := fb.feature("mod", slices.Concat(set.shared.problems, set.mod.problems), func(out discordOut) core.Module {
		m = mod.New(mod.Deps{
			Settings: set.mod.src, GuildID: guild, DB: pool, Cases: cs, REST: out.rest, Access: acc, Caches: client.Caches, Self: botSelf{client},
			Locales: pick, Posts: out.posts, Shared: set.shared.src, LogChannels: set.logChannels(), Global: global, BanLocks: bans, Section: sec, Now: time.Now, Log: log,
			Prefix: set.tagPrefix(), PrefixFix: core.FixSetting("tags", tags.KeyPrefix),
		})
		return m
	})
	if !built {
		return sm, nil, nil, noNativeCases{}
	}
	return m, []core.Trigger{m}, []webapi.Provider{m}, m
}

// staticModules are the static declarations of the shadow log and status (core services with a
// capability) and the feature modules, in the catalog's order: the catalog's, the modules group's keys, and what a
// stand-in keeps while a module is Off or down.
func staticModules() []staticModule {
	return []staticModule{
		{name: shadowlog.Name, st: settings.Static{Capabilities: shadowlog.Capabilities()}},
		{name: status.Name, st: settings.Static{Capabilities: status.Capabilities()}},
		{name: "mod", feature: true, offNote: mod.OffNote(), st: settings.Static{
			Permissions: mod.Permissions, Capabilities: mod.Capabilities(), Scopes: mod.Scopes(),
		}},
		{name: "modlog", feature: true, st: settings.Static{Permissions: modlog.Permissions, Capabilities: modlog.Capabilities()}},
		{name: "antispam", feature: true, shadow: true, offNote: antispam.OffNote(), st: settings.Static{
			Permissions: antispam.Permissions, Capabilities: antispam.Capabilities(), Scopes: antispam.Scopes(),
		}},
		{name: "tags", feature: true, shadow: true, onNote: tags.OnNote(), st: settings.Static{Permissions: tags.Permissions, Capabilities: tags.Capabilities()}},
		{name: autoresp.Name, feature: true, shadow: true, st: settings.Static{
			Permissions: autoresp.Permissions, Capabilities: autoresp.Capabilities(), Scopes: autoresp.Scopes(),
		}},
		{name: sticky.Name, feature: true, shadow: true, offNote: sticky.OffNote(), st: settings.Static{
			Permissions: sticky.Permissions, Capabilities: sticky.Capabilities(),
		}},
		{name: welcome.Name, feature: true, shadow: true, st: settings.Static{Permissions: welcome.Permissions}},
		{name: "levels", feature: true, shadow: true, st: settings.Static{
			Permissions: levels.Permissions, Capabilities: levels.Capabilities(), Scopes: levels.Scopes(),
		}},
		{name: "github", feature: true, shadow: true, st: settings.Static{
			Permissions: github.Permissions, Capabilities: github.Capabilities(), Scopes: github.Scopes(),
		}},
		{name: extannounce.Name, feature: true, shadow: true, onNote: extannounce.OnNote(), st: settings.Static{Permissions: extannounce.Permissions}},
		{name: extlookup.Name, feature: true, st: settings.Static{Permissions: extlookup.Permissions}},
		{name: emoji.Name, feature: true, st: settings.Static{Permissions: emoji.Permissions, Capabilities: emoji.Capabilities()}},
		{name: reports.Name, feature: true, st: settings.Static{Permissions: reports.Permissions, Capabilities: reports.Capabilities()}},
	}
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

// settingsSection is the dashboard's settings section over the registered groups (every
// group stays editable, a down module's too), their text and field errors rendered in each
// request's locale (pick), their scope lines named by acc, their
// history's members by ppl, a group whose module's mode is
// stored other than running flagged for a restart. description reads the bot's from Discord.
func settingsSection(guild snowflake.ID, set botSettings, pick *i18n.Locales, c settingsapi.Cache, acc settingsapi.Scopes,
	ppl settingsapi.Directory, running map[string]core.Mode, description func(context.Context) (string, error),
) (*settingsapi.API, error) {
	eds := make([]settingsapi.Editor, len(set.groups))
	for i, g := range set.groups {
		eds[i] = g
	}
	api, err := settingsapi.New(settingsapi.Deps{
		Groups: eds, Cache: c, GuildID: guild, Locales: pick, Scopes: acc,
		Revisions: set.registry, People: ppl, Description: description,
		Running: func(module string) core.Mode { return running[module] },
	})
	if err != nil {
		return nil, fmt.Errorf("dashboard: %w", err)
	}
	return api, nil
}

// orEmpty is src, or the empty shared group (no mod log, English) when shared is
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
	// queueCloser writes what waits: the log posts, the shadow log.
	queueCloser interface {
		Close(ctx context.Context) error
	}
	restCloser interface{ Close(ctx context.Context) }
	poolCloser interface{ Close() }
)

type closers struct {
	gateway gatewayCloser // the client's gateway
	host    drainer       // host.Host
	posts   queueCloser   // logpost.Poster
	shadow  queueCloser   // shadowlog.Service
	rest    restCloser    // the client's REST client
	pool    poolCloser    // the database pool
}

// shutdown stops in order: the gateway (no new events), the host, which drains its modules'
// queues last (anti-spam's actions, github's replies), within drainTimeout, what
// the shadow log still holds, the log posts the modules left (including those posted while draining),
// the REST client they went out on, then the pool.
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
	sctx, scancel := context.WithTimeout(ctx, shadowCloseTimeout)
	if err := c.shadow.Close(sctx); err != nil {
		log.ErrorContext(ctx, "close shadow log", slog.Any("err", err))
	}
	scancel()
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
		bot.WithLogger(redact.Payloads(log)),
		bot.WithRestClientConfigOpts(rest.WithRateLimiter(limiter)),
		bot.WithGatewayConfigOpts(gateway.WithIntents(intents)),
		// Members are chunked so leave and nick/role logs have the old state. Messages use
		// our own Postgres cache instead of disgo's.
		bot.WithCacheConfigOpts(cache.WithCaches(cache.FlagGuilds, cache.FlagChannels, cache.FlagRoles, cache.FlagMembers, cache.FlagEmojis)),
		bot.WithCacheConfigOpts(gwext.CacheOpts()...),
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
