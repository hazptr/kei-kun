package starboard

import (
	"errors"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/settings"
)

// The settings' keys.
const (
	keyChannel   = "channel"
	keyReactions = "reactions"
	keyNeeded    = "stars_needed"
	keyIgnored   = "ignored_channels"
)

const (
	minNeeded = 1
	maxNeeded = 50
	// maxIgnored is how many channels can be ignored.
	maxIgnored = 25
)

// Reactions is which reactions count.
type Reactions string

// The reactions that count: ⭐ alone, or any emoji, each member once.
const (
	ReactionsStar Reactions = "star"
	ReactionsAny  Reactions = "any"
)

// Settings are the module's settings.
type Settings struct {
	// Channel is the starboard; 0: none, so nothing is posted.
	Channel snowflake.ID
	// Reactions are those that count. A change is for new posts.
	Reactions Reactions
	// Needed are the stars that get a message on it: how many members reacted. A change is for new posts.
	Needed int
	// Ignored are the channels nothing is shown of, nor of threads under them.
	Ignored []snowflake.ID
}

// DefaultSettings are the defaults: no channel, 5 stars, ⭐ alone.
func DefaultSettings() Settings { return Settings{Reactions: ReactionsStar, Needed: 5} }

// sourceTypes are the types of channel a message can come from, threads aside.
func sourceTypes() []discord.ChannelType {
	return []discord.ChannelType{
		discord.ChannelTypeGuildText, discord.ChannelTypeGuildNews, discord.ChannelTypeGuildForum, discord.ChannelTypeGuildMedia,
		discord.ChannelTypeGuildVoice, discord.ChannelTypeGuildStageVoice,
	}
}

// SettingsSpec describes the module's settings group.
func SettingsSpec() settings.Spec[Settings] {
	const section = "starboard"
	return settings.Spec[Settings]{
		Name:    Name,
		Module:  Name,
		Default: DefaultSettings,
		Fields: []settings.Field[Settings]{
			settings.Channel(keyChannel, func(s *Settings) *snowflake.ID { return &s.Channel }, settings.Opts{
				Section: section, ChannelTypes: []discord.ChannelType{discord.ChannelTypeGuildText, discord.ChannelTypeGuildNews},
			}),
			settings.Enum(keyReactions, func(s *Settings) *Reactions { return &s.Reactions }, []settings.Choice{
				{Value: string(ReactionsStar)}, {Value: string(ReactionsAny)},
			}, settings.Opts{Section: section, Search: true}),
			settings.Int(keyNeeded, func(s *Settings) *int { return &s.Needed }, settings.Opts{Section: section}),
			settings.Channels(keyIgnored, func(s *Settings) *[]snowflake.ID { return &s.Ignored }, settings.Opts{
				Section: section, Search: true, ChannelTypes: sourceTypes(),
			}),
		},
	}
}

// Validate implements core.Settings: health names a channel that is missing.
func (s Settings) Validate() error {
	errs := core.CheckRoles(keyIgnored, s.Ignored)
	if s.Needed < minNeeded || s.Needed > maxNeeded {
		errs = append(errs, core.ErrBetween(keyNeeded, minNeeded, maxNeeded))
	}
	if len(s.Ignored) > maxIgnored {
		errs = append(errs, core.ErrAtMostItems(keyIgnored, maxIgnored))
	}
	return errors.Join(errs...)
}
