package welcome

import (
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/reply"
	"github.com/hazptr/kei-kun/internal/settings"
)

// The settings' keys.
const (
	keyChannel = "channel"
	keyTag     = "tag"
)

// Settings are the module's settings.
type Settings struct {
	// Channel is where welcomes are posted; 0: nowhere.
	Channel snowflake.ID
	// Tag is the name or an alias of the tag that is the message; "": none.
	Tag string
}

// DefaultSettings are the defaults: no channel and no tag, so nothing is posted.
func DefaultSettings() Settings { return Settings{} }

// SettingsSpec describes the module's settings group.
func SettingsSpec() settings.Spec[Settings] {
	const message = "message"
	return settings.Spec[Settings]{
		Name:    Name,
		Module:  Name,
		Default: DefaultSettings,
		Fields: []settings.Field[Settings]{
			settings.Channel(keyChannel, func(s *Settings) *snowflake.ID { return &s.Channel }, settings.Opts{
				Section: message, ChannelTypes: []discord.ChannelType{discord.ChannelTypeGuildText, discord.ChannelTypeGuildNews},
			}),
			settings.String(keyTag, func(s *Settings) *string { return &s.Tag }, settings.Opts{
				Section: message, Optional: true, MaxLen: reply.MaxName,
			}),
		},
	}
}

// Validate implements core.Settings: health names a channel or a tag that is missing.
func (Settings) Validate() error { return nil }
