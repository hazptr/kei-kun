package updates

import (
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/settings"
)

const keyChannel = "channel"

// Settings are the module's settings.
type Settings struct {
	// Channel is where new updates are posted; 0: none, so nothing is.
	Channel snowflake.ID
}

// DefaultSettings are the defaults: no channel.
func DefaultSettings() Settings { return Settings{} }

// SettingsSpec describes the module's settings group.
func SettingsSpec() settings.Spec[Settings] {
	return settings.Spec[Settings]{
		Name:    Name,
		Module:  Name,
		Default: DefaultSettings,
		Fields: []settings.Field[Settings]{
			settings.Channel(keyChannel, func(s *Settings) *snowflake.ID { return &s.Channel }, settings.Opts{
				Section: "posts", ChannelTypes: channelTypes(),
			}),
		},
	}
}

// channelTypes are the types of channel updates can be posted in.
func channelTypes() []discord.ChannelType {
	return []discord.ChannelType{discord.ChannelTypeGuildText, discord.ChannelTypeGuildNews}
}

// Validate implements core.Settings: health names a channel that is missing.
func (Settings) Validate() error { return nil }

var _ core.Settings = Settings{}
