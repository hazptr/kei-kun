package antispam

import (
	"errors"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/settings"
)

// Setting keys that Validate names.
const (
	keyHoneypotAction         = "honeypot_action"
	keyHoneypotDeleteMessages = "honeypot_delete_messages"
	keyDuplicateChannels      = "duplicate_channels"
	keyDuplicateWindow        = "duplicate_window"
	keyDuplicateMinTextLength = "duplicate_min_text_length"
	keyDuplicateTimeout       = "duplicate_timeout"
	keyExemptRoles            = "exempt_roles"
)

// Settings are anti-spam's settings.
type Settings struct {
	Shadow      bool           // log what would happen, act on nothing
	ExemptRoles []snowflake.ID // members with any of these are skipped like staff

	HoneypotChannel    snowflake.ID
	HoneypotAction     Action
	HoneypotDeleteSpan time.Duration // message history deleted with the ban

	Dup           DupConfig
	DupMinTextLen int
	DupTimeout    time.Duration
	AlertRoleID   snowflake.ID // pinged on duplicate alerts; optional
}

// Validate reports values Discord or the detector can't work with, by setting key.
func (s Settings) Validate() error {
	errs := core.CheckRoles(keyExemptRoles, s.ExemptRoles)
	switch {
	case s.HoneypotDeleteSpan < 0 || s.HoneypotDeleteSpan > duration.MaxBanDelete:
		errs = append(errs, core.ErrBetween(keyHoneypotDeleteMessages, 0, duration.MaxBanDelete))
	case s.HoneypotAction == ActionSoftban && s.HoneypotDeleteSpan == 0:
		errs = append(errs, core.ErrAboveZeroWhen(keyHoneypotDeleteMessages, keyHoneypotAction, string(ActionSoftban)))
	}
	if s.DupTimeout < time.Second || s.DupTimeout > duration.MaxTimeout {
		errs = append(errs, core.ErrBetween(keyDuplicateTimeout, time.Second, duration.MaxTimeout))
	}
	if s.Dup.Channels < 2 {
		errs = append(errs, core.ErrAtLeast(keyDuplicateChannels, 2))
	}
	if s.Dup.Window <= 0 {
		errs = append(errs, core.ErrAboveZero(keyDuplicateWindow))
	}
	if s.DupMinTextLen < 1 {
		errs = append(errs, core.ErrAtLeast(keyDuplicateMinTextLength, 1))
	}
	return errors.Join(errs...)
}

// DefaultSettings are anti-spam's defaults: shadow mode on and no honeypot channel, so a fresh
// install acts on nothing.
func DefaultSettings() Settings {
	return Settings{
		Shadow:             true,
		HoneypotAction:     ActionBan,
		HoneypotDeleteSpan: time.Hour,
		Dup:                DupConfig{Channels: 3, Window: 30 * time.Second},
		DupMinTextLen:      10,
		DupTimeout:         time.Hour,
	}
}

// SettingsSpec describes anti-spam's settings group; its text is locales/en/antispam.json's.
func SettingsSpec() settings.Spec[Settings] {
	const honeypot, dup, alerts = "honeypot", "duplicates", "alerts"
	return settings.Spec[Settings]{
		Name:    "antispam",
		Module:  "antispam",
		Default: DefaultSettings,
		Fields: []settings.Field[Settings]{
			settings.Shadow(func(s *Settings) *bool { return &s.Shadow }),
			settings.Channel("honeypot_channel", func(s *Settings) *snowflake.ID { return &s.HoneypotChannel }, settings.Opts{
				Section:      honeypot,
				ChannelTypes: []discord.ChannelType{discord.ChannelTypeGuildText, discord.ChannelTypeGuildForum},
			}),
			settings.Enum(keyHoneypotAction, func(s *Settings) *Action { return &s.HoneypotAction },
				[]settings.Choice{{Value: string(ActionBan)}, {Value: string(ActionSoftban)}}, settings.Opts{Section: honeypot}),
			settings.Duration(keyHoneypotDeleteMessages, func(s *Settings) *time.Duration { return &s.HoneypotDeleteSpan }, settings.Opts{Section: honeypot}),
			settings.Int(keyDuplicateChannels, func(s *Settings) *int { return &s.Dup.Channels }, settings.Opts{Section: dup}),
			settings.Duration(keyDuplicateWindow, func(s *Settings) *time.Duration { return &s.Dup.Window }, settings.Opts{Section: dup}),
			settings.Int(keyDuplicateMinTextLength, func(s *Settings) *int { return &s.DupMinTextLen }, settings.Opts{Section: dup}),
			settings.Duration(keyDuplicateTimeout, func(s *Settings) *time.Duration { return &s.DupTimeout }, settings.Opts{Section: dup}),
			settings.Role("alert_role", func(s *Settings) *snowflake.ID { return &s.AlertRoleID }, settings.Opts{Section: alerts}),
			settings.ExemptRoles(func(s *Settings) *[]snowflake.ID { return &s.ExemptRoles }),
		},
	}
}
