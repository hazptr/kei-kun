package extlookup

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/access/accesstest"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extindex/extindextest"
	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/posthere"
	"github.com/hazptr/kei-kun/internal/posthere/postheretest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// Repositories and channels of the /ext tests.
const (
	repoA                     = "https://a.example.org/index.json"
	repoB                     = "https://b.example.org/repo/index.min.json"
	repoGone                  = "https://gone.example.org/index.json" // stored, not configured
	extChannel   snowflake.ID = 7001
	extThread    snowflake.ID = 7002
	sendPerms                 = discord.PermissionSendMessages | discord.PermissionSendMessagesInThreads
	extRemovedAt              = 1_765_000_000
)

func TestSourceLine(t *testing.T) {
	t.Parallel()
	got := sourceLine(core.Msg.English, &extindex.Source{Name: "Ex_ample", Lang: "en", URL: "https://example.org/a_(b)<c>"})
	if want := `Ex\_ample · en · [example.org](https://example.org/a_%28b%29%3Cc%3E)`; got != want {
		t.Errorf("sourceLine = %q, want %q", got, want)
	}
}

func TestParseID(t *testing.T) {
	t.Parallel()
	for v, want := range map[string]bool{
		"id:1": true, "id:9223372036854775807": true, "id:9223372036854775808": false, "id:0": false, "id:012": false,
		"": false, "id:": false, "id:12a": false, "id:-1": false, "id:12345678901234567890": false, "1": false,
		"ID:1": false, "xid:1": false,
	} {
		if _, ok := parseID(v); ok != want {
			t.Errorf("parseID(%q) ok = %v, want %v", v, ok, want)
		}
	}
}

func TestExtCommand(t *testing.T) {
	t.Parallel()
	m := New(Deps{Settings: core.Fixed(DefaultSettings()), Issues: extissues.New()})
	cmds := m.Commands()
	if len(cmds) != 1 || cmds[0].Create.Name != "ext" || !slices.Equal(cmds[0].Create.Contexts,
		[]discord.InteractionContextType{discord.InteractionContextTypeGuild}) || !cmds[0].Create.DefaultMemberPermissions.IsZero() {
		t.Fatalf("commands = %+v, want /ext, guild only, for everyone", cmds)
	}
	opts := cmds[0].Create.Options
	if len(opts) != 1 {
		t.Fatalf("options = %+v", opts)
	}
	n, ok := opts[0].(discord.ApplicationCommandOptionString)
	if !ok || n.Name != "name" || !n.Required || !n.Autocomplete || n.MaxLength == nil || *n.MaxLength != maxQuery {
		t.Errorf("name = %+v", opts[0])
	}
}

// commandsOnly is the module's commands and buttons alone, so the host runs them without its poll job.
type commandsOnly struct{ m *Module }

func (commandsOnly) Name() string                           { return Name }
func (c commandsOnly) Commands() []core.Command             { return c.m.Commands() }
func (c commandsOnly) Components(r handler.Router)          { c.m.Components(r) }
func (c commandsOnly) ComponentCaps() map[string]core.CapID { return c.m.ComponentCaps() }

// extEnv is the module's commands on an inline host over a test database.
type extEnv struct {
	t      *testing.T
	m      *Module
	host   *host.Host
	rest   *discordtest.Rest
	client *bot.Client
	pool   *pgxpool.Pool
	idx    *extindex.Service
	set    *liveSettings
	// answers is the module's own setting.
	answers *liveAnswers
	clk     *clock
	gh      *fakeGitHub
}

const testGuild = 42

// liveSettings is an extensions settings source a test changes between answers.
type liveSettings struct {
	v atomic.Pointer[extindex.Settings]
}

func (l *liveSettings) Current() extindex.Settings { return *l.v.Load() }
func (l *liveSettings) set(s extindex.Settings)    { l.v.Store(&s) }

// liveAnswers is the module's settings source.
type liveAnswers struct{ v atomic.Pointer[Settings] }

func (l *liveAnswers) Current() Settings      { return *l.v.Load() }
func (l *liveAnswers) set(a posthere.Answers) { l.v.Store(&Settings{Answers: a}) }

// clock is a test's clock, moved by hand.
type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

// extSettings configure repoA (APK links) and repoB (page links).
func extSettings() extindex.Settings {
	s := extindex.DefaultSettings()
	s.Repositories = []extindex.Repository{
		{URL: repoA, Link: extindex.LinkAPK},
		{URL: repoB, Link: extindex.LinkPage, PageURL: "https://example.org/ext/{pkg}#top"},
	}
	return s
}

func newExtEnv(t *testing.T) *extEnv {
	t.Helper()
	return newExtEnvWith(t, extissues.New())
}

