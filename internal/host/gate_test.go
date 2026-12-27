package host_test

import (
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/logtest"
)

// The gate tests (ADR 0018 §1): every command path and component pattern is gated, Register
// refuses what the gate couldn't see, and dispatch refuses by the declared map.

const (
	capManage core.CapID = "m.manage"
	capBan    core.CapID = "m.ban"

	granted   = snowflake.ID(500) // a role holding capManage
	plainRole = snowflake.ID(501)
	caller    = snowflake.ID(77)
)

// grantAccess declares capManage and capBan: capManage for members with the granted role,
// capBan for them too but needing Ban Members. Roles are swappable mid-test (revoke).
type grantAccess struct {
	mu   sync.Mutex
	role snowflake.ID
}

func (a *grantAccess) Declared(c core.CapID) bool { return c == capManage || c == capBan }

func (a *grantAccess) ScopeDeclared(s core.ScopeID) bool { return s == "m.exempt" }

func (a *grantAccess) Check(m core.Member, c core.CapID) (bool, discord.Permissions) {
	a.mu.Lock()
	defer a.mu.Unlock()
	held := false
	for _, r := range m.RoleIDs {
		held = held || r == a.role
	}
	switch {
	case !a.Declared(c) || !held:
		return false, 0
	case c == capBan && !m.Permissions.Has(discord.PermissionBanMembers):
		return false, discord.PermissionBanMembers
	}
	return true, 0
}

func (a *grantAccess) revoke() {
	a.mu.Lock()
	a.role = 0
	a.mu.Unlock()
}

// memberJSON is an interaction's member with roles.
func memberJSON(roles ...snowflake.ID) string {
	ids := make([]string, len(roles))
	for i, r := range roles {
		ids[i] = fmt.Sprintf("%q", r.String())
	}
	return fmt.Sprintf(`"member":{"user":{"id":"%d","username":"u"},"roles":[%s],"joined_at":"2026-01-01T00:00:00Z"}`,
		caller, strings.Join(ids, ","))
}

func gatedSlash(name, member string) string {
	return fmt.Sprintf(`{"type":2,"id":"1","application_id":"2","token":"t","guild_id":"%v",%s,
		"data":{"type":1,"id":"4","name":%q}}`, discordtest.GuildID, member, name)
}

func gatedSub(name, sub, member string) string {
	return fmt.Sprintf(`{"type":2,"id":"1","application_id":"2","token":"t","guild_id":"%v",%s,
		"data":{"type":1,"id":"4","name":%q,"options":[{"type":1,"name":%q}]}}`, discordtest.GuildID, member, name, sub)
}

func gatedUserCommand(name, member string) string {
	return fmt.Sprintf(`{"type":2,"id":"1","application_id":"2","token":"t","guild_id":"%v",%s,
		"data":{"type":2,"id":"4","name":%q,"target_id":"9","resolved":{"users":{"9":{"id":"9","username":"t"}}}}}`,
		discordtest.GuildID, member, name)
}

func gatedAutocomplete(name, sub, member string) string {
	return fmt.Sprintf(`{"type":4,"id":"1","application_id":"2","token":"t","guild_id":"%v",%s,
		"data":{"type":1,"id":"4","name":%q,"options":[{"type":1,"name":%q,"options":[{"type":3,"name":"q","value":"x","focused":true}]}]}}`,
		discordtest.GuildID, member, name, sub)
}

func gatedButton(customID, member string) string {
	return fmt.Sprintf(`{"type":3,"id":"1","application_id":"2","token":"t","guild_id":"%v",%s,
		"message":{"id":"9","channel_id":"8"},"data":{"component_type":2,"custom_id":%q}}`, discordtest.GuildID, member, customID)
}

// gatedModule is "m": /tags with a public info, a gated create, a gated autocomplete under edit,
// a /ban needing Ban Members, a user command /inspect, and the button /m/edit/{id} gated.
type gatedModule struct {
	ran   []string
	caps  map[string]core.CapID
	mu    sync.Mutex
	extra func(r handler.Router)
	// kept is the router Components got, for registering past the Register checks.
	kept handler.Router
}

func (m *gatedModule) Name() string { return "m" }

func (m *gatedModule) did(what string) {
	m.mu.Lock()
	m.ran = append(m.ran, what)
	m.mu.Unlock()
}

func (m *gatedModule) handled() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.ran...)
}

