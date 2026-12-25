package quotes

import (
	"errors"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/settings"
)

const (
	keyExempt = "exempt_channels"
	// maxExempt is how many channels the setting takes.
	maxExempt = 25
)

// Settings are the module's settings.
type Settings struct {
	// Exempt are the channels nothing is quoted in, nor in threads under them.
	Exempt []snowflake.ID
}

// DefaultSettings are the defaults: every channel.
func DefaultSettings() Settings { return Settings{} }

// SettingsSpec describes the module's settings group.
func SettingsSpec() settings.Spec[Settings] {
	return settings.Spec[Settings]{
		Name:    Name,
		Module:  Name,
		Default: DefaultSettings,
		Fields: []settings.Field[Settings]{
			settings.Channels(keyExempt, func(s *Settings) *[]snowflake.ID { return &s.Exempt }, settings.Opts{
				Section: "quotes", Search: true, ChannelTypes: []discord.ChannelType{
					discord.ChannelTypeGuildText, discord.ChannelTypeGuildNews, discord.ChannelTypeGuildForum,
					discord.ChannelTypeGuildVoice, discord.ChannelTypeGuildStageVoice,
				},
			}),
		},
	}
}

// Validate implements core.Settings.
func (s Settings) Validate() error {
	errs := core.CheckRoles(keyExempt, s.Exempt)
	if len(s.Exempt) > maxExempt {
		errs = append(errs, core.ErrAtMostItems(keyExempt, maxExempt))
	}
	return errors.Join(errs...)
}
