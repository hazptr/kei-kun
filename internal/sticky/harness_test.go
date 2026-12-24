package sticky

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/shadowlog/shadowlogtest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// IDs of the tests' server.
const (
	ownerID   = snowflake.ID(1215000000000000010)
	staffID   = snowflake.ID(1215000000000000020)
	memberID  = snowflake.ID(1215000000000000023)
	otherBot  = snowflake.ID(1215000000000000024)
	botRole   = snowflake.ID(1215000000000000030) // the bot's: every permission it needs
	chanA     = snowflake.ID(1215000000000000050)
	chanB     = snowflake.ID(1215000000000000051) // an announcement channel, above chanA
	voice     = snowflake.ID(1215000000000000052)
	hidden    = snowflake.ID(1215000000000000053) // only the bot and Administrators see it
	forbidden = snowflake.ID(1215000000000000054) // the bot may not send there
	unknown   = snowflake.ID(1215000000000000059) // not in the cache
)

// clock is the tests' settable clock.
type clock struct{ ns atomic.Int64 }

func (c *clock) now() time.Time { return time.Unix(0, c.ns.Load()).UTC() }

// fakePeople names every ID "user <id>".
type fakePeople struct{}

func (fakePeople) Resolve(_ context.Context, ids []snowflake.ID, _ map[snowflake.ID]people.Person) map[snowflake.ID]people.Person {
	out := make(map[snowflake.ID]people.Person, len(ids))
	for _, id := range ids {
		out[id] = people.Person{ID: id, Name: "user " + id.String()}
	}
	return out
}

// logBuf is a log handler's output, safe for concurrent writes.
type logBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// errLost is a call whose answer never came.
var errLost = fmt.Errorf("connection reset: %w", context.DeadlineExceeded)

// lossyREST is Discord with calls whose answer can be lost, or that fail once.
type lossyREST struct {
	*discordtest.Rest
	mu       sync.Mutex
	loseNext bool             // the next post lands and its answer is lost
	fail     map[string]error // the next call of the method fails with it, once
	onPost   func(id snowflake.ID)
}

func (l *lossyREST) take(method string) (lose bool, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	err = l.fail[method]
	delete(l.fail, method)
	if method == discordtest.MethodCreateMessage {
		lose, l.loseNext = l.loseNext, false
	}
	return lose, err
}

func (l *lossyREST) CreateMessage(ch snowflake.ID, mc discord.MessageCreate, opts ...rest.RequestOpt) (*discord.Message, error) {
	lose, err := l.take(discordtest.MethodCreateMessage)
	if err != nil {
		return nil, err
	}
	m, err := l.Rest.CreateMessage(ch, mc, opts...)
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	hook := l.onPost
	l.mu.Unlock()
	if hook != nil {
		hook(m.ID)
	}
	if lose {
		return nil, errLost
	}
	return m, nil
}

func (l *lossyREST) UpdateMessage(ch, id snowflake.ID, mu discord.MessageUpdate, opts ...rest.RequestOpt) (*discord.Message, error) {
	if _, err := l.take(discordtest.MethodUpdateMessage); err != nil {
		return nil, err
	}
	if _, ok := l.Message(id); !ok {
		return nil, discordtest.ErrUnknownMessage
	}
	return l.Rest.UpdateMessage(ch, id, mu, opts...)
}

func (l *lossyREST) DeleteMessage(ch, id snowflake.ID, opts ...rest.RequestOpt) error {
	if _, err := l.take(discordtest.MethodDeleteMessage); err != nil {
		return err
	}
	if _, ok := l.Message(id); !ok {
		return discordtest.ErrUnknownMessage
	}
	return l.Rest.DeleteMessage(ch, id, opts...)
}

func (l *lossyREST) GetMessages(ch, around, before, after snowflake.ID, limit int, opts ...rest.RequestOpt) ([]discord.Message, error) {
	if _, err := l.take(discordtest.MethodGetMessages); err != nil {
		return nil, err
	}
	return l.Rest.GetMessages(ch, around, before, after, limit, opts...)
}

// failNext makes the next call of method fail with err.
func (l *lossyREST) failNext(method string, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fail == nil {
		l.fail = map[string]error{}
	}
	l.fail[method] = err
}

