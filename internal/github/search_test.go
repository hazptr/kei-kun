package github

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/clocktest"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/posthere"
	"github.com/hazptr/kei-kun/internal/posthere/postheretest"
	"github.com/hazptr/kei-kun/internal/settings/settingstest"
	"github.com/hazptr/kei-kun/internal/shadowlog/shadowlogtest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// Channels of the search tests: a reference channel, a thread under it, another channel whose
// category is the reference channel's ID (a parent that isn't a thread's), and a channel not listed.
const (
	refChannel   snowflake.ID = 7001
	refThread    snowflake.ID = 7002
	inCategory   snowflake.ID = 7003
	otherChannel snowflake.ID = 7004
	extRepoID                 = 9
	// longRepo is a key of 103 characters: over a choice value's 100.
	longRepo  = "example-org/a-long-repository-name-that-goes-on-and-on-past-the-hundred-characters-of-a-choice-value-xx"
	maxRepoID = math.MaxInt64
)

// commandsOnly is the module's commands and buttons alone, so the host runs them without its sync job.
type commandsOnly struct{ m *Module }

func (commandsOnly) Name() string                           { return "github" }
func (c commandsOnly) Commands() []core.Command             { return c.m.Commands() }
func (c commandsOnly) Components(r handler.Router)          { c.m.Components(r) }
func (c commandsOnly) ComponentCaps() map[string]core.CapID { return c.m.ComponentCaps() }

// searchEnv is the module's commands on an inline host over a test database.
type searchEnv struct {
	t      *testing.T
	m      *Module
	host   *host.Host
	rest   *discordtest.Rest
	client *bot.Client
	pool   *pgxpool.Pool
	set    *settingstest.Live[Settings]
	clk    *clocktest.Clock
}

// searchSettings are two repositories, example-org/app (the default) and example-org/extensions
// (alias ext), with references on in refChannel.
func searchSettings() Settings {
	s := validSettings()
	s.References, s.ReferenceChannels = true, []snowflake.ID{refChannel}
	return s
}

