package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/botprofile"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/logpost"
	"github.com/hazptr/kei-kun/internal/modes"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/shadowlog"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// exitRestart is the exit status of a restart asked for on the dashboard (ADR 0020 §4): a
// failure for on-failure, any exit for unless-stopped and always, so the container is started
// again.
const exitRestart = 75

// restartTimeout is how long a restart may take to end the process: past the shutdown budget
// (22 s), and for what has none.
const restartTimeout = 30 * time.Second

// errRestart ends run after a restart's shutdown: main exits with exitRestart.
var errRestart = errors.New("restart requested")

// hostOps are what buildHost takes besides the settings: the feature modules' last runs
// (modes.Runs; nil: none recorded, as on a first start) and the process's restarter (nil: none,
// POST /api/restart refuses).
type hostOps struct {
	runs    map[string]modes.Run
	restart *restarter
	// noRetry is noRetryREST's client; nil uses the client's.
	noRetry rest.Rest
	// presence is what the client's gateway identifies with (newBot); required.
	presence *botprofile.Presence
}

// features are the feature modules as the modules group lists them (staticModules' Feature
// entries, in order).
func features() []settings.Feature {
	var out []settings.Feature
	mods := staticModules()
	for i := range mods {
		if m := &mods[i]; m.feature {
			out = append(out, settings.Feature{Name: m.name, Shadow: m.shadow})
		}
	}
	return out
}

// writer is how a feature module posts to the log channels: the bot's logpost.Poster, or a
// Shadow module's modes.ShadowPoster over it.
type writer interface {
	Enqueue(ctx context.Context, channelID snowflake.ID, p logpost.Post)
	EnqueueEdit(ctx context.Context, channelID snowflake.ID, e logpost.Edit)
	EditNow(ctx context.Context, channelID, messageID snowflake.ID, mu discord.MessageUpdate) error
}

// discordOut is what a feature module changes Discord through: the client's REST and the bot's
// poster, or for a Shadow module their wrappers, which refuse every write but reads and mod log
// posts (ADR 0020 §1).
type discordOut struct {
	rest rest.Rest
	// noRetry is the client that hands a 429 back at once (noRetryREST).
	noRetry rest.Rest
	posts   writer
}

// featureBuild builds the feature modules of one buildHost in their modes (ADR 0020 §1, §4) and
// records what it built, for the host's Config.Modules, the runs saved once the host started, and
// the dashboard's feature pages.
type featureBuild struct {
	ctx     context.Context //nolint:containedctx // buildHost's, for Resume and EnterOff, during buildHost only
	set     botSettings
	runs    map[string]modes.Run
	out     discordOut // the bot's own
	started time.Time
	text    fieldText
	log     *slog.Logger

	running map[string]core.Mode // every feature module's mode this run
	built   map[string]bool      // built (not a stand-in)
	resumed map[string]bool      // Resume failed: no run is saved, so the next start retries it
	err     error                // a module the modules group put in a mode it doesn't offer
}

func newFeatureBuild(ctx context.Context, set botSettings, runs map[string]modes.Run, out discordOut,
	started time.Time, text fieldText, log *slog.Logger,
) *featureBuild {
	b := &featureBuild{
		ctx: ctx, set: set, runs: runs, out: out, started: started, text: text, log: log,
		running: map[string]core.Mode{}, built: map[string]bool{}, resumed: map[string]bool{},
	}
	for _, f := range features() {
		b.running[f.Name] = set.mode(f.Name)
	}
	return b
}

// built is what main has of a feature module in its mode.
type built struct {
	module core.Module
	step   core.Trigger    // its step of the message chain; nil: none
	page   webapi.Provider // its dashboard section; nil: none
}

