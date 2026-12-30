package updates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/clocktest"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extindex/extindextest"
	"github.com/hazptr/kei-kun/internal/extstatus"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/logtest"
	"github.com/hazptr/kei-kun/internal/people/peopletest"
	"github.com/hazptr/kei-kun/internal/settings/settingstest"
	"github.com/hazptr/kei-kun/internal/testdb"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// IDs of the tests' server.
const (
	ownerID = snowflake.ID(1215000000000000010)
	staffID = snowflake.ID(1215000000000000020)
	otherID = snowflake.ID(1215000000000000021)
	botRole = snowflake.ID(1215000000000000030) // the bot's: every permission it needs
	news    = snowflake.ID(1215000000000000050) // an announcement channel, the settings'
	text    = snowflake.ID(1215000000000000051)
	mute    = snowflake.ID(1215000000000000052) // the bot may not send there
	blind   = snowflake.ID(1215000000000000053) // the bot may not read the history there
	unknown = snowflake.ID(1215000000000000059) // not in the cache
)

// The extension repositories, and three extensions of theirs.
const (
	repoA = "https://a.example.org/index.json"
	repoB = "https://b.example.org/index.json"
	alpha = "app.example.en.alpha"
	beta  = "app.example.en.beta"
	gamma = "app.example.en.gamma"
)

// errLost is a call whose answer never came.
var errLost = fmt.Errorf("connection reset: %w", context.DeadlineExceeded)

// fate is what happens to a call: it fails with err and isn't done; it is done and its answer lost; or the bot
// crashes before it, or right after.
type fate struct {
	err                     error
	lost                    bool
	crashBefore, crashAfter bool
	// during runs while the call is under way: Discord has done it, the bot doesn't know yet.
	during func()
}

// fateREST is Discord with calls that have a fate.
type fateREST struct {
	*discordtest.Rest
	mu    sync.Mutex
	fates map[string][]fate // of the next calls, by method
}

// next gives the next call of method the fate f, after those it has.
func (r *fateREST) next(method string, f fate) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fates == nil {
		r.fates = map[string][]fate{}
	}
	r.fates[method] = append(r.fates[method], f)
}

func call[T any](r *fateREST, method string, do func() (T, error)) (T, error) {
	r.mu.Lock()
	var f fate
	if fs := r.fates[method]; len(fs) > 0 {
		f, r.fates[method] = fs[0], fs[1:]
	}
	r.mu.Unlock()
	var none T
	if f.crashBefore {
		runtime.Goexit()
	}
	if f.err != nil {
		if f.during != nil {
			f.during()
		}
		return none, f.err
	}
	v, err := do()
	if f.crashAfter {
		runtime.Goexit()
	}
	if f.during != nil {
		f.during()
	}
	if err == nil && f.lost {
		return none, errLost
	}
	return v, err
}

func (r *fateREST) CreateMessage(ch snowflake.ID, mc discord.MessageCreate, opts ...rest.RequestOpt) (*discord.Message, error) {
	return call(r, discordtest.MethodCreateMessage, func() (*discord.Message, error) { return r.Rest.CreateMessage(ch, mc, opts...) })
}

func (r *fateREST) UpdateMessage(ch, id snowflake.ID, mu discord.MessageUpdate, opts ...rest.RequestOpt) (*discord.Message, error) {
	return call(r, discordtest.MethodUpdateMessage, func() (*discord.Message, error) {
		if _, ok := r.Message(id); !ok {
			return nil, discordtest.ErrUnknownMessage
		}
		return r.Rest.UpdateMessage(ch, id, mu, opts...)
	})
}

func (r *fateREST) CrosspostMessage(ch, id snowflake.ID, opts ...rest.RequestOpt) (*discord.Message, error) {
	return call(r, discordtest.MethodCrosspostMessage, func() (*discord.Message, error) { return r.Rest.CrosspostMessage(ch, id, opts...) })
}

func (r *fateREST) DeleteMessage(ch, id snowflake.ID, opts ...rest.RequestOpt) error {
	_, err := call(r, discordtest.MethodDeleteMessage, func() (struct{}, error) {
		if _, ok := r.Message(id); !ok {
			return struct{}{}, discordtest.ErrUnknownMessage
		}
		return struct{}{}, r.Rest.DeleteMessage(ch, id, opts...)
	})
	return err
}

func (r *fateREST) GetMessage(ch, id snowflake.ID, opts ...rest.RequestOpt) (*discord.Message, error) {
	return call(r, discordtest.MethodGetMessage, func() (*discord.Message, error) { return r.Rest.GetMessage(ch, id, opts...) })
}

func (r *fateREST) GetMessages(ch, around, before, after snowflake.ID, limit int, opts ...rest.RequestOpt) ([]discord.Message, error) {
	return call(r, discordtest.MethodGetMessages, func() ([]discord.Message, error) {
		return r.Rest.GetMessages(ch, around, before, after, limit, opts...)
	})
}