func newSearchEnv(t *testing.T, token string) *searchEnv {
	t.Helper()
	e := &searchEnv{t: t, pool: testdb.Pool(t), set: &settingstest.Live[Settings]{}, clk: newClock()}
	e.set.Set(searchSettings())
	e.rest = &discordtest.Rest{}
	e.client = discordtest.Client(e.rest)
	e.m = New(Deps{
		Settings: e.set, Pool: e.pool, GuildID: testGuild, Token: token, Issues: extissues.New(),
		Discord: Discord{PostHere: postheretest.New(t, e.client, nil, e.clk.Now)}, Would: &shadowlogtest.Log{}, Now: e.clk.Now,
		Log: slog.New(slog.DiscardHandler),
	})
	e.host = host.New(host.Config{
		Locales: i18ntest.Fixed{Printer: i18ntest.Catalog(t).Printer()}, GuildID: discordtest.GuildID, Intents: gateway.IntentGuilds, Inline: true,
		Access: hostAccess(t), Members: e.client.Caches,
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
	return e
}

// repo stores a repository row: its GitHub ID, full_name and state.
func (e *searchEnv) repo(repo string, id int64, fullName string, state repoState) {
	e.t.Helper()
	if _, err := e.pool.Exec(e.t.Context(), `INSERT INTO github_repos (guild_id, repo, repo_id, full_name, state, checked_at)
		VALUES ($1, $2, $3, $4, $5, now())`, testGuild, repo, id, fullName, string(state)); err != nil {
		e.t.Fatal(err)
	}
}

// item is a stored item: its number, title, state and minutes after t0 it was updated.
type item struct {
	n       int
	title   string
	state   string
	updated int
	pr      bool
}

func (e *searchEnv) items(repo string, items ...item) {
	e.t.Helper()
	stored := make([]storedItem, len(items))
	for i, it := range items {
		st := it.state
		if st == "" {
			st = stateOpen
		}
		stored[i] = storedItem{
			Number: it.n, Title: it.title, State: st, IsPR: it.pr, Author: "someone", Labels: []string{},
			Created: at(0), Updated: at(it.updated),
		}
	}
	var id int64
	numbers := make([]int, len(stored))
	for i := range stored {
		numbers[i] = stored[i].Number
	}
	if err := e.pool.QueryRow(e.t.Context(), `SELECT repo_id FROM github_repos WHERE repo = $1`, repo).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	if _, err := upsertItems(e.t.Context(), e.pool, testGuild, repo, id, stored); err != nil {
		e.t.Fatal(err)
	}
	var n int
	if err := e.pool.QueryRow(e.t.Context(), `SELECT count(*) FROM github_items WHERE repo = $1 AND number = ANY($2)`,
		repo, numbers).Scan(&n); err != nil || n != len(stored) {
		e.t.Fatalf("stored %d of %d items: %v", n, len(stored), err)
	}
}

// opts are an interaction's options: query, repo, state ("" each to leave it out).
type opts struct {
	query, repo, state string
	channel            string // the interaction's channel JSON; refChannel's when empty
	// perms are the member's permissions in the channel; Send Messages and Send Messages in
	// Threads when nil.
	perms *discord.Permissions
}

// sendPerms are a member's permissions to post in channels and threads.
const sendPerms = discord.PermissionSendMessages | discord.PermissionSendMessagesInThreads

// jsonString is s as a JSON string.
func jsonString(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		panic(err) //nolint:forbidigo // a string always encodes
	}
	return string(b)
}

func channelJSON(id snowflake.ID, typ discord.ChannelType, parent snowflake.ID) string {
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

func (o opts) options(focused string) string {
	var parts []string
	add := func(name, v string) {
		f := ""
		if name == focused {
			f = `,"focused":true`
		}
		parts = append(parts, fmt.Sprintf(`{"type":3,"name":%q,"value":%s%s}`, name, jsonString(v), f))
	}
	if o.query != "" || focused == optQuery {
		add(optQuery, o.query)
	}
	if o.repo != "" || focused == optRepo {
		add(optRepo, o.repo)
	}
	if o.state != "" {
		add(optState, o.state)
	}
	return `[{"type":1,"name":"search","options":[` + strings.Join(parts, ",") + `]}]`
}

func (o opts) channelJSON() string {
	if o.channel == "" {
		return channelJSON(refChannel, discord.ChannelTypeGuildText, 0)
	}
	return o.channel
}

func interactionJSON(typ int, o opts, focused string) string {
	perms := sendPerms
	if o.perms != nil {
		perms = *o.perms
	}
	return fmt.Sprintf(`{"type":%d,"id":"1","application_id":"2","token":"t","guild_id":"%d","channel":%s,"app_permissions":"%d",
		"member":{"user":{"id":"5","username":"someone"},"roles":[],"permissions":"%d"},
		"data":{"type":1,"id":"4","name":"issue","options":%s}}`, typ, discordtest.GuildID, o.channelJSON(), postheretest.CanWrite, perms,
		o.options(focused))
}

// autocompleteData is the data of /issue search's autocomplete with o, focused on focused.
func autocompleteData(tb testing.TB, c *bot.Client, o opts, focused string) discord.AutocompleteInteractionData {
	tb.Helper()
	ev, _ := discordtest.Interaction(c, interactionJSON(4, o, focused))
	ai, ok := ev.Interaction.(discord.AutocompleteInteraction)
	if !ok {
		tb.Fatalf("interaction %T, want autocomplete", ev.Interaction)
	}
	return ai.Data
}

// search runs /issue search with o and returns its one answer.
func (e *searchEnv) search(o opts) discord.MessageCreate {
	e.t.Helper()
	ev, got := discordtest.Slash(e.client, interactionJSON(2, o, ""))
	e.host.OnEvent(ev)
	all := got.All()
	if len(all) != 1 || all[0].Type != discord.InteractionResponseTypeCreateMessage {
		e.t.Fatalf("responses = %+v, want one message", all)
	}
	mc, ok := all[0].Data.(discord.MessageCreate)
	if !ok {
		e.t.Fatalf("response data = %#v", all[0].Data)
	}
	return mc
}

// choices runs the autocomplete with o, focused on focused, and returns its choices.
func (e *searchEnv) choices(o opts, focused string) []discord.AutocompleteChoiceString {
	e.t.Helper()
	ev, got := discordtest.Interaction(e.client, interactionJSON(4, o, focused))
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
		out[i] = s
	}
	return out
}

func names(cs []discord.AutocompleteChoiceString) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = c.Name
	}
	return out
}