// feature is name, a feature module, in its mode: Off, its stand-in (whatever its settings'
// problems); On or Shadow with problems, its stand-in Down; otherwise build's module, built on the
// bot's Discord access or, in Shadow, the write-refusing one, then EnterShadow in Shadow and
// Resume when its last run was Off, Down or absent. A failed Resume gives the stand-in Down.
// Its step and page are the module itself where it implements them; a stand-in has neither.
func (b *featureBuild) feature(name string, problems []core.FieldError, build func(out discordOut) core.Module) built {
	mode := b.running[name]
	switch {
	case mode == core.ModeOff:
		return built{module: standIn(name, core.ModeOff, nil)}
	case len(problems) > 0:
		return built{module: standIn(name, mode, b.text.problems(core.StateDown, problems))}
	}
	out := b.out
	if mode == core.ModeShadow {
		out = b.refusing(name, orEmpty(b.set.shared.src))
	}
	m := build(out)
	if mode == core.ModeShadow {
		s, ok := m.(core.Shadowable)
		if !ok {
			b.err = errors.Join(b.err, fmt.Errorf("module %s: shadow mode, but it has none", name))
			return built{module: standIn(name, mode, nil)}
		}
		s.EnterShadow()
	}
	if r, ok := m.(core.Resumer); ok && modes.NeedsResume(b.lastRun(name)) {
		if err := r.Resume(b.ctx); err != nil {
			b.log.ErrorContext(b.ctx, "resume failed, module down", slog.String("module", name), slog.Any("err", err))
			b.resumed[name] = true
			return built{module: standIn(name, mode, []core.Problem{settings.NotStarted()})}
		}
	}
	b.built[name] = true
	f := built{module: m}
	f.step, _ = m.(core.Trigger)
	f.page, _ = m.(webapi.Provider)
	return f
}

// refusing is name's Discord access without writes, but for posts to the mod log shared names.
func (b *featureBuild) refusing(name string, shared core.Source[core.Shared]) discordOut {
	log := b.log.With(slog.String("module", name))
	return discordOut{
		rest: modes.ShadowREST(b.out.rest, log), noRetry: modes.ShadowREST(b.out.noRetry, log),
		posts: modes.NewShadowPoster(b.out.posts, shared, log),
	}
}

// offFeature is a feature module whose dashboard section works while the feature is Off (ADR 0032
// §7): EnterOff is called once instead of registering the module, whose jobs, listeners and commands
// then never start. ctx ends with the bot.
type offFeature interface {
	webapi.Provider
	EnterOff(ctx context.Context)
}

// featureOrOffPage is feature for a module whose dashboard section is there while it is Off: the stand-in
// then has the page of build's module on Discord access that refuses every write, the mod log's too, and
// nothing else of it. None while its settings have problems: fixing those comes first.
func (b *featureBuild) featureOrOffPage(name string, problems []core.FieldError, build func(out discordOut) offFeature) built {
	f := b.feature(name, problems, func(out discordOut) core.Module { return build(out) })
	if b.running[name] == core.ModeOff && len(problems) == 0 {
		m := build(b.refusing(name, core.Fixed(core.Shared{})))
		m.EnterOff(b.ctx)
		f.page = m
	}
	return f
}

func (b *featureBuild) lastRun(name string) (modes.Run, bool) {
	r, ok := b.runs[name]
	return r, ok
}

// since is when name started running as it runs now: its last run's start when it ran the same
// (mode and built), else this start, as SaveRuns keeps it.
func (b *featureBuild) since(name string) time.Time {
	if r, ok := b.runs[name]; ok && r.Mode == b.running[name] && r.Built == b.built[name] {
		return r.StartedAt
	}
	return b.started
}

// afterStart runs once the host started: it saves each feature module's run, then posts to the
// mod log the modes that changed since the last run, with who saved them and when (the modules
// group's history). A module whose Resume failed is left out of both: it is Down, and the start
// that resumes it saves its run and posts its change, once. Failures are logged: the bot runs on.
func (b *featureBuild) afterStart(ctx context.Context, pool *pgxpool.Pool, guild snowflake.ID, posts writer,
	pick *i18n.Locales,
) {
	runs := make([]modes.Run, 0, len(b.running))
	var changes []modes.Change
	for _, f := range features() {
		name := f.Name
		mode := b.running[name]
		if b.resumed[name] {
			// Down, not in its mode; its change is posted once a start resumes it.
			continue
		}
		runs = append(runs, modes.Run{Module: name, Mode: mode, Built: b.built[name], StartedAt: b.since(name)})
		from := core.ModeOff
		if last, ok := b.runs[name]; ok {
			from = last.Mode
		}
		if from != mode {
			changes = append(changes, modes.Change{Module: name, From: from, To: mode})
		}
	}
	if err := modes.SaveRuns(ctx, pool, guild, runs); err != nil {
		b.log.ErrorContext(ctx, "save module runs", slog.Any("err", err))
	}
	logMod := orEmpty(b.set.shared.src).Current().Logs.Mod
	if len(changes) == 0 || logMod == 0 {
		return
	}
	b.attribute(ctx, changes)
	posts.Enqueue(ctx, logMod, logpost.Post{Embeds: []discord.Embed{modes.StartEmbed(pick.ForServer(), changes)}})
}

