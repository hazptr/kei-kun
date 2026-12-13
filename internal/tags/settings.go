package tags

import (
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/settings"
)

// Setting keys that Validate names.
const (
	keyPrefix       = "prefix"
	keyManagerRoles = "manager_roles"
	keyCooldown     = "cooldown"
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
	// ManagerRoles may create, edit and delete tags, besides staff; empty: members with Manage
	// Messages.
	ManagerRoles []snowflake.ID
	// Cooldown is a channel's quiet time after a tag was posted there; 0 is none.
	Cooldown time.Duration
}

// DefaultSettings are the defaults: shadow mode, the "!" prefix, a 5 s cooldown.
func DefaultSettings() Settings {
	return Settings{Shadow: true, Prefix: "!", Cooldown: 5 * time.Second}
}

// SettingsSpec describes the module's settings group.
func SettingsSpec() settings.Spec[Settings] {
	const calls, managers = "calls", "managers"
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
			settings.Roles(keyManagerRoles, func(s *Settings) *[]snowflake.ID { return &s.ManagerRoles }, settings.Opts{
				Section: managers,
			}),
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
	errs = append(errs, core.CheckRoles(keyManagerRoles, s.ManagerRoles)...)
	return errors.Join(errs...)
}
