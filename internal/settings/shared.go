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

// The bounds of who runs the bot and the contact, a line each on the privacy page.
const (
	maxOperator = 100
	maxContact  = 200
)

// SharedSpec is the spec of core.Shared, the group several modules use: the mod log's channel
// (unset, that log is off; UnsetOff: forms show Off), the server's language, the bot's profile and the privacy page's contact. locales are the
// shipped locales (the catalog's manifest), the language's choices: each a tag and the
// language's own name. Its text is locales/en/shared.json's.
func SharedSpec(locales []LiteralChoice) Spec[core.Shared] {
	return Spec[core.Shared]{
		Name:    "shared",
		Module:  "core",
		Default: DefaultShared,
		Fields: []Field[core.Shared]{
			// Protected: staff could otherwise turn the mod log off.
			Channel("log_mod", func(s *core.Shared) *snowflake.ID { return &s.Logs.Mod }, Opts{
				Section: "log_channels", Search: true, ChannelTypes: LogChannelTypes(), Protected: true, UnsetOff: true,
			}),
			// Protected, like the mod log: it sets the language of every post. A stored
			// tag no longer shipped reads as English rather than taking the modules down.
			LiteralEnum("locale", func(s *core.Shared) *string { return &s.Locale }, locales, Opts{
				Section: "language", Search: true, Protected: true, StaleAsDefault: true,
			}),
			// Protected: everyone who meets the bot reads them.
			Enum(core.KeyBotStatusType, func(s *core.Shared) *core.BotStatusType { return &s.Bot.StatusType }, []Choice{
				{Value: string(core.BotStatusNone)},
				{Value: string(core.BotStatusCustom)},
				{Value: string(core.BotStatusPlaying)},
				{Value: string(core.BotStatusWatching)},
				{Value: string(core.BotStatusListening)},
				{Value: string(core.BotStatusCompeting)},
			}, Opts{Section: "bot_profile", Search: true, Protected: true}),
			String(core.KeyBotStatusText, func(s *core.Shared) *string { return &s.Bot.StatusText }, Opts{
				Section: "bot_profile", Protected: true, Optional: true, MaxLen: maxBotStatus,
				When: When{Key: core.KeyBotStatusType, Values: []string{
					string(core.BotStatusCustom), string(core.BotStatusPlaying), string(core.BotStatusWatching),
					string(core.BotStatusListening), string(core.BotStatusCompeting),
				}},
			}),
			Enum("bot_presence", func(s *core.Shared) *core.BotPresence { return &s.Bot.Presence }, []Choice{
				{Value: string(core.BotOnline)}, {Value: string(core.BotIdle)}, {Value: string(core.BotDND)},
			}, Opts{Section: "bot_profile", Protected: true}),
			String(core.KeyBotDescription, func(s *core.Shared) *string { return &s.Bot.Description }, Opts{
				Section: "bot_profile", Search: true, Protected: true, Optional: true, MaxLen: maxBotDescription, Multiline: true,
			}),
			// Protected: they are on a public page, in the name of who runs the bot.
			String("privacy_operator", func(s *core.Shared) *string { return &s.Operator }, Opts{
				Section: "privacy", Search: true, Protected: true, Optional: true, MaxLen: maxOperator,
			}),
			String("privacy_contact", func(s *core.Shared) *string { return &s.Contact }, Opts{
				Section: "privacy", Search: true, Protected: true, Optional: true, MaxLen: maxContact,
			}),
		},
	}
}

// DefaultShared is the shared group's defaults: no mod log, English, the bot
// online without a status and its description left alone.
func DefaultShared() core.Shared {
	return core.Shared{
		Locale: "en",
		Bot:    core.BotProfile{StatusType: core.BotStatusNone, Presence: core.BotOnline},
	}
}

// LogChannelTypes are the channel types a log can go to: text and announcement.
func LogChannelTypes() []discord.ChannelType {
	return []discord.ChannelType{discord.ChannelTypeGuildText, discord.ChannelTypeGuildNews}
}
