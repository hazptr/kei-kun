package extindex

import (
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/settings"
)

func TestSettingsSpec(t *testing.T) {
	t.Parallel()
	if err := settings.CheckSpec(SettingsSpec(), i18ntest.English(t)); err != nil {
		t.Fatal(err)
	}
	fields := SettingsSpec().Fields
	for _, f := range fields {
		info := f.Info()
		if info.Protected != (info.Key == keyRepositories) {
			t.Errorf("%s: Protected = %v", info.Key, info.Protected)
		}
	}
	info := fields[0].Info()
	if info.MaxItems != maxRepositories || !info.Items[0].NaturalKey || info.Items[0].Key != fieldURL {
		t.Errorf("repositories = %+v", info)
	}
	// The ADR's text form parses, and formats back the same.
	const text = "'https://example.org/repo/index.json' source=example-org/app link=page page_url='https://example.org/x?p={pkg}&a=b;c'"
	raw, err := settings.ParseText(info, text)
	if err != nil {
		t.Fatal(err)
	}
	back, err := settings.FormatText(info, raw)
	if err != nil || back != text {
		t.Errorf("FormatText = %q, %v; want %q", back, err, text)
	}
}

// TestSources: each source once, in order; none while the group is invalid.
func TestSources(t *testing.T) {
	t.Parallel()
	s := DefaultSettings()
	for i, src := range []string{"example-org/b", "", "example-org/a", "example-org/b"} {
		s.Repositories = append(s.Repositories, Repository{URL: "https://example.org/" + strings.Repeat("x", i+1), Source: src})
	}
	if got := New(core.Fixed(s), nil, nil, 1, nil, time.Now, slog.New(slog.DiscardHandler)).Sources(); !slices.Equal(got, []string{"example-org/b", "example-org/a"}) {
		t.Errorf("sources = %q", got)
	}
	if got := New(nil, nil, nil, 1, nil, time.Now, slog.New(slog.DiscardHandler)).Sources(); got != nil {
		t.Errorf("sources of an invalid group = %q", got)
	}
}

func validSettings() Settings {
	s := DefaultSettings()
	s.Repositories = []Repository{{URL: "https://repo.example.org/index.min.json", Link: LinkAPK}}
	return s
}