func (m *gatedModule) Commands() []core.Command {
	sub := func(n string) discord.ApplicationCommandOption {
		return discord.ApplicationCommandOptionSubCommand{Name: n, Description: n}
	}
	slash := func(what string) handler.SlashCommandHandler {
		return func(_ discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
			m.did(what)
			return e.CreateMessage(discord.MessageCreate{Content: "ok"})
		}
	}
	return []core.Command{
		{
			Create: discord.SlashCommandCreate{Name: "tags", Description: "t", Options: []discord.ApplicationCommandOption{
				sub("info"), sub("create"), sub("edit"),
			}},
			Caps: map[string]core.CapID{"/tags/info": core.Public, "/tags/create": capManage, "/tags/edit": capManage},
			Mount: func(r handler.Router) {
				r.SlashCommand("/tags/info", slash("info"))
				r.SlashCommand("/tags/create", slash("create"))
				r.SlashCommand("/tags/edit", slash("edit"))
				r.Autocomplete("/tags/edit", func(e *handler.AutocompleteEvent) error {
					m.did("autocomplete")
					return e.AutocompleteResult([]discord.AutocompleteChoice{discord.AutocompleteChoiceString{Name: "a", Value: "a"}})
				})
			},
		},
		{
			Create: discord.SlashCommandCreate{Name: "ban", Description: "b"},
			Caps:   map[string]core.CapID{"/ban": capBan},
			Mount:  func(r handler.Router) { r.SlashCommand("/ban", slash("ban")) },
		},
		{
			Create: discord.SlashCommandCreate{Name: "inspect", Description: "i"},
			Caps:   map[string]core.CapID{"/inspect": capManage},
			Mount: func(r handler.Router) {
				r.Command("/inspect", func(e *handler.CommandEvent) error {
					m.did("inspect")
					return e.CreateMessage(discord.MessageCreate{Content: "ok"})
				})
			},
		},
	}
}

func (m *gatedModule) Components(r handler.Router) {
	m.kept = r
	r.Route("/edit", func(r handler.Router) {
		r.ButtonComponent("/{id}", func(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
			m.did("edit button")
			return e.DeferUpdateMessage()
		})
	})
	if m.extra != nil {
		m.extra(r)
	}
}

func (m *gatedModule) ComponentCaps() map[string]core.CapID {
	if m.caps != nil {
		return m.caps
	}
	return map[string]core.CapID{"/edit/{id}": capManage}
}

func gatedHost(t *testing.T) (*host.Host, *gatedModule, *grantAccess, *logtest.Log) {
	t.Helper()
	acc := &grantAccess{role: granted}
	mc := newMemberCache()
	mc.roles[granted], mc.roles[plainRole] = 0, discord.PermissionBanMembers
	h, l, _ := newHost(t, host.Config{Inline: true, Access: acc, Members: mc})
	m := &gatedModule{}
	mustRegister(t, h, m)
	start(t, h)
	return h, m, acc, l
}

// answer runs one interaction and returns its single response.
func answer(t *testing.T, h *host.Host, payload string) discordtest.Response {
	t.Helper()
	ev, got := discordtest.Interaction(discordtest.Client(&discordtest.Rest{}), payload)
	h.OnEvent(ev)
	all := got.All()
	if len(all) != 1 {
		t.Fatalf("%d responses %+v, want 1", len(all), all)
	}
	return all[0]
}

func refusalText(t *testing.T, r discordtest.Response) string {
	t.Helper()
	text, eph := content(t, r.Data)
	if !eph {
		t.Errorf("refusal %q not ephemeral", text)
	}
	return text
}

// TestGateDispatch: what reaches a handler is decided at dispatch by the declared map.
func TestGateDispatch(t *testing.T) {
	t.Parallel()
	h, m, _, _ := gatedHost(t)
	holder, other := memberJSON(granted), memberJSON(plainRole)

	answer(t, h, gatedSub("tags", "info", `"member":null`)) // public: no member needed
	answer(t, h, gatedSub("tags", "create", holder))
	if got := refusalText(t, answer(t, h, gatedSub("tags", "create", other))); got != "Not allowed." {
		t.Errorf("refusal %q", got)
	}
	if got := refusalText(t, answer(t, h, gatedSlash("ban", holder))); got != "Missing: Ban Members." {
		t.Errorf("required refusal %q", got)
	}
	if got := refusalText(t, answer(t, h, gatedUserCommand("inspect", other))); got != "Not allowed." {
		t.Errorf("user command refusal %q", got)
	}
	answer(t, h, gatedUserCommand("inspect", holder))
	if got := refusalText(t, answer(t, h, gatedButton("/m/edit/5", other))); got != "Not allowed." {
		t.Errorf("button refusal %q", got)
	}
	answer(t, h, gatedButton("/m/edit/5", holder))

	r := answer(t, h, gatedAutocomplete("tags", "edit", other))
	if res, ok := r.Data.(discord.AutocompleteResult); r.Type != discord.InteractionResponseTypeAutocompleteResult || !ok || len(res.Choices) != 0 {
		t.Errorf("refused autocomplete answered %+v, want no choices", r)
	}
	answer(t, h, gatedAutocomplete("tags", "edit", holder))

	want := []string{"info", "create", "inspect", "edit button", "autocomplete"}
	if got := m.handled(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("handlers ran %v, want %v (none for a refusal)", got, want)
	}
}

