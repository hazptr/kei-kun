package github

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"golang.org/x/text/cases"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/githubapi/ghhttp"
	"github.com/hazptr/kei-kun/internal/posthere"
	"github.com/hazptr/kei-kun/internal/settings"
)

// Setting keys that Validate names, and the repository record's fields.
const (
	keyRepositories      = "repositories"
	keyReferences        = "references"
	keyReferenceScope    = "reference_scope"
	keyReferenceChannels = "reference_channels"
	keyHints             = "hints"
	keyHintChannels      = "hint_channels"
	keyHintIgnore        = "hint_ignore"
	keyHintWaitMember    = "hint_wait_member"
	keyHintWaitMemberPkg = "hint_wait_member_extension"
	keyHintWaitChanPkg   = "hint_wait_channel_extension"
	keyHintFixedDays     = "hint_fixed_days"
	keySearch            = "search"
	keySearchAnswers     = "search_answers"
	keyEmbedImage        = "embed_image"
	keyFixed             = "fixed"
	keyFixedChannels     = "fixed_channels"
	keyFixedPing         = "fixed_ping"

	fieldRepo       = "repo"
	fieldAlias      = "alias"
	fieldMatch      = "match"
	fieldFormFields = "form_fields"
	fieldLangFields = "language_fields"
	fieldSkipLabels = "skip_labels"
	fieldSiteLabels = "site_labels"
)

// Bounds of the settings (ADR 0011 §2).
const (
	maxRepositories = 10
	maxRepo         = 140 // owner (39) + "/" + name (100)
	maxAlias        = 20
	maxFormFields   = 302 // three labels of maxFormLabel and two separators
	maxFormLabels   = 3
	maxFormLabel    = 100                                               // runes of one form_fields label
	maxIssueLabels  = 10                                                // of skip_labels, and of site_labels
	maxIssueLabel   = maxLabel                                          // runes of one
	maxLabelsText   = maxIssueLabels*maxIssueLabel + maxIssueLabels - 1 // the most labels and their separators
	maxChannels     = 25
	maxHintIgnore   = 1000
	maxIgnoreNames  = 200

	maxHintWaitMember     = time.Hour
	maxHintWaitMemberPkg  = 7 * 24 * time.Hour
	maxHintWaitChannelPkg = 24 * time.Hour
	maxHintFixedDays      = 30
)

// labelSep separates the labels of form_fields, language_fields, skip_labels and site_labels; ignoreSep separates hint_ignore's names.
const (
	labelSep  = "|"
	ignoreSep = ","
)

// MatchMode is whether a repository's open issues feed hints and /ext.
type MatchMode string

// The match modes.
const (
	MatchOn  MatchMode = "on"
	MatchOff MatchMode = "off"
)

// ReferenceScope is where references are answered.
type ReferenceScope string

