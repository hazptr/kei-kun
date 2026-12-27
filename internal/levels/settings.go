package levels

import (
	"errors"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/posthere"
	"github.com/hazptr/kei-kun/internal/settings"
)

// Setting keys that Validate names.
const (
	keyCooldown       = "cooldown"
	keyXPMin          = "xp_min"
	keyXPMax          = "xp_max"
	keyExemptChannels = "exempt_channels"
	keyAnnounce       = "announce"
	keyAnnounceChan   = "announce_channel"
	keyAnnounceLevels = "announce_levels"
	keyRewardRoles    = "reward_roles"
	keyRewardMode     = "reward_mode"
	keyRankAnswers    = "rank_answers"
	keyBoardAnswers   = "leaderboard_answers"
)

// Bounds of the settings (ADR 0015 §2).
const (
	minCooldown = 10 * time.Second
	maxCooldown = time.Hour
	minAward    = 1
	maxAward    = 1000
	maxChannels = 25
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

// AnnounceLevels is which level-ups are announced (ADR 0015 §16).
type AnnounceLevels string

// The choices of announce_levels.
const (
	// AnnounceAll announces every level-up.
	AnnounceAll AnnounceLevels = "all"
	// AnnounceRoles announces those that pass a reward the bot can give, naming its role.
	AnnounceRoles AnnounceLevels = "roles"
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

// Settings are the module's settings (ADR 0015 §2).
type Settings struct {
	// Cooldown is the least time between two awards to one member.
	Cooldown time.Duration
	// XPMin and XPMax bound an award, both included.
	XPMin, XPMax int
	// ExemptChannels earn no XP, nor do threads under them.
	ExemptChannels []snowflake.ID
	// Announce is where level-ups are announced.
	Announce AnnounceMode
	// AnnounceChannel is where they are announced in AnnounceChannel mode; 0 unset.
	AnnounceChannel snowflake.ID
	// AnnounceLevels is which level-ups are announced.
	AnnounceLevels AnnounceLevels
	// RewardRoles is whether role syncs change roles. Off, a sync due is dropped, not kept for later.
	RewardRoles bool
	// RewardMode is which reward roles a member holds.
	RewardMode RewardMode
	// RankAnswers and LeaderboardAnswers are where /rank and /leaderboard answer.
	RankAnswers, LeaderboardAnswers posthere.Answers
}

// DefaultSettings are the defaults: one award of 15–25 XP per member per minute, no role changes, rewards
// stacking, no announcements (every level, once on), private answers.
func DefaultSettings() Settings {
	return Settings{
		Cooldown: time.Minute, XPMin: 15, XPMax: 25, RewardMode: RewardStack, Announce: AnnounceOff, AnnounceLevels: AnnounceAll,
		RankAnswers: posthere.Private, LeaderboardAnswers: posthere.Private,
	}
}

// exemptChannelTypes are the channels exempt_channels takes: those members post in, threads
// following their parent.
func exemptChannelTypes() []discord.ChannelType {
	return []discord.ChannelType{
		discord.ChannelTypeGuildText, discord.ChannelTypeGuildNews, discord.ChannelTypeGuildForum,
		discord.ChannelTypeGuildVoice, discord.ChannelTypeGuildStageVoice,
	}
}

// SettingsSpec describes the module's settings group; levels.no_xp shows as a line closing the
// exemptions section (ADR 0018 §8).
func SettingsSpec() settings.Spec[Settings] {
	const earning, rewards, announcements, commands, exemptions = "earning", "rewards", "announcements", "commands", "exemptions"
	return settings.Spec[Settings]{
		Name:    "levels",
		Module:  "levels",
		Default: DefaultSettings,
		Fields: []settings.Field[Settings]{
			// In the page's order: what staff change first.
			settings.Enum(keyAnnounce, func(s *Settings) *AnnounceMode { return &s.Announce }, []settings.Choice{
				{Value: string(AnnounceOff)}, {Value: string(AnnounceHere)}, {Value: string(AnnounceChannel)},
			}, settings.Opts{Section: announcements, Search: true}),
			settings.Channel(keyAnnounceChan, func(s *Settings) *snowflake.ID { return &s.AnnounceChannel }, settings.Opts{
				Section: announcements, Search: true, ChannelTypes: []discord.ChannelType{discord.ChannelTypeGuildText, discord.ChannelTypeGuildNews},
				When: settings.When{Key: keyAnnounce, Values: []string{string(AnnounceChannel)}},
			}),
			settings.Enum(keyAnnounceLevels, func(s *Settings) *AnnounceLevels { return &s.AnnounceLevels }, []settings.Choice{
				{Value: string(AnnounceAll)}, {Value: string(AnnounceRoles)},
			}, settings.Opts{
				Section: announcements, Search: true,
				When: settings.When{Key: keyAnnounce, Values: []string{string(AnnounceHere), string(AnnounceChannel)}},
			}),
			settings.Duration(keyCooldown, func(s *Settings) *time.Duration { return &s.Cooldown }, settings.Opts{Section: earning, Search: true}),
			settings.Int(keyXPMin, func(s *Settings) *int { return &s.XPMin }, settings.Opts{Section: earning, Search: true}),
			settings.Int(keyXPMax, func(s *Settings) *int { return &s.XPMax }, settings.Opts{Section: earning, Search: true}),
			settings.Bool(keyRewardRoles, func(s *Settings) *bool { return &s.RewardRoles }, settings.Opts{Section: rewards, Search: true}),
			// Without When: Shadow logs what it would do with it whatever reward_roles says.
			settings.Enum(keyRewardMode, func(s *Settings) *RewardMode { return &s.RewardMode }, []settings.Choice{
				{Value: string(RewardStack)}, {Value: string(RewardReplace)},
			}, settings.Opts{Section: rewards, Search: true}),
			settings.Channels(keyExemptChannels, func(s *Settings) *[]snowflake.ID { return &s.ExemptChannels }, settings.Opts{
				Section: exemptions, Search: true, ChannelTypes: exemptChannelTypes(),
			}),
			settings.Enum(keyRankAnswers, func(s *Settings) *posthere.Answers { return &s.RankAnswers }, posthere.Choices(), settings.Opts{Section: commands, Search: true}),
			settings.Enum(keyBoardAnswers, func(s *Settings) *posthere.Answers { return &s.LeaderboardAnswers }, posthere.Choices(), settings.Opts{Section: commands, Search: true}),
		},
		Scopes: []settings.ScopeRef{{Scope: ScopeNoXP, Section: exemptions}},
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
	return errors.Join(errs...)
}
