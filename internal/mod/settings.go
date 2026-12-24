package mod

import (
	"errors"
	"strings"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/reply"
	"github.com/hazptr/kei-kun/internal/settings"
)

// Setting keys: those of Settings, and of a SavedTimeout.
const (
	keyNativeCases   = "native_cases"
	KeySavedTimeouts = "saved_timeouts"

	// FieldName is a saved timeout's name, which main reads from the stored value for Tags.
	FieldName     = "name"
	fieldDuration = "duration"
	fieldReason   = "reason"
	fieldRoles    = "roles"
)

// Bounds of the saved timeouts (ADR 0034 §1).
const (
	maxSavedTimeouts = 25
	maxSavedRoles    = 25
	maxSavedReason   = 512 // characters
	minSavedDuration = time.Minute
)

// Settings are the mod group.
type Settings struct {
	// NativeCases opens a case for each ban, unban, kick and timeout done outside the bot (native.go).
	NativeCases bool
	// SavedTimeouts are the timeouts given by name in a message ("!name @member", saved.go).
	SavedTimeouts []SavedTimeout
}

// SavedTimeout is a timeout with a saved length and reason (ADR 0034).
type SavedTimeout struct {
	Name     string // one word; unique by reply.FoldName
	Duration time.Duration
	Reason   string // one line; "" for none
	// Roles are the roles whose members may use it, besides who holds mod.timeout.
	Roles []snowflake.ID
}

// DefaultSettings are the defaults: native cases on, no saved timeouts.
func DefaultSettings() Settings { return Settings{NativeCases: true} }

// Validate implements core.Settings: the saved timeouts' names, lengths, reasons and roles.
func (s Settings) Validate() error {
	var errs []error
	names := make(map[string]int, len(s.SavedTimeouts))
	for i := range s.SavedTimeouts {
		t, n := &s.SavedTimeouts[i], i+1
		field := func(f string) string { return core.ItemField(KeySavedTimeouts, n, f) }
		errs = append(errs, checkSavedName(field(FieldName), t.Name)...)
		key := reply.FoldName(t.Name)
		if first, ok := names[key]; ok {
			errs = append(errs, core.ErrSameKey(field(FieldName), first))
		} else {
			names[key] = n
		}
		if t.Duration < minSavedDuration || t.Duration > duration.MaxTimeout {
			errs = append(errs, core.ErrBetween(field(fieldDuration), minSavedDuration, duration.MaxTimeout))
		}
		if at := strings.IndexAny(t.Reason, "\n\r\t"); at >= 0 {
			errs = append(errs, core.ErrForbiddenChar(field(fieldReason), t.Reason[at:at+1]))
		}
		if len(t.Roles) > maxSavedRoles {
			errs = append(errs, core.ErrAtMostItems(field(fieldRoles), maxSavedRoles))
		}
		errs = append(errs, core.CheckRoles(field(fieldRoles), t.Roles)...)
	}
	return errors.Join(errs...)
}

// checkSavedName checks a name by a tag name's rules: one word a message can hold, not only dots
// (decoding refused a blank or long one).
func checkSavedName(key, name string) []error {
	for _, r := range name {
		if !reply.NameChars(string(r)) {
			return []error{core.ErrForbiddenChar(key, string(r))}
		}
	}
	if strings.Trim(name, ".") == "" {
		return []error{core.ErrForbiddenChar(key, ".")}
	}
	return nil
}

// SettingsSpec describes the mod group. Changing the saved timeouts needs settings.protected and
// mod.timeout too: they give what mod.timeout does to whoever they name.
func SettingsSpec() settings.Spec[Settings] {
	return settings.Spec[Settings]{
		Name:    "mod",
		Module:  "mod",
		Default: DefaultSettings,
		Fields: []settings.Field[Settings]{
			settings.Bool(keyNativeCases, func(s *Settings) *bool { return &s.NativeCases }, settings.Opts{Section: "cases"}),
			settings.Records(KeySavedTimeouts, func(s *Settings) *[]SavedTimeout { return &s.SavedTimeouts }, []settings.Field[SavedTimeout]{
				settings.String(FieldName, func(t *SavedTimeout) *string { return &t.Name },
					settings.Opts{MaxLen: reply.MaxName, NaturalKey: true}),
				settings.Duration(fieldDuration, func(t *SavedTimeout) *time.Duration { return &t.Duration }, settings.Opts{}),
				settings.String(fieldReason, func(t *SavedTimeout) *string { return &t.Reason },
					settings.Opts{MaxLen: maxSavedReason, Optional: true}),
				settings.Roles(fieldRoles, func(t *SavedTimeout) *[]snowflake.ID { return &t.Roles }, settings.Opts{}),
			}, settings.Opts{
				Section: "saved_timeouts", MaxItems: maxSavedTimeouts, Protected: true, Cap: CapTimeout,
			}),
		},
	}
}
