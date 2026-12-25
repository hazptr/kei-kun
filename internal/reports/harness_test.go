package reports

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/access/accesstest"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
)

// IDs of the tests.
const (
	guild     = discordtest.GuildID
	general   = snowflake.ID(1215000000000000050)
	staffRoom = snowflake.ID(1215000000000000051)
	openRoom  = snowflake.ID(1215000000000000052)
	mutedRoom = snowflake.ID(1215000000000000053) // the bot can't send there

	botRole   = snowflake.ID(1215000000000000030)
	staffRole = snowflake.ID(1215000000000000031)
	adminRole = snowflake.ID(1215000000000000032)
	pingRole  = snowflake.ID(1215000000000000033)

	author  = snowflake.ID(1215000000000000070)
	anna    = snowflake.ID(1215000000000000071)
	ben     = snowflake.ID(1215000000000000072)
	staff   = snowflake.ID(1215000000000000073)
	staff2  = snowflake.ID(1215000000000000074)
	admin   = snowflake.ID(1215000000000000075)
	owner   = snowflake.ID(1215000000000000076)
	invited = snowflake.ID(1215000000000000077) // sees the reports by an overwrite of their own
	gone    = snowflake.ID(1215000000000000078) // not in the server

	reported = snowflake.ID(1215000000000000900)
	page     = "https://bot.example.org"
)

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
type liveSettings struct {
	mu sync.Mutex
	s  Settings
}

func (l *liveSettings) Current() Settings {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.s
}

func (l *liveSettings) set(s Settings) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.s = s
}

// testLocales is i18ntest.Fixed with no command localizations.
type testLocales struct{ i18ntest.Fixed }

func (testLocales) Descriptions(core.Msg) map[discord.Locale]string { return nil }

// logBuffer is the log's text.
type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// env is the module on an inline host over a fake Discord.
type env struct {
	t      *testing.T
	rest   *discordtest.Rest
	client *bot.Client
	host   *host.Host
	clk    *clock
	set    *liveSettings
	log    *logBuffer
	m      *Module
}

func english(tb testing.TB) *i18n.Printer {
	tb.Helper()
	return i18ntest.Catalog(tb).Printer()
}

// cacheServer fills the caches: the staff room hidden from everyone but the bot, staff and one member.
func cacheServer(tb testing.TB, c *bot.Client) {
	tb.Helper()
	c.Caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: guild, OwnerID: owner}})
	const plain = discord.PermissionViewChannel | discord.PermissionSendMessages | discord.PermissionReadMessageHistory | discord.PermissionEmbedLinks
	for id, perms := range map[snowflake.ID]discord.Permissions{
		guild: plain, botRole: 0, staffRole: 0, adminRole: discord.PermissionAdministrator, pingRole: 0,
	} {
		c.Caches.AddRole(discord.Role{ID: id, GuildID: guild, Permissions: perms})
	}
	for id, role := range map[snowflake.ID]snowflake.ID{
		discordtest.SelfID: botRole, staff: staffRole, staff2: staffRole, admin: adminRole, author: 0, anna: 0, ben: 0, owner: 0, invited: 0,
	} {
		mem := discord.Member{User: discord.User{ID: id}, GuildID: guild}
		if role != 0 {
			mem.RoleIDs = []snowflake.ID{role}
		}
		c.Caches.AddMember(mem)
	}
	type overwrite struct {
		id          snowflake.ID
		member      int
		allow, deny discord.Permissions
	}
	const view = discord.PermissionViewChannel
	hidden := []overwrite{{guild, 0, 0, view}, {botRole, 0, view, 0}, {staffRole, 0, view, 0}, {invited, 1, view, 0}}
	for id, over := range map[snowflake.ID][]overwrite{
		general: nil, openRoom: nil, staffRoom: hidden,
		mutedRoom: {{guild, 0, 0, view}, {botRole, 0, view, discord.PermissionSendMessages}},
	} {
		var parts []string
		for _, o := range over {
			parts = append(parts, fmt.Sprintf(`{"id":"%d","type":%d,"allow":"%d","deny":"%d"}`, o.id, o.member, o.allow, o.deny))
		}
		var ch discord.GuildTextChannel
		if err := json.Unmarshal(fmt.Appendf(nil, `{"id":"%d","type":0,"guild_id":"%d","name":"room","permission_overwrites":[%s]}`,
			id, guild, strings.Join(parts, ",")), &ch); err != nil {
			tb.Fatal(err)
		}
		c.Caches.AddChannel(ch)
	}
}

func newEnv(t *testing.T) *env {
	t.Helper()
	return newEnvIn(t, english(t))
}

