package status

import (
	"context"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/access/accesstest"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
)

const (
	colorRed    = 0xE74C3C
	colorOrange = 0xE67E22
	colorBlue   = 0x3498DB
)

func started() time.Time { return time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC) }

// testSilent names tags.shadow as the settings do (its label); other keys read as themselves.
func testSilent(key string) core.Msg {
	if key == "tags.shadow" {
		return core.Msg{ID: "tags.settings.shadow.label", Pattern: "Prefix: silent"}
	}
	return core.Literal(key)
}

func TestEmbed(t *testing.T) {
	t.Parallel()
	ok := core.ModuleHealth{
		Module: "modlog",
		Health: core.Health{Fields: []core.Field{{Name: "Cached messages", Value: "~12"}}},
		Host:   core.HostStats{Handled: 40, Errors: 2},
	}
	idle := core.ModuleHealth{Module: "status"}
	degraded := core.ModuleHealth{
		Module: "logpost",
		Health: core.Health{State: core.StateDegraded, Detail: "last post failed: 403 *Missing* Access"},
		Host:   core.HostStats{Dropped: 3, JobRestarts: 1},
	}
	down := core.ModuleHealth{Module: "x", Health: core.Health{State: core.StateDown, Detail: "gone"}}
	full := core.ModuleHealth{
		Module: "modlog",
		Health: core.Health{State: core.StateDegraded, Detail: "queue full, dropping deletes and member events"},
		Host:   core.HostStats{Queued: 7496, QueuedBytes: 19 << 20, Dropped: 120, DroppedProtected: 4},
	}
	small := core.ModuleHealth{Module: "modlog", Host: core.HostStats{Queued: 1, QueuedBytes: 2458}}
	edge := core.ModuleHealth{Module: "chain", Host: core.HostStats{Queued: 400, QueuedBytes: 1<<20 - 1}}
	tests := []struct {
		name   string
		rows   []core.ModuleHealth
		color  int
		fields []string // name=value of the module fields
	}{
		{name: "all ok", rows: []core.ModuleHealth{ok, idle}, color: colorBlue, fields: []string{
			"modlog=OK\nCached messages: ~12\nHandled: 40 · Errors: 2", "status=OK",
		}},
		{name: "degraded", rows: []core.ModuleHealth{ok, degraded}, color: colorOrange, fields: []string{
			"modlog=OK\nCached messages: ~12\nHandled: 40 · Errors: 2",
			`logpost=Degraded: last post failed: 403 \*Missing\* Access` + "\nDropped: 3 · Job restarts: 1",
		}},
		{name: "down wins", rows: []core.ModuleHealth{degraded, down}, color: colorRed, fields: []string{
			`logpost=Degraded: last post failed: 403 \*Missing\* Access` + "\nDropped: 3 · Job restarts: 1",
			"x=Down: gone",
		}},
		{name: "queue bytes and protected drops", rows: []core.ModuleHealth{full}, color: colorOrange, fields: []string{
			"modlog=Degraded: queue full, dropping deletes and member events\nQueued: 7496 · Queued size: 19 MiB · Dropped: 120 · Dropped protected: 4",
		}},
		{name: "modes", rows: []core.ModuleHealth{
			{Module: "levels", Mode: core.ModeOff, Health: core.Health{Detail: "Off"}},
			{Module: "antispam", Mode: core.ModeShadow, Host: core.HostStats{Handled: 3}},
			{Module: "github", Mode: core.ModeShadow, Health: core.Health{State: core.StateDown, Detail: "resume: boom"}},
			{Module: "tags", Mode: core.ModeOn, Health: core.Health{Silent: []string{"tags.shadow", "tags.x"}}},
		}, color: colorRed, fields: []string{
			"levels=Off", "antispam=OK · Shadow\nHandled: 3", "github=Down · Shadow: resume: boom",
			"tags=OK\nPrefix: silent · tags.x",
		}},
		{name: "queue bytes under a MiB in KiB", rows: []core.ModuleHealth{small, edge}, color: colorBlue, fields: []string{
			"modlog=OK\nQueued: 1 · Queued size: 2.4 KiB", "chain=OK\nQueued: 400 · Queued size: 1 MiB",
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := Embed(i18ntest.Catalog(t).Printer(), "v1.2", started(), 42*time.Millisecond+400*time.Microsecond, tt.rows, testSilent)
			if e.Title != "kei-kun v1.2" || e.Color != tt.color {
				t.Errorf("title %q colour %#x, want kei-kun v1.2 and %#x", e.Title, e.Color, tt.color)
			}
			want := []string{fmt.Sprintf("Up since=<t:%d:R>", started().Unix()), "Gateway ping=42 ms"}
			want = append(want, tt.fields...)
			var got []string
			for _, f := range e.Fields {
				got = append(got, f.Name+"="+f.Value)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("fields:\n got %q\nwant %q", got, want)
			}
		})
	}
}