// historyDepth is how many versions of the modules group afterStart reads to name who saved
// each change.
const historyDepth = 100

// attribute sets each change's By and At from the newest version of the modules group that set
// its module to the mode it runs in now; a change none of the last historyDepth versions made
// keeps neither.
func (b *featureBuild) attribute(ctx context.Context, changes []modes.Change) {
	g := b.set.modulesGroup
	if g == nil {
		return
	}
	history, err := g.History(ctx, 0, historyDepth)
	if err != nil {
		b.log.WarnContext(ctx, "read modules history", slog.Any("err", err))
		return
	}
	for i := range changes {
		c := &changes[i]
		want, err := json.Marshal(string(c.To))
		if err != nil {
			continue
		}
		for _, h := range history {
			if after := h.After[c.Module]; bytes.Equal(bytes.TrimSpace(after), want) &&
				!bytes.Equal(bytes.TrimSpace(h.Before[c.Module]), want) {
				c.By, c.At = h.ActorID, h.At
				break
			}
		}
	}
}

// fieldText is every settings field's text by "<group>.<key>", from the groups' specs with their
// text from the catalog (describedGroups), so it needs no database: labels, and the silent state
// of each inner switch (settings.FieldInfo.Silent).
type fieldText struct {
	labels, silent map[string]core.Msg
	// fields and titles are each group's, by its name; groups is each module's first group.
	fields map[string][]settings.FieldInfo
	titles map[string]core.Msg
	groups map[string]string
}

// newFieldText reads the fields' text of every settings group in catalog.
func newFieldText(catalog *i18n.Catalog, guild snowflake.ID) (fieldText, error) {
	groups, err := describedGroups(settings.NewRegistry(nil, guild, catalog.English, slog.New(slog.DiscardHandler)),
		localeChoices(catalog))
	if err != nil {
		return fieldText{}, err
	}
	t := fieldText{
		labels: map[string]core.Msg{}, silent: map[string]core.Msg{},
		fields: map[string][]settings.FieldInfo{}, titles: map[string]core.Msg{}, groups: map[string]string{},
	}
	for _, g := range groups {
		fields := g.Fields()
		t.fields[g.Name()], t.titles[g.Name()] = fields, g.Title()
		if _, ok := t.groups[g.Module()]; !ok {
			t.groups[g.Module()] = g.Name()
		}
		for i := range fields {
			f := &fields[i]
			key := g.Name() + "." + f.Key
			t.labels[key] = f.Label
			if f.Silent.ID != "" {
				t.silent[key] = f.Silent
			}
		}
	}
	return t, nil
}

// silentLabel names an inner switch by its setting key ("github.hints") as its silent state reads
// ("Issue hints: Shadow"): what core.Health.Silent's keys show as on /status and the
// dashboard (ADR 0020 §1). A key that is no inner switch reads as itself.
func (t fieldText) silentLabel(key string) core.Msg {
	if m, ok := t.silent[key]; ok {
		return m
	}
	return core.Literal(key)
}

// silentSwitch names an inner switch for the dashboard: its label, and silentLabel.
func (t fieldText) silentSwitch(key string) (name, state core.Msg) {
	return t.label(key), t.silentLabel(key)
}

// title is the group's title.
func (t fieldText) title(group string) core.Msg { return t.titles[group] }

// label is the label of the setting key ("shared.log_mod"), or the key itself.
func (t fieldText) label(key string) core.Msg {
	if m, ok := t.labels[key]; ok {
		return m
	}
	return core.Literal(key)
}

// search holds the other words for the setting key of group; zero for none.
func (t fieldText) search(group, key string) core.Msg {
	fields := t.fields[group]
	if i := slices.IndexFunc(fields, func(f settings.FieldInfo) bool { return f.Key == key }); i >= 0 {
		return fields[i].Search
	}
	return core.Msg{}
}

// modesView gives the dashboard the feature modules: their modes offered, the mode each runs in and
// the one stored now (the modules group, read per call), each one's settings group, and the modules
// group's version and problems.
type modesView struct {
	features []settings.Feature
	group    *settings.Group // the modules group; nil (tests): stored is running
	running  map[string]core.Mode
	text     fieldText
}

// newModesView is the view over b's run and set's modules group, with the fields' text.
func newModesView(b *featureBuild, set botSettings, text fieldText) modesView {
	return modesView{features: features(), group: set.modulesGroup, running: b.running, text: text}
}