// newExtEnvWith is newExtEnv with issues as /ext's issue finder.
func newExtEnvWith(t *testing.T, issues IssueFinder) *extEnv {
	t.Helper()
	e := &extEnv{t: t, pool: testdb.Pool(t), set: &liveSettings{}, clk: &clock{t: time.Unix(1_766_000_000, 0)}}
	e.set.set(extSettings())
	e.idx = extindex.New(e.set, nil, e.pool, testGuild, nil, e.clk.now, slog.New(slog.DiscardHandler))
	e.rest = &discordtest.Rest{}
	e.client = discordtest.Client(e.rest)
	e.answers = &liveAnswers{}
	e.answers.set(posthere.Private)
	e.gh = newFakeGitHub()
	e.m = New(Deps{
		Settings: e.answers, Index: e.idx, Pool: e.pool, Issues: issues, PostHere: postheretest.New(t, e.client, nil, e.clk.now),
		GitHub: e.gh, Token: "tok", Now: e.clk.now, Log: slog.New(slog.DiscardHandler),
	})
	e.host = host.New(host.Config{
		Locales: i18ntest.Fixed{Printer: i18ntest.Catalog(t).Printer()}, GuildID: discordtest.GuildID, Intents: gateway.IntentGuilds, Inline: true,
		Access: accesstest.New(t, accesstest.Roles(nil, nil)), Members: e.client.Caches,
	},
		slog.New(slog.DiscardHandler))
	if err := e.host.Register(commandsOnly{e.m}); err != nil {
		t.Fatal(err)
	}
	if err := e.host.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := e.host.Shutdown(context.WithoutCancel(t.Context())); err != nil {
			t.Error(err)
		}
	})
	extindextest.Feeds(t, e.pool, testGuild, repoA, repoB, repoGone)
	return e
}

// store stores pkgs as listed in url's repository, version_at set to at (nil: from the seed).
func (e *extEnv) store(url string, at *time.Time, pkgs ...extindex.Package) {
	e.t.Helper()
	extindextest.Store(e.t, e.pool, testGuild, url, e.clk.now(), at, pkgs...)
}

func (e *extEnv) remove(url string, pkgs ...string) {
	e.t.Helper()
	extindextest.Remove(e.t, e.pool, testGuild, url, time.Unix(extRemovedAt, 0), pkgs...)
}

func (e *extEnv) repoName(url, name string) {
	e.t.Helper()
	extindextest.RepoName(e.t, e.pool, testGuild, url, name)
}

// id is the choice value of pkg in url's repository.
func (e *extEnv) id(url, pkg string) string {
	e.t.Helper()
	return choicePrefix + strconv.FormatInt(extindextest.ID(e.t, e.pool, testGuild, url, pkg), 10)
}

// extOpts are an interaction's options and context.
type extOpts struct {
	name    string
	channel string               // JSON of the interaction's channel; "" a text channel
	perms   *discord.Permissions // the member's permissions; nil sendPerms
	locale  string               // the member's locale; "" en-US
}

func extChannelJSON(id snowflake.ID, typ discord.ChannelType, parent snowflake.ID) string {
	p := ""
	if parent != 0 {
		p = fmt.Sprintf(`,"parent_id":"%d"`, parent)
	}
	meta := ""
	if typ == discord.ChannelTypeGuildPublicThread {
		meta = `,"thread_metadata":{"archived":false,"auto_archive_duration":60,"archive_timestamp":"2026-12-12T00:00:00Z","locked":false}`
	}
	return fmt.Sprintf(`{"id":"%d","type":%d,"guild_id":"%d","name":"c","permissions":"0"%s%s}`, id, typ, discordtest.GuildID, p, meta)
}

func extInteraction(typ int, o extOpts) string {
	perms := sendPerms
	if o.perms != nil {
		perms = *o.perms
	}
	ch := o.channel
	if ch == "" {
		ch = extChannelJSON(extChannel, discord.ChannelTypeGuildText, 0)
	}
	loc := o.locale
	if loc == "" {
		loc = "en-US"
	}
	name, err := json.Marshal(o.name)
	if err != nil {
		panic(err) //nolint:forbidigo // a string always encodes
	}
	options := fmt.Sprintf(`{"type":3,"name":"name","value":%s%s}`, name, map[bool]string{true: `,"focused":true`}[typ == 4])
	return fmt.Sprintf(`{"type":%d,"id":"1","application_id":"2","token":"t","guild_id":"%d","channel":%s,"locale":%q,"app_permissions":"%d",
		"member":{"user":{"id":"5","username":"someone"},"roles":[],"permissions":"%d"},
		"data":{"type":1,"id":"4","name":"ext","options":[%s]}}`, typ, discordtest.GuildID, ch, loc, postheretest.CanWrite, perms, options)
}

// ext runs /ext with o and returns its one answer.
func (e *extEnv) ext(o extOpts) discord.MessageCreate {
	e.t.Helper()
	ev, got := discordtest.Slash(e.client, extInteraction(2, o))
	e.host.OnEvent(ev)
	all := got.All()
	if len(all) != 1 || all[0].Type != discord.InteractionResponseTypeCreateMessage {
		e.t.Fatalf("responses = %+v, want one message", all)
	}
	mc, ok := all[0].Data.(discord.MessageCreate)
	if !ok {
		e.t.Fatalf("response data = %#v", all[0].Data)
	}
	if mc.AllowedMentions == nil || len(mc.AllowedMentions.Parse) > 0 {
		e.t.Errorf("answer may ping: %+v", mc.AllowedMentions)
	}
	return mc
}

