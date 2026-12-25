package welcome

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/gwext"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/shadowlog"
	"github.com/hazptr/kei-kun/internal/shadowlog/shadowlogtest"
	"github.com/hazptr/kei-kun/internal/tagtext"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// IDs of the tests' server.
const (
	newcomer  = snowflake.ID(1215000000000000023)
	botRole   = snowflake.ID(1215000000000000030) // the bot's: every permission it needs
	hall      = snowflake.ID(1215000000000000050)
	forbidden = snowflake.ID(1215000000000000051) // the bot may not send there
	noEmbeds  = snowflake.ID(1215000000000000052) // the bot may not embed there
	deleted   = snowflake.ID(1215000000000000059)
)

const (
	plainTag = "plain"
	embedTag = "hello"
	noPing   = "quiet"
	blankTag = "blank"
)

// fakeTags is the tags' source: plainTag mentions its caller, embedTag has an embed too, noPing has the
// name alone, blankTag nothing.
type fakeTags struct {
	mu    sync.Mutex
	state tagtext.State
	names []string // a tag's ID is its place, from 1
}

var _ tagtext.Source = (*fakeTags)(nil)

func (f *fakeTags) State() tagtext.State {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state
}

func (f *fakeTags) Named(name string) (tagtext.Tag, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := slices.Index(f.names, name)
	if f.state != tagtext.StateReady || i < 0 {
		return tagtext.Tag{}, false
	}
	return tagtext.Tag{ID: int64(i) + 1, Name: name}, true
}

func (f *fakeTags) Answer(id int64, c tagtext.Caller) (tagtext.Answer, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.state != tagtext.StateReady || id < 1 || id > int64(len(f.names)) {
		return tagtext.Answer{}, false
	}
	switch f.names[id-1] {
	case embedTag:
		return tagtext.Answer{
			Content: "Hi " + c.Mention, Mentions: true,
			Embed: &discord.Embed{Description: c.Name + " in " + c.Channel, Footer: &discord.EmbedFooter{Text: c.Name, IconURL: c.Avatar}},
		}, true
	case blankTag:
		return tagtext.Answer{Content: " "}, true
	case noPing:
		return tagtext.Answer{Content: "Hi " + c.Name}, true
	}
	return tagtext.Answer{Content: "Hi " + c.Mention + " " + c.Name, Mentions: true}, true
}

func (f *fakeTags) Tag(int64) (tagtext.Tag, bool) { return tagtext.Tag{}, false }

func (f *fakeTags) Tags() []tagtext.Tag { return nil }

func (f *fakeTags) MayUse(webapi.Viewer, int64) bool { return false }

// change sets the state and the tags' names.
func (f *fakeTags) change(state tagtext.State, names ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.state, f.names = state, names
}

// settable is a settings source the test changes.
type settable struct{ p atomic.Pointer[Settings] }

func (s *settable) Current() Settings { return *s.p.Load() }

func (s *settable) set(v Settings) { s.p.Store(&v) }

// clock is the tests' settable clock.
type clock struct{ ns atomic.Int64 }

func (c *clock) now() time.Time { return time.Unix(0, c.ns.Load()).UTC() }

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

// listener is the module on a host without its queue's worker, which the test runs.
type listener struct{ m *Module }

func (l listener) Name() string                 { return Name }
func (l listener) Listen(s *core.Subscriptions) { l.m.Listen(s) }

// env is the module on a host over faked Discord, its queue's worker not running until work.
type env struct {
	t      *testing.T
	m      *Module
	h      *host.Host
	rest   *discordtest.Rest
	client *bot.Client
	set    *settable
	tags   *fakeTags
	clk    *clock
	logs   *logBuf
	would  shadowlogtest.Log
}

func newEnv(t *testing.T, shadow bool) *env {
	t.Helper()
	e := &env{t: t, rest: &discordtest.Rest{}, set: &settable{}, tags: &fakeTags{}, clk: &clock{}, logs: &logBuf{}}
	e.clk.ns.Store(time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC).UnixNano())
	e.set.set(Settings{Channel: hall, Tag: plainTag})
	e.tags.change(tagtext.StateReady, plainTag, embedTag, noPing, blankTag)
	e.client = discordtest.Client(e.rest)
	seedCaches(t, e.client)
	log := slog.New(slog.NewTextHandler(e.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	e.m = New(Deps{
		Settings: e.set, GuildID: discordtest.GuildID, REST: e.rest, Caches: e.client.Caches, Self: e.client, Tags: e.tags,
		Would: &e.would, Now: e.clk.now, Log: log,
	})
	if shadow {
		e.m.EnterShadow()
	}
	e.h = host.New(host.Config{
		Locales: i18ntest.Fixed{Printer: i18ntest.Catalog(t).Printer()}, GuildID: discordtest.GuildID, Intents: gateway.IntentGuildMembers, Inline: true,
	}, log)
	if err := e.h.Register(listener{e.m}); err != nil {
		t.Fatal(err)
	}
	if err := e.h.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := e.h.Shutdown(context.WithoutCancel(t.Context())); err != nil {
			t.Error(err)
		}
	})
	return e
}

