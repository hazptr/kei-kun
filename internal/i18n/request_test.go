package i18n

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"golang.org/x/text/language"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/locales"
)

func TestAcceptLanguage(t *testing.T) {
	t.Parallel()
	tests := []struct {
		header string
		want   []string
	}{
		{"", nil},
		{"de", []string{"de"}},
		{"de-AT, en;q=0.5", []string{"de-AT", "en"}},
		{"en;q=0.3, pl;q=0.9, pt-BR", []string{"pt-BR", "pl", "en"}},
		{"fr;q=0.5, de;q=0.5", []string{"fr", "de"}},
		{"*, de;q=0.1", []string{"de"}},
		{"de;q=0, pl", []string{"pl"}},
		{"not a tag!!", nil},
		{"de, not a tag!!, pl;q=0.5", []string{"de", "pl"}},
		{"de;q=x, pl", []string{"pl"}},
		{strings.Repeat("de,", 200), nil},
	}
	for _, tt := range tests {
		var got []string
		for _, tag := range AcceptLanguage(tt.header) {
			got = append(got, tag.String())
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("AcceptLanguage(%q) = %v, want %v", tt.header, got, tt.want)
		}
	}
}

// TestAcceptLanguagePrinter: the first shipped locale of the header renders, base languages
// included; none shipped is English.
func TestAcceptLanguagePrinter(t *testing.T) {
	t.Parallel()
	c := load(t)
	for header, want := range map[string]string{
		"de-AT,en;q=0.5": "Abgelaufen.", "fr, pt-BR;q=0.8": "Expirou.", "fr": "Expired.", "": "Expired.",
	} {
		if got := c.Printer(AcceptLanguage(header)...).Render("host.expired", "Expired.", nil); got != want {
			t.Errorf("%q: %q, want %q", header, got, want)
		}
	}
}

func TestSentence(t *testing.T) {
	t.Parallel()
	en := load(t).Printer(language.English)
	for in, want := range map[string]string{
		"": "", "must be set": "must be set.", "done.": "done.", "why?": "why?", "stop!": "stop!", "完了。": "完了。", "wait…": "wait…", "全角．": "全角．", "trailing  ": "trailing.", " \n": "",
	} {
		if got := en.Sentence(in); got != want {
			t.Errorf("Sentence(%q) = %q, want %q", in, got, want)
		}
	}
	// The pseudo-locale renders common.sentence around the text, checked as a nested message.
	shipped, err := Load(locales.FS)
	if err != nil {
		t.Fatal(err)
	}
	ps := shipped.Pseudo()
	got := ps.Sentence("abc")
	if !strings.ContainsRune(got, NestedStart) || !strings.HasPrefix(got, "⟦") {
		t.Errorf("pseudo Sentence = %q", got)
	}
}

// TestLocalesForRequest: a request renders in the first shipped locale of its Accept-Language,
// else English; en-XA, the pseudo-locale, is never picked by a tag.
func TestLocalesForRequest(t *testing.T) {
	t.Parallel()
	l := NewLocales(load(t), core.Fixed(core.Shared{}))
	for header, want := range map[string]string{
		"de-AT,en;q=0.5": "Abgelaufen.", "fr, pt-BR;q=0.8": "Expirou.", "fr": "Expired.", "": "Expired.",
		"en-XA": "Expired.", "en-XA, de;q=0.5": "Expired.",
	} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
		if header != "" {
			r.Header.Set("Accept-Language", header)
		}
		if got := l.ForRequest(r).Render("host.expired", "Expired.", nil); got != want {
			t.Errorf("%q: %q, want %q", header, got, want)
		}
	}
}