// TestGateRevoked: a component press is checked again on each press, so a member who lost the
// capability since the message was sent is refused.
func TestGateRevoked(t *testing.T) {
	t.Parallel()
	h, m, acc, _ := gatedHost(t)
	answer(t, h, gatedButton("/m/edit/1", memberJSON(granted)))
	acc.revoke()
	if got := refusalText(t, answer(t, h, gatedButton("/m/edit/2", memberJSON(granted)))); got != "Not allowed." {
		t.Errorf("after revocation %q", got)
	}
	if got := m.handled(); len(got) != 1 {
		t.Errorf("handlers ran %v, want the first press only", got)
	}
}

// TestGateCacheMiss: a member whose role the cache lacks is never let through: the guard
// answers the error, the handler doesn't run.
func TestGateCacheMiss(t *testing.T) {
	t.Parallel()
	h, m, _, l := gatedHost(t)
	unknownRole := snowflake.ID(999)
	if got := refusalText(t, answer(t, h, gatedSub("tags", "create", memberJSON(granted, unknownRole)))); got != "Error. Logged." {
		t.Errorf("cache miss answered %q", got)
	}
	if len(l.At(slog.LevelError, "interaction failed")) == 0 {
		t.Error("cache miss not logged as an interaction error")
	}
	if len(m.handled()) != 0 {
		t.Errorf("handler ran on a cache miss: %v", m.handled())
	}
}

// TestGateHiddenHandler: a handler added after Register (so no completeness check saw it) is
// still behind the gate, and its custom ID, matching no entry, is refused.
func TestGateHiddenHandler(t *testing.T) {
	t.Parallel()
	h, m, _, l := gatedHost(t)
	m.kept.ButtonComponent("/late", func(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
		m.did("late")
		return e.DeferUpdateMessage()
	})
	if got := refusalText(t, answer(t, h, gatedButton("/m/late", memberJSON(granted)))); got != "Not allowed." {
		t.Errorf("hidden handler answered %q", got)
	}
	if len(m.handled()) != 0 {
		t.Errorf("hidden handler ran: %v", m.handled())
	}
	if len(l.At(slog.LevelError, "interaction matches no gate entry, refused")) != 1 {
		t.Error("refusal of an unmapped custom ID not logged")
	}
}

