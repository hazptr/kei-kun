package starboard

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/clocktest"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/logtest"
	"github.com/hazptr/kei-kun/internal/settings/settingstest"
	"github.com/hazptr/kei-kun/internal/shadowlog/shadowlogtest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// The tests' server.
const (
	ownerID   = snowflake.ID(1215000000000000010)
	artist    = snowflake.ID(1215000000000000020) // who writes the messages
	fan       = snowflake.ID(1215000000000000100) // the first of many members
	staffRole = snowflake.ID(1215000000000000030)
	botRole   = snowflake.ID(1215000000000000031)
	board     = snowflake.ID(1215000000000000050)
	general   = snowflake.ID(1215000000000000051)
	staffRoom = snowflake.ID(1215000000000000052) // only staffRole sees it
	adults    = snowflake.ID(1215000000000000053) // age-restricted
	forum     = snowflake.ID(1215000000000000054)
	voice     = snowflake.ID(1215000000000000055)
	spoilers  = snowflake.ID(1215000000000000056) // a Spoiler Channel
	deaf      = snowflake.ID(1215000000000000057) // the bot can't read its history
	unseen    = snowflake.ID(1215000000000000058) // hidden from the bot
	thread    = snowflake.ID(1215000000000000060) // in general
	forumPost = snowflake.ID(1215000000000000061) // in forum
	private   = snowflake.ID(1215000000000000062) // in general
	staffTalk = snowflake.ID(1215000000000000063) // in staffRoom
	uncached  = snowflake.ID(1215000000000000099)
	fans      = 60
)

var starEmoji = discord.PartialEmoji{Name: new(star)} //nolint:gochecknoglobals // a fixture, never written

// errLost is a call whose answer never came.
var errLost = fmt.Errorf("connection reset: %w", context.DeadlineExceeded)

// lossyREST is Discord with a post whose answer is lost, and calls that fail once.
type lossyREST struct {
	*discordtest.Rest
	mu       sync.Mutex
	loseNext bool // the next post lands and its answer is lost
	loseCopy bool // the next emoji lands and its answer is lost
	// refuseCopy is the name of an emoji Discord always fails to make.
	refuseCopy string
	fail       map[string]error
	down       bool              // every post fails and doesn't land
	behind     bool              // the next list of messages misses the last
	during     map[string]func() // runs once, when the call is made
	edits      rest.Channels     // takes the edits; nil: the fake
	now        func() time.Time  // of Discord's IDs
	seq        snowflake.ID
	posting    sync.Mutex         // one post at a time, for its ID
	gone       snowflake.ID       // a deleted channel
	landed     func(snowflake.ID) // runs when a post was made, before its answer
	reacted    func()             // runs before each list of who reacted, unlocked
	editing    sync.Mutex         // one edit at a time through edits: disgo's limiter reads a bucket for its log unlocked
}

func (l *lossyREST) take(method string) (lose bool, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if fn := l.during[method]; fn != nil {
		delete(l.during, method)
		fn()
	}
	err = l.fail[method]
	delete(l.fail, method)
	if method == discordtest.MethodCreateMessage && l.down {
		return false, discordtest.RESTError(http.StatusBadGateway, 0)
	}
	if method == discordtest.MethodCreateMessage {
		lose, l.loseNext = l.loseNext, false
	}
	return lose, err
}

func (l *lossyREST) failNext(method string, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fail == nil {
		l.fail = map[string]error{}
	}
	l.fail[method] = err
}

func (l *lossyREST) CreateMessage(ch snowflake.ID, mc discord.MessageCreate, opts ...rest.RequestOpt) (*discord.Message, error) {
	lose, err := l.take(discordtest.MethodCreateMessage)
	if err != nil {
		return nil, err
	}
	l.posting.Lock()
	l.seq++
	l.SetNextMessageID(snowflake.New(l.now()) + 1<<20 + l.seq) // apart from env.message's
	m, err := l.Rest.CreateMessage(ch, mc, opts...)
	l.posting.Unlock()
	if lose {
		return nil, errLost
	}
	if l.landed != nil && err == nil {
		l.landed(m.ID)
	}
	return m, err
}

