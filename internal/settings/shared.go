package settings

import (
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
)

// The bot profile's bounds, Discord's own.
const (
	maxBotStatus      = 128
	maxBotDescription = 400
)

// SharedSpec is the spec of core.Shared, the group several modules use: the log channels,
// the server's language and the bot's profile. Unset log channels turn that log off (UnsetOff: forms show Off). locales are the
// shipped locales (the catalog's manifest), the language's choices: each a tag and the
// language's own name. Its text is locales/en/shared.json's.
func SharedSpec(locales []LiteralChoice) Spec[core.Shared] {
	logs := []discord.ChannelType{discord.ChannelTypeGuildText, discord.ChannelTypeGuildNews}
	logChannel := func(key string, f func(*core.LogChannels) *snowflake.ID) Field[core.Shared] {
		// Protected: staff could otherwise send logged message content elsewhere or turn
		// the mod log off.
		return Channel(key, func(s *core.Shared) *snowflake.ID { return f(&s.Logs) }, Opts{
			Section: "log_channels", ChannelTypes: logs, Protected: true, UnsetOff: true,
		})
	}
	return Spec[core.Shared]{
		Name:    "shared",
		Module:  "core",
		Default: DefaultShared,
		Fields: []Field[core.Shared]{
			logChannel("log_messages", func(l *core.LogChannels) *snowflake.ID { return &l.Messages }),
			logChannel("log_members", func(l *core.LogChannels) *snowflake.ID { return &l.Members }),
			logChannel("log_member_updates", func(l *core.LogChannels) *snowflake.ID { return &l.MemberUpdates }),
			logChannel("log_mod", func(l *core.LogChannels) *snowflake.ID { return &l.Mod }),
			// Protected, like the log channels: it sets the language of every post. A stored
			// tag no longer shipped reads as English rather than taking the modules down.
			LiteralEnum("locale", func(s *core.Shared) *string { return &s.Locale }, locales, Opts{
				Section: "language", Protected: true, StaleAsDefault: true,
			}),
			// Protected: everyone who meets the bot reads them.
			Enum(core.KeyBotStatusType, func(s *core.Shared) *core.BotStatusType { return &s.Bot.StatusType }, []Choice{
				{Value: string(core.BotStatusNone)},
				{Value: string(core.BotStatusCustom)},
				{Value: string(core.BotStatusPlaying)},
				{Value: string(core.BotStatusWatching)},
				{Value: string(core.BotStatusListening)},
				{Value: string(core.BotStatusCompeting)},
			}, Opts{Section: "bot_profile", Protected: true}),
			String(core.KeyBotStatusText, func(s *core.Shared) *string { return &s.Bot.StatusText }, Opts{
				Section: "bot_profile", Protected: true, Optional: true, MaxLen: maxBotStatus,
			}),
			Enum("bot_presence", func(s *core.Shared) *core.BotPresence { return &s.Bot.Presence }, []Choice{
				{Value: string(core.BotOnline)}, {Value: string(core.BotIdle)}, {Value: string(core.BotDND)},
			}, Opts{Section: "bot_profile", Protected: true}),
			String(core.KeyBotDescription, func(s *core.Shared) *string { return &s.Bot.Description }, Opts{
				Section: "bot_profile", Protected: true, Optional: true, MaxLen: maxBotDescription, Multiline: true,
			}),
		},
	}
}

// DefaultShared is the shared group's defaults: every log off, English, the bot
// online without a status and its description left alone.
func DefaultShared() core.Shared {
	return core.Shared{
		Locale: "en",
		Bot:    core.BotProfile{StatusType: core.BotStatusNone, Presence: core.BotOnline},
	}
}
