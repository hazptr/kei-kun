package levels

import (
	"errors"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/settings"
)

// Setting keys that Validate names.
const (
	keyEnabled        = "enabled"
	keyCooldown       = "cooldown"
	keyXPMin          = "xp_min"
	keyXPMax          = "xp_max"
	keyExemptChannels = "exempt_channels"
	keyExemptRoles    = "exempt_roles"
)

// Bounds of the settings (ADR 0015 §2).
const (
	minCooldown = 10 * time.Second
	maxCooldown = time.Hour
	minAward    = 1
	maxAward    = 1000
	maxChannels = 25
	maxRoles    = 25
)

// Settings are the module's settings (slice L1's part of ADR 0015 §2).
type Settings struct {
	// Enabled off: no XP counted.
	Enabled bool
	// Cooldown is the least time between two awards to one member.
	Cooldown time.Duration
	// XPMin and XPMax bound an award, both included.
	XPMin, XPMax int
	// ExemptChannels earn no XP, nor do threads under them.
	ExemptChannels []snowflake.ID
	// ExemptRoles: a member with any of them earns no XP. Staff earn like anyone.
	ExemptRoles []snowflake.ID
}

// DefaultSettings are the defaults: off, one award of 15–25 XP per member per minute.
func DefaultSettings() Settings {
	return Settings{Cooldown: time.Minute, XPMin: 15, XPMax: 25}
}

// exemptChannelTypes are the channels exempt_channels takes: those members post in, threads
// following their parent.
func exemptChannelTypes() []discord.ChannelType {
	return []discord.ChannelType{
		discord.ChannelTypeGuildText, discord.ChannelTypeGuildNews, discord.ChannelTypeGuildForum,
		discord.ChannelTypeGuildVoice, discord.ChannelTypeGuildStageVoice,
	}
}

// SettingsSpec describes the module's settings group. exempt_roles is a plain role list in the
// exemptions section rather than settings.ExemptRoles, whose shared help says members are skipped
// like staff: staff earn XP here (ADR 0015 §2).
func SettingsSpec() settings.Spec[Settings] {
	const earning, exemptions = "earning", "exemptions"
	return settings.Spec[Settings]{
		Name:    "levels",
		Module:  "levels",
		Default: DefaultSettings,
		Fields: []settings.Field[Settings]{
			settings.Bool(keyEnabled, func(s *Settings) *bool { return &s.Enabled }, settings.Opts{Section: earning}),
			settings.Duration(keyCooldown, func(s *Settings) *time.Duration { return &s.Cooldown }, settings.Opts{Section: earning}),
			settings.Int(keyXPMin, func(s *Settings) *int { return &s.XPMin }, settings.Opts{Section: earning}),
			settings.Int(keyXPMax, func(s *Settings) *int { return &s.XPMax }, settings.Opts{Section: earning}),
			settings.Channels(keyExemptChannels, func(s *Settings) *[]snowflake.ID { return &s.ExemptChannels }, settings.Opts{
				Section: exemptions, ChannelTypes: exemptChannelTypes(),
			}),
			settings.Roles(keyExemptRoles, func(s *Settings) *[]snowflake.ID { return &s.ExemptRoles }, settings.Opts{Section: exemptions}),
		},
	}
}

// Validate reports what the module can't work with, by setting key.
func (s Settings) Validate() error {
	var errs []error
	if s.Cooldown < minCooldown || s.Cooldown > maxCooldown {
		errs = append(errs, core.ErrBetween(keyCooldown, minCooldown, maxCooldown))
	}
	if s.XPMin < minAward || s.XPMin > maxAward {
		errs = append(errs, core.ErrBetween(keyXPMin, minAward, maxAward))
	}
	switch {
	case s.XPMax < minAward || s.XPMax > maxAward:
		errs = append(errs, core.ErrBetween(keyXPMax, minAward, maxAward))
	case s.XPMax < s.XPMin:
		errs = append(errs, core.ErrAtLeast(keyXPMax, s.XPMin))
	}
	errs = append(errs, core.CheckRoles(keyExemptChannels, s.ExemptChannels)...)
	if len(s.ExemptChannels) > maxChannels {
		errs = append(errs, core.ErrAtMostItems(keyExemptChannels, maxChannels))
	}
	errs = append(errs, core.CheckRoles(keyExemptRoles, s.ExemptRoles)...)
	if len(s.ExemptRoles) > maxRoles {
		errs = append(errs, core.ErrAtMostItems(keyExemptRoles, maxRoles))
	}
	return errors.Join(errs...)
}
