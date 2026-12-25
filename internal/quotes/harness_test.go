package quotes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/access/accesstest"
	"github.com/hazptr/kei-kun/internal/card"
	"github.com/hazptr/kei-kun/internal/cardlook"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/msgtext"
	"github.com/hazptr/kei-kun/internal/posthere"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// IDs of the tests.
const (
	guild   = discordtest.GuildID
	general = snowflake.ID(1215000000000000050)
	hidden  = snowflake.ID(1215000000000000051) // not everyone sees it
	thread  = snowflake.ID(1215000000000000052) // a public one in hidden
	open    = snowflake.ID(1215000000000000053) // a public one in general
	private = snowflake.ID(1215000000000000054) // a private one in general

	author = snowflake.ID(1215000000000000070)
	anna   = snowflake.ID(1215000000000000071)
	ben    = snowflake.ID(1215000000000000072)
	left   = snowflake.ID(1215000000000000073) // not in the server

	original1 = snowflake.ID(1215000000000000900)
	original2 = snowflake.ID(1215000000000000901)

	canPost = discord.PermissionViewChannel | discord.PermissionSendMessages | discord.PermissionSendMessagesInThreads |
		discord.PermissionAttachFiles | discord.PermissionReadMessageHistory
)

var errTest = errors.New("test failure")

// start is when the tests' clock starts.
func start() time.Time { return time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC) }

// clock is a test clock: it moves only when told.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// liveSettings is a settings source the test changes.
type liveSettings struct{ s atomic.Pointer[Settings] }

func (l *liveSettings) Current() Settings { return *l.s.Load() }
func (l *liveSettings) set(s Settings)    { l.s.Store(&s) }

// testLocales is i18ntest.Fixed with no command localizations.
type testLocales struct{ i18ntest.Fixed }

func (testLocales) Descriptions(core.Msg) map[discord.Locale]string { return nil }

// fakeCards draws quotes and fetches pictures.
type fakeCards struct {
	mu       sync.Mutex
	drawable error
	err      error
	during   func() // runs while a quote is drawn
	drawn    []*card.Quote
	paths    []string
}

func (f *fakeCards) Drawable(text msgtext.Text) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(text) == 0 {
		return card.ErrNoText
	}
	return f.drawable
}

func (f *fakeCards) Quote(_ context.Context, _ card.Theme, v *card.Quote) ([]byte, error) {
	f.mu.Lock()
	during, err := f.during, f.err
	f.drawn = append(f.drawn, v)
	f.mu.Unlock()
	if during != nil {
		during()
	}
	return []byte("png"), err
}

func (f *fakeCards) Get(_ context.Context, paths []string, px int) []*image.RGBA {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.paths = append(f.paths, paths...)
	out := make([]*image.RGBA, len(paths))
	for i := range out {
		out[i] = image.NewRGBA(image.Rect(0, 0, px, px))
	}
	return out
}

func (*fakeCards) Look(context.Context) (cardlook.Look, error) { return cardlook.Default(), nil }
func (*fakeCards) Image(context.Context) ([]byte, error)       { return nil, cardlook.ErrNoImage }

// noJobs is the module without its jobs, which the tests run themselves.
type noJobs struct{ *Module }

func (noJobs) Jobs() []core.Job { return nil }

// env is the module on an inline host over a fake Discord and a real database. Its job runs only in settle.
type env struct {
	t      *testing.T
	pool   *pgxpool.Pool
	rest   *discordtest.Rest
	client *bot.Client
	host   *host.Host
	clk    *clock
	set    *liveSettings
	cards  *fakeCards
	m      *Module
	tokens atomic.Int64
}

func newEnv(t *testing.T) *env {
	t.Helper()
	return newEnvIn(t, i18ntest.Catalog(t).Printer())
}

