package github

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/settings"
)

func TestSettingsSpec(t *testing.T) {
	t.Parallel()
	if err := settings.CheckSpec(SettingsSpec(), i18ntest.English(t)); err != nil {
		t.Fatal(err)
	}
	// Each list stands where what it exempts from is (ADR 0032 §5), and closes its section without After.
	wantScopes := []settings.ScopeRef{
		{Scope: ScopeReferenceLimitExempt, Section: "references", When: settings.When{Key: "references"}},
		{Scope: ScopeHintExempt, Section: "hints", After: "hint_channels", When: settings.When{Key: "hints", Values: []string{"trial", "on"}}},
		{Scope: ScopeFixedNoPing, Section: "fixed", When: settings.When{Key: "fixed_ping"}},
	}
	if got := SettingsSpec().Scopes; !reflect.DeepEqual(got, wantScopes) {
		t.Errorf("scopes = %+v, want %+v", got, wantScopes)
	}
	info := fieldInfo(t, keyRepositories)
	if info.Key != keyRepositories || info.MaxItems != maxRepositories || !info.Items[0].NaturalKey ||
		info.Items[0].Key != fieldRepo {
		t.Errorf("repositories = %+v", info)
	}
	// Three labels of the most runes and their two separators fit.
	if got := info.Items[3]; got.Key != fieldFormFields || got.MaxLen != maxFormLabels*maxFormLabel+maxFormLabels-1 {
		t.Errorf("form_fields = %+v", got)
	}
	if got := info.Items[4]; got.Key != fieldLangFields || !got.Optional || got.MaxLen != maxFormFields {
		t.Errorf("language_fields = %+v", got)
	}
	// So do ten of GitHub's longest labels.
	if got := info.Items[5]; got.Key != fieldSkipLabels || !got.Optional || got.MaxLen != 10*50+9 {
		t.Errorf("skip_labels = %+v", got)
	}
	if got := info.Items[6]; got.Key != fieldSiteLabels || !got.Optional || got.MaxLen != 10*50+9 {
		t.Errorf("site_labels = %+v", got)
	}
	// The ADR's text form parses, and formats back with every field written.
	const text = "'example-org/app' alias=app match=off; " +
		"'example-org/extensions' alias=ext match=on form_fields='Extension name|Source' language_fields=Language skip_labels='New extension|Question' site_labels='Site down'"
	const want = "'example-org/app' alias=app match=off form_fields='' language_fields='' skip_labels='' site_labels=''; " +
		"'example-org/extensions' alias=ext match=on form_fields='Extension name|Source' language_fields=Language skip_labels='New extension|Question' site_labels='Site down'"
	raw, err := settings.ParseText(info, text)
	if err != nil {
		t.Fatal(err)
	}
	back, err := settings.FormatText(info, raw)
	if err != nil || back != want {
		t.Errorf("FormatText = %q, %v; want %q", back, err, want)
	}
}

// fieldInfo is the spec's field key.
func fieldInfo(t *testing.T, key string) settings.FieldInfo {
	t.Helper()
	for _, f := range SettingsSpec().Fields {
		if info := f.Info(); info.Key == key {
			return info
		}
	}
	t.Fatalf("no setting %s", key)
	return settings.FieldInfo{}
}

func validSettings() Settings {
	s := DefaultSettings()
	s.Repositories = []Repository{
		{Repo: "example-org/app", Alias: "app", Match: MatchOff},
		{Repo: "example-org/extensions", Alias: "ext", Match: MatchOn, FormFields: "Extension name|Source"},
	}
	return s
}

func ids(n int) []snowflake.ID {
	out := make([]snowflake.ID, n)
	for i := range out {
		out[i] = snowflake.ID(i + 1)
	}
	return out
}

