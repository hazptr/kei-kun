package host_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/handler"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/host"
)

// replyStates are the acknowledgement states the host answers from, one per way it answers:
// the error reply per state, and the not-found reply.
func replyStates() []string {
	return []string{
		"error, not acknowledged",
		"error, panic",
		"error, deferred create ephemeral",
		"error, deferred create public",
		"error, deferred update",
		"error, answered",
		"error, answered ephemeral",
		"error, autocomplete",
		"not found, command",
		"not found, button",
	}
}

// hostReply runs one interaction from the Discord client locale locale ("": none) in state on
// an inline host built with cfg, and describes the host's answer: how it was sent, whether
// ephemeral, and its text. state is one of replyStates, or a deferred create's state with
// ", pointer": the deferral's message given as a *discord.MessageCreate.
func hostReply(t *testing.T, cfg host.Config, locale, state string) string {
	t.Helper()
	errBoom := errors.New("boom")
	h, _, _ := newHost(t, cfg)
	cmd := slashCmd("ping", func(r handler.Router) {
		r.SlashCommand("/ping", func(_ discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
			switch state {
			case "error, panic":
				panic("boom") //nolint:forbidigo // the panic under test
			case "error, deferred create ephemeral":
				if err := e.DeferCreateMessage(true); err != nil {
					return err
				}
			case "error, deferred create public":
				if err := e.DeferCreateMessage(false); err != nil {
					return err
				}
			case "error, deferred create ephemeral, pointer":
				err := e.Respond(discord.InteractionResponseTypeDeferredCreateMessage, &discord.MessageCreate{Flags: discord.MessageFlagEphemeral})
				if err != nil {
					return err
				}
			case "error, deferred create public, pointer":
				if err := e.Respond(discord.InteractionResponseTypeDeferredCreateMessage, &discord.MessageCreate{}); err != nil {
					return err
				}
			case "error, answered":
				if err := e.CreateMessage(discord.NewMessageCreate().WithContent("done")); err != nil {
					return err
				}
			case "error, answered ephemeral":
				if err := e.CreateMessage(discord.NewMessageCreate().WithContent("done").WithEphemeral(true)); err != nil {
					return err
				}
			}
			return errBoom
		})
		r.Autocomplete("/ping", func(*handler.AutocompleteEvent) error { return errBoom })
	})
	mustRegister(t, h, &commander{name: "m", cmds: []core.Command{cmd}, components: func(r handler.Router) {
		r.ButtonComponent("/again", func(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
			if err := e.DeferUpdateMessage(); err != nil {
				return err
			}
			return errBoom
		})
	}})
	start(t, h)
	r := &discordtest.Rest{}
	c := discordtest.Client(r)
	loc := ""
	if locale != "" {
		loc = fmt.Sprintf(`"locale":%q,`, locale)
	}
	slash := fmt.Sprintf(`{"type":2,"id":"1","application_id":"2","token":"t","guild_id":"%v",%s
		"data":{"type":1,"id":"4","name":%%q}}`, discordtest.GuildID, loc)
	button := fmt.Sprintf(`{"type":3,"id":"1","application_id":"2","token":"t","guild_id":"%v",%s
		"message":{"id":"9","channel_id":"8"},"data":{"component_type":2,"custom_id":%%q}}`, discordtest.GuildID, loc)
	var ev *events.InteractionCreate
	var got *discordtest.Responses
	switch state {
	case "error, deferred update":
		ev, got = discordtest.Interaction(c, fmt.Sprintf(button, "/m/again"))
	case "error, autocomplete":
		ev, got = discordtest.Interaction(c, fmt.Sprintf(`{"type":4,"id":"1","application_id":"2","token":"t",
			"guild_id":"%v",%s"data":{"type":1,"id":"4","name":"ping","options":[{"type":3,"name":"q","value":"x",
			"focused":true}]}}`, discordtest.GuildID, loc))
	case "not found, command":
		ev, got = discordtest.Slash(c, fmt.Sprintf(slash, "gone"))
	case "not found, button":
		ev, got = discordtest.Interaction(c, fmt.Sprintf(button, "/old/button"))
	default:
		ev, got = discordtest.Slash(c, fmt.Sprintf(slash, "ping"))
	}
	h.OnEvent(ev)

	var out []string
	for _, rs := range got.All() {
		switch d := rs.Data.(type) {
		case discord.MessageCreate:
			out = append(out, fmt.Sprintf("response %d ephemeral=%v %q", rs.Type, d.Flags.Has(discord.MessageFlagEphemeral), d.Content))
		case *discord.MessageCreate: // described as the value form, so the two compare
			out = append(out, fmt.Sprintf("response %d ephemeral=%v %q", rs.Type, d.Flags.Has(discord.MessageFlagEphemeral), d.Content))
		case discord.AutocompleteResult:
			out = append(out, fmt.Sprintf("response %d choices=%d", rs.Type, len(d.Choices)))
		default:
			out = append(out, fmt.Sprintf("response %d", rs.Type))
		}
	}
	for _, call := range r.Calls() {
		switch {
		case call.Message != nil:
			out = append(out, fmt.Sprintf("%s ephemeral=%v %q", call.Method, call.Message.Flags.Has(discord.MessageFlagEphemeral), call.Message.Content))
		default:
			out = append(out, call.Method)
		}
	}
	for _, u := range r.Edits() {
		if u.Content != nil {
			out = append(out, fmt.Sprintf("edit %q", *u.Content))
		}
	}
	return strings.Join(out, "; ")
}

// TestRepliesGolden pins the host's own answers in English, per acknowledgement state, against
// testdata/replies.golden (GOLDEN_UPDATE=1 rewrites it).
func TestRepliesGolden(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	for _, state := range replyStates() {
		fmt.Fprintf(&b, "%s\n  %s\n", state, hostReply(t, host.Config{Inline: true}, "", state))
	}
	golden(t, filepath.Join("testdata", "replies.golden"), b.String())
}

// golden compares got with the file at p, or writes it with GOLDEN_UPDATE=1.
func golden(t *testing.T, p, got string) {
	t.Helper()
	if os.Getenv("GOLDEN_UPDATE") == "1" {
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(got), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("%s differs:\n%s", p, got)
	}
}