func newEnvIn(t *testing.T, p *i18n.Printer) *env {
	t.Helper()
	r := &discordtest.Rest{}
	e := &env{
		t: t, pool: testdb.Pool(t), rest: r, client: discordtest.Client(r), set: &liveSettings{}, cards: &fakeCards{},
		clk: &clock{t: start()},
	}
	e.set.set(Settings{})
	e.cacheServer()
	for _, id := range []snowflake.ID{original1, original2} {
		e.rest.SetMessage(discord.Message{ID: id, ChannelID: general})
	}
	log, loc := slog.New(slog.DiscardHandler), testLocales{i18ntest.Fixed{Printer: p}}
	e.m = New(Deps{
		Settings: e.set, Pool: e.pool, GuildID: guild, REST: r, Caches: e.client.Caches, Locales: loc,
		Draw: e.cards, Pictures: e.cards, Look: e.cards, Now: e.clk.now, Log: log,
		PostHere: posthere.New(posthere.Deps{REST: r, Locales: loc, Now: e.clk.now, Log: log}),
	})
	e.host = host.New(host.Config{
		Locales: loc, GuildID: guild, Intents: gateway.IntentGuilds | gateway.IntentGuildMessages, Inline: true,
		Access: accesstest.Live(t, accesstest.NewDoc(accesstest.Roles(nil, nil)), e.m), Members: e.client.Caches,
	}, log)
	if err := e.host.Register(noJobs{e.m}); err != nil {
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

// cacheServer fills the caches with the members, roles and channels.
func (e *env) cacheServer() {
	e.t.Helper()
	c := e.client.Caches
	c.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: guild, OwnerID: 1}})
	c.AddRole(discord.Role{ID: guild, GuildID: guild, Name: "@everyone", Permissions: canPost})
	for _, id := range []snowflake.ID{author, anna, ben} {
		c.AddMember(discord.Member{User: discord.User{ID: id, Username: name(id)}, GuildID: guild})
	}
	for _, raw := range []string{
		fmt.Sprintf(`{"id":"%d","type":0,"guild_id":"%d","name":"general"}`, general, guild),
		fmt.Sprintf(`{"id":"%d","type":0,"guild_id":"%d","name":"council","permission_overwrites":[{"id":"%d","type":0,"allow":"0","deny":"1024"}]}`,
			hidden, guild, guild),
	} {
		var ch discord.GuildTextChannel
		if err := json.Unmarshal([]byte(raw), &ch); err != nil {
			e.t.Fatal(err)
		}
		c.AddChannel(ch)
	}
	for _, th := range []struct {
		id, parent snowflake.ID
		typ        discord.ChannelType
		name       string
	}{
		{thread, hidden, discord.ChannelTypeGuildPublicThread, "plans"},
		{open, general, discord.ChannelTypeGuildPublicThread, "chat"},
		{private, general, discord.ChannelTypeGuildPrivateThread, "secret"},
	} {
		var ch discord.GuildThread
		if err := json.Unmarshal(fmt.Appendf(nil, `{"id":"%d","type":%d,"guild_id":"%d","parent_id":"%d","name":%q}`,
			th.id, th.typ, guild, th.parent, th.name), &ch); err != nil {
			e.t.Fatal(err)
		}
		c.AddChannel(ch)
	}
}

// name is a member's username in the tests.
func name(id snowflake.ID) string {
	s := id.String()
	return "member" + s[max(0, len(s)-2):]
}

// press is one interaction: what is there besides its data.
type press struct {
	user       snowflake.ID
	channel    string // JSON; "" for general
	perms, app discord.Permissions
	extra      string
}

// run sends an interaction of type typ and returns the responses.
func (e *env) run(typ int, data string, p press) []discordtest.Response {
	e.t.Helper()
	if p.channel == "" {
		p.channel = fmt.Sprintf(`{"id":"%d","type":0,"guild_id":"%d","name":"general"}`, general, guild)
	}
	if p.perms == 0 {
		p.perms = canPost
	}
	if p.app == 0 {
		p.app = canPost
	}
	payload := fmt.Sprintf(`{"type":%d,"id":"1","application_id":"2","token":"t%d","guild_id":"%d","channel":%s,
		"member":{"user":{"id":"%d","username":%q},"roles":[],"permissions":"%d"},"app_permissions":"%d","locale":"en-US","data":%s%s}`,
		typ, e.tokens.Add(1), guild, p.channel, p.user, name(p.user), p.perms, p.app, data, p.extra)
	ev, got := discordtest.Interaction(e.client, payload)
	e.host.OnEvent(ev)
	return got.All()
}

// written is a message of from in general as Discord sends it with the command.
func written(id, from snowflake.ID, content string, more map[string]any) map[string]any {
	msg := map[string]any{
		"id": id.String(), "channel_id": general.String(), "content": content, "type": 0, "timestamp": "2026-12-25T10:00:00Z",
		"author": map[string]any{"id": from.String(), "username": name(from)},
	}
	for k, v := range more {
		msg[k] = v
	}
	return msg
}