func (l *lossyREST) CreateApplicationEmoji(app snowflake.ID, ec discord.EmojiCreate, opts ...rest.RequestOpt) (*discord.Emoji, error) {
	if _, err := l.take(discordtest.MethodCreateApplicationEmoji); err != nil {
		return nil, err
	}
	if ec.Name == l.refuseCopy {
		return nil, discordtest.RESTError(http.StatusInternalServerError, 0)
	}
	e, err := l.Rest.CreateApplicationEmoji(app, ec, opts...)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.loseCopy {
		l.loseCopy = false
		return nil, errLost
	}
	return e, err
}

func (l *lossyREST) DeleteApplicationEmoji(app, id snowflake.ID, opts ...rest.RequestOpt) error {
	if _, err := l.take(discordtest.MethodDeleteApplicationEmoji); err != nil {
		return err
	}
	return l.Rest.DeleteApplicationEmoji(app, id, opts...)
}

func (l *lossyREST) UpdateMessage(ch, id snowflake.ID, mu discord.MessageUpdate, opts ...rest.RequestOpt) (*discord.Message, error) {
	if _, err := l.take(discordtest.MethodUpdateMessage); err != nil {
		return nil, err
	}
	if l.edits != nil {
		l.editing.Lock()
		defer l.editing.Unlock()
		return l.edits.UpdateMessage(ch, id, mu, opts...)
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
		if err := l.Rest.DeleteMessage(ch, id, opts...); err != nil { // recorded
			return err
		}
		return discordtest.ErrUnknownMessage
	}
	return l.Rest.DeleteMessage(ch, id, opts...)
}

func (l *lossyREST) GetMessage(ch, id snowflake.ID, opts ...rest.RequestOpt) (*discord.Message, error) {
	if _, err := l.take(discordtest.MethodGetMessage); err != nil {
		return nil, err
	}
	return l.Rest.GetMessage(ch, id, opts...)
}

func (l *lossyREST) GetMessages(ch, around, before, after snowflake.ID, limit int, opts ...rest.RequestOpt) ([]discord.Message, error) {
	if _, err := l.take(discordtest.MethodGetMessages); err != nil {
		return nil, err
	}
	if ch == uncached || ch == l.gone {
		return nil, discordtest.ErrUnknownChannel
	}
	msgs, err := l.Rest.GetMessages(ch, around, before, after, limit, opts...)
	if l.behind && len(msgs) > 0 {
		l.behind, msgs = false, msgs[1:]
	}
	return msgs, err
}

func (l *lossyREST) GetReactions(ch, id snowflake.ID, emoji string, typ discord.MessageReactionType, after, limit int,
	opts ...rest.RequestOpt,
) ([]discord.User, error) {
	if l.reacted != nil {
		l.reacted()
	}
	if _, err := l.take(discordtest.MethodGetReactions); err != nil {
		return nil, err
	}
	return l.Rest.GetReactions(ch, id, emoji, typ, after, limit, opts...)
}

// listed says whether the member list was read.
type listed struct{ no atomic.Bool }

func (l *listed) MembersListed() bool { return !l.no.Load() }

// link is the gateway's connection.
type link struct{ down atomic.Bool }

func (l *link) Status() gateway.Status {
	if l.down.Load() {
		return gateway.StatusResuming
	}
	return gateway.StatusReady
}

// quoteFake says which messages of the bot's are quotes, and of what.
type quoteFake struct {
	mu    sync.Mutex
	of    map[snowflake.ID]snowflake.ID
	err   error // of the next one asked for
	asked int
}

func (q *quoteFake) OriginalOf(_ context.Context, message snowflake.ID) (snowflake.ID, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.asked++
	err := q.err
	q.err = nil
	return q.of[message], err
}

// env is the module over a fresh database and a faked Discord. 3 stars are needed.
type env struct {
	t      *testing.T
	m      *Module
	pool   *pgxpool.Pool
	rest   *lossyREST
	cdn    cdnFake
	quotes quoteFake
	client *bot.Client
	clk    *clocktest.Clock
	set    *settingstest.Live[Settings]
	listed listed
	link   link
	logs   logtest.Log
	would  shadowlogtest.Log
	seq    snowflake.ID
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{
		t: t, pool: testdb.Pool(t), rest: &lossyREST{Rest: &discordtest.Rest{}},
		clk: clocktest.New(time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)),
		set: settingstest.NewLive(Settings{Channel: board, Needed: 3}),
	}
	e.rest.now = e.clk.Now
	e.client = discordtest.Client(e.rest.Rest)
	seed(t, e.client.Caches, e.clk.Now())
	e.start(false)
	return e
}

