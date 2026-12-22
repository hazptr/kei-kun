package host_test

import (
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/host"
)

// The message command tests (ADR 0022 §1): a core.MessageCommander's commands are mounted by
// the host at "/<name>", routed by command type, gated by their Cap, and refused where their
// path would clash with a slash command's root or an earlier route takes it.

// messageCommander is a module with slash commands (gated core.Public unless they carry Caps)
// and message commands.
type messageCommander struct {
	name string
	cmds []core.Command
	msgs []core.MessageCommand
}

func (m *messageCommander) Name() string                           { return m.name }
func (m *messageCommander) Commands() []core.Command               { return publicCaps(m.cmds) }
func (m *messageCommander) MessageCommands() []core.MessageCommand { return m.msgs }

// messagesOnly is a module with message commands only.
type messagesOnly struct {
	name string
	msgs []core.MessageCommand
}

func (m *messagesOnly) Name() string                           { return m.name }
func (m *messagesOnly) MessageCommands() []core.MessageCommand { return m.msgs }

func noopMessage(discord.MessageCommandInteractionData, *handler.CommandEvent) error { return nil }

func msgCmd(name string, c core.CapID) core.MessageCommand {
	return core.MessageCommand{Create: discord.MessageCommandCreate{Name: name}, Handle: noopMessage, Cap: c}
}

func msgs(name string, c ...core.MessageCommand) *messagesOnly {
	return &messagesOnly{name: name, msgs: c}
}

func pingSlash(name string) core.Command {
	return slashCmd(name, func(r handler.Router) { r.SlashCommand("/"+name, noopSlash) })
}

// messageCommand is a message command interaction on message 9 from member.
func messageCommand(name, member string) string {
	return fmt.Sprintf(`{"type":2,"id":"1","application_id":"2","token":"t","guild_id":"%v",%s,
		"data":{"type":3,"id":"4","name":%q,"target_id":"9","resolved":{"messages":{"9":{"id":"9","channel_id":"8",
		"content":"hi","author":{"id":"5","username":"a"},"timestamp":"2026-01-01T00:00:00Z"}}}}}`,
		discordtest.GuildID, member, name)
}

// ran records which handler ran, with what it saw.
type ran struct {
	mu  sync.Mutex
	all []string
}

func (r *ran) add(s string) {
	r.mu.Lock()
	r.all = append(r.all, s)
	r.mu.Unlock()
}

func (r *ran) list() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.all)
}

// TestMessageCommandRoutes: a message command registers and routes beside a slash command,
// gets its target, is listed in Commands after the module's slash commands and in Gates, and
// its Timeout bounds its call. Routing is by type: a slash command at the message command's
// path doesn't reach it.
func TestMessageCommandRoutes(t *testing.T) {
	t.Parallel()
	h, _, clk := newHost(t, host.Config{Inline: true})
	ts := recordTimeouts(h, clk)
	var got ran
	m := &messageCommander{
		name: "quotes",
		cmds: []core.Command{slashCmd("quote", func(r handler.Router) {
			r.SlashCommand("/quote", func(_ discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
				got.add("slash")
				return e.CreateMessage(discord.MessageCreate{Content: "ok"})
			})
		})},
		msgs: []core.MessageCommand{{
			Create:  discord.MessageCommandCreate{Name: "Quote"},
			Timeout: time.Minute,
			Cap:     core.Public,
			Handle: func(d discord.MessageCommandInteractionData, e *handler.CommandEvent) error {
				got.add("message " + d.TargetMessage().Content)
				return e.CreateMessage(discord.MessageCreate{Content: "ok"})
			},
		}},
	}
	mustRegister(t, h, m)
	start(t, h)

	answer(t, h, messageCommand("Quote", memberJSON()))
	answer(t, h, gatedSlash("quote", memberJSON()))
	if text, _ := content(t, answer(t, h, gatedSlash("Quote", memberJSON())).Data); text != "Expired." {
		t.Errorf("slash command at the message path answered %q, want Expired.", text)
	}
	if want := []string{"message hi", "slash"}; !slices.Equal(got.list(), want) {
		t.Errorf("handlers ran %v, want %v", got.list(), want)
	}
	if l := ts.list(); len(l) == 0 || l[0].d != time.Minute {
		t.Errorf("timeouts %+v, want the message command's minute first", l)
	}

	created := h.Commands()
	names := make([]string, 0, len(created))
	for _, c := range created {
		names = append(names, fmt.Sprintf("%s %d", c.CommandName(), c.Type()))
	}
	if want := []string{"quote 1", "Quote 3"}; !slices.Equal(names, want) {
		t.Errorf("Commands = %v, want %v", names, want)
	}
	if c, ok := h.CommandCap("/Quote"); !ok || c != core.Public {
		t.Errorf("CommandCap(/Quote) = %q, %v", c, ok)
	}
	if !slices.Contains(h.Gates(), host.Gate{Module: "quotes", Kind: host.GateCommand, Key: "/Quote", Cap: core.Public}) {
		t.Errorf("Gates %v lack /Quote", h.Gates())
	}
}