// TestSettingsValidate: each broken row gives exactly one FieldError, naming the setting or
// record field to change.
func TestSettingsValidate(t *testing.T) {
	t.Parallel()
	repo := func(s *Settings) *Repository { return &s.Repositories[1] }
	add := func(r Repository) func(s *Settings) {
		return func(s *Settings) { s.Repositories = append(s.Repositories, r) }
	}
	const r2 = "repositories.2."
	tests := []struct {
		name   string
		modify func(s *Settings)
		key    string // "" means valid
	}{
		{"defaults", func(s *Settings) { *s = DefaultSettings() }, ""},
		{"valid", func(*Settings) {}, ""},
		{"repo dots and underscore", func(s *Settings) { repo(s).Repo = "example-org/extensions.go_x" }, ""},
		{"repo upper case owner", func(s *Settings) { repo(s).Repo = "Example-Org/extensions" }, r2 + fieldRepo},
		{"repo upper case name", func(s *Settings) { repo(s).Repo = "example-org/Extensions" }, r2 + fieldRepo},
		{"repo owner leading hyphen", func(s *Settings) { repo(s).Repo = "-example/app2" }, r2 + fieldRepo},
		{"repo owner inner hyphen", func(s *Settings) { repo(s).Repo = "e-x/app2" }, ""},
		{"repo .git", func(s *Settings) { repo(s).Repo = "example-org/app2.git" }, r2 + fieldRepo},
		{"repo .git inside", func(s *Settings) { repo(s).Repo = "example-org/app.github" }, ""},
		{"repo hyphen only", func(s *Settings) { repo(s).Repo = "example-org/-" }, r2 + fieldRepo},
		{"repo dots and hyphens only", func(s *Settings) { repo(s).Repo = "example-org/.-." }, r2 + fieldRepo},
		{"repo leading dot", func(s *Settings) { repo(s).Repo = "example-org/.github" }, ""},
		{"repo longest", func(s *Settings) { repo(s).Repo = strings.Repeat("a", 39) + "/" + strings.Repeat("b", 100) }, ""},
		{"repo owner too long", func(s *Settings) { repo(s).Repo = strings.Repeat("a", 40) + "/b" }, r2 + fieldRepo},
		{"repo name too long", func(s *Settings) { repo(s).Repo = "a/" + strings.Repeat("b", 101) }, r2 + fieldRepo},
		{"repo no slash", func(s *Settings) { repo(s).Repo = "example-org" }, r2 + fieldRepo},
		{"repo two slashes", func(s *Settings) { repo(s).Repo = "example-org/a/b" }, r2 + fieldRepo},
		{"repo no owner", func(s *Settings) { repo(s).Repo = "/app" }, r2 + fieldRepo},
		{"repo no name", func(s *Settings) { repo(s).Repo = "example-org/" }, r2 + fieldRepo},
		{"repo dot", func(s *Settings) { repo(s).Repo = "example-org/." }, r2 + fieldRepo},
		{"repo dot dot", func(s *Settings) { repo(s).Repo = "example-org/.." }, r2 + fieldRepo},
		{"repo dots in name", func(s *Settings) { repo(s).Repo = "example-org/..." }, r2 + fieldRepo},
		{"repo dot in owner", func(s *Settings) { repo(s).Repo = "example.org/app2" }, r2 + fieldRepo},
		{"repo URL", func(s *Settings) { repo(s).Repo = "https://github.com/example-org/app2" }, r2 + fieldRepo},
		{"repo space", func(s *Settings) { repo(s).Repo = "example-org/my app" }, r2 + fieldRepo},
		{"repo same", func(s *Settings) { repo(s).Repo = "example-org/app" }, r2 + fieldRepo},
		{"alias empty", func(s *Settings) { repo(s).Alias = "" }, ""},
		{"alias hyphen and digit", func(s *Settings) { repo(s).Alias = "ext-2" }, ""},
		{"alias upper case", func(s *Settings) { repo(s).Alias = "Ext-2" }, r2 + fieldAlias},
		{"alias leading hyphen", func(s *Settings) { repo(s).Alias = "-ext" }, r2 + fieldAlias},
		{"alias hyphen only", func(s *Settings) { repo(s).Alias = "-" }, r2 + fieldAlias},
		{"alias underscore", func(s *Settings) { repo(s).Alias = "ext_2" }, r2 + fieldAlias},
		{"alias hash", func(s *Settings) { repo(s).Alias = "ext#" }, r2 + fieldAlias},
		{"alias accented", func(s *Settings) { repo(s).Alias = "exté" }, r2 + fieldAlias},
		{"alias space", func(s *Settings) { repo(s).Alias = "e xt" }, r2 + fieldAlias},
		{"alias same", func(s *Settings) { repo(s).Alias = "app" }, r2 + fieldAlias},
		{"two without alias", func(s *Settings) { s.Repositories[0].Alias, repo(s).Alias = "", "" }, ""},
		{"form_fields empty", func(s *Settings) { repo(s).FormFields = "" }, ""},
		{"form_fields three", func(s *Settings) { repo(s).FormFields = "A| B |C" }, ""},
		{"form_fields four", func(s *Settings) { repo(s).FormFields = "A|B|C|D" }, r2 + fieldFormFields},
		{"form_fields empty label", func(s *Settings) { repo(s).FormFields = "A||C" }, r2 + fieldFormFields},
		{"form_fields blank label", func(s *Settings) { repo(s).FormFields = "A| " }, r2 + fieldFormFields},
		{"form_fields trailing bar", func(s *Settings) { repo(s).FormFields = "A|" }, r2 + fieldFormFields},
		{"form_fields 100 runes", func(s *Settings) { repo(s).FormFields = strings.Repeat("é", 100) }, ""},
		{"form_fields 101 runes", func(s *Settings) { repo(s).FormFields = strings.Repeat("é", 101) }, r2 + fieldFormFields},
		{"form_fields tab", func(s *Settings) { repo(s).FormFields = "Extension\tname" }, r2 + fieldFormFields},
		{"form_fields newline", func(s *Settings) { repo(s).FormFields = "Extension\nname" }, r2 + fieldFormFields},
		{"form_fields zero-width space", func(s *Settings) { repo(s).FormFields = "Exten\u200bsion" }, r2 + fieldFormFields},
		{"form_fields bidi mark", func(s *Settings) { repo(s).FormFields = "\u202eSource" }, r2 + fieldFormFields},
		{"form_fields three of 100 runes", func(s *Settings) {
			l := strings.Repeat("é", 99)
			repo(s).FormFields = l + "a|" + l + "b|" + l + "c"
		}, ""},
		{"form_fields same ignoring case", func(s *Settings) { repo(s).FormFields = "Source|SOURCE" }, r2 + fieldFormFields},
		{"form_fields same after NFKC", func(s *Settings) { repo(s).FormFields = "Source|Ｓｏｕｒｃｅ" }, r2 + fieldFormFields},
		{"form_fields same once trimmed", func(s *Settings) { repo(s).FormFields = "Source| Source" }, r2 + fieldFormFields},
		{"language_fields three", func(s *Settings) { repo(s).LanguageFields = "A| B |C" }, ""},
		{"language_fields four", func(s *Settings) { repo(s).LanguageFields = "A|B|C|D" }, r2 + fieldLangFields},
		{"language_fields as form_fields", func(s *Settings) { repo(s).LanguageFields = repo(s).FormFields }, ""},
		{"skip_labels ten of 50 runes", func(s *Settings) {
			l := make([]string, 10)
			for i := range l {
				l[i] = strings.Repeat("é", 49) + string(rune('a'+i))
			}
			repo(s).SkipLabels = strings.Join(l, "|")
		}, ""},
		{"skip_labels eleven", func(s *Settings) { repo(s).SkipLabels = "A|B|C|D|E|F|G|H|I|J|K" }, r2 + fieldSkipLabels},
		{"skip_labels 51 runes", func(s *Settings) { repo(s).SkipLabels = strings.Repeat("é", 51) }, r2 + fieldSkipLabels},
		{"skip_labels empty label", func(s *Settings) { repo(s).SkipLabels = "A||C" }, r2 + fieldSkipLabels},
		{"skip_labels zero-width space", func(s *Settings) { repo(s).SkipLabels = "Ques\u200btion" }, r2 + fieldSkipLabels},
		{"skip_labels same ignoring case", func(s *Settings) { repo(s).SkipLabels = "Question|QUESTION" }, r2 + fieldSkipLabels},
		{"site_labels ten, one ignored too", func(s *Settings) {
			repo(s).SiteLabels, repo(s).SkipLabels = "A|B|C|D|E|F|G|H|I|J", "A"
		}, ""},
		{"site_labels eleven", func(s *Settings) { repo(s).SiteLabels = "A|B|C|D|E|F|G|H|I|J|K" }, r2 + fieldSiteLabels},
		{"site_labels 51 runes", func(s *Settings) { repo(s).SiteLabels = strings.Repeat("é", 51) }, r2 + fieldSiteLabels},
		{"references without channels", func(s *Settings) { s.References = true }, keyReferenceChannels},
		{"references with channels", func(s *Settings) { s.References, s.ReferenceChannels = true, ids(1) }, ""},
		{"references everywhere without channels", func(s *Settings) { s.References, s.ReferenceScope = true, ReferencesAll }, ""},
		{"26 reference channels, references everywhere", func(s *Settings) {
			s.References, s.ReferenceScope, s.ReferenceChannels = true, ReferencesAll, ids(26)
		}, keyReferenceChannels},
		{"reference channels while off", func(s *Settings) { s.ReferenceChannels = ids(1) }, ""},
		{"25 reference channels", func(s *Settings) { s.ReferenceChannels = ids(25) }, ""},
		{"26 reference channels", func(s *Settings) { s.ReferenceChannels = ids(26) }, keyReferenceChannels},
		{"repeated reference channel", func(s *Settings) { s.ReferenceChannels = []snowflake.ID{3, 3} }, keyReferenceChannels},
		{"zero reference channel", func(s *Settings) { s.ReferenceChannels = []snowflake.ID{0} }, keyReferenceChannels},
		{"hints on without channels", func(s *Settings) { s.Hints = HintsOn }, keyHintChannels},
		{"hints trial without channels", func(s *Settings) { s.Hints = HintsTrial }, keyHintChannels},
		{"hints on with channels", func(s *Settings) { s.Hints, s.HintChannels = HintsOn, ids(2) }, ""},
		{"26 hint channels", func(s *Settings) { s.HintChannels = ids(26) }, keyHintChannels},
		{"repeated hint channel", func(s *Settings) { s.HintChannels = []snowflake.ID{4, 4} }, keyHintChannels},
		{"hint_ignore", func(s *Settings) { s.HintIgnore = "Example Scans, Example,, " }, ""},
		{"200 ignored names", func(s *Settings) { s.HintIgnore = strings.Repeat("ab,", 200) }, ""},
		{"201 ignored names", func(s *Settings) { s.HintIgnore = strings.Repeat("a,", 201) }, keyHintIgnore},
		{"no hint waits", func(s *Settings) { s.HintWaitMember, s.HintWaitMemberPkg, s.HintWaitChannelPkg = 0, 0, 0 }, ""},
		{"longest hint waits", func(s *Settings) {
			s.HintWaitMember, s.HintWaitMemberPkg, s.HintWaitChannelPkg = time.Hour, 7*24*time.Hour, 24*time.Hour
		}, ""},
		{"hint_wait_member over 1h", func(s *Settings) { s.HintWaitMember = time.Hour + time.Second }, "hint_wait_member"},
		{"negative hint_wait_member", func(s *Settings) { s.HintWaitMember = -time.Second }, "hint_wait_member"},
		{"hint_wait_member_extension over 7d", func(s *Settings) { s.HintWaitMemberPkg = 7*24*time.Hour + time.Second }, "hint_wait_member_extension"},
		{"negative hint_wait_member_extension", func(s *Settings) { s.HintWaitMemberPkg = -1 }, "hint_wait_member_extension"},
		{"hint_wait_channel_extension over 1d", func(s *Settings) { s.HintWaitChannelPkg = 24*time.Hour + time.Second }, "hint_wait_channel_extension"},
		{"negative hint_wait_channel_extension", func(s *Settings) { s.HintWaitChannelPkg = -1 }, "hint_wait_channel_extension"},
		{"no fixed issues in hints", func(s *Settings) { s.HintFixedDays = 0 }, ""},
		{"fixed issues for 30 days", func(s *Settings) { s.HintFixedDays = 30 }, ""},
		{"hint_fixed_days over 30", func(s *Settings) { s.HintFixedDays = 31 }, "hint_fixed_days"},
		{"negative hint_fixed_days", func(s *Settings) { s.HintFixedDays = -1 }, "hint_fixed_days"},
		{"ten repositories", func(s *Settings) {
			for i := range 8 {
				add(Repository{Repo: "example-org/r" + string(rune('a'+i)), Match: MatchOn})(s)
			}
		}, ""},
		{"third repeats the first", add(Repository{Repo: "example-org/app", Match: MatchOn}), "repositories.3." + fieldRepo},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := validSettings()
			tt.modify(&s)
			keys := fieldKeys(t, s.Validate())
			var want []string
			if tt.key != "" {
				want = []string{tt.key}
			}
			if !slices.Equal(keys, want) {
				t.Errorf("Validate keys = %v, want %v", keys, want)
			}
		})
	}
}

