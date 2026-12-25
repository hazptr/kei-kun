package main

import (
	"context"
	"log/slog"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/access"
	"github.com/hazptr/kei-kun/internal/antispam"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/extannounce"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extlookup"
	"github.com/hazptr/kei-kun/internal/github"
	"github.com/hazptr/kei-kun/internal/github/filing"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/levels"
	"github.com/hazptr/kei-kun/internal/mod"
	"github.com/hazptr/kei-kun/internal/modlog"
	"github.com/hazptr/kei-kun/internal/quotes"
	"github.com/hazptr/kei-kun/internal/reports"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/tags"
	"github.com/hazptr/kei-kun/internal/testdb"
	"github.com/hazptr/kei-kun/internal/welcome"
)

// defaultSettings is every group at its defaults, as fixed sources.
func defaultSettings() botSettings {
	logging := modlog.DefaultSettings()
	logging.LogMessages = 7
	return botSettings{ // Logging and extannounce need a channel to be healthy
		modes:       allModes(core.ModeOn),
		shared:      group[core.Shared]{src: core.Fixed(settings.DefaultShared())},
		access:      group[access.Settings]{src: core.Fixed(access.SettingsSpec(0).Default())},
		antispam:    group[antispam.Settings]{src: core.Fixed(antispam.DefaultSettings())},
		modlog:      group[modlog.Settings]{src: core.Fixed(logging)},
		extensions:  group[extindex.Settings]{src: core.Fixed(extindex.DefaultSettings())},
		extannounce: group[extannounce.Settings]{src: core.Fixed(extannounce.Settings{Channel: 7})},
		extlookup:   group[extlookup.Settings]{src: core.Fixed(extlookup.DefaultSettings())},
		github:      group[github.Settings]{src: core.Fixed(github.DefaultSettings())},
		tags:        group[tags.Settings]{src: core.Fixed(tags.DefaultSettings())},
		welcome:     group[welcome.Settings]{src: core.Fixed(welcome.DefaultSettings())},
		levels:      group[levels.Settings]{src: core.Fixed(levels.DefaultSettings())},
		mod:         group[mod.Settings]{src: core.Fixed(mod.DefaultSettings())},
		reports:     group[reports.Settings]{src: core.Fixed(reports.Settings{Channel: 7})},
		quotes:      group[quotes.Settings]{src: core.Fixed(quotes.DefaultSettings())},
	}
}

// registeredSettings are the settings groups registered on pool, every feature
// module in mode: what buildHost needs for the dashboard (the Access page edits the
// registered access group).
func registeredSettings(tb testing.TB, pool *pgxpool.Pool, mode core.Mode) botSettings {
	tb.Helper()
	log := slog.New(slog.DiscardHandler)
	set, err := loadSettings(tb.Context(), settings.NewRegistry(pool, discordtest.GuildID, i18ntest.English(tb), log),
		i18ntest.ShippedLocales[settings.LiteralChoice](tb), log)
	if err != nil {
		tb.Fatal(err)
	}
	set.modes = allModes(mode)
	return set
}

// allModes puts every feature module in mode (a module without Shadow On instead, when mode is
// Shadow).
func allModes(mode core.Mode) map[string]core.Mode {
	out := map[string]core.Mode{}
	for _, f := range features() {
		out[f.Name] = mode
		if mode == core.ModeShadow && !f.Shadow {
			out[f.Name] = core.ModeOn
		}
	}
	return out
}

// testText is the settings groups' text in English.
func testText(tb testing.TB) fieldText {
	tb.Helper()
	text, err := newFieldText(i18ntest.Catalog(tb), testGuild)
	if err != nil {
		tb.Fatal(err)
	}
	return text
}

// testFeatureBuild is a featureBuild over set with no last runs, on client's REST and posts.
func testFeatureBuild(tb testing.TB, set botSettings, client *bot.Client, posts writer) *featureBuild {
	tb.Helper()
	return newFeatureBuild(tb.Context(), set, nil, discordOut{rest: client.Rest, posts: posts}, time.Now(),
		testText(tb), slog.New(slog.DiscardHandler))
}