// choices runs the autocomplete with o and returns its choices.
func (e *extEnv) choices(o extOpts) []discord.AutocompleteChoiceString {
	e.t.Helper()
	ev, got := discordtest.Interaction(e.client, extInteraction(4, o))
	e.host.OnEvent(ev)
	all := got.All()
	if len(all) != 1 || all[0].Type != discord.InteractionResponseTypeAutocompleteResult {
		e.t.Fatalf("responses = %+v, want one autocomplete result", all)
	}
	res, ok := all[0].Data.(discord.AutocompleteResult)
	if !ok {
		e.t.Fatalf("response data = %#v", all[0].Data)
	}
	out := make([]discord.AutocompleteChoiceString, len(res.Choices))
	for i, c := range res.Choices {
		s, ok := c.(discord.AutocompleteChoiceString)
		if !ok {
			e.t.Fatalf("choice %#v, want a string choice", c)
		}
		if discordfmt.Units(s.Name) > maxChoiceName || len(s.Value) > len(choicePrefix)+19 {
			e.t.Errorf("choice %q (%d units) value %q over its limits", s.Name, discordfmt.Units(s.Name), s.Value)
		}
		if _, ok := parseID(s.Value); !ok {
			e.t.Errorf("choice value %q isn't an id", s.Value)
		}
		out[i] = s
	}
	return out
}

func choiceNames(cs []discord.AutocompleteChoiceString) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = c.Name
	}
	return out
}

func isEphemeral(mc discord.MessageCreate) bool { return mc.Flags&discord.MessageFlagEphemeral != 0 }

func tpkgOf(p, name, version string, code int64, langs []string, content extindex.Content, sources ...extindex.Source) extindex.Package {
	return extindex.Package{
		Pkg: p, Name: name, Version: version, Code: code, Langs: langs, Content: content, Sources: sources,
		APK: "https://a.example.org/apk/" + p + ".apk",
	}
}

// seedExt stores a few packages: in repoA Example Scans (en), Café Manga (fr, mixed), Night
// Reader (en, NSFW), Aniyomi: Example Anime (all), Multi Source (sources Alpha Comics and Beta
// Toons); in repoB Example Scans again (same pkg) and Other Thing; a removed Old Example in
// repoA; and Example Scans in the unconfigured repoGone.
func (e *extEnv) seedExt() {
	e.t.Helper()
	at := time.Unix(1_765_500_000, 0)
	e.store(repoA, nil,
		tpkgOf("org.test.en.examplescans", "Example Scans", "1.4.2", 2, []string{"en"}, extindex.ContentSafe,
			extindex.Source{ID: 1, Name: "Example Scans", Lang: "en", URL: "https://examplescans.example.org"}),
		tpkgOf("org.test.fr.cafemanga", "Café Manga", "1.4.7", 7, []string{"fr"}, extindex.ContentMixed),
		tpkgOf("org.test.en.nightreader", "Night Reader", "1.4.1", 1, []string{"en"}, extindex.ContentNSFW),
		tpkgOf("org.test.all.exampleanime", "Aniyomi: Example Anime", "14.3", 3, []string{"all"}, extindex.ContentSafe),
		tpkgOf("org.test.all.multisource", "Multi Source", "1.4.9", 9, []string{"en", "es"}, extindex.ContentSafe,
			extindex.Source{ID: 2, Name: "Alpha Comics", Lang: "en"}, extindex.Source{ID: 3, Name: "Beta Toons", Lang: "es"}),
		tpkgOf("org.test.en.oldexample", "Old Example", "1.3.0", 30, []string{"en"}, extindex.ContentSafe),
	)
	e.store(repoB, &at,
		tpkgOf("org.test.en.examplescans", "Example Scans", "1.4.3", 3, []string{"en"}, extindex.ContentSafe),
		tpkgOf("org.test.de.otherthing", "Other Thing", "1.4.1", 1, []string{"de"}, extindex.ContentSafe),
	)
	e.store(repoGone, nil, tpkgOf("org.test.en.examplescans", "Example Scans", "1.0", 1, []string{"en"}, extindex.ContentSafe))
	e.remove(repoA, "org.test.en.oldexample")
	e.repoName(repoA, "Repo A")
}