func TestEmbedFieldLimit(t *testing.T) {
	t.Parallel()
	rows := make([]core.ModuleHealth, 30)
	for i := range rows {
		rows[i].Module = fmt.Sprintf("m%d", i)
	}
	if n := len(Embed(i18ntest.Catalog(t).Printer(), "v", started(), 0, rows, nil).Fields); n != 25 {
		t.Errorf("%d fields, want Discord's 25", n)
	}
}

func TestEmbedCharLimit(t *testing.T) {
	t.Parallel()
	rows := make([]core.ModuleHealth, 10)
	for i := range rows {
		rows[i] = core.ModuleHealth{Module: fmt.Sprintf("m%d", i), Health: core.Health{Detail: strings.Repeat("x", 1000)}}
	}
	e := Embed(i18ntest.Catalog(t).Printer(), "v", started(), 0, rows, nil)
	n := utf8.RuneCountInString(e.Title)
	for _, f := range e.Fields {
		n += utf8.RuneCountInString(f.Name) + utf8.RuneCountInString(f.Value)
	}
	if n > 6000 || len(e.Fields) != 7 {
		t.Errorf("%d characters in %d fields, want the 5 rows that fit under 6000", n, len(e.Fields))
	}
}

type fixedHealth []core.ModuleHealth

func (f fixedHealth) Health(context.Context) []core.ModuleHealth { return f }

type fixedLatency time.Duration

func (l fixedLatency) Latency() time.Duration { return time.Duration(l) }

// IDs of the /status tests' guild members and roles.
const (
	ownerID   = snowflake.ID(1215000000000000010)
	userID    = snowflake.ID(1215000000000000020)
	staffRole = snowflake.ID(1215000000000000030)
	modRole   = snowflake.ID(1215000000000000031) // Manage Messages, not a staff role
	plainRole = snowflake.ID(1215000000000000032)
	adminRole = snowflake.ID(1215000000000000033)
)

// slashHost builds the module on a host rendering in English, with the guild and its roles
// cached.
func slashHost(t *testing.T, rows fixedHealth) (*host.Host, *discordtest.Rest, *bot.Client) {
	t.Helper()
	return slashHostIn(t, rows, i18ntest.Fixed{Printer: i18ntest.Catalog(t).Printer()})
}

// pickers picks the printers of the module's and the host's replies (i18n.Locales).
type pickers interface {
	ForInteraction(i discord.Interaction) *i18n.Printer
	ForServer() *i18n.Printer
}

// slashHostIn is slashHost with the module and the host rendering through l.
func slashHostIn(t *testing.T, rows fixedHealth, l pickers) (*host.Host, *discordtest.Rest, *bot.Client) {
	t.Helper()
	r := &discordtest.Rest{}
	c := discordtest.Client(r)
	c.Caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: discordtest.GuildID, OwnerID: ownerID}})
	c.Caches.AddRole(discord.Role{ID: staffRole, GuildID: discordtest.GuildID, Permissions: discord.PermissionSendMessages})
	c.Caches.AddRole(discord.Role{ID: modRole, GuildID: discordtest.GuildID, Permissions: discord.PermissionManageMessages})
	c.Caches.AddRole(discord.Role{ID: plainRole, GuildID: discordtest.GuildID, Permissions: discord.PermissionSendMessages})
	c.Caches.AddRole(discord.Role{ID: adminRole, GuildID: discordtest.GuildID, Permissions: discord.PermissionAdministrator})
	m := New("v1", started(), rows, fixedLatency(5*time.Millisecond), l, nil)
	h := host.New(host.Config{
		Locales: l, GuildID: discordtest.GuildID, Intents: gateway.IntentGuilds, Inline: true,
		Access: accesstest.New(t, accesstest.Roles([]snowflake.ID{staffRole}, nil), m), Members: c.Caches,
	}, slog.New(slog.DiscardHandler))
	if err := h.Register(m); err != nil {
		t.Fatal(err)
	}
	if err := h.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := h.Shutdown(context.WithoutCancel(t.Context())); err != nil {
			t.Error(err)
		}
	})
	return h, r, c
}

// slashBy is /status run by user with roles; its member permissions (channel-level, as Discord
// sends them) include Manage Messages, so only the cached roles may decide.
func slashBy(c *bot.Client, user snowflake.ID, roles ...snowflake.ID) (*events.InteractionCreate, *discordtest.Responses) {
	return slashFrom(c, "", user, roles...)
}