// env is the module over a fresh database, an index of its own and faked Discord.
type env struct {
	t      *testing.T
	m      *Module
	pool   *pgxpool.Pool
	rest   *fateREST
	client *bot.Client
	status *extstatus.Service
	hints  bool // support hints are given
	set    *settingstest.Live[Settings]
	index  *extindex.Service
	clk    *clocktest.Clock
	logs   *logtest.Buffer
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{
		t: t, pool: testdb.Pool(t), rest: &fateREST{Rest: &discordtest.Rest{}}, hints: true, set: settingstest.NewLive(Settings{Channel: news}),
		clk: clocktest.New(time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)), logs: &logtest.Buffer{},
	}
	e.client = discordtest.Client(e.rest.Rest)
	seedCaches(t, e.client)
	repos := extindex.DefaultSettings()
	repos.Repositories = []extindex.Repository{{URL: repoA}, {URL: repoB}}
	e.index = extindex.New(core.Fixed(repos), nil, e.pool, discordtest.GuildID, nil, e.clk.Now, slog.New(slog.DiscardHandler))
	extindextest.Feeds(t, e.pool, discordtest.GuildID, repoA, repoB)
	e.list(repoA, "1.4.1", alpha, beta, gamma)
	e.restart()
	e.advance(0)
	return e
}