// quoteMsg is p picking Quote on msg.
func (e *env) quoteMsg(p press, msg map[string]any) []discordtest.Response {
	e.t.Helper()
	id := fmt.Sprint(msg["id"])
	data, err := json.Marshal(map[string]any{
		"type": 3, "id": "5", "name": CmdQuote, "target_id": id, "resolved": map[string]any{"messages": map[string]any{id: msg}},
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return e.run(2, string(data), p)
}

// quoted is user quoting message id of author; it must work. It gives the quote's ID.
func (e *env) quoted(user, id snowflake.ID) snowflake.ID {
	e.t.Helper()
	got := e.quoteMsg(press{user: user}, written(id, author, "hello", nil))
	wantPublicDefer(e.t, got)
	var quote snowflake.ID
	if err := e.pool.QueryRow(e.t.Context(), "SELECT quote_id FROM quotes WHERE message_id = $1 AND state = 'up'", int64(id)).Scan(&quote); err != nil {
		e.t.Fatalf("message %d not quoted: %v; follow-ups %q", id, err, e.told())
	}
	return quote
}

// button is user pressing customID on the message id in general.
func (e *env) button(user snowflake.ID, customID string, id snowflake.ID) []discordtest.Response {
	e.t.Helper()
	return e.run(3, fmt.Sprintf(`{"component_type":2,"custom_id":%q}`, customID),
		press{user: user, extra: fmt.Sprintf(`,"message":{"id":"%d","channel_id":"%d"}`, id, general)})
}

func removeID(message, by snowflake.ID) string {
	return "/quotes/remove/" + message.String() + "/" + author.String() + "/" + by.String()
}

// slash is user's /quotes.
func (e *env) slash(user snowflake.ID) discord.MessageCreate {
	e.t.Helper()
	return private1(e.t, e.run(2, `{"type":1,"id":"4","name":"quotes"}`, press{user: user}))
}

// private1 is the only response, a private message.
func private1(t *testing.T, got []discordtest.Response) discord.MessageCreate {
	t.Helper()
	if len(got) != 1 {
		t.Fatalf("responses %+v, want one", got)
	}
	mc, ok := got[0].Data.(discord.MessageCreate)
	if !ok || got[0].Type != discord.InteractionResponseTypeCreateMessage || !mc.Flags.Has(discord.MessageFlagEphemeral) {
		t.Fatalf("response %+v, want a private message", got[0])
	}
	return mc
}

func wantPublicDefer(t *testing.T, got []discordtest.Response) {
	t.Helper()
	if len(got) != 1 || got[0].Type != discord.InteractionResponseTypeDeferredCreateMessage {
		t.Fatalf("responses %+v, want a defer", got)
	}
	if mc, _ := got[0].Data.(discord.MessageCreate); mc.Flags.Has(discord.MessageFlagEphemeral) {
		t.Error("the quote is private")
	}
}

// labels are the texts of a message's buttons.
func labels(rows []discord.LayoutComponent) string {
	var out []string
	for _, r := range rows {
		row, _ := r.(discord.ActionRowComponent)
		for _, c := range row.Components {
			b, _ := c.(discord.ButtonComponent)
			out = append(out, b.Label)
		}
	}
	return strings.Join(out, ", ")
}

// told are the follow-ups after failed quotes.
func (e *env) told() []string {
	var out []string
	for _, c := range e.rest.Calls() {
		if c.Method == discordtest.MethodCreateFollowupMessage {
			if !c.Message.Flags.Has(discord.MessageFlagEphemeral) {
				e.t.Error("a follow-up in public")
			}
			out = append(out, c.Message.Content)
		}
	}
	return out
}

// settle runs the job until it waits for more than the next look at an original.
func (e *env) settle() {
	e.t.Helper()
	for range 1000 {
		wait, err := e.m.step(e.t.Context())
		if err != nil {
			e.t.Fatal(err)
		}
		if wait > checkEvery {
			return
		}
		e.clk.advance(wait)
	}
	e.t.Fatal("the job never waits")
}

// up reports whether the bot's message id is in the channel.
func (e *env) up(id snowflake.ID) bool {
	_, ok := e.rest.Message(id)
	return ok
}

// answers are the bot's answers still in the channel: the fake numbers them from 1.
func (e *env) answers() []snowflake.ID {
	var out []snowflake.ID
	for id := snowflake.ID(1); id < 50; id++ {
		if e.up(id) {
			out = append(out, id)
		}
	}
	return out
}

// rows are the quotes' states, by message and age: "900 up".
func (e *env) rows() string {
	e.t.Helper()
	var out []string
	rows, err := e.pool.Query(e.t.Context(), "SELECT message_id % 1000, state FROM quotes ORDER BY message_id, id")
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var state string
		if err := rows.Scan(&id, &state); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, strconv.FormatInt(id, 10)+" "+state)
	}
	if err := rows.Err(); err != nil {
		e.t.Fatal(err)
	}
	return strings.Join(out, ", ")
}

func (e *env) wantRows(want string) {
	e.t.Helper()
	if got := e.rows(); got != want {
		e.t.Errorf("rows %q, want %q", got, want)
	}
}

// wantUp checks which of the bot's answers are in the channel.
func (e *env) wantUp(want ...snowflake.ID) {
	e.t.Helper()
	if got := e.answers(); !slices.Equal(got, want) {
		e.t.Errorf("in the channel %v, want %v", got, want)
	}
}

func (e *env) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.pool.Exec(context.WithoutCancel(e.t.Context()), sql, args...); err != nil {
		e.t.Error(err)
	}
}

// delete is Discord deleting messages of general: the events, and the messages in the fake.
func (e *env) delete(ids ...snowflake.ID) {
	e.t.Helper()
	for _, id := range ids {
		e.rest.RemoveMessage(id)
	}
	if len(ids) == 1 {
		e.host.OnEvent(discordtest.GuildMessageDelete(e.client, guild, general, ids[0]))
		return
	}
	e.host.OnEvent(discordtest.BulkDelete(e.client, guild, general, ids...))
}

// file is the description and content of the last quote's picture.
func (e *env) file() (alt, content string) {
	e.t.Helper()
	edits := e.rest.Edits()
	if len(edits) == 0 || len(edits[len(edits)-1].Files) != 1 {
		e.t.Fatalf("edits %+v, want one with a file", edits)
	}
	f := edits[len(edits)-1].Files[0]
	var b bytes.Buffer
	if _, err := b.ReadFrom(f.Reader); err != nil {
		e.t.Fatal(err)
	}
	return f.Description, b.String()
}