// TestExtAutocomplete covers matching (name words by prefix, several words, the joined form,
// accents, source names, the pkg, the App: prefix), the order, tombstones and unconfigured
// repositories left out, and one package in two repositories offered twice.
func TestExtAutocomplete(t *testing.T) {
	t.Parallel()
	e := newExtEnv(t)
	e.seedExt()
	cases := []struct {
		typed string
		want  []string
	}{
		{"exa", []string{
			"Aniyomi: Example Anime · all · 14.3 · Repo A",
			"Example Scans · en · 1.4.2 · Repo A", "Example Scans · en · 1.4.3 · b.example.org/repo/index.min.…",
		}},
		{"example scans", []string{"Example Scans · en · 1.4.2 · Repo A", "Example Scans · en · 1.4.3 · b.example.org/repo/index.min.…"}},
		{"scans ex", []string{"Example Scans · en · 1.4.2 · Repo A", "Example Scans · en · 1.4.3 · b.example.org/repo/index.min.…"}},
		{"examplesc", []string{"Example Scans · en · 1.4.2 · Repo A", "Example Scans · en · 1.4.3 · b.example.org/repo/index.min.…"}},
		{"CAFE", []string{"Café Manga · fr · 1.4.7 · Repo A"}},
		{"beta", []string{"Multi Source · all · 1.4.9 · Repo A"}},
		{"alpha com", []string{"Multi Source · all · 1.4.9 · Repo A"}},
		{"org.test.de", []string{"Other Thing · de · 1.4.1 · b.example.org/repo/index.min.…"}},
		{"aniyomi", []string{"Aniyomi: Example Anime · all · 14.3 · Repo A"}},
		{"old", nil},
		{"zzz", nil},
	}
	for _, c := range cases {
		if got := choiceNames(e.choices(extOpts{name: c.typed})); !slices.Equal(got, c.want) {
			t.Errorf("%q: choices = %q, want %q", c.typed, got, c.want)
		}
	}
	// An exact name before a name that only starts with it, and a name before a source or pkg.
	e.store(repoB, nil,
		tpkgOf("org.test.en.beta", "Betamax", "1", 1, []string{"en"}, extindex.ContentSafe),
		tpkgOf("org.test.en.zbeta", "Beta", "1", 1, []string{"en"}, extindex.ContentSafe),
		tpkgOf("org.test.en.zz", "Zed Beta", "1", 1, []string{"en"}, extindex.ContentSafe),
	)
	want := []string{
		"Beta · en · 1 · b.example.org/repo/index.min.…", "Betamax · en · 1 · b.example.org/repo/index.min.…",
		"Zed Beta · en · 1 · b.example.org/repo/index.min.…", "Multi Source · all · 1.4.9 · Repo A",
	}
	if got := choiceNames(e.choices(extOpts{name: "beta"})); !slices.Equal(got, want) {
		t.Errorf("beta: choices = %q, want %q", got, want)
	}
	// Nothing typed: every listed package by name.
	if got := e.choices(extOpts{name: ""}); len(got) != 10 || !strings.HasPrefix(got[0].Name, "Aniyomi") {
		t.Errorf("empty: choices = %q", choiceNames(got))
	}
	// Each choice's value answers with its own repository's row.
	for _, c := range e.choices(extOpts{name: "example scans"}) {
		mc := e.ext(extOpts{name: c.Value})
		parts := strings.Split(c.Name, " · ")
		if len(mc.Embeds) != 1 || !strings.HasPrefix(mc.Embeds[0].Author.Name, strings.TrimSuffix(parts[len(parts)-1], "…")) {
			t.Errorf("choice %q answered %+v", c.Name, mc.Embeds)
		}
	}
	// No repositories: nothing offered.
	s := extSettings()
	s.Repositories = nil
	e.set.set(s)
	if got := e.choices(extOpts{name: "exa"}); len(got) != 0 {
		t.Errorf("no repositories: choices = %q", choiceNames(got))
	}
}

// TestExtAutocompleteLimits: at most 25 choices, names cut to 100 units (with characters
// outside the BMP), values ids; the locale's collation orders a rank.
func TestExtAutocompleteLimits(t *testing.T) {
	t.Parallel()
	e := newExtEnv(t)
	e.repoName(repoA, strings.Repeat("R", 100))
	pkgs := make([]extindex.Package, 0, 40)
	for i := range 40 {
		pkgs = append(pkgs, tpkgOf(fmt.Sprintf("org.test.en.p%02d", i), "Example "+strings.Repeat("😀", 50)+strconv.Itoa(i),
			strings.Repeat("9", 100), int64(i), []string{"pt-br"}, extindex.ContentSafe))
	}
	e.store(repoA, nil, pkgs...)
	got := e.choices(extOpts{name: "example"})
	if len(got) != maxChoices {
		t.Fatalf("%d choices, want %d", len(got), maxChoices)
	}
	if !strings.HasSuffix(got[0].Name, " · pt-br · 9999999999999999999… · RRRRRRRRRRRRRRRRRRRRRRRRRRRRR…") {
		t.Errorf("choice = %q", got[0].Name)
	}
}

// TestExtAutocompleteCollation: within a rank, names sort in the member's locale's collation.
func TestExtAutocompleteCollation(t *testing.T) {
	t.Parallel()
	e := newExtEnv(t)
	e.store(repoB, nil,
		tpkgOf("org.test.en.za", "Zeta", "1", 1, nil, extindex.ContentSafe),
		tpkgOf("org.test.en.ae", "Äpple", "1", 1, nil, extindex.ContentSafe),
		tpkgOf("org.test.en.ab", "Apple", "1", 1, nil, extindex.ContentSafe),
	)
	// Swedish sorts ä after z; English with a.
	for locale, want := range map[string][]string{"en-US": {"Apple", "Äpple", "Zeta"}, "sv-SE": {"Apple", "Zeta", "Äpple"}} {
		firsts := make([]string, 0, 3)
		for _, n := range choiceNames(e.choices(extOpts{name: "", locale: locale})) {
			firsts = append(firsts, strings.Split(n, " · ")[0])
		}
		if !slices.Equal(firsts, want) {
			t.Errorf("%s: order %q, want %q", locale, firsts, want)
		}
	}
}

