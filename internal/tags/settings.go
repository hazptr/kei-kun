package tags

import (
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/settings"
)

// Setting keys that Validate names.
const (
	keyPrefix    = "prefix"
	keyCooldown  = "cooldown"
	keyReplyPing = "reply_ping"
)

// Bounds of the settings (ADR 0016).
const (
	maxPrefix   = 5
	maxCooldown = 10 * time.Minute
)

// Settings are the module's settings.
type Settings struct {
	// Shadow logs what the prefix form would answer and answers nothing; the commands work.
	Shadow bool
	// Prefix starts a tag call in a message ("!cf"); "" turns the prefix form off.
	Prefix string
	// Cooldown is a channel's quiet time after a tag was posted there; 0 is none.
	Cooldown time.Duration
	// ReplyPing pings the member a prefix call replied to, in the tag's reply.
	ReplyPing bool
}

// DefaultSettings are the defaults: shadow mode, the "!" prefix, a 5 s cooldown, reply pings on.
func DefaultSettings() Settings {
	return Settings{Shadow: true, Prefix: "!", Cooldown: 5 * time.Second, ReplyPing: true}
}

// SettingsSpec describes the module's settings group.
func SettingsSpec() settings.Spec[Settings] {
	const calls = "calls"
	return settings.Spec[Settings]{
		Name:    "tags",
		Module:  "tags",
		Default: DefaultSettings,
		Fields: []settings.Field[Settings]{
			settings.Shadow(func(s *Settings) *bool { return &s.Shadow }),
			settings.String(keyPrefix, func(s *Settings) *string { return &s.Prefix }, settings.Opts{
				Section: calls, Optional: true, MaxLen: maxPrefix,
			}),
			settings.Duration(keyCooldown, func(s *Settings) *time.Duration { return &s.Cooldown }, settings.Opts{Section: calls}),
			settings.Bool(keyReplyPing, func(s *Settings) *bool { return &s.ReplyPing }, settings.Opts{Section: calls}),
		},
	}
}

// Validate reports what the module can't work with, by setting key.
func (s Settings) Validate() error {
	var errs []error
	if i := strings.IndexFunc(s.Prefix, unicode.IsSpace); i >= 0 {
		r, _ := utf8.DecodeRuneInString(s.Prefix[i:])
		errs = append(errs, core.ErrForbiddenChar(keyPrefix, string(r)))
	}
	if s.Cooldown < 0 || s.Cooldown > maxCooldown {
		errs = append(errs, core.ErrBetween(keyCooldown, time.Duration(0), maxCooldown))
	}
	return errors.Join(errs...)
}
