package core

import (
	"github.com/disgoorg/snowflake/v2"
)

// Settings is a module's settings group.
type Settings interface {
	Validate() error
}

// Source gives the current settings. Derive from Current per use, or rebuild what depends on
// it when the snapshot changes; never copy settings into a field at construction.
type Source[T Settings] interface {
	Current() T
}

// Fixed returns a Source that never changes: for tests, and for a stand-in when a stored group
// is invalid. Otherwise the bot passes live sources (settings.Live).
func Fixed[T Settings](v T) Source[T] {
	return fixed[T]{v: v}
}

type fixed[T Settings] struct{ v T }

func (f fixed[T]) Current() T { return f.v }

// Shared is the settings group several modules and services use. The guild ID is bootstrap
// configuration, not a setting.
type Shared struct {
	Logs LogChannels
	// Locale is the server's language, a shipped locale's tag ("en", "pt-BR"): the text
	// everyone reads (posts, public replies, reasons) and the fallback after a reader's own
	// language (ADR 0007 §2). "" (an invalid stored group's stand-in) is English.
	Locale string
	// Bot is the bot's own profile, seen by everyone.
	Bot BotProfile
	// Operator is who runs the bot, for its privacy page; "": the page names nobody.
	Operator string
	// Contact is where members ask about their data, a link or a line of text; "": there is no
	// privacy page.
	Contact string
}

// BotProfile is what Discord shows of the bot (package botprofile).
type BotProfile struct {
	// StatusType and StatusText are its status; "" and BotStatusNone are none.
	StatusType BotStatusType
	StatusText string
	Presence   BotPresence // "" is BotOnline
	// Description is its About Me; "": not managed, Discord keeps what it has.
	Description string
}

// BotStatusType is what the status text follows ("Playing ...").
type BotStatusType string

// The status types.
const (
	BotStatusNone      BotStatusType = "none"
	BotStatusCustom    BotStatusType = "custom" // the text alone
	BotStatusPlaying   BotStatusType = "playing"
	BotStatusWatching  BotStatusType = "watching"
	BotStatusListening BotStatusType = "listening"
	BotStatusCompeting BotStatusType = "competing"
)

// BotPresence is the bot's online status.
type BotPresence string

// The online statuses.
const (
	BotOnline BotPresence = "online"
	BotIdle   BotPresence = "idle"
	BotDND    BotPresence = "dnd"
)

// The keys of the profile's settings that messages and health name.
const (
	KeyBotStatusType  = "bot_status_type"
	KeyBotStatusText  = "bot_status_text"
	KeyBotDescription = "bot_description"
)

// LogChannels are the log channels several modules post to; a zero channel turns that log off.
// Logging's own are its settings.
type LogChannels struct {
	Mod snowflake.ID // bans, unbans, kicks, timeouts, cases and anti-spam alerts
}

// Validate checks that a status has its text; every value by itself is checked on decode.
func (s Shared) Validate() error {
	if t := s.Bot.StatusType; t != "" && t != BotStatusNone && s.Bot.StatusText == "" {
		return ErrRequiredWhen(KeyBotStatusText, KeyBotStatusType, string(t))
	}
	return nil
}

// CheckRoles reports zero or repeated IDs in the role list under key, as FieldErrors. Every
// role-list setting's Validate uses it.
func CheckRoles(key string, ids []snowflake.ID) []error {
	seen := make(map[snowflake.ID]bool, len(ids))
	var errs []error
	for _, id := range ids {
		switch {
		case id == 0:
			errs = append(errs, ErrContainsZero(key))
		case seen[id]:
			errs = append(errs, ErrListedTwice(key, id))
		}
		seen[id] = true
	}
	return errs
}