// Modules implements the dashboard's modulesView.
func (v modesView) Modules() dashboard.ModuleModes {
	out := dashboard.ModuleModes{Features: make([]dashboard.ModuleMode, 0, len(v.features))}
	stored := v.running
	if v.group != nil {
		doc := v.group.Snapshot()
		out.Version = doc.Version
		stored, out.Problems = settings.ModesOf(v.group.Fields(), doc.Values)
	}
	mods := staticModules()
	for _, f := range v.features {
		offered := []core.Mode{core.ModeOff, core.ModeOn}
		if f.Shadow {
			offered = []core.Mode{core.ModeOff, core.ModeShadow, core.ModeOn}
		}
		m := dashboard.ModuleMode{
			Name: f.Name, Label: v.text.label(settings.ModulesGroup + "." + f.Name), Search: v.text.search(settings.ModulesGroup, f.Name), Modes: offered,
			Running: v.running[f.Name], Stored: stored[f.Name], Group: v.text.groups[f.Name],
		}
		if i := slices.IndexFunc(mods, func(s staticModule) bool { return s.name == f.Name }); i >= 0 {
			m.OffNote, m.OnNote = mods[i].offNote, mods[i].onNote
		}
		out.Features = append(out.Features, m)
	}
	return out
}

// newShadowLog is the shadow log (ADR 0031) of guild.
func newShadowLog(guild snowflake.ID, pool *pgxpool.Pool, client *bot.Client, ppl *people.Resolver, pick *i18n.Locales, text fieldText,
	log *slog.Logger,
) *shadowlog.Service {
	return shadowlog.New(shadowlog.Deps{
		Pool: pool, GuildID: guild, Caches: client.Caches, People: ppl, Locales: pick, Features: shadowFeatures(text),
		Now: time.Now, Log: log,
	})
}

// shadowFeatures are the feature modules that have a Shadow mode, for the shadow log.
func shadowFeatures(text fieldText) []shadowlog.FeatureInfo {
	var out []shadowlog.FeatureInfo
	for _, f := range features() {
		if f.Shadow {
			out = append(out, shadowlog.FeatureInfo{
				Name: f.Name, Label: text.label(settings.ModulesGroup + "." + f.Name), Group: text.groups[f.Name],
			})
		}
	}
	return out
}

// restarter restarts the process for the dashboard (ADR 0020 §4): Restart ends the run's
// context, as a signal does, and run then returns errRestart after the normal shutdown.
type restarter struct {
	policy string
	ctx    context.Context //nolint:containedctx // the run's context, whose end is the shutdown
	stop   func()          // ends ctx
	exit   func()          // ends the process at once, with exitRestart

	mu        sync.Mutex
	requested bool
}

// newRestarter is the restarter of the run ctx, which stop ends, under the container's restart
// policy. exit ends the process at once with exitRestart.
func newRestarter(ctx context.Context, stop func(), policy string, exit func()) *restarter {
	return &restarter{policy: policy, ctx: ctx, stop: stop, exit: exit}
}

// Available implements the dashboard's restarter: the policy starts the bot again.
func (r *restarter) Available() bool { return restarts(r.policy) }

// Restart implements the dashboard's restarter: once, before any shutdown began. A shutdown that
// hangs is cut off after restartTimeout: Docker kills only a container it stops itself.
func (r *restarter) Restart() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.requested || r.ctx.Err() != nil {
		return dashboard.ErrShuttingDown
	}
	r.requested = true
	time.AfterFunc(restartTimeout, r.exit)
	r.stop()
	return nil
}

// after is what run returns once the process's run returned err: err, or errRestart when it
// ended cleanly on a restart.
func (r *restarter) after(err error, log *slog.Logger) error {
	if err != nil || !r.Requested() {
		return err
	}
	log.Info("restarting", slog.Int("exit_status", exitRestart))
	return errRestart
}

// Requested reports whether a restart ended the run.
func (r *restarter) Requested() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.requested
}

// standIn is settings.StandIn for the feature module name in mode, with its static declarations
// (none for a name staticModules lacks: TestBuildHostSharedDown's permissions and
// TestEveryRouteGated's catalog check catch it).
func standIn(name string, mode core.Mode, problems []core.Problem) core.Module {
	var st settings.Static
	if i := slices.IndexFunc(staticModules(), func(m staticModule) bool { return m.name == name }); i >= 0 {
		st = staticModules()[i].st
	}
	return settings.StandIn(name, st, mode, problems)
}