// TestGateRegister: Register refuses what the gate couldn't see or check.
func TestGateRegister(t *testing.T) {
	t.Parallel()
	noop := func(discord.SlashCommandInteractionData, *handler.CommandEvent) error { return nil }
	button := func(discord.ButtonInteractionData, *handler.ComponentEvent) error { return nil }
	cmd := func(caps map[string]core.CapID, mount func(r handler.Router), subs ...string) core.Command {
		c := core.Command{Create: discord.SlashCommandCreate{Name: "x", Description: "x"}, Caps: caps, Mount: mount}
		for _, s := range subs {
			c.Create.Options = append(c.Create.Options, discord.ApplicationCommandOptionSubCommand{Name: s, Description: s})
		}
		return c
	}
	both := func(r handler.Router) {
		r.SlashCommand("/x/a", noop)
		r.SlashCommand("/x/b", noop)
	}
	tests := []struct {
		name string
		mod  core.Module
		want string
	}{
		{
			"ungated command path", &gatedCmds{cmds: []core.Command{cmd(map[string]core.CapID{"/x/a": capManage}, both, "a", "b")}},
			"/x/b has no entry",
		},
		{"no Caps at all", &gatedCmds{cmds: []core.Command{cmd(nil, both, "a", "b")}}, "/x/a has no entry"},
		{
			"key no path", &gatedCmds{cmds: []core.Command{cmd(map[string]core.CapID{"/x/a": capManage, "/x/b": capManage, "/x/c": capManage}, both, "a", "b")}},
			"entry /x/c gates nothing registered",
		},
		{
			"undeclared capability", &gatedCmds{cmds: []core.Command{cmd(map[string]core.CapID{"/x/a": capManage, "/x/b": "m.other"}, both, "a", "b")}},
			"names m.other, which nobody declared",
		},
		{
			"empty capability", &gatedCmds{cmds: []core.Command{cmd(map[string]core.CapID{"/x/a": capManage, "/x/b": ""}, both, "a", "b")}},
			"entry /x/b names no capability",
		},
		{
			"offered key no path", &gatedCmds{cmds: []core.Command{func() core.Command {
				c := cmd(map[string]core.CapID{"/x/a": capManage, "/x/b": capManage}, both, "a", "b")
				c.Offered = map[string]func() bool{"/x/c": func() bool { return true }}
				return c
			}()}},
			"Offered entry /x/c is nil or none of its paths",
		},
		{
			"offered nil", &gatedCmds{cmds: []core.Command{func() core.Command {
				c := cmd(map[string]core.CapID{"/x/a": capManage, "/x/b": capManage}, both, "a", "b")
				c.Offered = map[string]func() bool{"/x/a": nil}
				return c
			}()}},
			"Offered entry /x/a is nil or none of its paths",
		},
		{"Mount in a command", &gatedCmds{cmds: []core.Command{cmd(map[string]core.CapID{"/x": core.Public}, func(r handler.Router) {
			r.Mount("/x", handler.New())
		})}}, "Mount(\"/x\"): refused"},
		{"With in a command", &gatedCmds{cmds: []core.Command{cmd(map[string]core.CapID{"/x": core.Public}, func(r handler.Router) {
			r.With().SlashCommand("/x", noop)
		})}}, "With under"},
		{"ungated component", &gatedModule{caps: map[string]core.CapID{}}, "ComponentCaps: /edit/{id} has no entry"},
		{
			"component entry matching nothing", &gatedModule{caps: map[string]core.CapID{"/edit/{id}": capManage, "/gone": capManage}},
			"entry /gone gates nothing registered",
		},
		{"undeclared component capability", &gatedModule{caps: map[string]core.CapID{"/edit/{id}": "m.nothing"}}, "names m.nothing"},
		{"overlapping prefixes, different caps", &gatedModule{
			caps:  map[string]core.CapID{"/edit/{id}": capManage, "/edit": core.Public},
			extra: func(r handler.Router) { r.ButtonComponent("/edit", button) },
		}, "/edit (public) and /edit/{id} (m.manage) overlap with different capabilities"},
		{"Mount in Components", &gatedModule{extra: func(r handler.Router) { r.Mount("/sub", handler.New()) }}, "Mount(\"/sub\"): refused"},
		{"With in Components", &gatedModule{extra: func(r handler.Router) { r.With().ButtonComponent("/w", button) }}, "With under"},
		{"Components without ComponentCaps", halfInteractive{}, "components without ComponentCaps"},
		{"capability not in the catalog", capable{caps: []core.Capability{{ID: "m.unknown"}}}, "capability m.unknown isn't in the access catalog"},
		{"scope not in the catalog", scoped{scopes: []core.Scope{{ID: "m.exempt"}, {ID: "m.unknown"}}}, "scope m.unknown isn't in the access catalog"},
		{"user command in a command's Mount", &gatedCmds{cmds: []core.Command{cmd(map[string]core.CapID{"/x/a": capManage, "/x/b": capManage}, func(r handler.Router) {
			both(r)
			r.UserCommand("/y", func(discord.UserCommandInteractionData, *handler.CommandEvent) error { return nil })
		}, "a", "b")}}, "command /x: route /y has no Caps entry"},
		{"message command in a command's Mount", &gatedCmds{cmds: []core.Command{cmd(map[string]core.CapID{"/x/a": capManage, "/x/b": capManage}, func(r handler.Router) {
			both(r)
			r.MessageCommand("/y", func(discord.MessageCommandInteractionData, *handler.CommandEvent) error { return nil })
		}, "a", "b")}}, "command /x: route /y has no Caps entry"},
		{"entry point command in a command's Mount", &gatedCmds{cmds: []core.Command{cmd(map[string]core.CapID{"/x/a": capManage, "/x/b": capManage}, func(r handler.Router) {
			both(r)
			r.EntryPointCommand("/y", func(discord.EntryPointCommandInteractionData, *handler.CommandEvent) error { return nil })
		}, "a", "b")}}, "command /x: route /y has no Caps entry"},
		{"route registered on a Route's router later", &gatedCmds{cmds: []core.Command{cmd(map[string]core.CapID{"/x/a": capManage, "/x/b": capManage}, func(r handler.Router) {
			sub := r.Route("/x", func(r handler.Router) {
				r.SlashCommand("/a", noop)
				r.SlashCommand("/b", noop)
			})
			sub.SlashCommand("/c", noop)
		}, "a", "b")}}, "command /x: route /x/c has no Caps entry"},
		{"user command in Components", &gatedModule{extra: func(r handler.Router) {
			r.UserCommand("/u", func(discord.UserCommandInteractionData, *handler.CommandEvent) error { return nil })
		}}, "ComponentCaps: /u has no entry"},
		{"message command in Components", &gatedModule{extra: func(r handler.Router) {
			r.MessageCommand("/u", func(discord.MessageCommandInteractionData, *handler.CommandEvent) error { return nil })
		}}, "ComponentCaps: /u has no entry"},
		{"entry point command in Components", &gatedModule{extra: func(r handler.Router) {
			r.EntryPointCommand("/u", func(discord.EntryPointCommandInteractionData, *handler.CommandEvent) error { return nil })
		}}, "ComponentCaps: /u has no entry"},
		{"button on a Route's router later", &gatedModule{extra: func(r handler.Router) {
			r.Route("/g", func(handler.Router) {}).ButtonComponent("/b", button)
		}}, "ComponentCaps: /g/b has no entry"},
		{"button in a Group", &gatedModule{extra: func(r handler.Router) {
			r.Group(func(r handler.Router) { r.ButtonComponent("/grouped", button) })
		}}, "ComponentCaps: /grouped has no entry"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h, _, _ := newHost(t, host.Config{Access: &grantAccess{}})
			if err := h.Register(tt.mod); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Register = %v, want %q", err, tt.want)
			}
		})
	}
	// Overlapping keys with the same capability are fine.
	h, _, _ := newHost(t, host.Config{Access: &grantAccess{}})
	mustRegister(t, h, &gatedModule{
		caps:  map[string]core.CapID{"/edit/{id}": capManage, "/edit": capManage},
		extra: func(r handler.Router) { r.ButtonComponent("/edit", button) },
	})
	// No access service: commands are refused.
	bare := host.New(host.Config{GuildID: discordtest.GuildID, Intents: allIntents}, slog.New(slog.DiscardHandler))
	if err := bare.Register(&gatedModule{}); err == nil || !strings.Contains(err.Error(), "need Config.Access") {
		t.Errorf("Register without access = %v", err)
	}
}

