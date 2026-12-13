package settings

import (
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
)

// SharedSpec is the spec of core.Shared, the group several modules use: staff roles, the log
// channels and the server's language. Unset log channels turn that log off. locales are the
// shipped locales (the catalog's manifest), the language's choices: each a tag and the
// language's own name. Its text is locales/en/shared.json's.
func SharedSpec(locales []LiteralChoice) Spec[core.Shared] {
	logs := []discord.ChannelType{discord.ChannelTypeGuildText, discord.ChannelTypeGuildNews}
	logChannel := func(key string, f func(*core.LogChannels) *snowflake.ID) Field[core.Shared] {
		// Admin-only: staff could otherwise send logged message content elsewhere or turn
		// the mod log off.
		return Channel(key, func(s *core.Shared) *snowflake.ID { return f(&s.Logs) }, Opts{
			Section: "log_channels", ChannelTypes: logs, AdminOnly: true,
		})
	}
	return Spec[core.Shared]{
		Name:    "shared",
		Module:  "core",
		Default: DefaultShared,
		Fields: []Field[core.Shared]{
			Roles("staff_roles", func(s *core.Shared) *[]snowflake.ID { return &s.StaffRoles }, Opts{
				Section: "staff",
				// Staff can't make others staff: only the owner and Administrators change it.
				AdminOnly: true,
			}),
			logChannel("log_messages", func(l *core.LogChannels) *snowflake.ID { return &l.Messages }),
			logChannel("log_members", func(l *core.LogChannels) *snowflake.ID { return &l.Members }),
			logChannel("log_member_updates", func(l *core.LogChannels) *snowflake.ID { return &l.MemberUpdates }),
			logChannel("log_mod", func(l *core.LogChannels) *snowflake.ID { return &l.Mod }),
			// Admin-only, like the log channels: it sets the language of every post. A stored
			// tag no longer shipped reads as English rather than taking the modules down.
			LiteralEnum("locale", func(s *core.Shared) *string { return &s.Locale }, locales, Opts{
				Section: "language", AdminOnly: true, StaleAsDefault: true,
			}),
		},
	}
}

// DefaultShared is the shared group's defaults: no staff roles, every log off, English.
func DefaultShared() core.Shared {
	return core.Shared{Locale: "en"}
}
