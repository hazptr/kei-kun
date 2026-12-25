package tags

import (
	"bytes"
	"context"
	"log/slog"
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
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/posthere/postheretest"
	"github.com/hazptr/kei-kun/internal/shadowlog/shadowlogtest"
	"github.com/hazptr/kei-kun/internal/testdb"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// IDs of the tests' server: its members, roles and channels.
const (
	ownerID   = snowflake.ID(1215000000000000010)
	staffID   = snowflake.ID(1215000000000000020) // has staffRole
	managerID = snowflake.ID(1215000000000000021) // has managerRole
	modID     = snowflake.ID(1215000000000000022) // has modRole: Manage Messages
	memberID  = snowflake.ID(1215000000000000023) // no roles
	uncached  = snowflake.ID(1215000000000000029) // not in the member cache
	staffRole = snowflake.ID(1215000000000000030)
	mgrRole   = snowflake.ID(1215000000000000031)
	modRole   = snowflake.ID(1215000000000000032)
	chanA     = snowflake.ID(1215000000000000050)
	chanB     = snowflake.ID(1215000000000000051)
	threadA   = snowflake.ID(1215000000000000052)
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

// settable is a settings source the test changes.
type settable struct{ p atomic.Pointer[Settings] }

func newSettable(s Settings) *settable {
	x := &settable{}
	x.p.Store(&s)
	return x
}

func (s *settable) Current() Settings { return *s.p.Load() }

func (s *settable) change(fn func(*Settings)) {
	c := *s.p.Load()
	fn(&c)
	s.p.Store(&c)
}

// testLocales is i18ntest.Fixed with command descriptions (none: English only).
type testLocales struct{ i18ntest.Fixed }

func (testLocales) Descriptions(core.Msg) map[discord.Locale]string { return nil }

// fakePeople names every ID "user <id>" and records the calls.
type fakePeople struct {
	mu    sync.Mutex
	calls [][]snowflake.ID
}

func (f *fakePeople) Resolve(_ context.Context, ids []snowflake.ID, _ map[snowflake.ID]people.Person) map[snowflake.ID]people.Person {
	f.mu.Lock()
	f.calls = append(f.calls, append([]snowflake.ID(nil), ids...))
	f.mu.Unlock()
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

// env is the module over a fresh database and faked Discord, its tags loaded, its settings
// live (shadow off) unless changed.
type env struct {
	t      *testing.T
	m      *Module
	pool   *pgxpool.Pool
	rest   *discordtest.Rest
	client *bot.Client
	set    *settable
	clk    *clock
	logs   *logBuf
	would  shadowlogtest.Log
	people *fakePeople
	// doc is the access document the host's gate reads (newCmdEnv).
	doc *accesstest.Doc
	// envelope renders the section's error envelopes; English when nil.
	envelope webapi.Printer
}

// envOpts change what newEnv builds.
type envOpts struct {
	printer *i18n.Printer // the locales' printer; English when nil
	noLoad  bool          // leave the index unloaded
	taken   func() []string
}

func newEnv(t *testing.T, opts ...envOpts) *env {
	t.Helper()
	var o envOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	if o.printer == nil {
		o.printer = i18ntest.Catalog(t).Printer()
	}
	pool := testdb.Pool(t)
	r := &discordtest.Rest{}
	c := discordtest.Client(r)
	g := discordtest.GuildID
	c.Caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: g, OwnerID: ownerID, Name: "server"}})
	c.Caches.AddRole(discord.Role{ID: g, GuildID: g})
	c.Caches.AddRole(discord.Role{ID: staffRole, GuildID: g, Position: 5})
	c.Caches.AddRole(discord.Role{ID: mgrRole, GuildID: g, Position: 3})
	c.Caches.AddRole(discord.Role{ID: modRole, GuildID: g, Position: 2, Permissions: discord.PermissionManageMessages})
	for id, roles := range map[snowflake.ID][]snowflake.ID{
		ownerID: nil, staffID: {staffRole}, managerID: {mgrRole}, modID: {modRole}, memberID: nil,
	} {
		c.Caches.AddMember(discord.Member{User: discord.User{ID: id, Username: "u" + id.String()[15:]}, GuildID: g, RoleIDs: roles})
	}
	e := &env{
		t: t, pool: pool, rest: r, client: c, clk: newClock(), logs: &logBuf{}, people: &fakePeople{},
		set: newSettable(Settings{Prefix: "!", Cooldown: 5 * time.Second}),
	}
	e.doc = accesstest.NewDoc(accesstest.Roles([]snowflake.ID{staffRole}, nil))
	e.m = New(Deps{
		Settings: e.set, Pool: pool, GuildID: g, REST: r, Caches: c.Caches,
		Access:  accesstest.Live(t, e.doc, accesstest.Declaring("tags", Capabilities(), nil)),
		Locales: testLocales{i18ntest.Fixed{Printer: o.printer}}, People: e.people, Would: &e.would, Now: e.clk.now,
		PostHere: postheretest.With(t, c, testLocales{i18ntest.Fixed{Printer: o.printer}}, nil, e.clk.now),
		Taken:    o.taken, TakenFix: core.FixSetting("other", "names"),
		Log: slog.New(slog.NewTextHandler(e.logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	if !o.noLoad {
		e.load()
	}
	return e
}

// load loads the index now.
func (e *env) load() {
	e.t.Helper()
	if err := e.m.index.load(e.t.Context()); err != nil {
		e.t.Fatal(err)
	}
}

// start runs the reply queue's workers until the test ends, then drains it.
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

// settle waits until the reply queue is empty and nothing runs.
func (e *env) settle() {
	e.t.Helper()
	select {
	case <-e.m.queue.Settled():
	case <-time.After(30 * time.Second):
		e.t.Fatal("reply queue never settled")
	}
}

// actor is user as the cores take them: the gates in front of them checked tags.manage.
func (e *env) actor(user snowflake.ID) Actor {
	return Actor{ID: user, Via: ViaCommand}
}

// managers is the access document whose tags.manage is Staff and mgrRole, the hand grant off:
// ADR 0016 §3's "a manager role set".
func managers() accesstest.Settings {
	doc := accesstest.Roles([]snowflake.ID{staffRole}, nil)
	doc.Grants = []accesstest.GrantRecord{{Capability: string(CapManage), Groups: []string{"staff"}, Roles: []snowflake.ID{mgrRole}}}
	return doc
}

// create makes a tag as staff, with aliases, and returns its ID.
func (e *env) create(name, content string, aliases ...string) int64 {
	e.t.Helper()
	return e.createWith(name, content, Options{}, aliases...)
}

// createWith is create with options o.
func (e *env) createWith(name, content string, o Options, aliases ...string) int64 {
	e.t.Helper()
	ctx := e.t.Context()
	p, refusal, err := e.m.PrepareCreate(ctx, e.actor(staffID), name, Body{Content: content}, o)
	if err != nil || refused(refusal) {
		e.t.Fatalf("PrepareCreate(%q) = %v, %q", name, err, refusal.English())
	}
	out, refusal, err := p.Run(ctx)
	if err != nil || refused(refusal) {
		e.t.Fatalf("create %q: %v, %q", name, err, refusal.English())
	}
	for _, a := range aliases {
		p, refusal, err := e.m.PrepareAlias(ctx, e.actor(staffID), out.ID, a)
		if err != nil || refused(refusal) {
			e.t.Fatalf("PrepareAlias(%q) = %v, %q", a, err, refusal.English())
		}
		if _, refusal, err := p.Run(ctx); err != nil || refused(refusal) {
			e.t.Fatalf("alias %q: %v, %q", a, err, refusal.English())
		}
	}
	e.m.Reload(ctx)
	return out.ID
}

// tag reads tag id from the database.
func (e *env) tag(id int64) (stored, bool) {
	e.t.Helper()
	var (
		t  stored
		ok bool
	)
	if err := db.Read(e.t.Context(), e.pool, func(q db.DBTX) error {
		var err error
		t, ok, err = getTag(e.t.Context(), q, discordtest.GuildID, id)
		return err
	}); err != nil {
		e.t.Fatal(err)
	}
	return t, ok
}

// version is the stored tag version.
func (e *env) version() int64 {
	e.t.Helper()
	var v int64
	if err := db.Read(e.t.Context(), e.pool, func(q db.DBTX) error {
		var err error
		v, err = version(e.t.Context(), q, discordtest.GuildID)
		return err
	}); err != nil {
		e.t.Fatal(err)
	}
	return v
}