func seedCaches(tb testing.TB, c *bot.Client) {
	tb.Helper()
	g := discordtest.GuildID
	c.Caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: g, Name: "server"}})
	c.Caches.AddRole(discord.Role{ID: g, GuildID: g})
	c.Caches.AddRole(discord.Role{ID: botRole, GuildID: g, Position: 5, Permissions: Permissions})
	c.Caches.AddMember(discord.Member{User: discord.User{ID: discordtest.SelfID, Bot: true}, GuildID: g, RoleIDs: []snowflake.ID{botRole}})
	for id, deny := range map[snowflake.ID]discord.Permissions{
		hall: 0, forbidden: discord.PermissionSendMessages, noEmbeds: discord.PermissionEmbedLinks,
	} {
		var ch discord.GuildTextChannel
		if err := json.Unmarshal(fmt.Appendf(nil,
			`{"id":"%d","type":0,"guild_id":"%d","name":"c","permission_overwrites":[{"id":"%d","type":0,"allow":"0","deny":"%d"}]}`,
			id, g, botRole, deny), &ch); err != nil {
			tb.Fatal(err)
		}
		c.Caches.AddChannel(ch)
	}
}

// member is a member called name.
func member(id snowflake.ID, name string) discord.Member {
	avatar := "0123456789abcdef"
	return discord.Member{User: discord.User{ID: id, Username: "someone", Avatar: &avatar}, Nick: &name, GuildID: discordtest.GuildID}
}

// join is m joining, cached as the client does before its listeners.
func (e *env) join(m discord.Member) {
	e.t.Helper()
	m.GuildID = discordtest.GuildID
	e.client.Caches.AddMember(m)
	e.h.OnEvent(discordtest.MemberJoin(e.client, discordtest.GuildID, m))
}

// work does the queued items.
func (e *env) work() {
	e.t.Helper()
	ctx, cancel := context.WithCancel(e.t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = e.m.queue.Job().Run(ctx)
	}()
	select {
	case <-e.m.queue.Settled():
	case <-time.After(30 * time.Second):
		e.t.Error("queue never settled")
	}
	cancel()
	<-done
}

// one is the only message posted.
func (e *env) one() discord.MessageCreate {
	e.t.Helper()
	calls := e.rest.Calls()
	if len(calls) != 1 || calls[0].Method != discordtest.MethodCreateMessage || calls[0].ChannelID != e.set.Current().Channel {
		e.t.Fatalf("calls %+v, want one post in the channel", calls)
	}
	return *calls[0].Message
}

// TestHandlersNeverCallDiscord is the seam test of ADR 0014 §2: every event the module subscribes to
// is handled without a REST call; the queue posts afterwards.
func TestHandlersNeverCallDiscord(t *testing.T) {
	t.Parallel()
	e := newEnv(t, false)
	pending, there := member(newcomer+1, "b"), member(newcomer+1, "b")
	pending.Pending = true
	for _, m := range []discord.Member{member(newcomer, "a"), there} {
		e.client.Caches.AddMember(m)
	}
	g := discordtest.GuildID
	evs := []bot.Event{
		discordtest.MemberJoin(e.client, g, member(newcomer, "a")),
		discordtest.MemberJoin(e.client, g, pending),
		discordtest.MemberUpdate(e.client, g, discord.Member{}, there), // old member not cached
		discordtest.MemberUpdate(e.client, g, pending, there),
		discordtest.MemberUpdate(e.client, g, there, there),
	}
	// A new subscription fails here until this test sends it.
	subs := &core.Subscriptions{}
	e.m.Listen(subs)
	subscribed, sent := map[reflect.Type]bool{}, map[reflect.Type]bool{}
	for _, sub := range subs.List() {
		subscribed[sub.Event] = true
	}
	for _, ev := range evs {
		sent[reflect.TypeOf(ev)] = true
	}
	if !maps.Equal(subscribed, sent) {
		t.Fatalf("subscribed to %v, the test sends %v", subscribed, sent)
	}

	done := e.rest.Forbid(t)
	for _, ev := range evs {
		e.h.OnEvent(ev)
	}
	done()
	if n := len(e.rest.Calls()); n != 0 {
		t.Fatalf("%d REST calls before the queue ran", n)
	}
	e.work()
	var pinged []snowflake.ID
	for _, c := range e.rest.Calls() {
		pinged = append(pinged, c.Message.AllowedMentions.Users...)
	}
	if want := []snowflake.ID{newcomer, newcomer + 1}; !slices.Equal(pinged, want) {
		t.Errorf("welcomed %v, want the join and the member who accepted: %v", pinged, want)
	}
}