// The reference scopes: selected is reference_channels and the threads under them.
const (
	ReferencesSelected ReferenceScope = "selected"
	ReferencesAll      ReferenceScope = "all"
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

// FixedMode is the fixed replies' mode (ADR 0027 §4).
type FixedMode string

// The fixed reply modes: trial does everything but send, so turning on sends nothing old.
const (
	FixedOff   FixedMode = "off"
	FixedTrial FixedMode = "trial"
	FixedOn    FixedMode = "on"
)

// Settings are the module's settings.
type Settings struct {
	Repositories      []Repository
	References        bool
	ReferenceScope    ReferenceScope
	ReferenceChannels []snowflake.ID // kept but not read with ReferencesAll
	Search            bool
	SearchAnswers     posthere.Answers // where /issue search answers
	EmbedImage        bool             // GitHub's card image on the compact embed
	Hints             HintMode
	HintChannels      []snowflake.ID
	HintIgnore        string // names separated by commas
	// The waits after a hint, 0 for none: the member's in every channel, the member's about the same
	// extension, and the channel's (threads aside) about the same extension.
	HintWaitMember     time.Duration
	HintWaitMemberPkg  time.Duration
	HintWaitChannelPkg time.Duration
	HintFixedDays      int // how long hints show a fixed issue after its closing; 0: never
	Fixed              FixedMode
	FixedChannels      []snowflake.ID
	FixedPing          bool // ping the asker
}

// Repository is one configured repository. Repo and Alias are lower case (Validate).
type Repository struct {
	Repo       string // owner/name; the natural key
	Alias      string // "" none
	Match      MatchMode
	FormFields string // issue-form labels separated by "|"; "" titles only
	// LanguageFields are the issue-form labels of the extension's language, as FormFields; "" none.
	LanguageFields string
	SkipLabels     string // issue labels separated by "|": an open issue with one is tied to no extension; "" none
	SiteLabels     string // issue labels separated by "|": an issue with one is about the extension's site; "" none
}

// Labels are FormFields' labels, trimmed, empty ones dropped.
func (r *Repository) Labels() []string { return splitTrim(r.FormFields, labelSep) }

// LanguageLabels are LanguageFields' labels as Labels gives them.
func (r *Repository) LanguageLabels() []string { return splitTrim(r.LanguageFields, labelSep) }

// SkippedLabels are SkipLabels' labels, folded as labels compare (foldLabel), empty ones dropped.
func (r *Repository) SkippedLabels() []string { return foldedLabels(r.SkipLabels) }

// SiteProblemLabels are SiteLabels' labels as SkippedLabels gives them.
func (r *Repository) SiteProblemLabels() []string { return foldedLabels(r.SiteLabels) }

func foldedLabels(raw string) []string {
	out := splitTrim(raw, labelSep)
	caser := cases.Fold()
	for i := range out {
		out[i] = foldLabel(caser, out[i])
	}
	return out
}

// IgnoreNames are HintIgnore's names, trimmed, empty ones dropped.
func (s *Settings) IgnoreNames() []string { return splitTrim(s.HintIgnore, ignoreSep) }

// fixedDays is how many days back the hints' fixed issues are read: 0 without hints.
func (s *Settings) fixedDays() int {
	if s.Hints == HintsOff {
		return 0
	}
	return s.HintFixedDays
}

// repository is the record of the repository with key repo; false when it isn't configured.
func (s *Settings) repository(repo string) (Repository, bool) {
	i := slices.IndexFunc(s.Repositories, func(r Repository) bool { return r.Repo == repo })
	if i < 0 {
		return Repository{}, false
	}
	return s.Repositories[i], true
}

// DefaultSettings are the defaults: no repositories, so nothing is requested.
func DefaultSettings() Settings {
	return Settings{
		ReferenceScope: ReferencesSelected, Search: true, SearchAnswers: posthere.Private, EmbedImage: true, Hints: HintsOff, Fixed: FixedOff, FixedPing: true,
		HintWaitMember: 10 * time.Second, HintWaitMemberPkg: 6 * time.Hour, HintWaitChannelPkg: 2 * time.Minute,
		HintFixedDays: 7,
	}
}

// SettingsSpec describes the module's settings group. Its scopes show as lines closing their
// sections (ADR 0018 §8).
func SettingsSpec() settings.Spec[Settings] {
	const repos, refs, search, embeds, hints, fixed = "repositories", "references", "search", "embeds", "hints", "fixed"
	matched := settings.When{Key: fieldMatch, Values: []string{string(MatchOn)}}
	answered := settings.When{Key: keyReferences}
	hinting := settings.When{Key: keyHints, Values: []string{string(HintsTrial), string(HintsOn)}}
	fixing := settings.When{Key: keyFixed, Values: []string{string(FixedTrial), string(FixedOn)}}
	record := []settings.Field[Repository]{
		settings.String(fieldRepo, func(r *Repository) *string { return &r.Repo }, settings.Opts{MaxLen: maxRepo, NaturalKey: true}),
		settings.String(fieldAlias, func(r *Repository) *string { return &r.Alias }, settings.Opts{Optional: true, MaxLen: maxAlias}),
		settings.Enum(fieldMatch, func(r *Repository) *MatchMode { return &r.Match }, []settings.Choice{
			{Value: string(MatchOn)}, {Value: string(MatchOff)},
		}, settings.Opts{}),
		settings.String(fieldFormFields, func(r *Repository) *string { return &r.FormFields }, settings.Opts{Optional: true, MaxLen: maxFormFields, When: matched}),
		settings.String(fieldLangFields, func(r *Repository) *string { return &r.LanguageFields }, settings.Opts{Optional: true, MaxLen: maxFormFields, When: matched}),
		settings.String(fieldSkipLabels, func(r *Repository) *string { return &r.SkipLabels }, settings.Opts{Optional: true, MaxLen: maxLabelsText, When: matched}),
		settings.String(fieldSiteLabels, func(r *Repository) *string { return &r.SiteLabels }, settings.Opts{Optional: true, MaxLen: maxLabelsText, When: matched}),
	}
	return settings.Spec[Settings]{
		Name:    "github",
		Module:  "github",
		Default: DefaultSettings,
		Fields: []settings.Field[Settings]{
			// In the page's order: what staff change first.
			settings.Enum(keyHints, func(s *Settings) *HintMode { return &s.Hints }, []settings.Choice{
				{Value: string(HintsOff)}, {Value: string(HintsTrial)}, {Value: string(HintsOn)},
			}, settings.Opts{Section: hints, Search: true, Silent: true}),
			settings.Channels(keyHintChannels, func(s *Settings) *[]snowflake.ID { return &s.HintChannels }, settings.Opts{
				Section: hints, Search: true,
				When:         hinting,
				ChannelTypes: []discord.ChannelType{discord.ChannelTypeGuildText, discord.ChannelTypeGuildForum},
			}),
			// Without When: it holds for /ext's issues and the fixed replies too.
			settings.String(keyHintIgnore, func(s *Settings) *string { return &s.HintIgnore }, settings.Opts{
				Section: hints, Search: true, Optional: true, MaxLen: maxHintIgnore,
			}),
			settings.Duration(keyHintWaitMember, func(s *Settings) *time.Duration { return &s.HintWaitMember }, settings.Opts{Section: hints, When: hinting}),
			settings.Duration(keyHintWaitMemberPkg, func(s *Settings) *time.Duration { return &s.HintWaitMemberPkg }, settings.Opts{Section: hints, When: hinting}),
			settings.Duration(keyHintWaitChanPkg, func(s *Settings) *time.Duration { return &s.HintWaitChannelPkg }, settings.Opts{Section: hints, When: hinting}),
			settings.Int(keyHintFixedDays, func(s *Settings) *int { return &s.HintFixedDays }, settings.Opts{Section: hints, When: hinting}),
			settings.Bool(keyReferences, func(s *Settings) *bool { return &s.References }, settings.Opts{Section: refs, Search: true}),
			settings.Enum(keyReferenceScope, func(s *Settings) *ReferenceScope { return &s.ReferenceScope }, []settings.Choice{
				{Value: string(ReferencesAll)}, {Value: string(ReferencesSelected)},
			}, settings.Opts{Section: refs, When: answered}),
			settings.Channels(keyReferenceChannels, func(s *Settings) *[]snowflake.ID { return &s.ReferenceChannels }, settings.Opts{
				Section:      refs,
				When:         settings.When{Key: keyReferenceScope, Values: []string{string(ReferencesSelected)}},
				ChannelTypes: []discord.ChannelType{discord.ChannelTypeGuildText, discord.ChannelTypeGuildNews, discord.ChannelTypeGuildForum},
			}),
			settings.Enum(keyFixed, func(s *Settings) *FixedMode { return &s.Fixed }, []settings.Choice{
				{Value: string(FixedOff)}, {Value: string(FixedTrial)}, {Value: string(FixedOn)},
			}, settings.Opts{Section: fixed, Search: true, Silent: true}),
			settings.Channels(keyFixedChannels, func(s *Settings) *[]snowflake.ID { return &s.FixedChannels }, settings.Opts{
				Section:      fixed,
				When:         fixing,
				ChannelTypes: []discord.ChannelType{discord.ChannelTypeGuildText, discord.ChannelTypeGuildNews, discord.ChannelTypeGuildForum},
			}),
			settings.Bool(keyFixedPing, func(s *Settings) *bool { return &s.FixedPing }, settings.Opts{Section: fixed, Search: true, When: fixing}),
			settings.Bool(keySearch, func(s *Settings) *bool { return &s.Search }, settings.Opts{Section: search}),
			settings.Enum(keySearchAnswers, func(s *Settings) *posthere.Answers { return &s.SearchAnswers }, posthere.Choices(), settings.Opts{Section: search, Search: true, When: settings.When{Key: keySearch}}),
			settings.Records(keyRepositories, func(s *Settings) *[]Repository { return &s.Repositories }, record, settings.Opts{
				Section: repos, MaxItems: maxRepositories,
			}),
			settings.Bool(keyEmbedImage, func(s *Settings) *bool { return &s.EmbedImage }, settings.Opts{Section: embeds}),
		},
		Scopes: []settings.ScopeRef{
			{Scope: ScopeReferenceLimitExempt, Section: refs, When: answered},
			{Scope: ScopeHintExempt, Section: hints, After: keyHintChannels, When: hinting},
			{Scope: ScopeFixedNoPing, Section: fixed, When: settings.When{Key: keyFixedPing}},
		},
	}
}

// Validate reports what the module can't work with, by setting key; a repository's problems are
// named by record field (repositories.2.repo).
func (s Settings) Validate() error {
	errs := s.validateRepositories()
	// "on" names a bool's true value: the message reads "when References is on".
	listed := s.References && s.ReferenceScope != ReferencesAll
	errs = append(errs, checkChannels(keyReferenceChannels, s.ReferenceChannels, listed, keyReferences, "on")...)
	errs = append(errs, checkChannels(keyHintChannels, s.HintChannels, s.Hints != HintsOff, keyHints, string(s.Hints))...)
	errs = append(errs, checkChannels(keyFixedChannels, s.FixedChannels, s.Fixed != FixedOff, keyFixed, string(s.Fixed))...)
	if n := len(s.IgnoreNames()); n > maxIgnoreNames {
		errs = append(errs, core.ErrAtMostItems(keyHintIgnore, maxIgnoreNames))
	}
	for _, w := range []struct {
		key       string
		wait, max time.Duration
	}{
		{keyHintWaitMember, s.HintWaitMember, maxHintWaitMember},
		{keyHintWaitMemberPkg, s.HintWaitMemberPkg, maxHintWaitMemberPkg},
		{keyHintWaitChanPkg, s.HintWaitChannelPkg, maxHintWaitChannelPkg},
	} {
		if w.wait < 0 || w.wait > w.max {
			errs = append(errs, core.ErrBetween(w.key, 0, w.max))
		}
	}
	if s.HintFixedDays < 0 || s.HintFixedDays > maxHintFixedDays {
		errs = append(errs, core.ErrBetween(keyHintFixedDays, 0, maxHintFixedDays))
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
		if err := checkLabels(field(fieldFormFields), r.FormFields, maxFormLabels, maxFormLabel); err != nil {
			errs = append(errs, err)
		}
		if err := checkLabels(field(fieldLangFields), r.LanguageFields, maxFormLabels, maxFormLabel); err != nil {
			errs = append(errs, err)
		}
		if err := checkLabels(field(fieldSkipLabels), r.SkipLabels, maxIssueLabels, maxIssueLabel); err != nil {
			errs = append(errs, err)
		}
		if err := checkLabels(field(fieldSiteLabels), r.SiteLabels, maxIssueLabels, maxIssueLabel); err != nil {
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
	if !ghhttp.ValidRepo(s) {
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

// checkLabels applies the rules of form_fields, language_fields, skip_labels and site_labels: at most maxItems labels, each 1 to
// maxRunes runes once trimmed, without control or format (Cf: zero-width, bidi) characters, unique after NFKC and case folding (how §5 compares them).
func checkLabels(key, raw string, maxItems, maxRunes int) error {
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, labelSep)
	if len(parts) > maxItems {
		return core.ErrAtMostItems(key, maxItems)
	}
	caser := cases.Fold()
	seen := make(map[string]bool, len(parts))
	for _, p := range parts {
		label := strings.TrimSpace(p)
		switch {
		case label == "":
			return core.ErrEmptyEntry(key)
		case utf8.RuneCountInString(label) > maxRunes:
			return core.ErrEntryTooLong(key, maxRunes)
		}
		if i := strings.IndexFunc(label, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }); i >= 0 {
			r, _ := utf8.DecodeRuneInString(label[i:])
			return core.ErrForbiddenChar(key, shown(r))
		}
		folded := foldLabel(caser, label)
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