func ephemeral(mc discord.MessageCreate) bool { return mc.Flags&discord.MessageFlagEphemeral != 0 }

// seedApp stores example-org/app (ID 5) with a few items and example-org/extensions (ID 9).
func (e *searchEnv) seedApp() {
	e.t.Helper()
	e.repo(appRepo, appID, "Example-Org/App", stateOK)
	e.repo("example-org/extensions", extRepoID, "example-org/extensions", stateOK)
	e.items(appRepo,
		item{n: 1, title: "Crash on startup", updated: 10},
		item{n: 2, title: "Crashes when loading chapters", updated: 20},
		item{n: 3, title: "Cache broken", updated: 30},
		item{n: 4, title: "Crash in reader", state: stateClosed, updated: 40},
		item{n: 12, title: "Old crash report", state: stateClosed, updated: 5},
		item{n: 40, title: "Android 12 crash", updated: 50},
		item{n: 41, title: "Version 120 regression", updated: 1},
		item{n: 50, title: "Add crash reporter", updated: 60, pr: true},
	)
	e.items("example-org/extensions", item{n: 1, title: "Extension crash", updated: 70})
}

func TestSearchCommand(t *testing.T) {
	t.Parallel()
	m := New(Deps{
		Settings: core.Fixed(searchSettings()), GuildID: testGuild, Token: "tok", Issues: extissues.New(),
		Would: &shadowlogtest.Log{}, Now: newClock().Now, Log: slog.New(slog.DiscardHandler),
	})
	cmds := m.Commands()
	if len(cmds) != 1 || cmds[0].Create.Name != "issue" || !slices.Equal(cmds[0].Create.Contexts,
		[]discord.InteractionContextType{discord.InteractionContextTypeGuild}) || !cmds[0].Create.DefaultMemberPermissions.IsZero() {
		t.Fatalf("commands = %+v, want /issue, guild only, for everyone", cmds)
	}
	sub, ok := cmds[0].Create.Options[0].(discord.ApplicationCommandOptionSubCommand)
	if !ok || sub.Name != "search" || len(sub.Options) != 3 {
		t.Fatalf("options = %+v, want the search subcommand with 3 options", cmds[0].Create.Options)
	}
	q, ok := sub.Options[0].(discord.ApplicationCommandOptionString)
	if !ok || q.Name != "query" || !q.Required || !q.Autocomplete || q.MaxLength == nil || *q.MaxLength != maxQuery {
		t.Errorf("query = %+v", sub.Options[0])
	}
	r, ok := sub.Options[1].(discord.ApplicationCommandOptionString)
	if !ok || r.Name != "repo" || r.Required || !r.Autocomplete {
		t.Errorf("repo = %+v", sub.Options[1])
	}
	st, ok := sub.Options[2].(discord.ApplicationCommandOptionString)
	if !ok || st.Name != "state" || len(st.Choices) != 3 || st.Choices[0].Value != "open" || st.Choices[1].Value != "closed" ||
		st.Choices[2].Value != "all" {
		t.Errorf("state = %+v", sub.Options[2])
	}
}