// slashFrom is slashBy from a Discord client in locale ("": none sent).
func slashFrom(c *bot.Client, locale string, user snowflake.ID, roles ...snowflake.ID) (*events.InteractionCreate, *discordtest.Responses) {
	ids := make([]string, len(roles))
	for i, r := range roles {
		ids[i] = fmt.Sprintf("%q", r.String())
	}
	return discordtest.Slash(c, fmt.Sprintf(`{"type":2,"id":"1","application_id":"2","token":"t","guild_id":"%d","locale":%q,
		"member":{"user":{"id":"%d","username":"someone"},"roles":[%s],"permissions":"8192"},
		"data":{"type":1,"id":"4","name":"status"}}`, discordtest.GuildID, locale, user, strings.Join(ids, ",")))
}

// TestSlash runs /status through a host: for staff it defers, then edits in the embed.
func TestSlash(t *testing.T) {
	t.Parallel()
	rows := fixedHealth{{Module: "modlog"}}
	h, r, c := slashHost(t, rows)
	cmds := h.Commands()
	if len(cmds) != 1 || cmds[0].CommandName() != "status" {
		t.Fatalf("commands = %+v", cmds)
	}
	if sc, ok := cmds[0].(discord.SlashCommandCreate); !ok || !sc.DefaultMemberPermissions.IsZero() || sc.Description != "Bot status" {
		t.Errorf("command %+v: want description \"Bot status\" and no Discord-side permission gate", cmds[0])
	}

	ev, got := slashBy(c, userID, plainRole, staffRole)
	h.OnEvent(ev)

	resp := got.All()
	if len(resp) != 1 || resp[0].Type != discord.InteractionResponseTypeDeferredCreateMessage {
		t.Fatalf("responses = %+v, want one deferral", resp)
	}
	if mc, ok := resp[0].Data.(discord.MessageCreate); !ok || mc.Flags&discord.MessageFlagEphemeral == 0 {
		t.Errorf("deferral %+v is not ephemeral", resp[0].Data)
	}
	edits := r.Edits()
	if len(edits) != 1 || edits[0].Embeds == nil || len(*edits[0].Embeds) != 1 {
		t.Fatalf("edits = %+v, want one embed", edits)
	}
	want := Embed(i18ntest.Catalog(t).Printer(), "v1", started(), 5*time.Millisecond, rows, nil)
	if e := (*edits[0].Embeds)[0]; !reflect.DeepEqual(e, want) {
		t.Errorf("embed:\n got %+v\nwant %+v", e, want)
	}
}

// TestSlashCap: /status is under status.view, Staff by default. Manage Messages without a staff
// role is refused; a cache that can't answer refuses too, through the host's error reply.
func TestSlashCap(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		user    snowflake.ID
		roles   []snowflake.ID
		allowed bool
		failed  bool // the host's error reply
	}{
		{name: "staff role without Manage Messages", user: userID, roles: []snowflake.ID{staffRole}, allowed: true},
		{name: "owner", user: ownerID, allowed: true},
		{name: "administrator", user: userID, roles: []snowflake.ID{adminRole}, allowed: true},
		{name: "Manage Messages without a staff role", user: userID, roles: []snowflake.ID{modRole}},
		{name: "plain member", user: userID, roles: []snowflake.ID{plainRole}},
		{name: "role not cached", user: userID, roles: []snowflake.ID{staffRole, 1215000000000000099}, failed: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h, r, c := slashHost(t, fixedHealth{{Module: "modlog"}})
			ev, got := slashBy(c, tt.user, tt.roles...)
			h.OnEvent(ev)
			resp := got.All()
			if len(resp) != 1 {
				t.Fatalf("responses = %+v, want one", resp)
			}
			if tt.allowed {
				if resp[0].Type != discord.InteractionResponseTypeDeferredCreateMessage || len(r.Edits()) != 1 {
					t.Errorf("responses = %+v, edits = %d; want the status", resp, len(r.Edits()))
				}
				return
			}
			mc, ok := resp[0].Data.(discord.MessageCreate)
			if resp[0].Type != discord.InteractionResponseTypeCreateMessage || !ok || mc.Flags&discord.MessageFlagEphemeral == 0 {
				t.Fatalf("response %+v, want an ephemeral message", resp[0])
			}
			if refused := mc.Content == "Not allowed."; refused == tt.failed {
				t.Errorf("content = %q, failed = %v", mc.Content, tt.failed)
			}
			if len(r.Edits()) != 0 {
				t.Errorf("edits = %+v, want none", r.Edits())
			}
		})
	}
}

