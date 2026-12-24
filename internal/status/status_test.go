package status

import (
	"context"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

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

func started() time.Time { return time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC) }

// testSilent names github.hints as the settings do (its label); other keys read as themselves.
func testSilent(key string) core.Msg {
	if key == "github.hints" {
		return core.Msg{ID: "github.settings.hints.silent", Pattern: "Issue hints: Shadow"}
	}
	return core.Literal(key)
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
	rows := fixedHealth{{Module: "modlog", Label: core.Literal("Mod log")}}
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
			h, r, c := slashHost(t, fixedHealth{{Module: "modlog", Label: core.Literal("Mod log")}})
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

// TestSlashPseudo: the refusal comes from the catalog in en-XA.
func TestSlashPseudo(t *testing.T) {
	t.Parallel()
	h, _, c := slashHostIn(t, fixedHealth{{Module: "modlog", Label: core.Literal("Mod log")}}, i18ntest.Fixed{Printer: i18ntest.Pseudo(t)})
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
	h, r, c := slashHostIn(t, fixedHealth{{Module: "modlog", Label: core.Literal("Mod log")}}, l)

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
