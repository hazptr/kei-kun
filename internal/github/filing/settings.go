package filing

import (
	"errors"
	"strings"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/githubapi/ghhttp"
	"github.com/hazptr/kei-kun/internal/settings"
)

// Group is the name of the settings group.
const Group = "filing"

// Setting keys that Validate names, and the form record's field.
const (
	keyMode           = "mode"
	keyForms          = "forms"
	fieldForm         = "form"
	fieldClosedWithin = "closed_within"
	fieldExtSearch    = "extension_search"
	keyShowReporter   = "show_reporter"
	keyMemberDaily    = "member_daily"
	keyServerHourly   = "server_hourly"
	keyServerDaily    = "server_daily"
	keyAccountAge     = "account_age"
	keyMemberAge      = "member_age"
)

// The form's headings.
const (
	sectionFiling = "filing"
	sectionLimits = "limits"
)

// The most a limit takes: well under GitHub's own.
const (
	maxMemberDaily  = 20
	maxServerHourly = 60
	maxServerDaily  = 300
	maxAge          = 365 * duration.Day
	maxClosedWithin = 365 * duration.Day
)

const (
	maxForms    = 50
	maxFormName = 240 // owner/name (140) + "/" + a file name
)

// Mode is who may file.
type Mode string

// The modes.
const (
	// ModeOff files nothing, also nothing that waits.
	ModeOff Mode = "off"
	// ModeTrusted lets only ScopeOnly file: the selected members.
	ModeTrusted Mode = "trusted"
	// ModeOn lets every member file.
	ModeOn Mode = "on"
)

// modes are the modes offered.
func modes() []settings.Choice {
	return []settings.Choice{{Value: string(ModeOff)}, {Value: string(ModeOn)}, {Value: string(ModeTrusted)}}
}

// Settings are the filing group.
type Settings struct {
	Mode  Mode
	Forms []FormRef
	// ShowReporter names the member in the issue.
	ShowReporter bool
	// MemberDaily is how many a member may submit in 24 hours, ServerHourly and ServerDaily how many
	// are filed for everyone.
	MemberDaily  int
	ServerHourly int
	ServerDaily  int
	// AccountAge and MemberAge are the least age of a Discord account and of a membership; 0 none.
	AccountAge time.Duration
	MemberAge  time.Duration
}

// FormRef is a form switched on.
type FormRef struct {
	Form string // owner/name/file.yml, the repository in lower case; the natural key
	// ClosedWithin is how far back closed issues are shown as possible duplicates; 0 only open ones.
	ClosedWithin time.Duration
	// ExtensionSearch asks the member which extension they mean when the one they typed isn't recognized.
	ExtensionSearch bool
}

// DefaultSettings are the defaults: nothing is filed.
func DefaultSettings() Settings {
	return Settings{Mode: ModeOff, MemberDaily: 5, ServerHourly: 10, ServerDaily: 50, AccountAge: duration.Day}
}

// SettingsSpec describes the filing group, owned by the github module: while it is invalid only
// filing is off.
func SettingsSpec() settings.Spec[Settings] {
	filing := settings.When{Key: keyMode, Values: []string{string(ModeTrusted), string(ModeOn)}}
	return settings.Spec[Settings]{
		Name:    Group,
		Module:  "github",
		Default: DefaultSettings,
		Fields: []settings.Field[Settings]{
			settings.Enum(keyMode, func(s *Settings) *Mode { return &s.Mode }, modes(),
				settings.Opts{Section: sectionFiling, Search: true}),
			settings.Bool(keyShowReporter, func(s *Settings) *bool { return &s.ShowReporter }, settings.Opts{Section: sectionFiling, Search: true, When: filing}),
			settings.Int(keyMemberDaily, func(s *Settings) *int { return &s.MemberDaily }, settings.Opts{Section: sectionLimits, Search: true, When: filing}),
			settings.Int(keyServerHourly, func(s *Settings) *int { return &s.ServerHourly }, settings.Opts{Section: sectionLimits, Search: true, When: filing}),
			settings.Int(keyServerDaily, func(s *Settings) *int { return &s.ServerDaily }, settings.Opts{Section: sectionLimits, Search: true, When: filing}),
			settings.Duration(keyAccountAge, func(s *Settings) *time.Duration { return &s.AccountAge }, settings.Opts{Section: sectionLimits, Search: true, When: filing}),
			settings.Duration(keyMemberAge, func(s *Settings) *time.Duration { return &s.MemberAge }, settings.Opts{Section: sectionLimits, When: filing}),
			settings.Records(keyForms, func(s *Settings) *[]FormRef { return &s.Forms }, []settings.Field[FormRef]{
				settings.String(fieldForm, func(f *FormRef) *string { return &f.Form }, settings.Opts{MaxLen: maxFormName, NaturalKey: true}),
				settings.Duration(fieldClosedWithin, func(f *FormRef) *time.Duration { return &f.ClosedWithin }, settings.Opts{}),
				settings.Bool(fieldExtSearch, func(f *FormRef) *bool { return &f.ExtensionSearch }, settings.Opts{}),
			}, settings.Opts{Section: keyForms, MaxItems: maxForms}),
		},
		Scopes: []settings.ScopeRef{
			{Scope: ScopeOnly, Section: sectionFiling, After: keyMode, When: settings.When{Key: keyMode, Values: []string{string(ModeTrusted)}}},
			{Scope: ScopeTrusted, Section: sectionLimits, When: filing},
		},
	}
}

// Validate reports what filing can't work with, by setting key.
func (s Settings) Validate() error {
	var errs []error
	for _, l := range []struct {
		key     string
		n, most int
	}{
		{keyMemberDaily, s.MemberDaily, maxMemberDaily},
		{keyServerHourly, s.ServerHourly, maxServerHourly},
		{keyServerDaily, s.ServerDaily, maxServerDaily},
	} {
		if l.n < 1 || l.n > l.most {
			errs = append(errs, core.ErrBetween(l.key, 1, l.most))
		}
	}
	for _, a := range []struct {
		key string
		age time.Duration
	}{{keyAccountAge, s.AccountAge}, {keyMemberAge, s.MemberAge}} {
		if a.age < 0 || a.age > maxAge {
			errs = append(errs, core.ErrBetween(a.key, 0, maxAge))
		}
	}
	seen := make(map[string]int, len(s.Forms))
	for i, f := range s.Forms {
		key := core.ItemField(keyForms, i+1, fieldForm)
		if f.ClosedWithin < 0 || f.ClosedWithin > maxClosedWithin {
			errs = append(errs, core.ErrBetween(core.ItemField(keyForms, i+1, fieldClosedWithin), 0, maxClosedWithin))
		}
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