// TestMessageCommandRegisterErrors: Register refuses a message command whose path is a slash
// command's root, in either order, in one module or across modules and Register calls; a bad
// name, Handle, Timeout or Cap; and one an earlier route takes.
func TestMessageCommandRegisterErrors(t *testing.T) {
	t.Parallel()
	const clash = "command path /pin is both a "
	tests := []struct {
		name  string
		first []core.Module // registered in a Register call before mods
		mods  []core.Module
		want  string
	}{
		{
			name: "slash and message in one module",
			mods: []core.Module{&messageCommander{name: "a", cmds: []core.Command{pingSlash("pin")}, msgs: []core.MessageCommand{msgCmd("pin", core.Public)}}},
			want: clash + "slash and a message command",
		},
		{
			name: "slash module first",
			mods: []core.Module{cmds("a", pingSlash("pin")), msgs("b", msgCmd("pin", core.Public))},
			want: `register "b": ` + clash + "slash and a message command",
		},
		{
			name: "message module first",
			mods: []core.Module{msgs("a", msgCmd("pin", core.Public)), cmds("b", pingSlash("pin"))},
			want: `register "b": ` + clash + "message and a slash command",
		},
		{
			name:  "slash in an earlier Register",
			first: []core.Module{cmds("a", pingSlash("pin"))},
			mods:  []core.Module{msgs("b", msgCmd("pin", core.Public))},
			want:  clash + "slash and a message command",
		},
		{
			name:  "message in an earlier Register",
			first: []core.Module{msgs("a", msgCmd("pin", core.Public))},
			mods:  []core.Module{cmds("b", pingSlash("pin"))},
			want:  clash + "message and a slash command",
		},
		{
			name: "same message command in two modules",
			mods: []core.Module{msgs("a", msgCmd("Pin it", core.Public)), msgs("b", msgCmd("Pin it", core.Public))},
			want: `register "b": command path /Pin it is already handled by an earlier route`,
		},
		{
			name: "earlier command route takes it",
			mods: []core.Module{
				cmds("a", slashCmd("ping", func(r handler.Router) {
					r.SlashCommand("/ping", noopSlash)
					r.Command("/Pin it", func(*handler.CommandEvent) error { return nil }) // any command type
				})),
				msgs("b", msgCmd("Pin it", core.Public)),
			},
			want: `register "b": command path /Pin it is already handled by an earlier route`,
		},
		{
			name: "own slash command's route takes it",
			mods: []core.Module{&messageCommander{
				name: "a",
				cmds: []core.Command{slashCmd("ping", func(r handler.Router) { r.Command("/{any}", func(*handler.CommandEvent) error { return nil }) })},
				msgs: []core.MessageCommand{msgCmd("Pin it", core.Public)},
			}},
			want: "command path /Pin it is already handled by an earlier route",
		},
		{name: "unknown Cap", mods: []core.Module{msgs("a", msgCmd("Pin it", "m.unknown"))}, want: "/Pin it names m.unknown, which nobody declared"},
		{name: "empty Cap", mods: []core.Module{msgs("a", msgCmd("Pin it", ""))}, want: "entry /Pin it names no capability"},
		{name: "empty name", mods: []core.Module{msgs("a", msgCmd("", core.Public))}, want: `message command "": name empty`},
		{name: "slash in the name", mods: []core.Module{msgs("a", msgCmd("a/b", core.Public))}, want: "holding a /"},
		{name: "variable name", mods: []core.Module{msgs("a", msgCmd("{x}", core.Public))}, want: "or a {var}"},
		{name: "padded name", mods: []core.Module{msgs("a", msgCmd(" Pin it", core.Public))}, want: "padded"},
		{name: "trailing space", mods: []core.Module{msgs("a", msgCmd("Pin it ", core.Public))}, want: "padded"},
		{name: "blank name", mods: []core.Module{msgs("a", msgCmd("   ", core.Public))}, want: "padded"},
		{
			name:  "sixth message command",
			first: []core.Module{msgs("a", msgCmd("A", core.Public), msgCmd("B", core.Public), msgCmd("C", core.Public))},
			mods:  []core.Module{msgs("b", msgCmd("D", core.Public), msgCmd("E", core.Public), msgCmd("F", core.Public))},
			want:  `message command "F": over Discord's 5 message commands`,
		},
		{name: "long name", mods: []core.Module{msgs("a", msgCmd(strings.Repeat("é", 33), core.Public))}, want: "over 32 characters"},
		{
			name: "nil Handle",
			mods: []core.Module{msgs("a", core.MessageCommand{Create: discord.MessageCommandCreate{Name: "Pin it"}, Cap: core.Public})},
			want: "nil Handle",
		},
		{
			name: "negative timeout",
			mods: []core.Module{msgs("a", core.MessageCommand{
				Create: discord.MessageCommandCreate{Name: "Pin it"}, Handle: noopMessage, Cap: core.Public, Timeout: -1,
			})},
			want: "negative timeout",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h, _, _ := newHost(t, host.Config{Access: &grantAccess{}})
			mustRegister(t, h, tt.first...)
			before := len(h.Commands())
			if err := h.Register(tt.mods...); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Register = %v, want one containing %q", err, tt.want)
			}
			if got := len(h.Commands()); got != before {
				t.Errorf("%d commands after a failed Register, want %d", got, before)
			}
		})
	}
	// A name of 32 characters, spaces and capitals are fine; a slash command's subcommand of the
	// same word is not its root.
	h, _, _ := newHost(t, host.Config{})
	mustRegister(t, h,
		msgs("a", msgCmd(strings.Repeat("é", 32), core.Public), msgCmd("Pin It", core.Public)),
		cmds("b", slashCmd("tag", func(r handler.Router) { r.SlashCommand("/tag/pin", noopSlash) },
			discord.ApplicationCommandOptionSubCommand{Name: "pin"})),
		msgs("c", msgCmd("pin", core.Public)))
}

