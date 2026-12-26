package antispam

import (
	"context"
	"log/slog"
	"slices"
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

// chainStep is the module as the chain sees it, without its job (no queue worker starts) or its
// Drain (the test calls it after the host).
type chainStep struct{ m *Module }

func (c chainStep) Name() string { return c.m.Name() }
func (c chainStep) OnMessage(ctx context.Context, msg *core.Message) (core.Verdict, error) {
	return c.m.OnMessage(ctx, msg)
}

// TestChainStepNeverCallsDiscord is the seam test of ADR 0014 §2: with no jobs started, every
// path of the chain step is taken without a REST call, an uncached app owner's included: their
// member is fetched by the action (ADR 0014 G2). After the window the host shuts down and Drain
// runs the queued actions, whose calls the test checks: the uncached owner's GetMember before
// their ban and delete. In shadow mode the step still queues the honeypot actions (shadow may be
// off when they run, and the uncached owner's still fetches to decide its shadow alert) and
// queues no delete for a repeat or late copy.
func TestChainStepNeverCallsDiscord(t *testing.T) {
	t.Parallel()
	const (
		hitter    = snowflake.ID(1215000000000000101) // honeypot hit, then a repeat
		duper     = snowflake.ID(1215000000000000102) // a duplicate run, then a late copy
		ownerHit  = snowflake.ID(1215000000000000103) // installed an app, cached
		ownerMiss = snowflake.ID(1215000000000000104) // installed an app, not cached: fetched
		noRoles   = snowflake.ID(1215000000000000105) // has a role the cache doesn't know
		inThread  = snowflake.ID(1215000000000000106) // posts in a channel not in the cache
		unknown   = snowflake.ID(1215000000000000098)
		thread    = snowflake.ID(1215000000000000044)
	)
	tests := []struct {
		name   string
		shadow bool
		// want is the queued actions' calls: the users of AddBan and UpdateMember, the messages
		// of DeleteMessage.
		want map[string][]snowflake.ID
		// alerts and embeds are the messages and embeds posted to the alert channel.
		alerts, embeds int
	}{
		{
			name: "live",
			want: map[string][]snowflake.ID{
				discordtest.MethodGetMember:    {ownerMiss},
				discordtest.MethodAddBan:       {hitter, ownerHit, ownerMiss},
				discordtest.MethodUpdateMember: {duper}, // the run's timeout
				// The repeat, the run's three copies, the late copy and the apps' two messages.
				discordtest.MethodDeleteMessage: {messageID(2), messageID(3), messageID(4), messageID(5), messageID(6), messageID(7), messageID(8)},
			},
			alerts: 4, embeds: 8, // three honeypot bans and the run, each with its case
		},
		{
			// The same four alerts, embed-only without a case or a ping, share one message.
			name: "shadow", shadow: true, want: map[string][]snowflake.ID{discordtest.MethodGetMember: {ownerMiss}},
			alerts: 1, embeds: 4,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := baseConfig()
			cfg.Shadow = tt.shadow
			h, m, posts := buildHarness(t, cfg)
			hst := host.New(host.Config{Locales: i18ntest.Fixed{Printer: i18ntest.Catalog(t).Printer()}, GuildID: guildID, Intents: gateway.IntentGuildMessages, Inline: true}, slog.New(h.logs))
			step := chainStep{m: m}
			if err := hst.Register(step); err != nil {
				t.Fatal(err)
			}
			if err := hst.Chain(step); err != nil {
				t.Fatal(err)
			}
			if err := hst.Start(t.Context()); err != nil {
				t.Fatal(err)
			}
			from := func(u snowflake.ID, msg discord.Message) discord.Message {
				msg.Author = discord.User{ID: u, Username: username}
				return msg
			}
			plain := func(u snowflake.ID) discord.Member {
				return discord.Member{User: discord.User{ID: u, Username: username}, GuildID: guildID, RoleIDs: []snowflake.ID{plainRole}}
			}
			h.client.Caches.AddMember(plain(ownerHit))
			h.rest.SetMember(plain(ownerMiss))
			withRole := from(noRoles, message(10, honeypotCh, spamText))
			withRole.Member = &discord.Member{RoleIDs: []snowflake.ID{plainRole, unknown}}

			done := h.rest.Forbid(t)
			for _, msg := range []discord.Message{
				from(hitter, message(1, honeypotCh, spamText)),
				from(hitter, message(2, honeypotCh, spamText)), // a repeat while the ban is queued
				from(duper, message(3, chanA, dupText)),
				from(duper, message(4, chanB, dupText)),
				from(duper, message(5, chanC, dupText)), // the run triggers
				from(duper, message(6, chanA, dupText)), // a late copy
				appMessage(7, honeypotCh, spamText, ownerHit, owners{discord.ApplicationIntegrationTypeUserInstall: ownerHit}),
				appMessage(8, honeypotCh, spamText, ownerMiss, owners{discord.ApplicationIntegrationTypeUserInstall: ownerMiss}),
				withRole,
				from(inThread, message(11, thread, spamText)), // a channel not in the cache counts as itself
			} {
				hst.OnEvent(discordtest.GuildMessage(h.client, msg))
			}
			done()

			if calls := h.rest.Calls(); len(calls) != 0 {
				t.Fatalf("calls in the chain = %+v, want none", calls)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			if err := hst.Shutdown(ctx); err != nil {
				t.Fatal(err)
			}
			if err := m.Drain(ctx); err != nil {
				t.Fatal(err)
			}
			posts.Flush(ctx)

			// The workers run the actions in any order: compare who and what, sorted.
			got := map[string][]snowflake.ID{}
			alerts, embeds := 0, 0
			var missOrder []string // the uncached owner's calls, in order
			for _, c := range h.rest.Calls() {
				if c.UserID == ownerMiss || c.MessageID == messageID(8) {
					missOrder = append(missOrder, c.Method)
				}
				switch c.Method {
				case discordtest.MethodGetMember, discordtest.MethodAddBan, discordtest.MethodUpdateMember:
					got[c.Method] = append(got[c.Method], c.UserID)
				case discordtest.MethodDeleteMessage:
					got[c.Method] = append(got[c.Method], c.MessageID)
				case discordtest.MethodCreateMessage:
					if c.ChannelID == alertCh {
						alerts++
						embeds += len(c.Message.Embeds)
					}
				default:
					t.Errorf("unexpected %s call", c.Method)
				}
			}
			for method, ids := range tt.want {
				slices.Sort(got[method])
				if !slices.Equal(got[method], ids) {
					t.Errorf("%s = %v, want %v", method, got[method], ids)
				}
			}
			wantMiss := []string{discordtest.MethodGetMember}
			if !tt.shadow {
				wantMiss = append(wantMiss, discordtest.MethodAddBan, discordtest.MethodDeleteMessage)
			}
			if !slices.Equal(missOrder, wantMiss) {
				t.Errorf("uncached owner's calls = %v, want %v", missOrder, wantMiss)
			}
			if alerts != tt.alerts || embeds != tt.embeds {
				t.Errorf("alerts = %d with %d embeds, want %d with %d", alerts, embeds, tt.alerts, tt.embeds)
			}
			for method := range got {
				if _, ok := tt.want[method]; !ok {
					t.Errorf("%s = %v, want none", method, got[method])
				}
			}
			if n := len(h.logs.At(slog.LevelWarn, "")); n != 1 || len(h.logs.Errors()) != 0 {
				t.Errorf("warnings %d, error logs %d; want 1 (the uncached role), 0", n, len(h.logs.Errors()))
			}
		})
	}
}
