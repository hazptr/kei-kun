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
	keyAnnounce       = "announce"
	keyAnnounceChan   = "announce_channel"
	keyRewardMode     = "reward_mode"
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

// AnnounceMode is where level-ups are announced (ADR 0015 §16).
type AnnounceMode string

// The announcement modes.
const (
	// AnnounceOff announces nothing.
	AnnounceOff AnnounceMode = "off"
	// AnnounceHere announces in the channel of the member's last award in the batch, a thread
	// included (not necessarily the award that crossed the level).
	AnnounceHere AnnounceMode = "here"
	// AnnounceChannel announces in announce_channel.
	AnnounceChannel AnnounceMode = "channel"
)

// RewardMode is which reward roles a member holds (ADR 0015 §7).
type RewardMode string

// The reward modes.
const (
	// RewardStack holds every reward role whose level the member has reached.
	RewardStack RewardMode = "stack"
	// RewardReplace holds only the roles of the highest rewarded level reached.
	RewardReplace RewardMode = "replace"
)

// Settings are the module's settings (slices L1, L3 and L5 of ADR 0015 §2).
type Settings struct {
	// Shadow logs the role changes and the announcements and makes none; XP is counted either way.
	Shadow bool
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
	// Announce is where level-ups are announced.
	Announce AnnounceMode
	// AnnounceChannel is where they are announced in AnnounceChannel mode; 0 unset.
	AnnounceChannel snowflake.ID
	// RewardMode is which reward roles a member holds.
	RewardMode RewardMode
}

// DefaultSettings are the defaults: off, in shadow, one award of 15–25 XP per member per minute,
// rewards stacking, no announcements.
func DefaultSettings() Settings {
	return Settings{Shadow: true, Cooldown: time.Minute, XPMin: 15, XPMax: 25, RewardMode: RewardStack, Announce: AnnounceOff}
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
	const earning, rewards, announcements, exemptions = "earning", "rewards", "announcements", "exemptions"
	return settings.Spec[Settings]{
		Name:    "levels",
		Module:  "levels",
		Default: DefaultSettings,
		Fields: []settings.Field[Settings]{
			settings.Shadow(func(s *Settings) *bool { return &s.Shadow }),
			settings.Bool(keyEnabled, func(s *Settings) *bool { return &s.Enabled }, settings.Opts{Section: earning}),
			settings.Duration(keyCooldown, func(s *Settings) *time.Duration { return &s.Cooldown }, settings.Opts{Section: earning}),
			settings.Int(keyXPMin, func(s *Settings) *int { return &s.XPMin }, settings.Opts{Section: earning}),
			settings.Int(keyXPMax, func(s *Settings) *int { return &s.XPMax }, settings.Opts{Section: earning}),
			settings.Enum(keyRewardMode, func(s *Settings) *RewardMode { return &s.RewardMode }, []settings.Choice{
				{Value: string(RewardStack)}, {Value: string(RewardReplace)},
			}, settings.Opts{Section: rewards}),
			settings.Enum(keyAnnounce, func(s *Settings) *AnnounceMode { return &s.Announce }, []settings.Choice{
				{Value: string(AnnounceOff)}, {Value: string(AnnounceHere)}, {Value: string(AnnounceChannel)},
			}, settings.Opts{Section: announcements}),
			settings.Channel(keyAnnounceChan, func(s *Settings) *snowflake.ID { return &s.AnnounceChannel }, settings.Opts{
				Section: announcements, ChannelTypes: []discord.ChannelType{discord.ChannelTypeGuildText, discord.ChannelTypeGuildNews},
			}),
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
	if s.Announce == AnnounceChannel && s.AnnounceChannel == 0 {
		errs = append(errs, core.ErrRequiredWhen(keyAnnounceChan, keyAnnounce, string(AnnounceChannel)))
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
