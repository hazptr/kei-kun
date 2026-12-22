package filing

import (
	"errors"
	"strings"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/github/ghhttp"
	"github.com/hazptr/kei-kun/internal/settings"
)

// Group is the name of the settings group.
const Group = "filing"

// Setting keys that Validate names, and the form record's field.
const (
	keyMode   = "mode"
	keyForms  = "forms"
	fieldForm = "form"
)

const (
	maxForms    = 50
	maxFormName = 240 // owner/name (140) + "/" + a file name
)

// Mode is who may file.
type Mode string

// ModeOff files nothing.
const ModeOff Mode = "off"

// Settings are the filing group.
type Settings struct {
	Mode  Mode
	Forms []FormRef
}

// FormRef is a form switched on.
type FormRef struct {
	Form string // owner/name/file.yml, the repository in lower case; the natural key
}

// DefaultSettings are the defaults: nothing is filed.
func DefaultSettings() Settings { return Settings{Mode: ModeOff} }

// SettingsSpec describes the filing group, owned by the github module: while it is invalid only
// filing is off.
func SettingsSpec() settings.Spec[Settings] {
	return settings.Spec[Settings]{
		Name:    Group,
		Module:  "github",
		Default: DefaultSettings,
		Fields: []settings.Field[Settings]{
			settings.Enum(keyMode, func(s *Settings) *Mode { return &s.Mode }, []settings.Choice{{Value: string(ModeOff)}},
				settings.Opts{Section: "filing"}),
			settings.Records(keyForms, func(s *Settings) *[]FormRef { return &s.Forms }, []settings.Field[FormRef]{
				settings.String(fieldForm, func(f *FormRef) *string { return &f.Form }, settings.Opts{MaxLen: maxFormName, NaturalKey: true}),
			}, settings.Opts{Section: keyForms, MaxItems: maxForms}),
		},
	}
}

// Validate reports what filing can't work with, by setting key.
func (s Settings) Validate() error {
	var errs []error
	seen := make(map[string]int, len(s.Forms))
	for i, f := range s.Forms {
		key := core.ItemField(keyForms, i+1, fieldForm)
		if n, ok := seen[f.Form]; ok {
			errs = append(errs, core.ErrSameKey(key, n))
			continue
		}
		seen[f.Form] = i + 1
		if repo, file, ok := splitForm(f.Form); !ok || !ghhttp.ValidRepo(repo) || !isForm(file) {
			errs = append(errs, core.ErrNotIssueForm(key))
		}
	}
	return errors.Join(errs...)
}

// splitForm splits owner/name/file.yml.
func splitForm(s string) (repo, name string, ok bool) {
	i := strings.LastIndexByte(s, '/')
	if i < 0 {
		return "", "", false
	}
	return s[:i], s[i+1:], true
}

// isForm reports whether a file of the template directory is an issue form: YAML, and not the
// template chooser's configuration.
func isForm(name string) bool {
	lower := strings.ToLower(name)
	base, yml := strings.CutSuffix(lower, ".yml")
	if !yml {
		if base, yml = strings.CutSuffix(lower, ".yaml"); !yml {
			return false
		}
	}
	return base != "" && base != "config" && !strings.ContainsFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f || r == '/' })
}

// formKey is the filing group's value for a form of repository name.
func formKey(name, file string) string { return strings.ToLower(name) + "/" + file }