// start runs a new module over the env, as a restart does.
func (e *env) start(shadow bool) {
	e.t.Helper()
	m := New(Deps{
		Settings: e.set, Pool: e.pool, GuildID: discordtest.GuildID, AppID: discordtest.SelfID, REST: e.rest, Fetch: &e.cdn, Caches: e.client.Caches, Members: &e.listed, Gateway: &e.link, Self: e.client,
		Locales: i18ntest.Fixed{Printer: i18ntest.Catalog(e.t).Printer()}, QuoteOf: e.quotes.OriginalOf, Would: &e.would, Now: e.clk.Now, Log: slog.New(&e.logs),
	})
	if shadow {
		m.EnterShadow()
	}
	e.m = m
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

// seed caches the server: its owner, the artist and the fans, all of them members for a year.
func seed(tb testing.TB, c cache.Caches, now time.Time) {
	tb.Helper()
	g := discordtest.GuildID
	c.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: g, OwnerID: ownerID, Name: "server"}, MemberCount: fans + 3})
	base := discord.PermissionViewChannel | discord.PermissionReadMessageHistory | discord.PermissionConnect
	c.AddRole(discord.Role{ID: g, GuildID: g, Permissions: base})
	c.AddRole(discord.Role{ID: staffRole, GuildID: g})
	c.AddRole(discord.Role{ID: botRole, GuildID: g, Permissions: Permissions, Tags: &discord.RoleTag{BotID: new(discordtest.SelfID)}})
	joined := now.AddDate(-1, 0, 0)
	add := func(id snowflake.ID, name string, roles ...snowflake.ID) {
		c.AddMember(discord.Member{User: discord.User{ID: id, Username: name}, GuildID: g, RoleIDs: roles, JoinedAt: &joined})
	}
	add(ownerID, "owner")
	add(artist, "mira")
	add(discordtest.SelfID, "kei-kun", botRole)
	for i := range fans {
		add(fan+snowflake.ID(i), fmt.Sprintf("fan%d", i))
	}
	addChannel[discord.GuildTextChannel](tb, c, board, 0, "best-of", "")
	addChannel[discord.GuildTextChannel](tb, c, general, 0, "general", "")
	addChannel[discord.GuildTextChannel](tb, c, staffRoom, 0, "moderators", overwrites(
		overwriteJSON(g, 0, discord.PermissionViewChannel), overwriteJSON(staffRole, discord.PermissionViewChannel, 0),
		overwriteJSON(botRole, discord.PermissionViewChannel, 0)))
	addChannel[discord.GuildTextChannel](tb, c, adults, 0, "adults", `,"nsfw":true`)
	addChannel[discord.GuildForumChannel](tb, c, forum, 15, "ideas", "")
	addChannel[discord.GuildVoiceChannel](tb, c, voice, 2, "lounge", "")
	addChannel[discord.GuildTextChannel](tb, c, spoilers, 0, "endings", fmt.Sprintf(`,"flags":%d`, discord.ChannelFlagSpoiler))
	addChannel[discord.GuildTextChannel](tb, c, deaf, 0, "deaf", overwrites(overwriteJSON(botRole, 0, discord.PermissionReadMessageHistory)))
	addChannel[discord.GuildTextChannel](tb, c, unseen, 0, "unseen", fmt.Sprintf(`,"flags":%d`, discord.ChannelFlagObfuscated))
	parent := `,"parent_id":"%d"`
	addChannel[discord.GuildThread](tb, c, thread, 11, "a-thread", fmt.Sprintf(parent, general))
	addChannel[discord.GuildThread](tb, c, forumPost, 11, "an-idea", fmt.Sprintf(parent, forum))
	addChannel[discord.GuildThread](tb, c, private, 12, "private", fmt.Sprintf(parent, general))
	addChannel[discord.GuildThread](tb, c, staffTalk, 11, "staff-talk", fmt.Sprintf(parent, staffRoom))
}

func overwriteJSON(role snowflake.ID, allow, deny discord.Permissions) string {
	return fmt.Sprintf(`{"id":"%d","type":0,"allow":"%d","deny":"%d"}`, role, allow, deny)
}

func overwrites(list ...string) string {
	out := `,"permission_overwrites":[`
	for i, o := range list {
		if i > 0 {
			out += ","
		}
		out += o
	}
	return out + "]"
}