// TestMentions: a welcome may ping the new member alone, whatever their name says, and only when the
// tag mentions them.
func TestMentions(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"Ann", "<@1215000000000000099>", "@everyone", "<@&1215000000000000030>", "discord.gg/abcdef"} {
		for tag, want := range map[string][]snowflake.ID{plainTag: {newcomer}, embedTag: {newcomer}, noPing: nil} {
			t.Run(tag+" "+name, func(t *testing.T) {
				t.Parallel()
				e := newEnv(t, false)
				e.set.set(Settings{Channel: hall, Tag: tag})
				e.join(member(newcomer, name))
				e.work()
				m := e.one()
				am := m.AllowedMentions
				if am == nil || len(am.Parse) != 0 || len(am.Roles) != 0 || am.RepliedUser || !slices.Equal(am.Users, want) {
					t.Errorf("allowed mentions %+v, want users %v alone", am, want)
				}
				if m.Flags.Has(discord.MessageFlagSuppressNotifications) {
					t.Error("posted silently")
				}
				if strings.HasPrefix(name, "discord.gg") && strings.Contains(m.Content, name) {
					t.Errorf("the invite in the name still links: %q", m.Content)
				}
			})
		}
	}
}

// TestEmbed: the tag is filled for the member as they are when it is sent.
func TestEmbed(t *testing.T) {
	t.Parallel()
	e := newEnv(t, false)
	e.set.set(Settings{Channel: hall, Tag: embedTag})
	e.join(member(newcomer, "Ann"))
	e.client.Caches.AddMember(member(newcomer, "Bea"))
	e.work()
	m := e.one()
	if want := "Hi " + discord.UserMention(newcomer); m.Content != want || len(m.Embeds) != 1 {
		t.Fatalf("posted %+v, want %q and an embed", m, want)
	}
	em := m.Embeds[0]
	if em.Description != "Bea in "+discord.ChannelMention(hall) || em.Footer.Text != "Bea" || !strings.HasPrefix(em.Footer.IconURL, "https://") {
		t.Errorf("embed %+v, footer %+v", em, em.Footer)
	}
}

// TestNotPosted: nothing is sent where nothing can be, or for a member who left before.
func TestNotPosted(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		before  func(e *env) // the join
		between func(e *env) // the join and the send
		problem string
	}{
		{name: "gone before the send", between: func(e *env) { e.client.Caches.RemoveMember(discordtest.GuildID, newcomer) }},
		{
			name: "tags off", before: func(e *env) { e.tags.change(tagtext.StateOff) }, problem: "Tags off",
		},
		{
			name: "no such tag", before: func(e *env) { e.set.set(Settings{Channel: hall, Tag: "gone"}) }, problem: "No tag: gone",
		},
		{
			name: "tag deleted before the send", between: func(e *env) { e.tags.change(tagtext.StateReady, embedTag) }, problem: "No tag: plain",
		},
		{
			name: "no tag", before: func(e *env) { e.set.set(Settings{Channel: hall}) }, problem: "No tag",
		},
		{
			name: "empty tag", before: func(e *env) { e.set.set(Settings{Channel: hall, Tag: blankTag}) }, problem: "Tag empty: blank",
		},
		{
			name: "back before accepting the rules", between: func(e *env) {
				m := member(newcomer, "Ann")
				m.Pending = true
				e.client.Caches.AddMember(m)
			},
		},
		{
			name: "no channel", before: func(e *env) { e.set.set(Settings{Tag: plainTag}) }, problem: "No channel",
		},
		{
			name: "channel deleted", before: func(e *env) { e.set.set(Settings{Channel: deleted, Tag: plainTag}) }, problem: "Channel deleted",
		},
		{
			name: "may not send", before: func(e *env) { e.set.set(Settings{Channel: forbidden, Tag: plainTag}) },
			problem: "channel 1215000000000000051: Missing: Send Messages.",
		},
		{
			name: "may not embed", before: func(e *env) { e.set.set(Settings{Channel: noEmbeds, Tag: embedTag}) },
			problem: "channel 1215000000000000052: Missing: Embed Links.",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, false)
			if tt.before != nil {
				tt.before(e)
			}
			e.join(member(newcomer, "Ann"))
			if tt.between != nil {
				tt.between(e)
			}
			e.work()
			if calls := e.rest.Calls(); len(calls) != 0 {
				t.Errorf("calls %+v, want none", calls)
			}
			h := e.m.Health(t.Context())
			if got := healthtest.Problems(&h); got != tt.problem {
				t.Errorf("health %q, want %q", got, tt.problem)
			}
			// What wasn't sent isn't counted: the member is welcomed once it works.
			e.set.set(Settings{Channel: hall, Tag: plainTag})
			e.tags.change(tagtext.StateReady, plainTag)
			e.join(member(newcomer, "Ann"))
			e.work()
			e.one()
		})
	}
}