// TestEmbedPseudo: the embed's own text comes from the catalog in en-XA: title, field names, the
// ping, every state word and counter, the joins, over rows whose health has no text of its own
// (health text becomes messages with core.Health's slice).
func TestEmbedPseudo(t *testing.T) {
	t.Parallel()
	all := core.HostStats{
		Handled: 1234, Errors: 1, Panics: 2, Queued: 3, QueuedBytes: 2458, Dropped: 4, DroppedProtected: 5,
		Discarded: 6, JobRestarts: 7,
	}
	rows := []core.ModuleHealth{
		{Module: "a", Host: all},
		{Module: "b", Health: core.Health{State: core.StateDegraded}, Host: core.HostStats{QueuedBytes: 19 << 20}},
		{Module: "c", Health: core.Health{State: core.StateDown}},
		{Module: "d", Health: core.Health{State: core.State(9)}},
		{Module: "e", Mode: core.ModeOff},
		{Module: "f", Health: core.Health{Silent: []string{"tags.shadow"}}},
	}
	e := Embed(i18ntest.Pseudo(t), "v1.2", started(), 90*time.Minute, rows, testSilent)
	texts := []string{e.Title}
	for i, f := range e.Fields {
		if i < 2 { // the rest are named by their module
			texts = append(texts, f.Name)
		}
		texts = append(texts, f.Value)
	}
	if len(e.Fields) != 8 {
		t.Fatalf("fields = %+v, want the two of the bot and a row each", e.Fields)
	}
	i18ntest.NoEnglish(t, texts...)
}

// TestSlashPseudo: the refusal comes from the catalog in en-XA.
func TestSlashPseudo(t *testing.T) {
	t.Parallel()
	h, _, c := slashHostIn(t, fixedHealth{{Module: "modlog"}}, i18ntest.Fixed{Printer: i18ntest.Pseudo(t)})
	ev, got := slashBy(c, userID, plainRole)
	h.OnEvent(ev)
	resp := got.All()
	if len(resp) != 1 {
		t.Fatalf("responses = %+v, want one", resp)
	}
	mc, ok := resp[0].Data.(discord.MessageCreate)
	if !ok {
		t.Fatalf("responses = %+v, want one message", resp)
	}
	i18ntest.NoEnglish(t, mc.Content)
}

// TestSlashLocale: /status answers in the member's Discord locale, falling back per message to
// the server's and English, and a member whose client locale isn't shipped in the server's.
func TestSlashLocale(t *testing.T) {
	t.Parallel()
	cat := i18ntest.Translated(t, "de", map[string]string{
		"status.gateway_ping":                "Gateway-Latenz",
		"status.ping":                        "{ping}",
		"core.not_allowed":                   "Nicht erlaubt.",
		"common.duration.narrow.millisecond": "{n, number} Millisek.",
	})
	shared := i18ntest.NewSharedLocale("en")
	l := i18n.NewLocales(cat, shared)
	h, r, c := slashHostIn(t, fixedHealth{{Module: "modlog"}}, l)

	ev, _ := slashFrom(c, "de", userID, staffRole)
	h.OnEvent(ev)
	edits := r.Edits()
	if len(edits) != 1 || edits[0].Embeds == nil {
		t.Fatalf("edits = %+v, want the embed", edits)
	}
	e := (*edits[0].Embeds)[0]
	if got := e.Fields[1].Name + "=" + e.Fields[1].Value; got != "Gateway-Latenz=5 Millisek." {
		t.Errorf("ping field = %q, want German", got)
	}
	if e.Title != "kei-kun v1" || e.Fields[0].Name != "Up since" {
		t.Errorf("title %q, uptime %q: want English, which de lacks", e.Title, e.Fields[0].Name)
	}

	shared.Set("de")
	ev, got := slashFrom(c, "fr", userID, plainRole)
	h.OnEvent(ev)
	resp := got.All()
	if len(resp) != 1 {
		t.Fatalf("responses = %+v, want one", resp)
	}
	if mc, ok := resp[0].Data.(discord.MessageCreate); !ok || mc.Content != "Nicht erlaubt." {
		t.Errorf("responses = %+v, want the refusal in the server's German", resp)
	}
}

// TestDeclarations pins the module's capability IDs, defaults and gates: grants are stored by ID.
func TestDeclarations(t *testing.T) {
	t.Parallel()
	m := New("v1", started(), nil, fixedLatency(0), nil, nil)
	caps := m.Capabilities()
	if len(caps) != 1 || caps[0].ID != "status.view" || fmt.Sprint(caps[0].Default.Groups) != "[staff]" ||
		caps[0].Permission != 0 || caps[0].Dangerous || caps[0].Sensitive || caps[0].Locked {
		t.Errorf("capabilities %+v", caps)
	}
	if got := fmt.Sprint(m.Commands()[0].Caps); got != "map[/status:status.view]" {
		t.Errorf("Caps %s", got)
	}
}