// channel is a channel of the tests' server with the further JSON members extra, each after a comma.
func channel[C discord.GuildChannel](tb testing.TB, id snowflake.ID, typ int, name, extra string) C {
	tb.Helper()
	var ch C
	if err := json.Unmarshal(fmt.Appendf(nil, `{"id":"%d","type":%d,"guild_id":"%d","name":%q%s}`, id, typ, discordtest.GuildID, name, extra), &ch); err != nil {
		tb.Fatal(err)
	}
	return ch
}

func addChannel[C discord.GuildChannel](tb testing.TB, c cache.Caches, id snowflake.ID, typ int, name, extra string) {
	tb.Helper()
	c.AddChannel(channel[C](tb, id, typ, name, extra))
}

// message is a message of the artist in ch, sent now and held by Discord.
func (e *env) message(ch snowflake.ID, change func(*discord.Message)) discord.Message {
	e.t.Helper()
	return e.messageAt(ch, e.clk.Now(), change)
}

func (e *env) messageAt(ch snowflake.ID, at time.Time, change func(*discord.Message)) discord.Message {
	e.t.Helper()
	e.seq++
	m := discord.Message{ID: snowflake.New(at) + e.seq, ChannelID: ch, Content: "Finished at last", Author: discord.User{ID: artist, Username: "mira"}}
	if change != nil {
		change(&m)
	}
	e.rest.SetMessage(m)
	return m
}

func users(first snowflake.ID, n int) []discord.User {
	out := make([]discord.User, n)
	for i := range out {
		out[i] = discord.User{ID: first + snowflake.ID(i), Username: fmt.Sprintf("fan%d", i)}
	}
	return out
}

// stars gives m the stars of the first n fans, the last of them as an event.
func (e *env) stars(m *discord.Message, n int) {
	e.t.Helper()
	e.starsBy(m, users(fan, n)...)
}

func (e *env) starsBy(m *discord.Message, by ...discord.User) {
	e.t.Helper()
	e.rest.SetReactions(m.ID, star, discord.MessageReactionTypeNormal, by...)
	e.add(m)
}

// add is the event of a star on m by a fan.
func (e *env) add(m *discord.Message) {
	e.t.Helper()
	ev := discordtest.ReactionAdd(e.client, discordtest.GuildID, m.ChannelID, m.ID, discord.Member{User: discord.User{ID: fan}}, starEmoji)
	if err := e.m.onAdd(e.t.Context(), ev); err != nil {
		e.t.Fatal(err)
	}
}

// after moves the clock by d, runs the job and waits for the looks and deletions, for as long as they wake it.
func (e *env) after(d time.Duration) {
	e.t.Helper()
	e.clk.Advance(d)
	for woken := true; woken; {
		if _, err := e.m.step(e.t.Context()); err != nil {
			e.t.Fatal(err)
		}
		select {
		case <-e.m.queue.Settled():
		case <-time.After(30 * time.Second):
			e.t.Fatal("queue never settled")
		}
		select {
		case <-e.m.woken:
		default:
			woken = false
		}
	}
}

// posts are the bot's messages in the starboard, as Discord has them.
func (e *env) posts() []discord.Message {
	e.t.Helper()
	msgs, err := e.rest.Rest.GetMessages(board, 0, 0, 0, 1000)
	if err != nil {
		e.t.Fatal(err)
	}
	return msgs
}

// row is m's stored row.
func (e *env) row(m *discord.Message) (row, bool) {
	e.t.Helper()
	r, ok, err := e.m.db.get(e.t.Context(), m.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	return r, ok
}

// head is the first line of a post.
func head(tb testing.TB, m *discord.Message) string {
	tb.Helper()
	box, ok := m.Components[0].(discord.ContainerComponent)
	if !ok {
		tb.Fatalf("no container: %+v", m.Components)
	}
	section, ok := box.Components[0].(discord.SectionComponent)
	if !ok {
		tb.Fatalf("no section: %+v", box.Components)
	}
	text, ok := section.Components[0].(discord.TextDisplayComponent)
	if !ok {
		tb.Fatalf("no text: %+v", section.Components)
	}
	return text.Content
}

// calls are the Discord calls fn made.
func (e *env) calls(fn func()) []string {
	from := len(e.rest.Methods())
	fn()
	return e.rest.Methods()[from:]
}

// queries are the statements fn ran on the pool.
func (e *env) queries(fn func()) int64 {
	before := e.pool.Stat().AcquireCount()
	fn()
	return e.pool.Stat().AcquireCount() - before
}