// TestNoEmbedNeeded: a tag without an embed needs no Embed Links.
func TestNoEmbedNeeded(t *testing.T) {
	t.Parallel()
	e := newEnv(t, false)
	e.set.set(Settings{Channel: noEmbeds, Tag: plainTag})
	e.join(member(newcomer, "Ann"))
	e.work()
	e.one()
}

// TestShadow: Shadow keeps who would have been welcomed where with which tag, and sends nothing.
func TestShadow(t *testing.T) {
	t.Parallel()
	e := newEnv(t, true)
	e.join(member(newcomer, "Ann"))
	e.join(member(newcomer, "Ann")) // back at once
	e.work()
	e.would.Want(t, shadowlog.Entry{
		Kind: shadowlog.KindWelcome, Channel: hall, Users: []snowflake.ID{newcomer}, Detail: shadowlog.Detail{Name: plainTag},
	})
	if calls := e.rest.Calls(); len(calls) != 0 {
		t.Errorf("calls %+v, want none", calls)
	}
	if logs := e.logs.String(); !strings.Contains(logs, "would welcome") || strings.Contains(logs, "Ann") {
		t.Errorf("log %s", logs)
	}
}

// TestHealth is the module's health: what is posted and skipped, the queue and each problem.
func TestHealth(t *testing.T) {
	t.Parallel()
	cases := make([]healthtest.Case, 0, 8)
	add := func(name string, e *env) {
		cases = append(cases, healthtest.Case{Name: name, Health: e.m.Health(t.Context())})
	}
	e := newEnv(t, false)
	for i := range maxRecent + 2 {
		e.join(member(newcomer+snowflake.ID(i), "Ann"))
	}
	e.work()
	add("ten posted, two skipped", e)
	for _, tt := range []struct {
		name string
		s    Settings
	}{
		{"nothing set", Settings{}},
		{"channel deleted", Settings{Channel: deleted, Tag: plainTag}},
		{"no permission", Settings{Channel: forbidden, Tag: plainTag}},
		{"unknown tag", Settings{Channel: hall, Tag: "welcom"}},
		{"empty tag", Settings{Channel: hall, Tag: blankTag}},
	} {
		one := newEnv(t, false)
		one.set.set(tt.s)
		add(tt.name, one)
	}
	e = newEnv(t, false)
	e.tags.change(tagtext.StateOff)
	add("tags off", e)
	e.tags.change(tagtext.StateLoading)
	add("tags loading", e)
	e = newEnv(t, false)
	e.rest.Fail(discordtest.MethodCreateMessage, refusal())
	e.join(member(newcomer, "Ann"))
	e.work()
	add("refused", e)
	healthtest.Golden(t, cases)
}

// TestFailedPost: a post that failed isn't tried again, and its member is not welcomed twice.
func TestFailedPost(t *testing.T) {
	t.Parallel()
	e := newEnv(t, false)
	e.rest.Fail(discordtest.MethodCreateMessage, errors.New("connection reset"))
	e.join(member(newcomer, "Ann"))
	e.work()
	e.join(member(newcomer, "Ann"))
	e.work()
	if n := len(e.rest.Calls()); n != 1 {
		t.Errorf("%d calls, want 1", n)
	}
	if !strings.Contains(e.logs.String(), "post welcome in") {
		t.Errorf("no error logged: %s", e.logs.String())
	}
}

// refusal is Discord's answer to a post the bot may not make.
func refusal() error {
	return &rest.Error{Response: &http.Response{StatusCode: http.StatusForbidden}, Code: rest.JSONErrorCodeMissingAccess}
}