// TestSettingsValidateMessages pins the English of the errors this group adds.
func TestSettingsValidateMessages(t *testing.T) {
	t.Parallel()
	s := validSettings()
	s.Repositories[1] = Repository{Repo: "example-org", Alias: "e_x", Match: MatchOn, FormFields: "Source|source"}
	s.Repositories = append(s.Repositories,
		Repository{Repo: "Example-Org/Other", Alias: "-x", Match: MatchOn, FormFields: "A\u200bB"})
	s.Hints, s.References = HintsTrial, true
	got := s.Validate().Error()
	for _, want := range []string{
		"repositories.2.repo: must be a GitHub repository as owner/name",
		`repositories.2.alias: must not contain "_"`,
		`repositories.2.form_fields: lists "source" twice`,
		"hint_channels: must be set when hints is trial",
		"reference_channels: must be set when references is on",
		"repositories.3.repo: must be lower case",
		`repositories.3.alias: must not start with "-"`,
		`repositories.3.form_fields: must not contain "U+200B"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("Validate = %q, want it to contain %q", got, want)
		}
	}
}

func TestSplitLists(t *testing.T) {
	t.Parallel()
	r := Repository{Repo: "example-org/app", FormFields: " Extension name | Source |"}
	if got := r.Labels(); !slices.Equal(got, []string{"Extension name", "Source"}) {
		t.Errorf("Labels = %q", got)
	}
	r = Repository{SkipLabels: " New Extension | ＱＵＥＳＴＩＯＮ |"}
	if got := r.SkippedLabels(); !slices.Equal(got, []string{"new extension", "question"}) {
		t.Errorf("SkippedLabels = %q", got)
	}
	s := Settings{HintIgnore: "Example Scans, ,Example"}
	if got := s.IgnoreNames(); !slices.Equal(got, []string{"Example Scans", "Example"}) {
		t.Errorf("IgnoreNames = %q", got)
	}
}

// fieldKeys are the keys of err's FieldErrors, failing on any other error.
func fieldKeys(t *testing.T, err error) []string {
	t.Helper()
	if err == nil {
		return nil
	}
	var errs []error
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		errs = j.Unwrap()
	} else {
		errs = []error{err}
	}
	keys := make([]string, 0, len(errs))
	for _, e := range errs {
		fe, ok := errors.AsType[core.FieldError](e)
		if !ok {
			t.Fatalf("not a FieldError: %v", e)
		}
		keys = append(keys, fe.Field())
	}
	return keys
}
