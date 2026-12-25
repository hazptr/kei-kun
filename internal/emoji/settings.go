package emoji

import (
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/settings"
)

// Setting keys.
const (
	keySevenTV = "seventv"
	keyBTTV    = "bttv"
	keyVote    = "vote_channel"
)

// Settings are the emoji group (ADR 0022 §5): each outside source on or off, and the vote channel. Read per use.
type Settings struct {
	// SevenTV is 7TV: /emoji 7tv, its autocomplete, 7TV links and the dashboard's search.
	SevenTV bool
	// BTTV is BetterTTV links.
	BTTV bool
	// VoteChannel is where the votes on suggested emoji are; 0: members can't suggest any.
	VoteChannel snowflake.ID
}

// DefaultSettings are the defaults: both sources on, no vote channel.
func DefaultSettings() Settings { return Settings{SevenTV: true, BTTV: true} }

// SettingsSpec describes the emoji group.
func SettingsSpec() settings.Spec[Settings] {
	const sources, votes = "sources", "votes"
	return settings.Spec[Settings]{
		Name:    Name,
		Module:  Name,
		Default: DefaultSettings,
		Fields: []settings.Field[Settings]{
			settings.Bool(keySevenTV, func(s *Settings) *bool { return &s.SevenTV }, settings.Opts{Section: sources}),
			settings.Bool(keyBTTV, func(s *Settings) *bool { return &s.BTTV }, settings.Opts{Section: sources}),
			settings.Channel(keyVote, func(s *Settings) *snowflake.ID { return &s.VoteChannel }, settings.Opts{
				Section: votes, ChannelTypes: []discord.ChannelType{discord.ChannelTypeGuildText}, Search: true,
			}),
		},
	}
}

// Validate implements core.Settings: every value works.
func (Settings) Validate() error { return nil }

// sourceOn reports whether k's source is switched on; Discord emoji and uploads always are.
func (s *Settings) sourceOn(k Kind) bool {
	switch k {
	case Kind7TV:
		return s.SevenTV
	case KindBTTV:
		return s.BTTV
	case KindDiscord, KindAttachment, KindVote:
	}
	return true
}
