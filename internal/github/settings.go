package github

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/settings"
)

// Setting keys that Validate names, and the repository record's fields.
const (
	keyRepositories      = "repositories"
	keyReferences        = "references"
	keyReferenceChannels = "reference_channels"
	keyHints             = "hints"
	keyHintChannels      = "hint_channels"
	keyHintIgnore        = "hint_ignore"
	keyHintExemptRoles   = "hint_exempt_roles"

	fieldRepo       = "repo"
	fieldAlias      = "alias"
	fieldMatch      = "match"
	fieldFormFields = "form_fields"
)

// Bounds of the settings (ADR 0011 §2).
const (
	maxRepositories = 10
	maxRepo         = 140 // owner (39) + "/" + name (100)
	maxAlias        = 20
	maxFormFields   = 302 // three labels of maxFormLabel and two separators
	maxFormLabels   = 3
	maxFormLabel    = 100 // runes of one form_fields label
	maxChannels     = 25
	maxRoles        = 25
	maxHintIgnore   = 1000
	maxIgnoreNames  = 200
)

// labelSep separates form_fields' labels; ignoreSep separates hint_ignore's names.
const (
	labelSep  = "|"
	ignoreSep = ","
)

// repoPattern is a repository as owner/name in lower case: GitHub's login characters, not
// starting with a hyphen, and its repository name characters.
var repoPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,38}/[a-z0-9._-]{1,100}$`)

// MatchMode is whether a repository's open issues feed hints and /ext.
type MatchMode string

// The match modes.
const (
	MatchOn  MatchMode = "on"
	MatchOff MatchMode = "off"
)

// HintMode is the support hints' mode.
type HintMode string

// The hint modes: trial does everything but post and store cooldowns: it reads the stored
// limits but never writes them (§2).
const (
	HintsOff   HintMode = "off"
	HintsTrial HintMode = "trial"
	HintsOn    HintMode = "on"
)

// Settings are the module's settings.
type Settings struct {
	Repositories      []Repository
	References        bool
	ReferenceChannels []snowflake.ID
	Search            bool
	Hints             HintMode
	HintChannels      []snowflake.ID
	HintIgnore        string // names separated by commas
	HintExemptRoles   []snowflake.ID
}

// Repository is one configured repository. Repo and Alias are lower case (Validate).
type Repository struct {
	Repo       string // owner/name; the natural key
	Alias      string // "" none
	Match      MatchMode
	FormFields string // issue-form labels separated by "|"; "" titles only
}

// Labels are FormFields' labels, trimmed, empty ones dropped.
func (r *Repository) Labels() []string { return splitTrim(r.FormFields, labelSep) }

// IgnoreNames are HintIgnore's names, trimmed, empty ones dropped.
func (s *Settings) IgnoreNames() []string { return splitTrim(s.HintIgnore, ignoreSep) }

// DefaultSettings are the defaults: no repositories, so nothing is requested.
func DefaultSettings() Settings {
	return Settings{Search: true, Hints: HintsOff}
}

// SettingsSpec describes the module's settings group.
func SettingsSpec() settings.Spec[Settings] {
	const repos, refs, search, hints = "Repositories", "References", "Search", "Support hints"
	record := []settings.Field[Repository]{
		settings.String(fieldRepo, func(r *Repository) *string { return &r.Repo }, settings.Opts{
			Label: "Repository", Help: "A public GitHub repository, as owner/name in lower case.", MaxLen: maxRepo, NaturalKey: true,
		}),
		settings.String(fieldAlias, func(r *Repository) *string { return &r.Alias }, settings.Opts{
			Label: "Alias", Help: "Short prefix for alias#123: lower-case letters, digits and hyphens.", Optional: true, MaxLen: maxAlias,
		}),
		settings.Enum(fieldMatch, func(r *Repository) *MatchMode { return &r.Match }, []settings.Choice{
			{Value: string(MatchOn), Label: "On"}, {Value: string(MatchOff), Label: "Off"},
		}, settings.Opts{Label: "Match", Help: "Its open issues feed support hints and /ext."}),
		settings.String(fieldFormFields, func(r *Repository) *string { return &r.FormFields }, settings.Opts{
			Label: "Form fields", Help: "Issue-form labels hints match, separated by |; empty: titles only.",
			Optional: true, MaxLen: maxFormFields,
		}),
	}
	return settings.Spec[Settings]{
		Name:    "github",
		Module:  "github",
		Title:   "GitHub",
		Default: DefaultSettings,
		Fields: []settings.Field[Settings]{
			settings.Records(keyRepositories, func(s *Settings) *[]Repository { return &s.Repositories }, record, settings.Opts{
				Label: "Repositories", Help: "The first is the default for #123 and search.",
				Section: repos, MaxItems: maxRepositories,
			}),
			settings.Bool(keyReferences, func(s *Settings) *bool { return &s.References }, settings.Opts{
				Label: "References", Help: "Reply to #123, alias#123 and owner/name#123.", Section: refs,
			}),
			settings.Channels(keyReferenceChannels, func(s *Settings) *[]snowflake.ID { return &s.ReferenceChannels }, settings.Opts{
				Label: "Reference channels", Help: "Where references are answered; threads under them count too.", Section: refs,
				ChannelTypes: []discord.ChannelType{discord.ChannelTypeGuildText, discord.ChannelTypeGuildNews, discord.ChannelTypeGuildForum},
			}),
			settings.Bool("search", func(s *Settings) *bool { return &s.Search }, settings.Opts{
				Label: "Issue search", Help: "The /issue search command.", Section: search,
			}),
			settings.Enum(keyHints, func(s *Settings) *HintMode { return &s.Hints }, []settings.Choice{
				{Value: string(HintsOff), Label: "Off"},
				{Value: string(HintsTrial), Label: "Trial"},
				{Value: string(HintsOn), Label: "On"},
			}, settings.Opts{Label: "Hints", Help: "Point out open issues for the extensions a message names.", Section: hints}),
			settings.Channels(keyHintChannels, func(s *Settings) *[]snowflake.ID { return &s.HintChannels }, settings.Opts{
				Label: "Hint channels", Help: "Where hints are given; threads under them count too.", Section: hints,
				ChannelTypes: []discord.ChannelType{discord.ChannelTypeGuildText, discord.ChannelTypeGuildForum},
			}),
			settings.String(keyHintIgnore, func(s *Settings) *string { return &s.HintIgnore }, settings.Opts{
				Label: "Ignored names", Help: "Extension names that never trigger a hint, separated by commas.",
				Section: hints, Optional: true, MaxLen: maxHintIgnore,
			}),
			settings.Roles(keyHintExemptRoles, func(s *Settings) *[]snowflake.ID { return &s.HintExemptRoles }, settings.Opts{
				Label: "Exempt roles", Help: "Members with any of these roles never trigger a hint.", Section: hints,
			}),
		},
	}
}

// Validate reports what the module can't work with, by setting key; a repository's problems are
// named by record field (repositories.2.repo).
func (s Settings) Validate() error {
	errs := s.validateRepositories()
	// "on" names a bool's true value: the message reads "when References is on".
	errs = append(errs, checkChannels(keyReferenceChannels, s.ReferenceChannels, s.References, keyReferences, "on")...)
	errs = append(errs, checkChannels(keyHintChannels, s.HintChannels, s.Hints != HintsOff, keyHints, string(s.Hints))...)
	if n := len(s.IgnoreNames()); n > maxIgnoreNames {
		errs = append(errs, core.ErrAtMostItems(keyHintIgnore, maxIgnoreNames))
	}
	errs = append(errs, core.CheckRoles(keyHintExemptRoles, s.HintExemptRoles)...)
	if len(s.HintExemptRoles) > maxRoles {
		errs = append(errs, core.ErrAtMostItems(keyHintExemptRoles, maxRoles))
	}
	return errors.Join(errs...)
}

// checkChannels checks a feature's channel list: required while the feature is on (setting is
// value), at most 25, no zero or repeated ID.
func checkChannels(key string, ids []snowflake.ID, on bool, setting, value string) []error {
	errs := core.CheckRoles(key, ids)
	switch {
	case on && len(ids) == 0:
		errs = append(errs, core.ErrRequiredWhen(key, setting, value))
	case len(ids) > maxChannels:
		errs = append(errs, core.ErrAtMostItems(key, maxChannels))
	}
	return errs
}

func (s Settings) validateRepositories() []error {
	var errs []error
	repos := make(map[string]int, len(s.Repositories))
	aliases := make(map[string]int, len(s.Repositories))
	for i := range s.Repositories {
		r := &s.Repositories[i]
		n := i + 1
		field := func(f string) string { return core.ItemField(keyRepositories, n, f) }
		if err := checkRepo(field(fieldRepo), r.Repo); err != nil {
			errs = append(errs, err)
		} else if m, seen := repos[r.Repo]; seen {
			errs = append(errs, core.ErrSameKey(field(fieldRepo), m))
		} else {
			repos[r.Repo] = n
		}
		if r.Alias != "" {
			if err := checkAlias(field(fieldAlias), r.Alias); err != nil {
				errs = append(errs, err)
			} else if m, seen := aliases[r.Alias]; seen {
				errs = append(errs, core.ErrSameKey(field(fieldAlias), m))
			} else {
				aliases[r.Alias] = n
			}
		}
		if err := checkLabels(field(fieldFormFields), r.FormFields); err != nil {
			errs = append(errs, err)
		}
	}
	return errs
}

// checkRepo applies repo's rules: lower case, so it is stored as GitHub's lower-cased name;
// owner/name with GitHub's characters, the owner not starting with a hyphen, the name not made
// of dots and hyphens alone and not ending in ".git".
func checkRepo(key, s string) error {
	if s != strings.ToLower(s) {
		return core.ErrNotLowercase(key)
	}
	_, name, _ := strings.Cut(s, "/")
	if !repoPattern.MatchString(s) || strings.Trim(name, ".-") == "" || strings.HasSuffix(name, ".git") {
		return core.ErrNotGitHubRepo(key)
	}
	return nil
}

// checkAlias applies alias's rules: lower case, letters, digits and hyphens, not starting with
// a hyphen.
func checkAlias(key, alias string) error {
	if alias != strings.ToLower(alias) {
		return core.ErrNotLowercase(key)
	}
	if i := strings.IndexFunc(alias, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-'
	}); i >= 0 {
		r, _ := utf8.DecodeRuneInString(alias[i:])
		return core.ErrForbiddenChar(key, shown(r))
	}
	if strings.HasPrefix(alias, "-") {
		return core.ErrLeadingChar(key, "-")
	}
	return nil
}

// shown is a refused character as an error names it: itself, or U+XXXX when it can't be seen.
func shown(r rune) string {
	if !unicode.IsGraphic(r) || unicode.IsSpace(r) {
		return fmt.Sprintf("U+%04X", r)
	}
	return string(r)
}

// checkLabels applies form_fields' rules: at most 3 labels, each 1 to 100 runes once trimmed,
// without control or format (Cf: zero-width, bidi) characters, unique after NFKC and case folding (how §5 compares them).
func checkLabels(key, raw string) error {
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, labelSep)
	if len(parts) > maxFormLabels {
		return core.ErrAtMostItems(key, maxFormLabels)
	}
	caser := cases.Fold()
	seen := make(map[string]bool, len(parts))
	for _, p := range parts {
		label := strings.TrimSpace(p)
		switch {
		case label == "":
			return core.ErrEmptyEntry(key)
		case utf8.RuneCountInString(label) > maxFormLabel:
			return core.ErrEntryTooLong(key, maxFormLabel)
		}
		if i := strings.IndexFunc(label, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }); i >= 0 {
			r, _ := utf8.DecodeRuneInString(label[i:])
			return core.ErrForbiddenChar(key, shown(r))
		}
		folded := caser.String(norm.NFKC.String(label))
		if seen[folded] {
			return core.ErrEntryTwice(key, label)
		}
		seen[folded] = true
	}
	return nil
}

// splitTrim is s split at sep, each part trimmed, empty parts dropped.
func splitTrim(s, sep string) []string {
	var out []string
	for p := range strings.SplitSeq(s, sep) {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