// TestSearchAutocomplete covers prefix and number matching, the state option, the order, the
// repository option and repositories whose rows aren't in use.
func TestSearchAutocomplete(t *testing.T) {
	t.Parallel()
	e := newSearchEnv(t, "tok")
	e.seedApp()
	e.repo("example-org/gone", 11, "example-org/gone", stateNotFound)
	e.items("example-org/gone", item{n: 1, title: "Crash gone", updated: 1})
	s := searchSettings()
	s.Repositories = append(s.Repositories, Repository{Repo: "example-org/gone", Alias: "gone", Match: MatchOff},
		Repository{Repo: "example-org/new", Match: MatchOff}, Repository{Repo: longRepo, Alias: "long", Match: MatchOff})
	e.set.Set(s)
	tests := []struct {
		name string
		o    opts
		want []string
	}{
		{"prefix, newest first", opts{query: "cras"}, []string{
			"#50 · Open · Add crash reporter", "#40 · Open · Android 12 crash", "#2 · Open · Crashes when loading chapters",
			"#1 · Open · Crash on startup",
		}},
		{"case folded", opts{query: "CRASH"}, []string{
			"#50 · Open · Add crash reporter", "#40 · Open · Android 12 crash", "#2 · Open · Crashes when loading chapters",
			"#1 · Open · Crash on startup",
		}},
		{"every word", opts{query: "cras load"}, []string{"#2 · Open · Crashes when loading chapters"}},
		{"word inside a word isn't a prefix", opts{query: "rash"}, []string{}},
		{"closed", opts{query: "crash", state: "closed"}, []string{"#4 · Closed · Crash in reader", "#12 · Closed · Old crash report"}},
		{"all", opts{query: "crash rep", state: "all"}, []string{"#50 · Open · Add crash reporter", "#12 · Closed · Old crash report"}},
		{"number first, any state, then the number as a word", opts{query: "#12"}, []string{
			"#12 · Closed · Old crash report", "#40 · Open · Android 12 crash", "#41 · Open · Version 120 regression",
		}},
		{"bare number", opts{query: "12"}, []string{
			"#12 · Closed · Old crash report", "#40 · Open · Android 12 crash", "#41 · Open · Version 120 regression",
		}},
		{"number not held", opts{query: "#99"}, []string{}},
		{"no words: newest", opts{query: "", state: "closed"}, []string{"#4 · Closed · Crash in reader", "#12 · Closed · Old crash report"}},
		{"tsquery syntax is text", opts{query: `crash' & !(:* \ "x`}, []string{}},
		{"NUL removed", opts{query: "cra\x00sh lo\x00"}, []string{"#2 · Open · Crashes when loading chapters"}},
		{"by alias", opts{query: "crash", repo: "ext"}, []string{"#1 · Open · Extension crash"}},
		{"by key, any case", opts{query: "crash", repo: "Example-Org/Extensions"}, []string{"#1 · Open · Extension crash"}},
		{"unknown repository", opts{query: "crash", repo: "nope"}, []string{}},
		{"rows not in use", opts{query: "crash", repo: "gone"}, []string{}},
		{"not checked yet", opts{query: "crash", repo: "example-org/new"}, []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := names(e.choices(tt.o, optQuery)); !slices.Equal(got, tt.want) {
				t.Errorf("choices = %q, want %q", got, tt.want)
			}
		})
	}
	t.Run("values", func(t *testing.T) {
		t.Parallel()
		got := e.choices(opts{query: "#12"}, optQuery)
		if len(got) == 0 || got[0].Value != "5#12" || got[1].Value != "5#40" {
			t.Errorf("choices = %+v, want values 5#12, 5#40", got)
		}
	})
	t.Run("repositories", func(t *testing.T) {
		t.Parallel()
		want := []string{"example-org/app · app", "example-org/extensions · ext", "example-org/gone · gone", "example-org/new"}
		if got := e.choices(opts{}, optRepo); !slices.Equal(names(got), want) || got[1].Value != "example-org/extensions" {
			t.Errorf("repo choices = %+v, want %q", got, want)
		}
		if got := names(e.choices(opts{repo: "EXT"}, optRepo)); !slices.Equal(got, []string{"example-org/extensions · ext"}) {
			t.Errorf("repo choices for EXT = %q", got)
		}
		// A key over a choice value's 100 characters isn't offered; its alias and key still pick it.
		if got := e.choices(opts{repo: "long"}, optRepo); len(got) != 0 {
			t.Errorf("repo choices for long = %+v, want none", got)
		}
		for _, typed := range []string{"long", longRepo} {
			if c, ok := pickRepo(s.Repositories, typed); !ok || c.Repo != longRepo {
				t.Errorf("pickRepo(%q) = %+v, %v", typed, c, ok)
			}
		}
	})
}

// TestSearchAutocompleteLimits: 25 choices at most, names within 100 units and runes, values
// within 31 characters at the largest repository ID and number.
func TestSearchAutocompleteLimits(t *testing.T) {
	t.Parallel()
	e := newSearchEnv(t, "tok")
	e.repo(appRepo, maxRepoID, "example-org/app", stateOK)
	long := "crash " + strings.Repeat("😀é́*", 200)
	items := make([]item, 0, 30)
	for i := range 30 {
		items = append(items, item{n: math.MaxInt32 - i, title: long, updated: i})
	}
	e.items(appRepo, items...)
	got := e.choices(opts{query: "crash"}, optQuery)
	if len(got) != maxChoices {
		t.Fatalf("%d choices, want %d", len(got), maxChoices)
	}
	for _, c := range got {
		if n := len(utf16.Encode([]rune(c.Name))); n > 100 || utf8.RuneCountInString(c.Name) > 100 || !strings.HasSuffix(c.Name, "…") {
			t.Errorf("name %q: %d units, want at most 100, cut", c.Name, n)
		}
		if len(c.Value) > 31 || !strings.HasPrefix(c.Value, "9223372036854775807#") {
			t.Errorf("value %q: %d characters, want at most 31", c.Value, len(c.Value))
		}
	}
	if got[0].Value != "9223372036854775807#2147483618" {
		t.Errorf("newest = %q", got[0].Value)
	}
}