// TestExtAutocompleteNamespace: packages sharing a namespace in keiyoushi's shape
// (eu.kanade.tachiyomi.extension.<lang>.<name>) rank by name first; a prefix of the namespace
// matches every package, below the name matches, and the namespace's words match nothing on
// their own.
func TestExtAutocompleteNamespace(t *testing.T) {
	t.Parallel()
	e := newExtEnv(t)
	const ns = "eu.kanade.tachiyomi.extension."
	e.store(repoA, nil,
		tpkgOf(ns+"en.examplescans", "Example Scans", "1", 1, []string{"en"}, extindex.ContentSafe),
		tpkgOf(ns+"en.zetaeden", "Zeta Eden", "1", 1, []string{"en"}, extindex.ContentSafe),
		tpkgOf(ns+"de.otherthing", "Other Thing", "1", 1, []string{"de"}, extindex.ContentSafe),
		tpkgOf(ns+"en.tachiscans", "Tachi Scans", "1", 1, []string{"en"}, extindex.ContentSafe),
		tpkgOf(ns+"all.euphoria", "Euphoria", "1", 1, []string{"all"}, extindex.ContentSafe),
		tpkgOf(ns+"en.a_b", "Under Score", "1", 1, []string{"en"}, extindex.ContentSafe),
		tpkgOf(ns+"en.axb", "Axb", "1", 1, []string{"en"}, extindex.ContentSafe),
	)
	cases := []struct {
		typed string
		want  []string
	}{
		// names starting with e, a name word starting with e, then the pkg prefix
		{"e", []string{"Euphoria", "Example Scans", "Zeta Eden", "Axb", "Other Thing", "Tachi Scans", "Under Score"}},
		{"eu", []string{"Euphoria", "Axb", "Example Scans", "Other Thing", "Tachi Scans", "Under Score", "Zeta Eden"}},
		{"tac", []string{"Tachi Scans"}},
		{"tachiyomi", nil},
		{"kanade", nil},
		{"eu.kanade.tachiyomi.extension.de", []string{"Other Thing"}},
		// "_" is a literal in the prefix, not LIKE's any character
		{"eu.kanade.tachiyomi.extension.en.a_", []string{"Under Score"}},
	}
	for _, c := range cases {
		var got []string
		for _, ch := range e.choices(extOpts{name: c.typed}) {
			got = append(got, strings.Split(ch.Name, " · ")[0])
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%q: offered %q, want %q", c.typed, got, c.want)
		}
	}
}

// TestExtJoined: typed words joined match a one-word name, in autocomplete and as free text.
func TestExtJoined(t *testing.T) {
	t.Parallel()
	e := newExtEnv(t)
	e.store(repoA, nil, tpkgOf("org.test.en.mangadex", "MangaDex", "1", 1, []string{"en"}, extindex.ContentSafe),
		tpkgOf("org.test.en.dexter", "Dexter Manga", "1", 1, []string{"en"}, extindex.ContentSafe))
	got := choiceNames(e.choices(extOpts{name: "manga dex"}))
	if len(got) != 2 || !strings.HasPrefix(got[0], "MangaDex ·") {
		t.Errorf("manga dex: offered %q, want MangaDex first", got)
	}
	if mc := e.ext(extOpts{name: "Manga Dex"}); len(mc.Embeds) != 1 || mc.Embeds[0].Title != "MangaDex" {
		t.Errorf("free text: %+v", mc)
	}
}

// TestExtDigits: a name of digits is a name, not a row id.
func TestExtDigits(t *testing.T) {
	t.Parallel()
	e := newExtEnv(t)
	e.seedExt()
	e.store(repoB, nil, tpkgOf("org.test.en.nine", "9", "1", 1, []string{"en"}, extindex.ContentSafe))
	for _, v := range []string{"1", "2", "9"} { // row ids 1, 2 exist
		mc := e.ext(extOpts{name: v})
		switch {
		case v == "9" && (len(mc.Embeds) != 1 || mc.Embeds[0].Title != "9"):
			t.Errorf("%q: %+v, want the package named 9", v, mc)
		case v != "9" && mc.Content != "Not found.":
			t.Errorf("%q: %+v, want Not found.", v, mc)
		}
	}
}

// TestExtFilters: content and languages hide packages from autocomplete and answers alike,
// matching Filter.pass.
func TestExtFilters(t *testing.T) {
	t.Parallel()
	e := newExtEnv(t)
	e.seedExt()
	e.store(repoB, nil, tpkgOf("org.test.xx.nolang", "Example Nolang", "1", 1, nil, extindex.ContentSafe))
	cases := []struct {
		content extindex.ContentFilter
		langs   string
		want    []string // packages offered for nothing typed
	}{
		{extindex.ContentAll, "", []string{"Aniyomi: Example Anime", "Café Manga", "Example Nolang", "Example Scans", "Example Scans", "Multi Source", "Night Reader", "Other Thing"}},
		{extindex.ContentHideNSFW, "", []string{"Aniyomi: Example Anime", "Café Manga", "Example Nolang", "Example Scans", "Example Scans", "Multi Source", "Other Thing"}},
		{extindex.ContentSafeOnly, "", []string{"Aniyomi: Example Anime", "Example Nolang", "Example Scans", "Example Scans", "Multi Source", "Other Thing"}},
		{extindex.ContentAll, "fr", []string{"Aniyomi: Example Anime", "Café Manga", "Example Nolang"}},
		{extindex.ContentAll, "ES, De", []string{"Aniyomi: Example Anime", "Example Nolang", "Multi Source", "Other Thing"}},
		{"bogus", "", []string{"Aniyomi: Example Anime", "Example Nolang", "Example Scans", "Example Scans", "Multi Source", "Other Thing"}},
	}
	for _, c := range cases {
		s := extSettings()
		s.Content, s.Languages = c.content, c.langs
		e.set.set(s)
		chs := e.choices(extOpts{name: ""})
		got := make([]string, 0, len(chs))
		for _, ch := range chs {
			got = append(got, strings.Split(ch.Name, " · ")[0])
		}
		slices.Sort(got)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s %q: offered %q, want %q", c.content, c.langs, got, c.want)
		}
		// The same rule as posts, both ways: what is offered is exactly the listed packages of
		// the configured repositories that Filter.Pass passes.
		if offered, passed := e.offered(), e.passed(); !slices.Equal(offered, passed) {
			t.Errorf("%s %q: offered %q, Filter.Pass passes %q", c.content, c.langs, offered, passed)
		}
	}
	// A hidden package: its choice value and its name answer Not found.
	night := e.id(repoA, "org.test.en.nightreader")
	s := extSettings()
	s.Content = extindex.ContentHideNSFW
	e.set.set(s)
	for _, v := range []string{night, "Night Reader", "org.test.en.nightreader"} {
		if mc := e.ext(extOpts{name: v}); mc.Content != "Not found." || len(mc.Embeds) != 0 || !isEphemeral(mc) {
			t.Errorf("%q hidden: answer %+v", v, mc)
		}
	}
}