func newEnvIn(t *testing.T, p *i18n.Printer) *env {
	t.Helper()
	r := &discordtest.Rest{}
	e := &env{
		t: t, rest: r, client: discordtest.Client(r), clk: &clock{t: time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)},
		set: &liveSettings{s: Settings{Channel: staffRoom}}, log: &logBuffer{},
	}
	cacheServer(t, e.client)
	log := slog.New(slog.NewTextHandler(e.log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	loc := testLocales{i18ntest.Fixed{Printer: p}}
	e.m = New(Deps{
		GuildID: guild, Settings: e.set, REST: e.client.Rest, Caches: e.client.Caches, Self: e.client, Locales: loc,
		Dashboard: page, Now: e.clk.now, Log: log,
	})
	e.host = host.New(host.Config{
		Locales: loc, GuildID: guild, Intents: gateway.IntentGuilds, Inline: true,
		Access: accesstest.Live(t, accesstest.NewDoc(accesstest.Roles([]snowflake.ID{staffRole}, nil)), e.m), Members: e.client.Caches,
	}, log)
	if err := e.host.Register(e.m); err != nil {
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

// name is a member's username in the tests.
func name(id snowflake.ID) string {
	s := id.String()
	return "member" + s[max(0, len(s)-2):]
}

// run sends an interaction of type typ by user and returns the responses.
func (e *env) run(typ int, data, extra string, user snowflake.ID) []discordtest.Response {
	e.t.Helper()
	role := ""
	switch user {
	case staff, staff2:
		role = strconv.Quote(staffRole.String())
	default:
	}
	payload := fmt.Sprintf(`{"type":%d,"id":"1","application_id":"2","token":"t","guild_id":"%d","channel_id":"%d",
		"channel":{"id":"%d","type":0,"guild_id":"%d","name":"general"},
		"member":{"user":{"id":"%d","username":%q},"roles":[%s],"permissions":"0"},"locale":"en-US","data":%s%s}`,
		typ, guild, general, general, guild, user, name(user), role, data, extra)
	ev, got := discordtest.Interaction(e.client, payload)
	e.host.OnEvent(ev)
	return got.All()
}

// written is a message as Discord sends it with the command, by from.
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

// press is user picking Report to staff on msg.
func (e *env) press(user snowflake.ID, msg map[string]any) []discordtest.Response {
	e.t.Helper()
	id := fmt.Sprint(msg["id"])
	data, err := json.Marshal(map[string]any{
		"type": 3, "id": "5", "name": CmdReport, "target_id": id,
		"resolved": map[string]any{"messages": map[string]any{id: msg}},
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return e.run(2, string(data), "", user)
}

// open is press, giving the modal's custom ID.
func (e *env) open(user snowflake.ID, msg map[string]any) string {
	e.t.Helper()
	got := e.press(user, msg)
	if len(got) != 1 || got[0].Type != discord.InteractionResponseTypeModal {
		e.t.Fatalf("responses %+v, want a modal", got)
	}
	modal, ok := got[0].Data.(discord.ModalCreate)
	if !ok {
		e.t.Fatalf("modal %+v", got[0].Data)
	}
	return modal.CustomID
}

// submit sends the modal customID with a reason.
func (e *env) submit(user snowflake.ID, customID, reason string) []discordtest.Response {
	e.t.Helper()
	return e.run(5, fmt.Sprintf(`{"custom_id":%q,"components":[{"type":18,"id":1,"component":{"type":4,"custom_id":%q,"value":%q}}]}`,
		customID, inputReason, reason), "", user)
}

// report is user reporting msg with reason, and the answer.
func (e *env) report(user snowflake.ID, msg map[string]any, reason string) string {
	e.t.Helper()
	return e.deferred(e.submit(user, e.open(user, msg), reason))
}

// slash is user's /report of member, and the answer.
func (e *env) slash(user, member snowflake.ID, reason string) string {
	e.t.Helper()
	data := fmt.Sprintf(`{"type":1,"id":"4","name":"report","options":[{"type":6,"name":"member","value":"%d"},{"type":3,"name":"reason","value":%q}],
		"resolved":{"users":{"%d":{"id":"%d","username":%q}}}}`, member, reason, member, member, name(member))
	return e.deferred(e.run(2, data, "", user))
}

// done is user pressing Done on the post id.
func (e *env) done(user, id snowflake.ID) []discordtest.Response {
	e.t.Helper()
	return e.run(3, fmt.Sprintf(`{"component_type":2,"custom_id":%q}`, doneID),
		fmt.Sprintf(`,"message":{"id":"%d","channel_id":"%d"}`, id, staffRoom), user)
}

// deferred checks the only response is a private defer and returns the last answer.
func (e *env) deferred(got []discordtest.Response) string {
	e.t.Helper()
	if len(got) != 1 || got[0].Type != discord.InteractionResponseTypeDeferredCreateMessage {
		e.t.Fatalf("responses %+v, want a defer", got)
	}
	if mc, _ := got[0].Data.(discord.MessageCreate); !mc.Flags.Has(discord.MessageFlagEphemeral) {
		e.t.Errorf("defer not private: %+v", got[0].Data)
	}
	edits := e.rest.Edits()
	if len(edits) == 0 || edits[len(edits)-1].Content == nil {
		e.t.Fatalf("edits %+v", edits)
	}
	return *edits[len(edits)-1].Content
}

// refusal is the only response's text, a private message.
func refusal(t *testing.T, got []discordtest.Response) string {
	t.Helper()
	if len(got) != 1 {
		t.Fatalf("responses %+v, want one", got)
	}
	mc, ok := got[0].Data.(discord.MessageCreate)
	if !ok || !mc.Flags.Has(discord.MessageFlagEphemeral) {
		t.Fatalf("response %+v, want a private message", got[0])
	}
	return mc.Content
}

// posts are the reports in the staff room, oldest first.
func (e *env) posts() []discord.Message {
	e.t.Helper()
	var out []discord.Message
	for _, c := range e.rest.Created() {
		if c.ChannelID != staffRoom {
			e.t.Errorf("posted in %d", c.ChannelID)
		}
	}
	for id := snowflake.ID(1); ; id++ {
		m, ok := e.rest.Message(id)
		if !ok {
			return out
		}
		out = append(out, m)
	}
}

// post is the only report.
func (e *env) post() discord.Message {
	e.t.Helper()
	ps := e.posts()
	if len(ps) != 1 {
		e.t.Fatalf("%d posts, want 1", len(ps))
	}
	return ps[0]
}