// record is one log record: level, message and attributes as text.
type record struct {
	level slog.Level
	msg   string
	attrs map[string]string
}

// recorder is a slog handler keeping every record.
type recorder struct {
	mu   sync.Mutex
	recs []record
}

func (l *recorder) Enabled(context.Context, slog.Level) bool { return true }

func (l *recorder) Handle(_ context.Context, r slog.Record) error {
	rec := record{level: r.Level, msg: r.Message, attrs: map[string]string{}}
	r.Attrs(func(a slog.Attr) bool {
		rec.attrs[a.Key] = a.Value.String()
		return true
	})
	l.mu.Lock()
	l.recs = append(l.recs, rec)
	l.mu.Unlock()
	return nil
}

func (l *recorder) WithAttrs([]slog.Attr) slog.Handler { return l }
func (l *recorder) WithGroup(string) slog.Handler      { return l }

// at returns the records at level.
func (l *recorder) at(level slog.Level) []record {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []record
	for _, r := range l.recs {
		if r.level == level {
			out = append(out, r)
		}
	}
	return out
}

const testGuild snowflake.ID = 349436576037732353

// load runs loadSettings on pool, failing on an error.
func load(t *testing.T, pool *pgxpool.Pool) (botSettings, *recorder) {
	t.Helper()
	logs := &recorder{}
	log := slog.New(logs)
	set, err := loadSettings(t.Context(), settings.NewRegistry(pool, testGuild, i18ntest.English(t), log), i18ntest.ShippedLocales[settings.LiteralChoice](t), log)
	if err != nil {
		t.Fatalf("loadSettings: %v", err)
	}
	return set, logs
}

// current is each group's live value; every group must be valid.
func current(t *testing.T, set botSettings) (core.Shared, antispam.Settings, modlog.Settings) {
	t.Helper()
	if set.shared.src == nil || set.antispam.src == nil || set.modlog.src == nil {
		t.Fatalf("a group is down: %+v %+v %+v", set.shared.problems, set.antispam.problems, set.modlog.problems)
	}
	return set.shared.src.Current(), set.antispam.src.Current(), set.modlog.src.Current()
}

// TestSettingsRestart: the first start stores every group's defaults; a later one runs on what is
// stored and writes nothing.
func TestSettingsRestart(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	set, logs := load(t, pool)
	sh, as, ml := current(t, set)
	if !reflect.DeepEqual(sh, settings.DefaultShared()) || !reflect.DeepEqual(as, antispam.DefaultSettings()) ||
		!reflect.DeepEqual(ml, modlog.DefaultSettings()) {
		t.Errorf("first start: %+v %+v %+v, want the defaults", sh, as, ml)
	}
	if got := loadedGroups(logs); !reflect.DeepEqual(got, wantLoaded(true)) {
		t.Errorf("first start: settings loaded records = %v", got)
	}
	if w := logs.at(slog.LevelWarn); len(w) != 0 {
		t.Errorf("warnings on the first start: %+v", w)
	}

	setStored(t, pool, "antispam", `{"honeypot_channel": "1", "duplicate_channels": 4}`)
	set, logs = load(t, pool)
	if _, as, _ = current(t, set); as.HoneypotChannel != 1 || as.Dup.Channels != 4 {
		t.Errorf("after restart: %+v", as)
	}
	if got := loadedGroups(logs); !reflect.DeepEqual(got, wantLoaded(false)) {
		t.Errorf("after restart: settings loaded records = %v", got)
	}
	if n := countOf(t, pool, `SELECT count(*) FROM guild_settings_audit WHERE via = 'seed'`); n != len(settingsGroups()) {
		t.Errorf("seed versions = %d, want one per group", n)
	}
}