// offered are the packages Search offers for "" (everything the filter passes), as
// "<url> <pkg>", sorted.
func (e *extEnv) offered() []string {
	e.t.Helper()
	found, err := e.idx.Search(e.t.Context(), e.pool, extindex.SearchQuery{Filter: e.idx.Filter(), Limit: 100})
	if err != nil {
		e.t.Fatal(err)
	}
	out := make([]string, 0, len(found))
	for i := range found {
		out = append(out, found[i].Repo.URL+" "+found[i].Package.Pkg)
	}
	slices.Sort(out)
	return out
}

// passed are the listed packages of the configured repositories that the filter passes, as
// "<url> <pkg>", sorted.
func (e *extEnv) passed() []string {
	e.t.Helper()
	repos := e.set.Current().Repositories
	urls := make([]string, len(repos))
	for i := range repos {
		urls[i] = repos[i].URL
	}
	f := e.idx.Filter()
	var out []string
	listed := extindextest.ListedOf(e.t, e.pool, testGuild, urls...)
	for i := range listed {
		if l := &listed[i]; f.Pass(&l.Package) {
			out = append(out, l.URL+" "+l.Package.Pkg)
		}
	}
	slices.Sort(out)
	return out
}

// TestExtAnswer covers a choice's answer (fields, link, icon, version_at), free text matching
// one package exactly (name ignoring case and accents, the part after an App: prefix, the pkg),
// several, none, a removed one, and values that aren't a configured row.
func TestExtAnswer(t *testing.T) {
	t.Parallel()
	e := newExtEnv(t)
	e.seedExt()
	extindextest.SetArt(t, e.pool, testGuild, repoA, "org.test.all.multisource", "https://a.example.org/icon/x.png", "1.4")
	mc := e.ext(extOpts{name: e.id(repoA, "org.test.all.multisource")})
	if len(mc.Embeds) != 1 || !isEphemeral(mc) || mc.Content != "" {
		t.Fatalf("answer = %+v", mc)
	}
	em := mc.Embeds[0]
	want := map[string]string{
		"Version": "1.4.9", "Language": "all", "Content": "Safe", "Library": "1.4", "Package": "`org.test.all.multisource`",
		"Sources": "Alpha Comics · en\nBeta Toons · es",
	}
	if got := fieldMap(em); !mapsEqual(got, want) || em.Title != "Multi Source" || em.Author.Name != "Repo A" ||
		em.URL != "https://a.example.org/apk/org.test.all.multisource.apk" || em.Thumbnail == nil ||
		em.Thumbnail.URL != "https://a.example.org/icon/x.png" {
		t.Errorf("embed = %+v, fields %q", em, fieldMap(em))
	}
	// repoB: a page link, version_at shown; no library or icon fields.
	em = e.ext(extOpts{name: e.id(repoB, "org.test.en.examplescans")}).Embeds[0]
	if em.URL != "https://example.org/ext/org.test.en.examplescans#top" || em.Thumbnail != nil {
		t.Errorf("repoB embed = %+v", em)
	}
	if got := fieldMap(em); got["Version"] != "1.4.3 · <t:1765500000:R>" || got["Library"] != "" || got["Sources"] != "" {
		t.Errorf("repoB fields = %q", got)
	}
	free := []struct{ typed, title, author string }{
		{"night READER", "Night Reader", "Repo A"},
		{"cafe manga", "Café Manga", "Repo A"},
		{"Example Anime", "Aniyomi: Example Anime", "Repo A"},
		{"aniyomi: example anime", "Aniyomi: Example Anime", "Repo A"},
		{"ORG.TEST.DE.OTHERTHING", "Other Thing", "b.example.org/repo/index.min.json"},
	}
	for _, f := range free {
		got := e.ext(extOpts{name: f.typed})
		if len(got.Embeds) != 1 || got.Embeds[0].Title != f.title || got.Embeds[0].Author.Name != f.author {
			t.Errorf("%q: answer %+v", f.typed, got)
		}
	}
	// Several: a list (the configured repositories only).
	mc = e.ext(extOpts{name: "Example Scans"})
	if len(mc.Embeds) != 1 || mc.Embeds[0].Title != "2 extensions" ||
		mc.Embeds[0].Description != "**Example Scans** · en · Repo A\n**Example Scans** · en · b.example.org/repo/index.min.json" {
		t.Errorf("list = %+v", mc.Embeds)
	}
	// A prefix, an unconfigured repository's row, a choice value no row has: Not found.
	gone := e.id(repoGone, "org.test.en.examplescans")
	e.remove(repoGone, "org.test.en.examplescans")
	for _, v := range []string{"Example", "org.test", gone, "999999", "  ", "\x00"} {
		if mc := e.ext(extOpts{name: v}); mc.Content != "Not found." || !isEphemeral(mc) {
			t.Errorf("%q: answer %+v", v, mc)
		}
	}
	// Removed: by name, by pkg, and by its choice value.
	for _, v := range []string{"old example", "org.test.en.oldexample", e.id(repoA, "org.test.en.oldexample")} {
		mc := e.ext(extOpts{name: v})
		if len(mc.Embeds) != 1 || mc.Embeds[0].Description != "**Old Example** 1.3.0: removed <t:1765000000:D>." ||
			mc.Embeds[0].Author.Name != "Repo A" {
			t.Errorf("%q: removed answer %+v", v, mc.Embeds)
		}
	}
	// Listed in one repository and removed in another: the listed one.
	e.remove(repoB, "org.test.en.examplescans")
	if mc := e.ext(extOpts{name: "example scans"}); len(mc.Embeds) != 1 || mc.Embeds[0].Author.Name != "Repo A" ||
		mc.Embeds[0].Title != "Example Scans" {
		t.Errorf("listed and removed: %+v", mc.Embeds)
	}
	// More than 10 exact matches: 10 lines and "and N more".
	many := make([]extindex.Package, 0, 12)
	for i := range 12 {
		many = append(many, tpkgOf(fmt.Sprintf("org.test.en.same%02d", i), "Same Name", "1", 1, []string{"en"}, extindex.ContentSafe))
	}
	e.store(repoA, nil, many...)
	if mc := e.ext(extOpts{name: "same name"}); len(mc.Embeds) != 1 || mc.Embeds[0].Title != "12 extensions" ||
		!strings.HasSuffix(mc.Embeds[0].Description, "\nand 2 more") || strings.Count(mc.Embeds[0].Description, "\n") != 10 {
		t.Errorf("many: %+v", mc.Embeds)
	}
}

