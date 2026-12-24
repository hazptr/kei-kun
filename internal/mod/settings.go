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

// Setting keys: those of Settings, and of a SavedCommand.
const (
	keyNativeCases   = "native_cases"
	KeySavedCommands = "saved_commands"

	// FieldName is a saved command's name, which main reads from the stored value for Tags.
	FieldName     = "name"
	fieldCommand  = "command"
	fieldDuration = "duration"
	fieldRoles    = "roles"
	fieldReason   = "reason"
)

// Bounds of the saved commands (ADR 0035 §1).
const (
	maxSavedCommands = 25
	maxSavedRoles    = 25
	maxSavedReason   = 512 // characters
	minSavedDuration = time.Minute
)

// Settings are the mod group.
type Settings struct {
	// NativeCases opens a case for each ban, unban, kick and timeout done outside the bot (native.go).
	NativeCases bool
	// SavedCommands are the actions taken by name in a message ("!name @member", saved.go).
	SavedCommands []SavedCommand
}

// SavedCommand is a warning, timeout or kick with a saved reason (ADR 0035).
type SavedCommand struct {
	Name    string // one word; unique by reply.FoldName, whatever the command
	Command string // ActionWarn, ActionTimeout or ActionKick
	// Duration is a timeout's length. Another command keeps what is stored, unused and unchecked.
	Duration time.Duration
	// Roles are the roles whose members may use it, besides who holds the command's capability.
	Roles  []snowflake.ID
	Reason string // one line; "" for none, which a warning can't have
}

// savedChoices are the commands one can save, the mildest first: a new one starts as it.
func savedChoices() []settings.Choice {
	return []settings.Choice{{Value: ActionWarn}, {Value: ActionTimeout}, {Value: ActionKick}}
}

// DefaultSettings are the defaults: native cases on, no saved commands.
func DefaultSettings() Settings { return Settings{NativeCases: true} }

// Validate implements core.Settings: the saved commands' names, lengths, reasons and roles.
func (s Settings) Validate() error {
	var errs []error
	names := make(map[string]int, len(s.SavedCommands))
	for i := range s.SavedCommands {
		c, n := &s.SavedCommands[i], i+1
		field := func(f string) string { return core.ItemField(KeySavedCommands, n, f) }
		errs = append(errs, checkSavedName(field(FieldName), c.Name)...)
		key := reply.FoldName(c.Name)
		if first, ok := names[key]; ok {
			errs = append(errs, core.ErrSameKey(field(FieldName), first))
		} else {
			names[key] = n
		}
		errs = append(errs, checkSaved(c, field)...)
	}
	return errors.Join(errs...)
}

// checkSaved checks what c's command needs, and its roles; field is the path of one of its fields.
func checkSaved(c *SavedCommand, field func(string) string) []error {
	var errs []error
	if c.Command == ActionTimeout && (c.Duration < minSavedDuration || c.Duration > duration.MaxTimeout) {
		errs = append(errs, core.ErrBetween(field(fieldDuration), minSavedDuration, duration.MaxTimeout))
	}
	if len(c.Roles) > maxSavedRoles {
		errs = append(errs, core.ErrAtMostItems(field(fieldRoles), maxSavedRoles))
	}
	errs = append(errs, core.CheckRoles(field(fieldRoles), c.Roles)...)
	if c.Command == ActionWarn && c.Reason == "" {
		errs = append(errs, core.ErrRequiredWhen(field(fieldReason), field(fieldCommand), ActionWarn))
	}
	if at := strings.IndexAny(c.Reason, "\n\r\t"); at >= 0 {
		errs = append(errs, core.ErrForbiddenChar(field(fieldReason), c.Reason[at:at+1]))
	}
	return errs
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

// SettingsSpec describes the mod group. Changing the saved commands needs settings.protected and the
// capability of every command one can save: they give what those do to whoever they name.
func SettingsSpec() settings.Spec[Settings] {
	return settings.Spec[Settings]{
		Name:    "mod",
		Module:  "mod",
		Default: DefaultSettings,
		Fields: []settings.Field[Settings]{
			settings.Bool(keyNativeCases, func(s *Settings) *bool { return &s.NativeCases }, settings.Opts{Section: "cases"}),
			settings.Records(KeySavedCommands, func(s *Settings) *[]SavedCommand { return &s.SavedCommands }, []settings.Field[SavedCommand]{
				settings.String(FieldName, func(c *SavedCommand) *string { return &c.Name },
					settings.Opts{MaxLen: reply.MaxName, NaturalKey: true}),
				settings.Enum(fieldCommand, func(c *SavedCommand) *string { return &c.Command }, savedChoices(), settings.Opts{}),
				settings.Duration(fieldDuration, func(c *SavedCommand) *time.Duration { return &c.Duration },
					settings.Opts{When: settings.When{Key: fieldCommand, Values: []string{ActionTimeout}}}),
				settings.Roles(fieldRoles, func(c *SavedCommand) *[]snowflake.ID { return &c.Roles }, settings.Opts{}),
				settings.String(fieldReason, func(c *SavedCommand) *string { return &c.Reason },
					settings.Opts{MaxLen: maxSavedReason, Optional: true}),
			}, settings.Opts{
				Section: "saved_commands", MaxItems: maxSavedCommands, Protected: true,
				Caps: []core.CapID{CapWarn, CapTimeout, CapKick},
			}),
		},
	}
}