// settingsGroups are the names of the settings groups.
func settingsGroups() []string {
	return []string{
		"shared", "access", "modules", "antispam", "modlog", "extensions", "extannounce", "extlookup", "github", "filing",
		"tags", "welcome", "levels", "mod", "emoji", "reports", "quotes",
	}
}

// loadedGroups are the attributes of the "settings loaded" records by group.
func loadedGroups(logs *recorder) map[string]map[string]string {
	out := map[string]map[string]string{}
	for _, r := range logs.at(slog.LevelInfo) {
		if r.msg == "settings loaded" {
			out[r.attrs["group"]] = r.attrs
		}
	}
	return out
}

// wantLoaded is loadedGroups of a start with every group valid, at its first version.
func wantLoaded(seeded bool) map[string]map[string]string {
	out := map[string]map[string]string{}
	for _, name := range settingsGroups() {
		out[name] = map[string]string{"group": name, "version": "1", "seeded": strconv.FormatBool(seeded), "valid": "true"}
	}
	return out
}

// setStored overwrites a group's stored document, as a bad migration or manual edit might.
func setStored(t *testing.T, pool *pgxpool.Pool, grp, doc string) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `UPDATE guild_settings SET value = $1::jsonb WHERE guild_id = $2 AND grp = $3`,
		doc, int64(testGuild), grp); err != nil {
		t.Fatal(err)
	}
}

func runSQL(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), sql, args...); err != nil {
		t.Fatalf("%.80s: %v", sql, err)
	}
}

// put stores docs, group to JSON document ("" none), as guild's first versions.
func put(t *testing.T, pool *pgxpool.Pool, guild snowflake.ID, docs map[string]string) {
	t.Helper()
	for grp, doc := range docs {
		if doc == "" {
			continue
		}
		runSQL(t, pool, `WITH g AS (INSERT INTO guild_settings (guild_id, grp, value, version, updated_by) VALUES ($1, $2, $3, 1, 42))
			INSERT INTO guild_settings_audit (guild_id, grp, version, value, actor_id, via) VALUES ($1, $2, 1, $3, 42, 'dashboard')`,
			int64(guild), grp, doc)
	}
}

// upgraded stores doc as the next version of guild's group, as a migration does.
func upgraded(t *testing.T, pool *pgxpool.Pool, guild snowflake.ID, grp, doc string) {
	t.Helper()
	runSQL(t, pool, `WITH g AS (UPDATE guild_settings SET value = $3, version = version + 1, updated_by = NULL
			WHERE guild_id = $1 AND grp = $2 RETURNING guild_id, grp, version, value)
		INSERT INTO guild_settings_audit (guild_id, grp, version, value, via) SELECT guild_id, grp, version, value, 'upgrade' FROM g`,
		int64(guild), grp, doc)
}

func countOf(t *testing.T, pool *pgxpool.Pool, sql string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), sql).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// health starts h, returns each module's state with its field names, and stops it.
func health(t *testing.T, set botSettings, pool *pgxpool.Pool) (map[string]core.Health, []string) {
	t.Helper()
	cfg, err := LoadConfig(env(base()))
	if err != nil {
		t.Fatal(err)
	}
	cfg.HealthFile = filepath.Join(t.TempDir(), "health.json")
	logs := &errorCounter{}
	built, err := buildHost(t.Context(), cfg, testGuild, set, pool, i18ntest.Catalog(t), discordtest.Client(&discordtest.Rest{}), readyGateway{}, boundGuard(t, testGuild), nil, slog.New(logs), testOps())
	if err != nil {
		t.Fatal(err)
	}
	h, posts := built.host, built.posts
	if err := h.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	out := map[string]core.Health{}
	rows := h.Health(t.Context())
	names := make([]string, 0, len(rows))
	for i := range rows {
		out[rows[i].Module] = rows[i].Health
		names = append(names, rows[i].Module)
	}
	stopHost(t, h, posts)
	if errs := logs.errors(); len(errs) != 0 {
		t.Errorf("error records: %q", errs)
	}
	return out, names
}

