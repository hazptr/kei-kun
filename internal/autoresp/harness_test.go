package autoresp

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
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/access/accesstest"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/imagetext"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/shadowlog/shadowlogtest"
	"github.com/hazptr/kei-kun/internal/tagtext"
	"github.com/hazptr/kei-kun/internal/testdb"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// IDs of the tests' server: its members, roles and channels.
const (
	ownerID    = snowflake.ID(1215000000000000010)
	staffID    = snowflake.ID(1215000000000000020) // has staffRole
	modID      = snowflake.ID(1215000000000000022) // has modRole: Manage Messages
	memberID   = snowflake.ID(1215000000000000023) // no roles
	staffRole  = snowflake.ID(1215000000000000030)
	modRole    = snowflake.ID(1215000000000000032)
	exemptRole = snowflake.ID(1215000000000000033) // in autoresp.exempt
	category   = snowflake.ID(1215000000000000049)
	chanA      = snowflake.ID(1215000000000000050) // under category
	chanB      = snowflake.ID(1215000000000000051)
	threadA    = snowflake.ID(1215000000000000052) // a thread in chanA
	hidden     = snowflake.ID(1215000000000000053) // only roles with Administrator see it
	unknown    = snowflake.ID(1215000000000000059) // not in the cache
)

// The extension repositories of the tests' index.
const (
	repoA = "https://a.example.org/index.json"
	repoB = "https://b.example.org/index.json"
)

// clock is the tests' settable clock.
type clock struct{ ns atomic.Int64 }

func newClock() *clock {
	c := &clock{}
	c.ns.Store(time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC).UnixNano())
	return c
}

func (c *clock) now() time.Time          { return time.Unix(0, c.ns.Load()).UTC() }
func (c *clock) advance(d time.Duration) { c.ns.Add(int64(d)) }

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

// fakeReader is the image reader: each image reads as lines. Its step hands a wanted image's text over
// at once, or keeps it for release while hold is set.
type fakeReader struct {
	state imagetext.State
	lines []imagetext.Line
	err   error
	hold  bool

	taken    int    // images wanted
	answered []bool // what the takers said of each text
	held     []func()
	read     [][]byte
}

func (f *fakeReader) State() imagetext.State { return f.state }

// step is the image reader's step after t's, of a message with an image.
func (f *fakeReader) step(ctx context.Context, t imagetext.Taker, msg *core.Message) {
	if f.state != imagetext.StateRunning || msg.Claimed != "" {
		return
	}
	take := t.TakeImage(msg)
	if take == nil {
		return
	}
	f.taken++
	run := func() {
		if f.err == nil {
			f.answered = append(f.answered, take(ctx, imagetext.Text{Lines: f.lines}))
		}
	}
	if f.hold {
		f.held = append(f.held, run)
	} else {
		run()
	}
}

func (f *fakeReader) release() {
	for _, run := range f.held {
		run()
	}
	f.held = nil
}

func (f *fakeReader) Read(_ context.Context, img []byte) (imagetext.Text, error) {
	f.read = append(f.read, img)
	return imagetext.Text{Lines: f.lines}, f.err
}

// says makes every image read as lines.
func (f *fakeReader) says(lines ...string) {
	f.lines = make([]imagetext.Line, len(lines))
	for i, l := range lines {
		f.lines[i] = imagetext.Line{Text: l, Confidence: 0.9}
	}
}

// env is the module over a fresh database and faked Discord, its (empty) rules loaded.
type env struct {
	t      *testing.T
	m      *Module
	pool   *pgxpool.Pool
	rest   *discordtest.Rest
	client *bot.Client
	clk    *clock
	logs   *logBuf
	would  shadowlogtest.Log
	images *fakeReader // running
	issues *extissues.Service
	index  *extindex.Service // repoA and repoB, no NSFW
	tags   *fakeTags         // ready, none
	// envelope renders the section's error envelopes; English when nil.
	envelope webapi.Printer
}

func newEnv(t *testing.T) *env {
	t.Helper()
	return newEnvWith(t, i18ntest.Catalog(t).Printer())
}