// TestSearchAnswer covers a chosen choice, a stale one, free text with its count, an unknown
// repository and a renamed repository's links.
func TestSearchAnswer(t *testing.T) {
	t.Parallel()
	e := newSearchEnv(t, "tok")
	e.seedApp()
	many := make([]item, 0, 12)
	for i := range 12 {
		many = append(many, item{n: 100 + i, title: fmt.Sprintf("Timeout %d", i), updated: 100 + i})
	}
	e.items(appRepo, many...)

	mc := e.search(opts{query: "5#2"})
	if !ephemeral(mc) || len(mc.Embeds) != 1 || mc.Embeds[0].Title != "#2 Crashes when loading chapters" ||
		mc.Embeds[0].URL != "https://github.com/Example-Org/App/issues/2" || mc.Content != "" {
		t.Errorf("chosen = %+v, want #2's embed, ephemeral", mc)
	}
	if img, want := mc.Embeds[0].Image, "https://opengraph.githubassets.com/"+strconv.FormatInt(at(20).Unix(), 10)+"/Example-Org/App/issues/2"; img == nil || img.URL != want {
		t.Errorf("chosen image = %+v, want %s", img, want)
	}
	noImage := searchSettings()
	noImage.EmbedImage = false
	e.set.Set(noImage)
	if got := e.search(opts{query: "5#2"}); len(got.Embeds) != 1 || got.Embeds[0].Image != nil {
		t.Errorf("chosen with embed_image off = %+v, want no image", got)
	}
	e.set.Set(searchSettings())
	if got := e.search(opts{query: "9#1", repo: "app"}); len(got.Embeds) != 1 || got.Embeds[0].Title != "#1 Extension crash" {
		t.Errorf("chosen in another repository = %+v, want its embed", got)
	}
	if got := e.search(opts{query: "5#99"}); len(got.Embeds) != 1 || got.Embeds[0].Title != "No matches" {
		t.Errorf("chosen item gone = %+v, want free text: no matches", got)
	}
	if got := e.search(opts{query: "77#2"}); len(got.Embeds) != 1 || got.Embeds[0].Title != "No matches" {
		t.Errorf("unknown repository ID = %+v, want free text: no matches", got)
	}
	if got := e.search(opts{query: "time\x00out"}); len(got.Embeds) != 1 || got.Embeds[0].Title != "12 matches" {
		t.Errorf("NUL in query = %+v, want it removed", got)
	}
	// A repository removed from the settings keeps its row until the next sync run: its choices
	// no longer answer.
	removed := searchSettings()
	removed.Repositories = removed.Repositories[:1]
	e.set.Set(removed)
	if got := e.search(opts{query: "9#1"}); len(got.Embeds) != 1 || got.Embeds[0].Title != "No matches" {
		t.Errorf("choice of a removed repository = %+v, want free text: no matches", got)
	}
	e.set.Set(searchSettings())

	mc = e.search(opts{query: "timeout"})
	lines := strings.Split(mc.Embeds[0].Description, "\n")
	if mc.Embeds[0].Title != "12 matches" || len(lines) != 10 || mc.Embeds[0].Author.Name != "Example-Org/App" ||
		lines[0] != "[#111](https://github.com/Example-Org/App/issues/111) · Open · Timeout 11" {
		t.Errorf("list = %+v, want 12 matches, 10 lines, newest first", mc.Embeds[0])
	}
	mc = e.search(opts{query: "#12", state: "open"})
	if mc.Embeds[0].Title != "3 matches" || !strings.HasPrefix(mc.Embeds[0].Description, "[#12](") {
		t.Errorf("number = %+v, want 3 matches, #12 first", mc.Embeds[0])
	}
	if got := e.search(opts{query: "crash", repo: "nope"}); got.Content != "Unknown repository." || !ephemeral(got) || len(got.Embeds) != 0 {
		t.Errorf("unknown repository = %+v", got)
	}

	e.repo("example-org/old", 12, "example-org/new-name", stateRenamed)
	e.items("example-org/old", item{n: 3, title: "Renamed crash", updated: 1, pr: true})
	s := searchSettings()
	s.Repositories = append(s.Repositories, Repository{Repo: "example-org/old", Match: MatchOff})
	e.set.Set(s)
	mc = e.search(opts{query: "renamed", repo: "example-org/old"})
	if mc.Embeds[0].Author.Name != "example-org/new-name" ||
		!strings.Contains(mc.Embeds[0].Description, "https://github.com/example-org/new-name/pull/3") {
		t.Errorf("renamed = %+v, want its current name", mc.Embeds[0])
	}
}