// TestRefusedClears: Last post refused stays until a welcome is posted; a failed post isn't one.
func TestRefusedClears(t *testing.T) {
	t.Parallel()
	const refused = "channel 1215000000000000050: Last post refused"
	e := newEnv(t, false)
	for i, step := range []struct {
		err  error
		want string
	}{
		{refusal(), refused},
		{errors.New("connection reset"), refused},
		{nil, ""},
		{errors.New("connection reset"), ""},
	} {
		who := newcomer + snowflake.ID(i)
		e.rest.FailWhere(discordtest.MethodCreateMessage, step.err, func(c discordtest.Call) bool {
			return slices.Contains(c.Message.AllowedMentions.Users, who)
		})
		e.join(member(who, "Ann"))
		e.work()
		h := e.m.Health(t.Context())
		if got := healthtest.Problems(&h); got != step.want {
			t.Errorf("after post %d (%v): health %q, want %q", i+1, step.err, got, step.want)
		}
	}
	if n := len(e.rest.Calls()); n != 4 {
		t.Errorf("%d posts tried, want 4", n)
	}
}

// TestStale: a welcome that waited a minute isn't posted, and leaves its place to the next member.
func TestStale(t *testing.T) {
	t.Parallel()
	e := newEnv(t, false)
	joinTen := func(first snowflake.ID) {
		for i := range snowflake.ID(maxRecent) {
			e.join(member(first+i, "Ann"))
		}
	}
	joinTen(newcomer)
	e.clk.ns.Add(int64(time.Minute))
	e.work()
	if calls := e.rest.Calls(); len(calls) != 0 {
		t.Fatalf("%d stale welcomes posted", len(calls))
	}
	joinTen(newcomer + maxRecent)
	e.clk.ns.Add(int64(time.Minute - time.Second))
	e.work()
	if n := len(e.rest.Calls()); n != maxRecent {
		t.Errorf("%d welcomed after ten expired, want %d", n, maxRecent)
	}
}

// TestDropped: a welcome the queue no longer takes leaves its place.
func TestDropped(t *testing.T) {
	t.Parallel()
	e := newEnv(t, false)
	if err := e.m.Drain(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.join(member(newcomer, "Ann"))
	if got := e.m.recent.take(newcomer, e.clk.now()); got != verdictPost {
		t.Errorf("verdict %d after the drop, want %d", got, verdictPost)
	}
}

// TestGateway: raw gateway events through the client's own handlers, which cache members and hand
// over a member's state before an update.
func TestGateway(t *testing.T) {
	t.Parallel()
	add := func(pending bool) (gateway.EventType, string) {
		return gateway.EventTypeGuildMemberAdd, fmt.Sprintf(`"pending":%t`, pending)
	}
	update := func(pending bool, role string) (gateway.EventType, string) {
		return gateway.EventTypeGuildMemberUpdate, fmt.Sprintf(`"pending":%t,"roles":[%s]`, pending, role)
	}
	const role = `"1215000000000000030"`
	for _, tt := range []struct {
		name string
		run  func(send func(gateway.EventType, string))
		want int
	}{
		{"nothing to accept", func(send func(gateway.EventType, string)) { send(add(false)); send(update(false, role)) }, 1},
		{"accepts", func(send func(gateway.EventType, string)) {
			send(add(true))
			send(update(true, role))
			send(update(false, role))
			send(update(false, ""))
		}, 1},
		{"leaves before accepting", func(send func(gateway.EventType, string)) {
			send(add(true))
			send(gateway.EventTypeGuildMemberRemove, "")
			send(update(false, ""))
		}, 0},
		{"an old member after a restart", func(send func(gateway.EventType, string)) {
			send(update(false, ""))
			send(update(false, role))
		}, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, false)
			e.client.EventManager = bot.NewEventManager(e.client, bot.WithListeners(e.h))
			hs := gwext.Handlers()
			tt.run(func(typ gateway.EventType, fields string) {
				t.Helper()
				raw := fmt.Sprintf(`{"guild_id":"%d","user":{"id":"%d","username":"ann","discriminator":"0"}`, discordtest.GuildID, newcomer)
				if fields != "" {
					raw += "," + fields
				}
				ev, err := gateway.UnmarshalEventData([]byte(raw+"}"), typ)
				if err != nil {
					t.Fatal(err)
				}
				hs[typ].HandleGatewayEvent(e.client, 1, 0, ev)
			})
			e.work()
			if n := len(e.rest.Calls()); n != tt.want {
				t.Errorf("%d welcomes, want %d", n, tt.want)
			}
		})
	}
}