// fixes are the settings h's problems are fixed at, "group.key" each.
func fixes(h core.Health) []string {
	out := make([]string, 0, len(h.Problems))
	for i := range h.Problems {
		if f := h.Problems[i].Fix; f != nil {
			out = append(out, f.Group+"."+f.Key)
		}
	}
	return out
}

// TestInvalidStoredGroup: a stored group that doesn't validate takes down only the modules
// using it, named in their health by group and key; the rest of the bot starts.
func TestInvalidStoredGroup(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	load(t, pool)

	setStored(t, pool, "modlog", `{"log_messages": "7"}`)
	setStored(t, pool, "antispam", `{"duplicate_channels": 1}`)
	set, logs := load(t, pool)
	set.modes = allModes(core.ModeOn)
	if set.antispam.src != nil || set.shared.src == nil || set.modlog.src == nil {
		t.Fatalf("antispam %+v, shared %v, modlog %v", set.antispam, set.shared.src, set.modlog.src)
	}
	if e := logs.at(slog.LevelError); len(e) != 1 || e[0].attrs["group"] != "antispam" ||
		e[0].attrs["problems"] != "antispam.duplicate_channels: must be at least 2" {
		t.Errorf("error records = %+v", e)
	}
	rows, names := health(t, set, pool)
	if want := []string{"binding", "logpost", "access", "imagetext", "shadowlog", "modlog", "antispam", "tags", "autoresp", "sticky", "welcome", "extensions", "extannounce", "extlookup", "github", "levels", "mod", "emoji", "reports", "quotes", "botprofile", "status", "healthcheck", "permissions", "cmdsync", "chain", "router"}; !slices.Equal(names, want) {
		t.Errorf("health rows = %v, want %v", names, want)
	}
	if as := rows["antispam"]; as.Worst() != core.StateDown || !slices.Equal(fixes(as), []string{"antispam.duplicate_channels"}) {
		t.Errorf("antispam health = %+v", as)
	}
	for _, m := range []string{"logpost", "modlog", "mod", "status"} {
		if h := rows[m]; len(h.Problems) != 0 {
			t.Errorf("%s health = %+v", m, rows[m])
		}
	}

	// Shared invalid too: the modules using it are down, each listing every group's problems.
	setStored(t, pool, "shared", `{"locale": 5, "log_mod": "x"}`)
	set, _ = load(t, pool)
	set.modes = allModes(core.ModeOn)
	if set.shared.src != nil || set.modlog.src == nil {
		t.Fatalf("shared %+v, modlog %v", set.shared, set.modlog.src)
	}
	rows, _ = health(t, set, pool)
	if ml := rows["modlog"]; ml.Worst() != core.StateDown || !slices.Equal(fixes(ml), []string{"shared.log_mod", "shared.locale"}) {
		t.Errorf("modlog health = %+v", ml)
	}
	want := []string{"shared.log_mod", "shared.locale", "antispam.duplicate_channels"}
	if as := rows["antispam"]; as.Worst() != core.StateDown || !slices.Equal(fixes(as), want) {
		t.Errorf("antispam health = %+v", as)
	}
	if md := rows["mod"]; md.Worst() != core.StateDown || !slices.Equal(fixes(md), []string{"shared.log_mod", "shared.locale"}) {
		t.Errorf("mod health = %+v", md)
	}
	for _, m := range []string{"logpost", "access", "tags", "status"} {
		if h := rows[m]; len(h.Problems) != 0 {
			t.Errorf("%s health = %+v", m, rows[m])
		}
	}
}