// newEnvWith is newEnv with the locales' printer p.
func newEnvWith(t *testing.T, p *i18n.Printer) *env {
	t.Helper()
	e := &env{
		t: t, pool: testdb.Pool(t), rest: &discordtest.Rest{}, clk: newClock(), logs: &logBuf{},
		images: &fakeReader{state: imagetext.StateRunning}, issues: extissues.New(),
		tags: &fakeTags{state: tagtext.StateReady},
	}
	repos := extindex.DefaultSettings()
	repos.Content = extindex.ContentHideNSFW
	repos.Repositories = []extindex.Repository{{URL: repoA, Link: extindex.LinkNone}, {URL: repoB, Link: extindex.LinkNone}}
	e.index = extindex.New(core.Fixed(repos), nil, e.pool, discordtest.GuildID, nil, e.clk.now, slog.New(slog.DiscardHandler))
	e.client = discordtest.Client(e.rest)
	seedCaches(t, e.client)
	doc := accesstest.NewDoc(accesstest.InScope([]snowflake.ID{staffRole}, ScopeExempt, exemptRole))
	// The exemption's editor, which internal/access declares in the bot.
	editor := accesstest.Declaring("access", []core.Capability{{ID: "access.manage", Label: msgCapManage(), Help: msgCapManageHelp()}}, nil)
	e.m = New(Deps{
		Pool: e.pool, GuildID: discordtest.GuildID, REST: e.rest, Caches: e.client.Caches,
		Access:  accesstest.Live(t, doc, accesstest.Declaring(Name, Capabilities(), Scopes()), editor),
		Locales: i18ntest.Fixed{Printer: p}, People: fakePeople{}, Images: e.images, Issues: e.issues, Index: e.index, Tags: e.tags, Would: &e.would, Now: e.clk.now,
		Log: slog.New(slog.NewTextHandler(e.logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	if err := e.m.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	return e
}

func seedCaches(tb testing.TB, c *bot.Client) {
	tb.Helper()
	g := discordtest.GuildID
	c.Caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: g, OwnerID: ownerID, Name: "server"}})
	c.Caches.AddRole(discord.Role{ID: g, GuildID: g, Permissions: discord.PermissionViewChannel})
	c.Caches.AddRole(discord.Role{ID: staffRole, GuildID: g, Position: 5})
	c.Caches.AddRole(discord.Role{ID: modRole, GuildID: g, Position: 2, Permissions: discord.PermissionManageMessages})
	c.Caches.AddRole(discord.Role{ID: exemptRole, GuildID: g, Position: 1})
	for id, roles := range map[snowflake.ID][]snowflake.ID{ownerID: nil, staffID: {staffRole}, modID: {modRole}, memberID: nil} {
		c.Caches.AddMember(discord.Member{User: discord.User{ID: id, Username: "u" + id.String()[15:]}, GuildID: g, RoleIDs: roles})
	}
	addChannel[discord.GuildCategoryChannel](tb, c, category, discord.ChannelTypeGuildCategory, `"position":0`)
	addChannel[discord.GuildTextChannel](tb, c, chanA, discord.ChannelTypeGuildText, fmt.Sprintf(`"position":2,"parent_id":"%d"`, category))
	addChannel[discord.GuildTextChannel](tb, c, chanB, discord.ChannelTypeGuildText, `"position":1`)
	addChannel[discord.GuildThread](tb, c, threadA, discord.ChannelTypeGuildPublicThread, fmt.Sprintf(`"parent_id":"%d"`, chanA))
	addChannel[discord.GuildTextChannel](tb, c, hidden, discord.ChannelTypeGuildText,
		fmt.Sprintf(`"position":3,"permission_overwrites":[{"id":"%d","type":0,"allow":"0","deny":"%d"}]`, g, discord.PermissionViewChannel))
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

// start runs the response queue's workers until the test ends, then drains it.
func (e *env) start() {
	ctx, cancel := context.WithCancel(e.t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = e.m.queue.Job().Run(ctx)
	}()
	e.t.Cleanup(func() {
		cancel()
		if err := e.m.Drain(context.WithoutCancel(e.t.Context())); err != nil {
			e.t.Error(err)
		}
		<-done
	})
}

// settle waits until the response queue is empty and nothing runs.
func (e *env) settle() {
	e.t.Helper()
	select {
	case <-e.m.queue.Settled():
	case <-time.After(30 * time.Second):
		e.t.Fatal("response queue never settled")
	}
}

// input is an enabled rule "name": a message containing pattern is answered with response, no
// cooldown.
func input(name, pattern, response string) RuleInput {
	return RuleInput{
		Name: name, MatchType: MatchContains, Pattern: pattern, Response: response, Cooldown: "0s", Enabled: true,
	}
}

// add creates in as staff and returns its ID.
func (e *env) add(in RuleInput) int64 {
	e.t.Helper()
	id, err := e.m.create(e.t.Context(), staffID, &in)
	if err != nil {
		e.t.Fatalf("create %q: %v", in.Name, err)
	}
	return id
}

// rule reads rule id from the database.
func (e *env) rule(id int64) (stored, bool) {
	e.t.Helper()
	var (
		r  stored
		ok bool
	)
	if err := db.Read(e.t.Context(), e.pool, func(q db.DBTX) error {
		var err error
		r, ok, err = getRule(e.t.Context(), q, discordtest.GuildID, id)
		return err
	}); err != nil {
		e.t.Fatal(err)
	}
	return r, ok
}

// base is rule id's version.
func (e *env) base(id int64) time.Time {
	e.t.Helper()
	r, ok := e.rule(id)
	if !ok {
		e.t.Fatalf("no rule %d", id)
	}
	return r.UpdatedAt
}

// active are the names of the rules in use, in match order.
func (e *env) active() []string {
	rules := e.m.rules.Load().rules
	out := make([]string, 0, len(rules))
	for _, r := range rules {
		out = append(out, r.name)
	}
	return out
}

// wantActive fails the test unless the rules in use are names, in match order.
func (e *env) wantActive(when string, names ...string) {
	e.t.Helper()
	if got := e.active(); !slices.Equal(got, names) {
		e.t.Errorf("%s: active rules %q, want %q", when, got, names)
	}
}