type gatedCmds struct{ cmds []core.Command }

func (*gatedCmds) Name() string               { return "x" }
func (m *gatedCmds) Commands() []core.Command { return m.cmds }

type halfInteractive struct{}

func (halfInteractive) Name() string              { return "half" }
func (halfInteractive) Components(handler.Router) {}

type capable struct{ caps []core.Capability }

type scoped struct{ scopes []core.Scope }

func (scoped) Name() string           { return "m" }
func (s scoped) Scopes() []core.Scope { return s.scopes }

func (capable) Name() string                      { return "m" }
func (c capable) Capabilities() []core.Capability { return c.caps }

// TestGates: Gates lists every command path and component pattern Register gated, with its
// capability, in registration order.
func TestGates(t *testing.T) {
	t.Parallel()
	h, _, _, _ := gatedHost(t)
	want := []host.Gate{
		{Module: "m", Kind: host.GateCommand, Key: "/tags/info", Cap: core.Public},
		{Module: "m", Kind: host.GateCommand, Key: "/tags/create", Cap: capManage},
		{Module: "m", Kind: host.GateCommand, Key: "/tags/edit", Cap: capManage},
		{Module: "m", Kind: host.GateCommand, Key: "/ban", Cap: capBan},
		{Module: "m", Kind: host.GateCommand, Key: "/inspect", Cap: capManage},
		{Module: "m", Kind: host.GateComponent, Key: "/m/edit/{id}", Cap: capManage},
	}
	if got := h.Gates(); !slices.Equal(got, want) {
		t.Errorf("Gates =\n%v\nwant\n%v", got, want)
	}
}
