package tags

import (
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/settings"
)

// Setting keys that Validate names.
const (
	// KeyPrefix is the prefixes' key, which main reads for the saved commands too.
	KeyPrefix    = "prefix"
	keyCooldown  = "cooldown"
	keyReplyPing = "reply_ping"
)

// Bounds of the settings (ADR 0016).
const (
	maxPrefixes = 5
	maxPrefix   = 5 // characters of each
	maxCooldown = 10 * time.Minute
)

// Settings are the module's settings.
type Settings struct {
	// Prefix holds the prefixes that start a tag call in a message ("!cf"), separated by a space;
	// "" turns the prefix form off.
	Prefix string
	// Cooldown is a channel's quiet time after a tag was posted there; 0 is none.
	Cooldown time.Duration
	// ReplyPing pings the member a prefix call replied to and those it mentions, in the tag's reply.
	ReplyPing bool
}

// DefaultSettings are the defaults: the "!" prefix, a 5 s cooldown, reply pings on.
func DefaultSettings() Settings {
	return Settings{Prefix: "!", Cooldown: 5 * time.Second, ReplyPing: true}
}

// SettingsSpec describes the module's settings group.
func SettingsSpec() settings.Spec[Settings] {
	const calls = "calls"
	return settings.Spec[Settings]{
		Name:    "tags",
		Module:  "tags",
		Default: DefaultSettings,
		Fields: []settings.Field[Settings]{
			settings.String(KeyPrefix, func(s *Settings) *string { return &s.Prefix }, settings.Opts{
				Section: calls, Search: true, Optional: true, Words: true,
			}),
			settings.Duration(keyCooldown, func(s *Settings) *time.Duration { return &s.Cooldown }, settings.Opts{Section: calls, Search: true}),
			settings.Bool(keyReplyPing, func(s *Settings) *bool { return &s.ReplyPing }, settings.Opts{Section: calls, Search: true}),
		},
	}
}

// Validate reports what the module can't work with, by setting key.
func (s Settings) Validate() error {
	var errs []error
	prefixes := strings.Fields(s.Prefix)
	if len(prefixes) > maxPrefixes {
		errs = append(errs, core.ErrAtMostItems(KeyPrefix, maxPrefixes))
	}
	if slices.ContainsFunc(prefixes, func(p string) bool { return utf8.RuneCountInString(p) > maxPrefix }) {
		errs = append(errs, core.ErrEntryTooLong(KeyPrefix, maxPrefix))
	}
	if s.Cooldown < 0 || s.Cooldown > maxCooldown {
		errs = append(errs, core.ErrBetween(keyCooldown, time.Duration(0), maxCooldown))
	}
	return errors.Join(errs...)
}

// OnNote is the note the module's mode control shows under On.
func OnNote() core.Msg { return msgOnNote() }
