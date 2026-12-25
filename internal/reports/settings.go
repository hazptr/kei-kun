package reports

import (
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/settings"
)

// Setting keys. KeyChannel is read by main too: nobody may purge the channel.
const (
	KeyChannel = "channel"
	keyRole    = "role"
)

// Settings are the module's settings.
type Settings struct {
	Channel snowflake.ID // where the reports go; 0: nowhere, so none is taken
	Role    snowflake.ID // pinged by a new report; 0: nobody
}

// DefaultSettings are the defaults: no channel, no role.
func DefaultSettings() Settings { return Settings{} }

// SettingsSpec describes the module's settings group. The channel is protected: it decides who reads
// the reporters' names.
func SettingsSpec() settings.Spec[Settings] {
	const section = "reports"
	return settings.Spec[Settings]{
		Name:    Name,
		Module:  Name,
		Default: DefaultSettings,
		Fields: []settings.Field[Settings]{
			settings.Channel(KeyChannel, func(s *Settings) *snowflake.ID { return &s.Channel }, settings.Opts{
				Section: section, Protected: true, ChannelTypes: []discord.ChannelType{discord.ChannelTypeGuildText},
			}),
			settings.Role(keyRole, func(s *Settings) *snowflake.ID { return &s.Role }, settings.Opts{Section: section, Search: true}),
		},
	}
}

// Validate implements core.Settings: no channel yet is health's to name.
func (Settings) Validate() error { return nil }