// TestMessageCommandSetupAndShadow: a host without a guild refuses a MessageCommander; a module
// in Shadow registers no message command.
func TestMessageCommandSetupAndShadow(t *testing.T) {
	t.Parallel()
	setup := host.New(host.Config{Intents: allIntents}, slog.New(slog.DiscardHandler))
	if err := setup.Register(msgs("a", msgCmd("Pin it", core.Public))); err == nil ||
		!strings.Contains(err.Error(), "MessageCommander needs Config.GuildID") {
		t.Errorf("Register on the setup host = %v", err)
	}

	h, _, _ := newHost(t, host.Config{Modules: modules(map[string]core.Mode{"a": core.ModeShadow, "b": ""})})
	mustRegister(t, h, msgs("a", msgCmd("Pin it", core.Public)), msgs("b", msgCmd("Pin it", core.Public)))
	if got, g := h.Commands(), h.Gates(); len(got) != 1 || len(g) != 1 || g[0].Module != "b" {
		t.Errorf("Commands %v, Gates %v: want b's only", got, h.Gates())
	}
}

// TestMessageCommandGate: the gate refuses a member without the capability, and one holding it
// but not its Required permission, before the handler runs.
func TestMessageCommandGate(t *testing.T) {
	t.Parallel()
	acc := &grantAccess{role: granted}
	mc := newMemberCache()
	mc.roles[granted], mc.roles[plainRole] = 0, discord.PermissionBanMembers
	h, _, _ := newHost(t, host.Config{Inline: true, Access: acc, Members: mc})
	var got ran
	handle := func(what string) handler.MessageCommandHandler {
		return func(_ discord.MessageCommandInteractionData, e *handler.CommandEvent) error {
			got.add(what)
			return e.CreateMessage(discord.MessageCreate{Content: "ok"})
		}
	}
	mustRegister(t, h, msgs("m",
		core.MessageCommand{Create: discord.MessageCommandCreate{Name: "Edit"}, Handle: handle("edit"), Cap: capManage},
		core.MessageCommand{Create: discord.MessageCommandCreate{Name: "Ban author"}, Handle: handle("ban"), Cap: capBan}))
	start(t, h)

	if r := refusalText(t, answer(t, h, messageCommand("Edit", memberJSON(plainRole)))); r != "Not allowed." {
		t.Errorf("refusal %q", r)
	}
	answer(t, h, messageCommand("Edit", memberJSON(granted)))
	if r := refusalText(t, answer(t, h, messageCommand("Ban author", memberJSON(granted)))); r != "Missing: Ban Members." {
		t.Errorf("required refusal %q", r)
	}
	answer(t, h, messageCommand("Ban author", memberJSON(granted, plainRole)))
	if want := []string{"edit", "ban"}; !slices.Equal(got.list(), want) {
		t.Errorf("handlers ran %v, want %v (none for a refusal)", got.list(), want)
	}
}