// TestSettingsValidate: each broken row gives exactly one FieldError, naming the setting or
// record field to change.
func TestSettingsValidate(t *testing.T) {
	t.Parallel()
	repo := func(s *Settings) *Repository { return &s.Repositories[0] }
	tests := []struct {
		name   string
		modify func(s *Settings)
		key    string // "" means valid
	}{
		{"defaults", func(s *Settings) { *s = DefaultSettings() }, ""},
		{"valid", func(*Settings) {}, ""},
		{"interval under 1m", func(s *Settings) { s.Interval = 59 * time.Second }, keyInterval},
		{"interval of 1m", func(s *Settings) { s.Interval = time.Minute }, ""},
		{"interval of 1d", func(s *Settings) { s.Interval = 24 * time.Hour }, ""},
		{"interval over 1d", func(s *Settings) { s.Interval = 24*time.Hour + time.Second }, keyInterval},
		{"http", func(s *Settings) { repo(s).URL = "http://repo.example.org/index.json" }, "repositories.1.url"},
		{"relative", func(s *Settings) { repo(s).URL = "/index.json" }, "repositories.1.url"},
		{"no host", func(s *Settings) { repo(s).URL = "https:///index.json" }, "repositories.1.url"},
		{"user info", func(s *Settings) { repo(s).URL = "https://u:p@repo.example.org/i.json" }, "repositories.1.url"},
		{"fragment", func(s *Settings) { repo(s).URL = "https://repo.example.org/i.json#x" }, "repositories.1.url"},
		{"empty fragment", func(s *Settings) { repo(s).URL = "https://repo.example.org/i.json#" }, "repositories.1.url"},
		{"query", func(s *Settings) { repo(s).URL = "https://repo.example.org/i.json?ref=main" }, ""},
		{"upper case", func(s *Settings) { repo(s).URL = "HTTPS://Repo.Example.org/i.json" }, ""},
		{"same after normalising", func(s *Settings) {
			s.Repositories = append(s.Repositories, Repository{URL: "https://REPO.example.org:443/index.min.json", Link: LinkNone})
		}, "repositories.2.url"},
		{"other path", func(s *Settings) {
			s.Repositories = append(s.Repositories, Repository{URL: "https://repo.example.org/Index.min.json", Link: LinkNone})
		}, ""},
		{"source", func(s *Settings) { repo(s).Source = "example-org/app.source" }, ""},
		{"source in upper case", func(s *Settings) { repo(s).Source = "Example-Org/app" }, "repositories.1.source"},
		{"source as a link", func(s *Settings) { repo(s).Source = "https://github.com/example-org/app" }, "repositories.1.source"},
		{"source without an owner", func(s *Settings) { repo(s).Source = "app" }, "repositories.1.source"},
		{"page without page_url", func(s *Settings) { repo(s).Link = LinkPage }, "repositories.1.page_url"},
		{"page", func(s *Settings) { repo(s).Link, repo(s).PageURL = LinkPage, "https://x.example/e/{pkg}" }, ""},
		{"page_url without {pkg}", func(s *Settings) { repo(s).Link, repo(s).PageURL = LinkPage, "https://x.example/e" }, "repositories.1.page_url"},
		{"page_url {pkg} in host", func(s *Settings) { repo(s).PageURL = "https://{pkg}.x.example/" }, "repositories.1.page_url"},
		{"page_url {pkg} in path and host", func(s *Settings) { repo(s).PageURL = "https://{pkg}.x.example/{pkg}" }, "repositories.1.page_url"},
		{"page_url format char", func(s *Settings) { repo(s).PageURL = "https://x.example/\u200b{pkg}" }, "repositories.1.page_url"},
		{"page_url control char", func(s *Settings) { repo(s).PageURL = "https://x.example/\x7f{pkg}" }, "repositories.1.page_url"},
		{"page_url query", func(s *Settings) { repo(s).PageURL = "https://x.example/?id={pkg}" }, ""},
		{"same with empty query", func(s *Settings) {
			s.Repositories = append(s.Repositories, Repository{URL: "https://repo.example.org/index.min.json?", Link: LinkNone})
		}, "repositories.2.url"},
		{"same with trailing dot", func(s *Settings) {
			s.Repositories = append(s.Repositories, Repository{URL: "https://repo.example.org./index.min.json", Link: LinkNone})
		}, "repositories.2.url"},
		{"page_url kept with apk", func(s *Settings) { repo(s).PageURL = "https://x.example/{pkg}" }, ""},
		{"page_url fragment", func(s *Settings) { repo(s).PageURL = "https://x.example/extensions#{pkg}" }, ""},
		{"page_url user info", func(s *Settings) { repo(s).PageURL = "https://u@x.example/{pkg}" }, "repositories.1.page_url"},
		{"page_url http", func(s *Settings) { repo(s).PageURL = "http://x.example/{pkg}" }, "repositories.1.page_url"},
		{"page_url space", func(s *Settings) { repo(s).PageURL = "https://x.example/a {pkg}" }, "repositories.1.page_url"},
		{"page_url paren", func(s *Settings) { repo(s).PageURL = "https://x.example/({pkg})" }, "repositories.1.page_url"},
		{"page_url angle", func(s *Settings) { repo(s).PageURL = "https://x.example/<{pkg}" }, "repositories.1.page_url"},
		{"page_url placeholder", func(s *Settings) { repo(s).PageURL = "https://x.example/{name}" }, "repositories.1.page_url"},
		{"page_url literal braces", func(s *Settings) { repo(s).PageURL = "https://x.example/{Name}/{1}/{pkg}" }, ""},
		{"page_url only placeholder", func(s *Settings) { repo(s).PageURL = "{pkg}" }, "repositories.1.page_url"},
		{"languages", func(s *Settings) { s.Languages = "en, pt-BR,es  ja" }, ""},
		{"language too long", func(s *Settings) { s.Languages = strings.Repeat("a", 21) }, keyLanguages},
		{"language underscore", func(s *Settings) { s.Languages = "en pt_BR" }, keyLanguages},
		{"50 languages", func(s *Settings) { s.Languages = strings.Repeat("en ", 50) }, ""},
		{"51 languages", func(s *Settings) { s.Languages = strings.Repeat("en ", 51) }, keyLanguages},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := validSettings()
			tt.modify(&s)
			errs := unwrap(s.Validate())
			keys := make([]string, 0, len(errs))
			for _, e := range errs {
				fe, ok := errors.AsType[core.FieldError](e)
				if !ok {
					t.Fatalf("%v is not a FieldError", e)
				}
				keys = append(keys, fe.Field())
			}
			want := []string{tt.key}
			if tt.key == "" {
				want = nil
			}
			if !slices.Equal(keys, want) {
				t.Errorf("fields = %v, want %v", keys, want)
			}
		})
	}
}