// TestSearchPublic: search_answers Public posts the answer in any channel the member may write in,
// references there or not; while the cooldown runs, or where the member can't write, it comes
// privately with Post here, as Private always does. An answer without an item is private without it.
func TestSearchPublic(t *testing.T) {
	t.Parallel()
	e := newSearchEnv(t, "tok")
	e.seedApp()
	check := func(name string, mc discord.MessageCreate, public bool) {
		t.Helper()
		if ephemeral(mc) == public || (postheretest.Button(mc.Components) != "") == public || mc.Content != "" || len(mc.Embeds) != 1 ||
			mc.AllowedMentions == nil || !reflect.DeepEqual(*mc.AllowedMentions, discord.AllowedMentions{}) {
			t.Errorf("%s = %+v, want public %v, else with the button, pinging nobody", name, mc, public)
		}
	}
	check("private", e.search(opts{query: "crash"}), false)
	s := searchSettings()
	s.SearchAnswers, s.References = posthere.Public, false
	e.set.Set(s)
	other := channelJSON(otherChannel, discord.ChannelTypeGuildText, 0)
	noSend := discord.PermissionSendMessagesInThreads | discord.PermissionViewChannel
	noThreads := discord.PermissionSendMessages
	thread := channelJSON(refThread, discord.ChannelTypeGuildPublicThread, refChannel)
	check("can't write", e.search(opts{query: "crash", channel: other, perms: &noSend}), false)
	check("can't write in threads", e.search(opts{query: "crash", channel: thread, perms: &noThreads}), false)
	if mc := e.search(opts{query: "qqqq", channel: other}); !ephemeral(mc) || len(mc.Components) != 0 {
		t.Errorf("no matches = %+v, want private without the button", mc)
	}
	check("a channel without references", e.search(opts{query: "crash", channel: other}), true)
	check("again at once", e.search(opts{query: "crash", channel: other}), false)
	e.clk.Advance(15 * time.Second)
	check("after 15 s, in a thread", e.search(opts{query: "crash", channel: thread}), true)
}

// TestSearchPostHere: the button posts the list, or the item, that was shown, for the member who
// asked alone.
func TestSearchPostHere(t *testing.T) {
	t.Parallel()
	for _, query := range []string{"crash", "50"} {
		e := newSearchEnv(t, "tok")
		e.seedApp()
		mc := e.search(opts{query: query})
		press := func(by snowflake.ID) string {
			ev, got := postheretest.Press(t, e.client, &postheretest.Click{
				Message: postheretest.Shown(&mc), By: by, Channel: otherChannel, Perms: sendPerms, App: postheretest.CanWrite,
			})
			e.host.OnEvent(ev)
			text, _ := postheretest.Refusal(got)
			return text
		}
		if text := press(6); text != "Not allowed." {
			t.Errorf("%s: another member's press %q", query, text)
		}
		e.items("example-org/app", item{n: 50, title: "Renamed", updated: 99, pr: true})
		if text := press(5); text != "" {
			t.Errorf("%s: press answered %q", query, text)
		}
		posts := e.rest.Created()
		if len(posts) != 1 || posts[0].ChannelID != otherChannel || posts[0].Message.Content != "-# Asked by user5" ||
			len(posts[0].Message.Components) != 0 || !reflect.DeepEqual(posts[0].Message.Embeds, mc.Embeds) {
			t.Errorf("%s: posts %+v, want the answer shown", query, posts)
		}
	}
}