// TestStoredLocaleNotShipped: a stored shared.locale the manifest no longer lists reads as
// English with one warning; shared stays valid and the modules using it run.
func TestStoredLocaleNotShipped(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	load(t, pool)
	setStored(t, pool, "shared", `{"locale": "de"}`)
	set, logs := load(t, pool)
	if sh, _, _ := current(t, set); sh.Locale != "en" {
		t.Errorf("locale = %q, want en", sh.Locale)
	}
	if w := logs.at(slog.LevelWarn); len(w) != 1 || w[0].attrs["key"] != "locale" || w[0].attrs["value"] != `"de"` {
		t.Errorf("warnings = %+v, want one about locale", w)
	}
	rows, _ := health(t, set, pool)
	for _, m := range []string{"modlog", "antispam", "mod"} {
		if h := rows[m]; len(h.Problems) != 0 {
			t.Errorf("%s health = %+v", m, rows[m])
		}
	}
}

func TestQualify(t *testing.T) {
	t.Parallel()
	got := qualify("shared", []core.FieldError{core.ErrText("staff_roles", "a"), core.TextError("b")})
	want := []core.FieldError{core.ErrText("shared.staff_roles", "a"), core.ErrText("shared", "b")}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("qualify = %+v, want %+v", got, want)
	}
}

// TestBuildHostSharedDown runs without a database: with shared invalid, no module that uses
// it is built (nothing touches the nil pool) and the chain holds the image reader's step alone.
func TestBuildHostSharedDown(t *testing.T) {
	t.Parallel()
	set := defaultSettings()
	set.shared = group[core.Shared]{problems: []core.FieldError{core.ErrText("shared.log_mod", "not a channel")}}
	// extensions and tags don't use shared: invalid, extensions' poll touches nothing, and
	// extannounce's and tags' stand-ins do no work.
	set.extensions = group[extindex.Settings]{problems: []core.FieldError{core.ErrText("extensions.interval", "x")}}
	set.extannounce = group[extannounce.Settings]{problems: []core.FieldError{core.ErrText("extannounce.channel", "x")}}
	set.tags = group[tags.Settings]{problems: []core.FieldError{core.ErrText("tags.prefix", "x")}}
	set.modes["autoresp"], set.modes["sticky"] = core.ModeOff, core.ModeOff // no group that could be invalid
	set.modes["github"] = core.ModeOff                                      // reads its connected account
	rows, names := health(t, set, testdb.Pool(t))
	if want := []string{"binding", "logpost", "access", "imagetext", "shadowlog", "modlog", "antispam", "tags", "autoresp", "sticky", "welcome", "extensions", "extannounce", "extlookup", "github", "levels", "mod", "emoji", "reports", "quotes", "botprofile", "status", "healthcheck", "permissions", "cmdsync", "chain", "router"}; !slices.Equal(names, want) {
		t.Errorf("health rows = %v, want %v", names, want)
	}
	for _, m := range []string{"modlog", "antispam", "levels", "mod", "emoji"} {
		if h := rows[m]; h.Worst() != core.StateDown || healthtest.Problems(&h) != "Mod log: not a channel" {
			t.Errorf("%s health = %+v", m, h)
		}
	}
	// The stand-ins keep their modules' permissions: the invite asks for the full set.
	if h := rows["permissions"]; len(h.Problems) != 1 || !strings.Contains(h.Problems[0].Fix.Invite, "&permissions=573242037365910&") {
		t.Errorf("permissions health = %+v", h)
	}
}

// TestFilingInvalidIsDegraded: with filing's settings invalid github runs without it and says so,
// Degraded: Down would make the container unhealthy and have it restarted for nothing.
func TestFilingInvalidIsDegraded(t *testing.T) {
	t.Parallel()
	set := defaultSettings()
	set.filing = group[filing.Settings]{problems: []core.FieldError{core.ErrText("filing.forms", "x")}}
	rows, _ := health(t, set, testdb.Pool(t))
	h := rows["github"]
	if got := h.Worst(); got != core.StateDegraded {
		t.Errorf("github is %v, want Degraded: %+v", got, h.Problems)
	}
	if got := fixes(h); !slices.Contains(got, "filing.forms") {
		t.Errorf("fixes = %v, want filing.forms", got)
	}
}
