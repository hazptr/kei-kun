package levels

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
)

// chainStep is the module as the chain sees it, without its job or its Drain (the test calls
// it after the host).
type chainStep struct{ m *Module }

func (c chainStep) Name() string { return c.m.Name() }
func (c chainStep) OnMessage(ctx context.Context, msg *core.Message) (core.Verdict, error) {
	return c.m.OnMessage(ctx, msg)
}

// TestChainStepNeverCallsDiscord is the seam test of ADR 0014 §2 for the chain step: through a
// real host, every path of OnMessage (an award, a message inside the cooldown, a bot, an exempt
// channel and role, a thread under an exempt parent, a thread missing from the cache, a member
// refused at the bound) makes no REST call and no statement. After the window Drain writes what
// it counted, in one transaction.
func TestChainStepNeverCallsDiscord(t *testing.T) {
	t.Parallel()
	h := newHarness(t, enabled(), newClock().Now, 2)
	rest := h.rest
	hst := host.New(host.Config{
		Locales: i18ntest.Fixed{Printer: i18ntest.Catalog(t).Printer()}, GuildID: discordtest.GuildID,
		Intents: gateway.IntentGuildMessages, Inline: true,
	}, slog.New(slog.DiscardHandler))
	step := chainStep{m: h.m}
	if err := hst.Register(step); err != nil {
		t.Fatal(err)
	}
	if err := hst.Chain(step); err != nil {
		t.Fatal(err)
	}
	if err := hst.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	from := func(u discord.User, ch snowflake.ID, roles ...snowflake.ID) discord.Message {
		m := discord.Message{ChannelID: ch, Author: u}
		if len(roles) > 0 {
			m.Member = &discord.Member{RoleIDs: roles}
		}
		return m
	}
	done := rest.Forbid(t)
	for _, msg := range []discord.Message{
		from(discord.User{ID: member1}, chanA),
		from(discord.User{ID: member1}, chanA), // inside the cooldown
		from(discord.User{ID: member2, Bot: true}, chanA),
		from(discord.User{ID: member2}, forum),
		from(discord.User{ID: member2}, chanA, quiet),
		from(discord.User{ID: member2}, thread),
		from(discord.User{ID: member2}, uncached),
		from(discord.User{ID: member2}, chanB),
		from(discord.User{ID: member3}, chanA), // refused: two held
	} {
		hst.OnEvent(discordtest.GuildMessage(h.client, msg))
	}
	done()
	if calls := rest.Calls(); len(calls) != 0 {
		t.Fatalf("calls in the chain = %+v, want none", calls)
	}
	if n := h.db.transactions(); n != 0 {
		t.Fatalf("%d transactions in the chain, want none", n)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if err := hst.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if err := h.m.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	if n := h.db.transactions(); n != 1 {
		t.Errorf("%d transactions in Drain, want 1", n)
	}
	landedEqual(t, h.db, 1)
	awardOf(t, h.db, member1)
	awardOf(t, h.db, member2)
	if h.db.msgs[member1] != 2 || h.db.msgs[member2] != 1 || h.m.refused.Load() != 1 || h.m.parentUnknown.Load() != 1 {
		t.Errorf("messages %d and %d, refused %d, parent unknown %d; want 2, 1, 1, 1",
			h.db.msgs[member1], h.db.msgs[member2], h.m.refused.Load(), h.m.parentUnknown.Load())
	}
	if posts := h.posts.all(); len(posts) != 1 {
		t.Errorf("%d posts after Drain, want the not-recorded notice", len(posts))
	}
}