// TestSearchOff: search off, no token or no repository answers Off. and offers no choice.
func TestSearchOff(t *testing.T) {
	t.Parallel()
	off := searchSettings()
	off.Search = false
	none := searchSettings()
	none.Repositories = nil
	tests := []struct {
		name  string
		s     Settings
		token string
	}{
		{"search off", off, "tok"},
		{"no token", searchSettings(), ""},
		{"no repositories", none, "tok"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newSearchEnv(t, tt.token)
			e.seedApp()
			e.set.Set(tt.s)
			if mc := e.search(opts{query: "crash"}); mc.Content != "Off." || !ephemeral(mc) || len(mc.Embeds) != 0 {
				t.Errorf("answer = %+v, want Off., ephemeral", mc)
			}
			if got := e.choices(opts{query: "crash"}, optQuery); len(got) != 0 {
				t.Errorf("choices = %+v, want none", got)
			}
			if got := e.choices(opts{}, optRepo); len(got) != 0 {
				t.Errorf("repo choices = %+v, want none", got)
			}
		})
	}
}

func TestParseSearch(t *testing.T) {
	t.Parallel()
	numbers := []struct {
		in   string
		want int
		ok   bool
	}{
		{"123", 123, true},
		{"#123", 123, true},
		{"#2147483647", math.MaxInt32, true},
		{"2147483648", 0, false},
		{"0", 0, false},
		{"#012", 0, false},
		{"##1", 0, false},
		{"12a", 0, false},
		{"", 0, false},
		{"#", 0, false},
		{"+1", 0, false},
		{"1 2", 0, false},
	}
	for _, tt := range numbers {
		if n, ok := parseNumber(tt.in); n != tt.want || ok != tt.ok {
			t.Errorf("parseNumber(%q) = %d, %v, want %d, %v", tt.in, n, ok, tt.want, tt.ok)
		}
	}
	choices := []struct {
		in     string
		id     int64
		number int
		ok     bool
	}{
		{"5#12", 5, 12, true},
		{"9223372036854775807#2147483647", math.MaxInt64, math.MaxInt32, true},
		{"9223372036854775808#1", 0, 0, false},
		{"05#1", 0, 0, false},
		{"#1", 0, 0, false},
		{"5#", 0, 0, false},
		{"5#0", 0, 0, false},
		{"a#1", 0, 0, false},
		{"5#1#2", 0, 0, false},
		{"-5#1", 0, 0, false},
		{"5", 0, 0, false},
	}
	for _, tt := range choices {
		if id, n, ok := parseChoice(tt.in); id != tt.id || n != tt.number || ok != tt.ok {
			t.Errorf("parseChoice(%q) = %d, %d, %v, want %d, %d, %v", tt.in, id, n, ok, tt.id, tt.number, tt.ok)
		}
	}
	for opt, want := range map[string][]string{
		"": {"open"}, "open": {"open"}, "closed": {"closed"}, "all": {"open", "closed"}, "other": {"open"},
	} {
		if got := searchStates(opt); !slices.Equal(got, want) {
			t.Errorf("searchStates(%q) = %v, want %v", opt, got, want)
		}
	}
}

// TestReplyLimit: one reply per channel per 10 s, each channel its own; the map drops expired
// entries once it holds 1000.
func TestReplyLimit(t *testing.T) {
	t.Parallel()
	l := newRefLimits()
	now := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	n := 0
	allow := func(ch snowflake.ID, now time.Time) bool {
		n++ // a reference no channel had yet
		_, ok := l.admit(ch, 0, []refKey{{appRepo, n}}, true, now)
		return ok
	}
	if !allow(1, now) || allow(1, now.Add(showEvery-time.Nanosecond)) || !allow(2, now) || !allow(1, now.Add(showEvery)) {
		t.Error("limit per channel wrong")
	}
	for i := range maxLimited {
		allow(snowflake.ID(100+i), now)
	}
	later := now.Add(time.Hour)
	if !allow(99, later) {
		t.Fatal("refused a new channel")
	}
	if len(l.replied) != 1 {
		t.Errorf("%d entries after the sweep, want 1", len(l.replied))
	}
}
