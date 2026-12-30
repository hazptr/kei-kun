package updates

import (
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
)

// deliver hands ev to the module's subscriptions, as the host does.
func deliver(e *env, ev bot.Event) {
	e.t.Helper()
	subs := &core.Subscriptions{}
	e.m.Listen(subs)
	for _, s := range subs.List() {
		if s.Event != reflect.TypeOf(ev) {
			continue
		}
		if err := s.Handle(e.t.Context(), ev); err != nil {
			e.t.Error(err)
		}
	}
}

func ready() bot.Event {
	return &events.GuildReady{GenericGuild: &events.GenericGuild{GuildID: discordtest.GuildID}}
}

// TestListenerNeverCallsDiscord is the seam test of ADR 0014 §2: no event leads to a call; the job looks for the
// posts after a new session and after dropped events that may have been a deletion.
func TestListenerNeverCallsDiscord(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.up(input("Title"))
	done := e.rest.Forbid(t)
	deliver(e, discordtest.GuildMessageDelete(e.client, discordtest.GuildID, news, 7))
	deliver(e, discordtest.BulkDelete(e.client, discordtest.GuildID, news, 7, 8))
	deliver(e, discordtest.ChannelDelete(e.client, discordtest.GuildID, text, discord.GuildTextChannel{}))
	deliver(e, ready())
	e.m.EventsDropped(t.Context(), core.EventDrops{Events: map[string]int64{"GuildMessageDelete": 1}})
	done()
	looks := func(what string, want ...string) {
		t.Helper()
		if got := e.calls(func() { e.check() }); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", what, got, want)
		}
	}
	looks("after all of them", discordtest.MethodGetMessage)
	e.m.EventsDropped(t.Context(), core.EventDrops{Events: map[string]int64{"GuildBan": 1}, Discarded: 1})
	looks("other events")
	e.m.EventsDropped(t.Context(), core.EventDrops{Events: map[string]int64{"GuildChannelDelete": 1}})
	looks("a dropped deletion", discordtest.MethodGetMessage)
	deliver(e, ready())
	looks("a new session", discordtest.MethodGetMessage)
	e.wantPosts(news, u)

	e.client.Caches.RemoveGuild(discordtest.GuildID)
	deliver(e, ready())
	if got := e.calls(func() {
		if wait := e.check(); wait != readyEvery {
			t.Errorf("waits %s", wait)
		}
	}); len(got) != 0 {
		t.Errorf("without the server: %q", got)
	}
}

// nextID is a message ID of now.
func (e *env) nextID() snowflake.ID { return snowflake.New(e.clk.Now().Add(time.Millisecond)) }