// restart is the module after a crash or a stop: over the same database and Discord.
func (e *env) restart() {
	e.status = extstatus.New()
	e.status.Report(func() bool { return e.hints })
	e.m = New(Deps{
		Settings: e.set, Pool: e.pool, GuildID: discordtest.GuildID, REST: e.rest, NoRetry: e.rest, Index: e.index,
		Caches: e.client.Caches, Self: e.client, Status: e.status, Locales: i18ntest.Fixed{Printer: i18ntest.Catalog(e.t).Printer()},
		People: &peopletest.Names{}, Now: e.clk.Now, Log: slog.New(slog.NewTextHandler(e.logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
}

// list has url list pkgs, named after their last part, at version.
func (e *env) list(url, version string, pkgs ...string) {
	e.t.Helper()
	out := make([]extindex.Package, len(pkgs))
	for i, pkg := range pkgs {
		name := pkg[strings.LastIndexByte(pkg, '.')+1:]
		name = strings.ToUpper(name[:1]) + name[1:]
		out[i] = extindex.Package{
			Pkg: pkg, Name: name, Code: 1, Version: version, Langs: []string{"en"}, Content: extindex.ContentSafe,
			Sources: []extindex.Source{{ID: 1, Name: name + " Scans", Lang: "en"}},
		}
	}
	extindextest.Store(e.t, e.pool, discordtest.GuildID, url, e.clk.Now(), nil, out...)
}

func seedCaches(tb testing.TB, c *bot.Client) {
	tb.Helper()
	g := discordtest.GuildID
	c.Caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: g, OwnerID: ownerID, Name: "server"}})
	c.Caches.AddRole(discord.Role{ID: g, GuildID: g, Permissions: discord.PermissionViewChannel | discord.PermissionSendMessages})
	c.Caches.AddRole(discord.Role{ID: botRole, GuildID: g, Position: 5, Permissions: Permissions})
	for id, roles := range map[snowflake.ID][]snowflake.ID{ownerID: nil, staffID: nil, otherID: nil, discordtest.SelfID: {botRole}} {
		c.Caches.AddMember(discord.Member{User: discord.User{ID: id, Username: "u"}, GuildID: g, RoleIDs: roles})
	}
	addChannel[discord.GuildNewsChannel](tb, c, news, discord.ChannelTypeGuildNews, 0)
	addChannel[discord.GuildTextChannel](tb, c, text, discord.ChannelTypeGuildText, 0)
	addChannel[discord.GuildTextChannel](tb, c, mute, discord.ChannelTypeGuildText, discord.PermissionSendMessages)
	addChannel[discord.GuildTextChannel](tb, c, blind, discord.ChannelTypeGuildText, discord.PermissionReadMessageHistory)
}

// addChannel caches a channel named "c<last digits of id>" where the bot lacks denied.
func addChannel[C discord.GuildChannel](tb testing.TB, c *bot.Client, id snowflake.ID, typ discord.ChannelType, denied discord.Permissions) {
	tb.Helper()
	var ch C
	if err := json.Unmarshal(fmt.Appendf(nil,
		`{"id":"%d","type":%d,"guild_id":"%d","name":"c%s","permission_overwrites":[{"id":"%d","type":0,"allow":"0","deny":"%d"}]}`,
		id, typ, discordtest.GuildID, id.String()[17:], botRole, denied), &ch); err != nil {
		tb.Fatal(err)
	}
	c.Caches.AddChannel(ch)
}

// advance moves the clock by d; the messages from then on get IDs of that time.
func (e *env) advance(d time.Duration) {
	e.clk.Advance(d)
	e.rest.SetNextMessageID(snowflake.New(e.clk.Now()) + 1000)
}

// input is an update titled title about pkgs.
func input(title string, pkgs ...string) Input {
	in := Input{Title: title, Text: "Search is broken.", Extensions: pkgs, Names: []string{}, Publish: true}
	if len(pkgs) > 0 {
		in.Short = "Use the site."
	}
	return in
}

// must gives v, or ends the test on err.
func must[T any](e *env, v T, err error) T {
	e.t.Helper()
	if err != nil {
		e.t.Fatal(err)
	}
	return v
}

// draft writes in as a draft.
func (e *env) draft(in Input) update {
	e.t.Helper()
	u, _, err := e.m.write(e.t.Context(), uuid.New(), staffID, &in)
	return must(e, u, err)
}

// post posts u as it is stored.
func (e *env) post(u update) update {
	e.t.Helper()
	got, _, err := e.m.put(e.t.Context(), u.id, u.updatedAt)
	return must(e, got, err)
}

// up writes in and posts it, a second later.
func (e *env) up(in Input) update {
	e.t.Helper()
	u := e.draft(in)
	e.advance(time.Second)
	u = e.post(u)
	if u.status() != StatusUp || u.outdated("Updated") {
		e.t.Fatalf("posted: %+v", u)
	}
	return u
}

// edit changes u to say in.
func (e *env) edit(u update, in Input) update {
	e.t.Helper()
	got, _, err := e.m.rewrite(e.t.Context(), u.id, otherID, u.updatedAt, &in)
	return must(e, got, err)
}

func (e *env) end(u update) update {
	e.t.Helper()
	got, _, err := e.m.finish(e.t.Context(), u.id, otherID, time.Time{})
	return must(e, got, err)
}

// again is u as stored now.
func (e *env) again(u update) update {
	e.t.Helper()
	got, err := load(e.t.Context(), e.pool, discordtest.GuildID, u.id)
	return must(e, got, err)
}

// check runs the job once, and gives how long it waits then.
func (e *env) check() time.Duration {
	e.t.Helper()
	wait, err := e.m.check(e.t.Context())
	return must(e, wait, err)
}

// crash runs do, which the bot doesn't survive, and starts it again.
func (e *env) crash(do func()) {
	e.t.Helper()
	survived := make(chan bool, 1)
	go func() {
		did := false
		defer func() { survived <- did }()
		do()
		did = true
	}()
	if <-survived {
		e.t.Fatal("no crash")
	}
	e.restart()
}

// posted are the bot's messages in ch, oldest first.
func (e *env) posted(ch snowflake.ID) []discord.Message {
	e.t.Helper()
	msgs, err := e.rest.Rest.GetMessages(ch, 0, 0, 0, 1000)
	must(e, msgs, err)
	msgs = slices.DeleteFunc(msgs, func(m discord.Message) bool { return m.Author.ID != discordtest.SelfID })
	slices.Reverse(msgs)
	return msgs
}

// wantPosts fails the test unless the bot's messages in ch are of the updates us, each saying what its row does
// and confirmed there.
func (e *env) wantPosts(ch snowflake.ID, us ...update) {
	e.t.Helper()
	got := e.posted(ch)
	if len(got) != len(us) {
		e.t.Fatalf("%d posts, want %d: %q", len(got), len(us), contents(got))
	}
	for i := range us {
		u := e.again(us[i])
		at := slices.IndexFunc(got, func(m discord.Message) bool { return m.ID == u.post.message })
		if at < 0 {
			e.t.Fatalf("%q has no post: %s", u.title, u.status())
		}
		if want := u.body("Updated"); got[at].Content != want || u.outdated("Updated") {
			e.t.Errorf("post %q, want %q; stored as sent %q", got[at].Content, want, u.post.sent)
		}
	}
}

func contents(msgs []discord.Message) []string {
	out := make([]string, len(msgs))
	for i := range msgs {
		out[i] = msgs[i].Content
	}
	return out
}

// published reports whether message was sent to following servers.
func (e *env) published(message snowflake.ID) bool {
	m, _ := e.rest.Message(message)
	return m.Flags.Has(discord.MessageFlagCrossposted)
}

// calls runs fn and returns the Discord calls it made.
func (e *env) calls(fn func()) []string {
	from := len(e.rest.Methods())
	fn()
	return e.rest.Methods()[from:]
}

func (e *env) wantStatus(u update, want Status) update {
	e.t.Helper()
	u = e.again(u)
	if u.status() != want {
		e.t.Fatalf("%q is %s, want %s", u.title, u.status(), want)
	}
	return u
}

// wantRefused fails the test unless err refuses with exactly texts.
func wantRefused(t *testing.T, err error, texts ...string) {
	t.Helper()
	bad, _ := errors.AsType[webapi.Refusals](err)
	got := make([]string, len(bad))
	for i, r := range bad {
		got[i] = r.Msg.English()
		if r.Field != "" {
			got[i] = r.Field + ": " + got[i]
		}
	}
	if !slices.Equal(got, texts) {
		t.Errorf("refused with %q (%v), want %q", got, err, texts)
	}
}

// forbidden is what Discord answers for want of permissions, down what it does in an outage.
func forbidden() error {
	return discordtest.RESTError(http.StatusForbidden, rest.JSONErrorCodeLackPermissionsToPerformAction)
}

func down() error { return discordtest.RESTError(http.StatusBadGateway, 0) }