func unwrap(err error) []error {
	if err == nil {
		return nil
	}
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		return j.Unwrap()
	}
	return []error{err}
}

func TestSettingsMessages(t *testing.T) {
	t.Parallel()
	s := validSettings()
	s.Repositories[0].Link = LinkPage
	s.Repositories = append(s.Repositories,
		Repository{URL: "https://x.example/i.json", PageURL: "https://x.example/{id}"},
		Repository{URL: "https://y.example/i.json", PageURL: "https://{pkg}.y.example/"},
		Repository{URL: "https://z.example/i.json", PageURL: "https://z.example/\u200b{pkg}"})
	errs := unwrap(s.Validate())
	got := make([]string, 0, len(errs))
	for _, e := range errs {
		got = append(got, e.Error())
	}
	want := []string{
		"repositories.1.page_url: must be set when repositories.1.link is page",
		`repositories.2.page_url: contains the unknown placeholder "{id}"`,
		`repositories.3.page_url: must be an https URL with a host and no user info, with "{pkg}" outside the host`,
		`repositories.4.page_url: must not contain "U+200B"`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("errors = %q, want %q", got, want)
	}
}

func TestNormaliseURL(t *testing.T) {
	t.Parallel()
	cases := []struct{ in, want string }{
		{"https://repo.example.org/index.json", "https://repo.example.org/index.json"},
		{"HTTPS://Repo.Example.ORG:443/Path/Index.json", "https://repo.example.org/Path/Index.json"},
		{"https://repo.example.org:/i.json", "https://repo.example.org/i.json"},
		{"https://repo.example.org:8443/i.json", "https://repo.example.org:8443/i.json"},
		{"https://[2001:DB8::1]:443/i.json", "https://[2001:db8::1]/i.json"},
		{"https://repo.example.org/i.json?a=b", "https://repo.example.org/i.json?a=b"},
		{"https://repo.example.org/i.json?", "https://repo.example.org/i.json"},
		{"https://Repo.Example.org./i.json", "https://repo.example.org/i.json"},
		{"https://repo.example.org.:8443/i.json", "https://repo.example.org:8443/i.json"},
		{"https://repo.example.org", "https://repo.example.org/"},
		{"https://repo.example.org/", "https://repo.example.org/"},
		{"https://repo.example.org?a=b", "https://repo.example.org/?a=b"},
		{"https://./i.json", ""},
		{"http://repo.example.org/i.json", ""},
		{"https://repo.example.org/i.json#", ""},
		{"https://u@repo.example.org/i.json", ""},
		{"repo.example.org/i.json", ""},
	}
	for _, tc := range cases {
		got, ok := NormaliseURL(tc.in)
		if ok != (tc.want != "") || got != tc.want {
			t.Errorf("NormaliseURL(%q) = %q, %v; want %q", tc.in, got, ok, tc.want)
		}
	}
}

func TestParseLanguages(t *testing.T) {
	t.Parallel()
	got, err := ParseLanguages(" EN,pt-BR  en,,ja ")
	if err != nil || !slices.Equal(got, []string{"en", "pt-br", "ja"}) {
		t.Errorf("ParseLanguages = %v, %v", got, err)
	}
	if got, err := ParseLanguages(""); err != nil || got != nil {
		t.Errorf("ParseLanguages(\"\") = %v, %v", got, err)
	}
}