func fieldMap(em discord.Embed) map[string]string {
	out := map[string]string{}
	for _, f := range em.Fields {
		out[f.Name] = f.Value
	}
	return out
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// TestExtPublic: answers Public posts an extension in any channel or thread the member may write in;
// while the cooldown runs, or where they can't write, it comes privately with Post here, as Private
// always does. Not found is private without it and starts no cooldown.
func TestExtPublic(t *testing.T) {
	t.Parallel()
	e := newExtEnv(t)
	e.seedExt()
	check := func(name string, mc discord.MessageCreate, public bool) {
		t.Helper()
		if isEphemeral(mc) == public || (postheretest.Button(mc.Components) != "") == public || mc.Content != "" || len(mc.Embeds) != 1 {
			t.Errorf("%s: %+v, want public %v, else with the button", name, mc, public)
		}
	}
	check("private", e.ext(extOpts{name: "night reader"}), false)
	e.answers.set(posthere.Public)
	thread := extChannelJSON(extThread, discord.ChannelTypeGuildPublicThread, extChannel)
	inThreads, none := discord.PermissionSendMessagesInThreads, discord.Permissions(0)
	if mc := e.ext(extOpts{name: "zzz"}); !isEphemeral(mc) || mc.Content != "Not found." || len(mc.Components) != 0 {
		t.Errorf("not found: %+v, want private without the button", mc)
	}
	check("can't write", e.ext(extOpts{name: "night reader", perms: &none}), false)
	check("can write in threads alone", e.ext(extOpts{name: "night reader", perms: &inThreads}), false)
	check("public", e.ext(extOpts{name: "night reader"}), true)
	check("again at once", e.ext(extOpts{name: "night reader"}), false)
	e.clk.t = e.clk.t.Add(15 * time.Second)
	check("after 15 s, in a thread", e.ext(extOpts{name: "old example", channel: thread, perms: &inThreads}), true)
}

// TestExtPostHere: the button posts the extension that was shown, for the member who asked alone.
func TestExtPostHere(t *testing.T) {
	t.Parallel()
	e := newExtEnv(t)
	e.seedExt()
	mc := e.ext(extOpts{name: "night reader"})
	press := func(by snowflake.ID) string {
		ev, got := postheretest.Press(t, e.client, &postheretest.Click{
			Message: postheretest.Shown(&mc), By: by, Channel: extChannel, Perms: sendPerms, App: postheretest.CanWrite,
		})
		e.host.OnEvent(ev)
		text, _ := postheretest.Refusal(got)
		return text
	}
	if text := press(6); text != "Not allowed." || len(e.rest.Created()) != 0 {
		t.Errorf("another member's press %q", text)
	}
	if text := press(5); text != "" {
		t.Errorf("press answered %q", text)
	}
	posts := e.rest.Created()
	if len(posts) != 1 || posts[0].ChannelID != extChannel || posts[0].Message.Content != "-# Asked by user5" ||
		len(posts[0].Message.Embeds) != 1 || posts[0].Message.Embeds[0].Title != mc.Embeds[0].Title {
		t.Errorf("posts %+v, want the answer shown", posts)
	}
}

// TestSettings: private answers by default, the two choices alone.
func TestSettings(t *testing.T) {
	t.Parallel()
	if s := DefaultSettings(); s.Answers != posthere.Private || s.Validate() != nil {
		t.Errorf("defaults %+v", s)
	}
	spec := SettingsSpec()
	if spec.Name != Name || spec.Module != Name || len(spec.Fields) != 1 {
		t.Errorf("spec %+v", spec)
	}
}

// worstPackage has a 100-rune name and version of characters the escapes double, 500 sources
// with 100-rune names, 20-character languages and 491-byte URLs, and the longest library the
// lib rule allows.
func worstPackage() extindex.Found {
	md := strings.Repeat("*", 100)
	p := extindex.Package{
		Pkg: strings.Repeat("a", 200), Name: md, Version: md, Code: 1, Langs: []string{"all"}, Content: extindex.ContentNSFW,
		APK: "https://a.example.org/" + strings.Repeat("x", 450) + ".apk", Icon: "https://a.example.org/i.png", Lib: "999.999.999",
	}
	for i := range 500 {
		u := "https://" + strings.Repeat("h", 200) + ".example.org/" + strings.Repeat("p", 270)
		p.Sources = append(p.Sources, extindex.Source{ID: int64(i), Name: strings.Repeat("_", 100), Lang: strings.Repeat("l", 20), URL: u})
	}
	at := time.Unix(1_765_000_000, 0)
	return extindex.Found{Package: p, Repo: extindex.Repo{Name: strings.Repeat("😀", 100), URL: repoA, Link: extindex.LinkAPK}, VersionAt: &at}
}

// Discord's embed limits the answers are checked against.
const (
	maxTitle       = 256
	maxDescription = 4096
)

// TestAnswerLimits: the worst package's embed within Discord's limits with room for the open
// issues field; a list of 10 worst lines within one description.
func TestAnswerLimits(t *testing.T) {
	t.Parallel()
	for _, text := range []func(core.Msg) string{core.Msg.English, i18ntest.Pseudo(t).Text} {
		w := worstPackage()
		em := packageEmbed(text, &w, nil)
		total := discordfmt.Units(em.Title) + discordfmt.Units(em.Author.Name)
		if discordfmt.Units(em.Title) > maxTitle || discordfmt.Units(em.Author.Name) > maxTitle {
			t.Errorf("title %d, author %d units", discordfmt.Units(em.Title), discordfmt.Units(em.Author.Name))
		}
		for _, f := range em.Fields {
			total += discordfmt.Units(f.Name) + discordfmt.Units(f.Value)
			if discordfmt.Units(f.Value) > maxField || discordfmt.Units(f.Name) > maxTitle {
				t.Errorf("field %q: %d units", f.Name, discordfmt.Units(f.Value))
			}
		}
		if total > maxAnswerEmbeds-issueRoom || len(em.Fields) > 24 {
			t.Errorf("embed %d units, %d fields; want at most %d units with room for the issue field", total, len(em.Fields),
				maxAnswerEmbeds-issueRoom)
		}
		src := fieldMap(em)[text(msgField(fieldSources))]
		if !strings.Contains(src, "498") && !strings.Contains(src, "499") && !strings.Contains(src, "500") {
			t.Errorf("sources field without its count: %q", src)
		}
		rows := slices.Repeat([]extindex.Found{w}, maxListed)
		l := listEmbed(text, rows, 1_000_000)
		if discordfmt.Units(l.Description) > maxDescription || discordfmt.Units(l.Title) > maxTitle {
			t.Errorf("list: description %d, title %d units", discordfmt.Units(l.Description), discordfmt.Units(l.Title))
		}
	}
}

// TestAnswerPseudo: every answer and choice renders from the catalog in en-XA.
func TestAnswerPseudo(t *testing.T) {
	t.Parallel()
	p := i18ntest.Pseudo(t)
	f := extindex.Found{
		Package: extindex.Package{
			Pkg: "org.test.en.example", Name: "Example", Version: "1.4.2", Code: 2, Langs: []string{"en"}, Content: extindex.ContentMixed,
			Lib: "1.4", Sources: []extindex.Source{{ID: 1, Name: "Example", Lang: "en", URL: "https://example.org"}},
		},
		Repo: extindex.Repo{Name: "Repo", URL: repoA, Link: extindex.LinkAPK},
	}
	at := time.Unix(1_765_000_000, 0)
	f.VersionAt, f.RemovedAt = &at, &at
	em := packageEmbed(p.Text, &f, nil)
	texts := make([]string, 0, 16)
	texts = append(texts, em.Title)
	for _, fl := range em.Fields {
		texts = append(texts, fl.Name, fl.Value)
	}
	for _, c := range []extindex.Content{extindex.ContentSafe, extindex.ContentNSFW} {
		texts = append(texts, p.Text(msgContent(string(c))))
	}
	rm := removedEmbed(p.Text, &f)
	list := listEmbed(p.Text, []extindex.Found{f, f}, 12)
	texts = append(texts, rm.Description, list.Title, list.Description,
		answerMessage(p.Text, &answer{}).Content,
		choiceName(p.Text, &f))
	i18ntest.NoEnglish(t, texts...)
	for _, s := range texts {
		if s == "" {
			t.Error("empty text")
		}
	}
}

// TestPermissions pins what /ext's posted answers need (ADR 0033): the bot's own messages, with embeds.
func TestPermissions(t *testing.T) {
	t.Parallel()
	if p := (&Module{}).Permissions(); p != posthere.Permissions {
		t.Errorf("permissions %v", p)
	}
}