// env is the module over a fresh database and faked Discord, its (empty) stickies loaded.
type env struct {
	t      *testing.T
	m      *Module
	pool   *pgxpool.Pool
	rest   *lossyREST
	client *bot.Client
	clk    *clock
	logs   *logBuf
	would  shadowlogtest.Log
	seq    snowflake.ID // the next message's place within its millisecond
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, pool: testdb.Pool(t), rest: &lossyREST{Rest: &discordtest.Rest{}}, clk: &clock{}, logs: &logBuf{}}
	e.clk.ns.Store(time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC).UnixNano())
	e.client = discordtest.Client(e.rest.Rest)
	seedCaches(t, e.client)
	e.start(false)
	return e
}

// build makes the module, with nothing of it loaded or running.
func (e *env) build() {
	e.t.Helper()
	e.m = New(Deps{
		Pool: e.pool, GuildID: discordtest.GuildID, REST: e.rest, Caches: e.client.Caches, Self: e.client,
		Locales: i18ntest.Fixed{Printer: i18ntest.Catalog(e.t).Printer()}, People: fakePeople{}, Would: &e.would, Now: e.clk.now,
		Log: slog.New(slog.NewTextHandler(e.logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
}

// start runs a new module over the env, as a restart does, its queue's workers until the test ends.
func (e *env) start(shadow bool) {
	e.t.Helper()
	e.build()
	m := e.m
	if shadow {
		m.EnterShadow()
	}
	if err := m.load(e.t.Context()); err != nil {
		e.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(e.t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = m.queue.Job().Run(ctx)
	}()
	e.t.Cleanup(func() {
		cancel()
		if err := m.Drain(context.WithoutCancel(e.t.Context())); err != nil {
			e.t.Error(err)
		}
		<-done
	})
}

func seedCaches(tb testing.TB, c *bot.Client) {
	tb.Helper()
	g := discordtest.GuildID
	c.Caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: g, OwnerID: ownerID, Name: "server"}})
	c.Caches.AddRole(discord.Role{ID: g, GuildID: g, Permissions: discord.PermissionViewChannel})
	c.Caches.AddRole(discord.Role{ID: botRole, GuildID: g, Position: 5, Permissions: Permissions})
	for id, roles := range map[snowflake.ID][]snowflake.ID{ownerID: nil, staffID: nil, memberID: nil, discordtest.SelfID: {botRole}} {
		c.Caches.AddMember(discord.Member{User: discord.User{ID: id, Username: "u"}, GuildID: g, RoleIDs: roles})
	}
	addChannel[discord.GuildTextChannel](tb, c, chanA, discord.ChannelTypeGuildText, `"position":2`)
	addChannel[discord.GuildNewsChannel](tb, c, chanB, discord.ChannelTypeGuildNews, `"position":1`)
	addChannel[discord.GuildVoiceChannel](tb, c, voice, discord.ChannelTypeGuildVoice, `"position":3`)
	overwrite := `"position":4,"permission_overwrites":[{"id":"%d","type":0,"allow":"0","deny":"%d"},{"id":"%d","type":0,"allow":"%d","deny":"%d"}]`
	addChannel[discord.GuildTextChannel](tb, c, hidden, discord.ChannelTypeGuildText,
		fmt.Sprintf(overwrite, g, discord.PermissionViewChannel, botRole, discord.PermissionViewChannel, 0))
	addChannel[discord.GuildTextChannel](tb, c, forbidden, discord.ChannelTypeGuildText,
		fmt.Sprintf(overwrite, g, 0, botRole, 0, discord.PermissionSendMessages))
}

// addChannel caches a channel named "c<last digits of id>" with the further JSON members extra.
func addChannel[C discord.GuildChannel](tb testing.TB, c *bot.Client, id snowflake.ID, typ discord.ChannelType, extra string) {
	tb.Helper()
	var ch C
	if err := json.Unmarshal(fmt.Appendf(nil, `{"id":"%d","type":%d,"guild_id":"%d","name":"c%s",%s}`,
		id, typ, discordtest.GuildID, id.String()[17:], extra), &ch); err != nil {
		tb.Fatal(err)
	}
	c.Caches.AddChannel(ch)
}

// nextID is a message ID of now, after every one before it.
func (e *env) nextID() snowflake.ID {
	e.seq++
	return snowflake.New(e.clk.now()) + e.seq
}

// advance moves the clock by d.
func (e *env) advance(d time.Duration) { e.clk.ns.Add(int64(d)) }

// say is a message in ch by author, held by Discord; heard: the bot is online.
func (e *env) say(ch, author snowflake.ID, heard bool) snowflake.ID {
	e.t.Helper()
	m := discord.Message{ID: e.nextID(), ChannelID: ch, Content: "hi", Author: discord.User{ID: author, Bot: author != memberID}}
	e.rest.SetMessage(m)
	if heard {
		if err := e.m.onMessage(e.t.Context(), discordtest.GuildMessage(e.client, m)); err != nil {
			e.t.Fatal(err)
		}
	}
	return m.ID
}

// remove is a moderator's delete of the message id in ch; heard: the bot is online.
func (e *env) remove(ch, id snowflake.ID, heard bool) {
	e.t.Helper()
	e.rest.RemoveMessage(id)
	if heard {
		if err := e.m.onDelete(e.t.Context(), discordtest.GuildMessageDelete(e.client, discordtest.GuildID, ch, id)); err != nil {
			e.t.Fatal(err)
		}
	}
}

// tick runs the job once and waits for the queued items.
func (e *env) tick() {
	e.t.Helper()
	e.seq += 10
	e.rest.SetNextMessageID(e.nextID())
	e.seq += 100 // the IDs this tick's posts take
	if err := e.m.tick(e.t.Context()); err != nil {
		e.t.Fatal(err)
	}
	select {
	case <-e.m.queue.Settled():
	case <-time.After(30 * time.Second):
		e.t.Fatal("queue never settled")
	}
}

// after moves the clock by d and ticks.
func (e *env) after(d time.Duration) {
	e.t.Helper()
	e.advance(d)
	e.tick()
}

// add creates in for ch as staff.
func (e *env) add(ch snowflake.ID, in Input) {
	e.t.Helper()
	if err := e.m.create(e.t.Context(), staffID, ch, &in, nil); err != nil {
		e.t.Fatalf("create: %v", err)
	}
}

// edit replaces ch's sticky by in.
func (e *env) edit(ch snowflake.ID, in Input) {
	e.t.Helper()
	f, bad := clean(&in)
	if len(bad) > 0 {
		e.t.Fatal(bad)
	}
	if err := e.m.update(e.t.Context(), staffID, ch, e.row(ch).updatedAt, func(*fields) fields { return f }); err != nil {
		e.t.Fatalf("edit: %v", err)
	}
}

// del deletes ch's sticky.
func (e *env) del(ch snowflake.ID) {
	e.t.Helper()
	if err := e.m.remove(e.t.Context(), ch); err != nil {
		e.t.Fatalf("delete: %v", err)
	}
}

// rows are the stored stickies.
func (e *env) rows() []stored {
	e.t.Helper()
	var out []stored
	if err := db.Read(e.t.Context(), e.pool, func(q db.DBTX) error {
		var err error
		out, err = allStickies(e.t.Context(), q, discordtest.GuildID)
		return err
	}); err != nil {
		e.t.Fatal(err)
	}
	return out
}

// row is ch's stored sticky.
func (e *env) row(ch snowflake.ID) stored {
	e.t.Helper()
	rows := e.rows()
	i := slices.IndexFunc(rows, func(s stored) bool { return s.channel == ch })
	if i < 0 {
		e.t.Fatalf("no row for %d", ch)
	}
	return rows[i]
}

// copies are the bot's messages in ch, oldest first.
func (e *env) copies(ch snowflake.ID) []discord.Message {
	e.t.Helper()
	msgs, err := e.rest.Rest.GetMessages(ch, 0, 0, 0, 1000)
	if err != nil {
		e.t.Fatal(err)
	}
	msgs = slices.DeleteFunc(msgs, func(m discord.Message) bool { return m.Author.ID != discordtest.SelfID })
	slices.Reverse(msgs)
	return msgs
}

// wantOne fails the test unless exactly one copy is in ch, showing title, recorded in the row
// with nothing open, and returns its ID.
func (e *env) wantOne(what string, ch snowflake.ID, title string) snowflake.ID {
	e.t.Helper()
	c := e.copies(ch)
	if len(c) != 1 || len(c[0].Embeds) != 1 || c[0].Embeds[0].Title != title {
		e.t.Fatalf("%s: copies %+v, want one titled %q", what, c, title)
	}
	if p := e.row(ch).posted; p.message != c[0].ID || p.old != 0 || p.after != 0 {
		e.t.Fatalf("%s: row %+v, want copy %d alone", what, p, c[0].ID)
	}
	return c[0].ID
}

// calls runs fn and returns the Discord calls it made.
func (e *env) calls(fn func()) []string {
	from := len(e.rest.Methods())
	fn()
	return e.rest.Methods()[from:]
}
