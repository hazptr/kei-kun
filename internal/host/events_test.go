package host_test

import (
	"context"
	"testing"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/gwext"
	"github.com/hazptr/kei-kun/internal/host"
)

// see subscribes to E and records its name for every event it gets.
func see[E bot.Event](s *core.Subscriptions, name string, got *[]string) {
	core.On(s, nil, func(context.Context, E) error {
		*got = append(*got, name)
		return nil
	})
}

// TestEveryEventInTheTable dispatches each supported event in the guild and in another one:
// each reaches its subscriber once, from the guild only.
func TestEveryEventInTheTable(t *testing.T) {
	t.Parallel()
	const other snowflake.ID = 99
	build := map[string]func(g snowflake.ID) bot.Event{
		"GuildMessageCreate": func(g snowflake.ID) bot.Event {
			return discordtest.GuildMessage(nil, discord.Message{ID: 1, ChannelID: 2, GuildID: &g})
		},
		"GuildMessageUpdate": func(g snowflake.ID) bot.Event {
			return discordtest.GuildMessageUpdate(nil, discord.Message{ID: 1, ChannelID: 2, GuildID: &g}, discord.Message{})
		},
		"GuildMessageDelete":     func(g snowflake.ID) bot.Event { return discordtest.GuildMessageDelete(nil, g, 2, 1) },
		"GuildMessageDeleteBulk": func(g snowflake.ID) bot.Event { return discordtest.BulkDelete(nil, g, 2, 1) },
		"GuildMessageReactionAdd": func(g snowflake.ID) bot.Event {
			return discordtest.ReactionAdd(nil, g, 2, 1, discord.Member{User: discord.User{ID: 3}}, discord.PartialEmoji{})
		},
		"GuildMessageReactionRemove": func(g snowflake.ID) bot.Event {
			return discordtest.ReactionRemove(nil, g, 2, 1, 3, discord.PartialEmoji{})
		},
		"GuildMessageReactionRemoveEmoji": func(g snowflake.ID) bot.Event {
			return discordtest.ReactionRemoveEmoji(nil, g, 2, 1, discord.PartialEmoji{})
		},
		"GuildMessageReactionRemoveAll": func(g snowflake.ID) bot.Event { return discordtest.ReactionRemoveAll(nil, g, 2, 1) },
		"ThreadDelete": func(g snowflake.ID) bot.Event {
			return discordtest.ThreadDelete(nil, g, 2, 4, discord.GuildThread{})
		},
		"GuildChannelDelete": func(g snowflake.ID) bot.Event { return discordtest.ChannelDelete(nil, g, 2, nil) },
		"GuildMemberJoin": func(g snowflake.ID) bot.Event {
			return discordtest.MemberJoin(nil, g, discord.Member{User: discord.User{ID: 3}})
		},
		"GuildMemberLeave": func(g snowflake.ID) bot.Event {
			return discordtest.MemberLeave(nil, g, discord.User{ID: 3}, discord.Member{})
		},
		"GuildMemberUpdate": func(g snowflake.ID) bot.Event {
			return discordtest.MemberUpdate(nil, g, discord.Member{}, discord.Member{User: discord.User{ID: 3}})
		},
		"GuildAuditLogEntryCreate": func(g snowflake.ID) bot.Event {
			return discordtest.AuditLogEntry(nil, g, discord.AuditLogEntry{ID: 4})
		},
		"GuildJoin":      func(g snowflake.ID) bot.Event { return discordtest.GuildJoin(nil, g) },
		"GuildReady":     func(g snowflake.ID) bot.Event { return discordtest.GuildReady(nil, g) },
		"GuildAvailable": func(g snowflake.ID) bot.Event { return discordtest.GuildAvailable(nil, g) },
		"GuildLeave":     func(g snowflake.ID) bot.Event { return discordtest.GuildLeave(nil, g) },
	}
	for name, b := range build {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, _, _ := newHost(t, host.Config{Inline: true})
			var got []string
			mustRegister(t, h, &listener{name: "all", listen: func(s *core.Subscriptions) {
				see[*events.GuildMessageCreate](s, "GuildMessageCreate", &got)
				see[*events.GuildMessageUpdate](s, "GuildMessageUpdate", &got)
				see[*events.GuildMessageDelete](s, "GuildMessageDelete", &got)
				see[*gwext.GuildMessageDeleteBulk](s, "GuildMessageDeleteBulk", &got)
				see[*events.GuildMessageReactionAdd](s, "GuildMessageReactionAdd", &got)
				see[*events.GuildMessageReactionRemove](s, "GuildMessageReactionRemove", &got)
				see[*events.GuildMessageReactionRemoveEmoji](s, "GuildMessageReactionRemoveEmoji", &got)
				see[*events.GuildMessageReactionRemoveAll](s, "GuildMessageReactionRemoveAll", &got)
				see[*events.ThreadDelete](s, "ThreadDelete", &got)
				see[*events.GuildChannelDelete](s, "GuildChannelDelete", &got)
				see[*events.GuildMemberJoin](s, "GuildMemberJoin", &got)
				see[*events.GuildMemberLeave](s, "GuildMemberLeave", &got)
				see[*events.GuildMemberUpdate](s, "GuildMemberUpdate", &got)
				see[*events.GuildAuditLogEntryCreate](s, "GuildAuditLogEntryCreate", &got)
				see[*events.GuildJoin](s, "GuildJoin", &got)
				see[*events.GuildReady](s, "GuildReady", &got)
				see[*events.GuildAvailable](s, "GuildAvailable", &got)
				see[*events.GuildLeave](s, "GuildLeave", &got)
			}})
			start(t, h)
			h.OnEvent(b(other))
			h.OnEvent(b(discordtest.GuildID))
			if len(got) != 1 || got[0] != name {
				t.Errorf("got %v, want [%s] (the other guild's dropped)", got, name)
			}
		})
	}
}
