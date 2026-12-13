package i18n

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/disgoorg/disgo/discord"
	"golang.org/x/text/language"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/msgfmt"
	"github.com/hazptr/kei-kun/locales"
)

// sharedVar is a core.Source of the shared group whose locale a test changes, as settings.Live
// swaps it.
type sharedVar struct{ locale atomic.Pointer[string] }

func newShared(locale string) *sharedVar {
	s := &sharedVar{}
	s.set(locale)
	return s
}

func (s *sharedVar) Current() core.Shared {
	return core.Shared{Locale: *s.locale.Load()}
}

func (s *sharedVar) set(locale string) { s.locale.Store(&locale) }

// interaction is a slash command interaction from the Discord client locale locale ("": none).
func interaction(tb testing.TB, locale discord.Locale) discord.Interaction {
	tb.Helper()
	loc := ""
	if locale != "" {
		loc = fmt.Sprintf(`"locale":%q,`, string(locale))
	}
	i, err := discord.UnmarshalInteraction(fmt.Appendf(nil, `{"type":2,"id":"1","application_id":"2","token":"t",
		"guild_id":"3",%s"data":{"type":1,"id":"4","name":"ping"}}`, loc))
	if err != nil {
		tb.Fatal(err)
	}
	return i
}

func expired(p *Printer) string { return p.Render("host.expired", "Expired.", nil) }

// TestLocalesForServer: the server's printer is shared.locale, then English, read at each call:
// a change applies from the next printer on, and one built before keeps its locale.
func TestLocalesForServer(t *testing.T) {
	t.Parallel()
	shared := newShared("de")
	l := NewLocales(load(t), shared)
	before := l.ForServer()
	if got := expired(before); got != "Abgelaufen." {
		t.Errorf("de: %q", got)
	}
	shared.set("pt-BR")
	if got := expired(l.ForServer()); got != "Expirou." {
		t.Errorf("after the change to pt-BR: %q", got)
	}
	if got := expired(before); got != "Abgelaufen." {
		t.Errorf("printer built before the change: %q", got)
	}
	for _, locale := range []string{"", "fr", "not a tag"} {
		shared.set(locale)
		if p := l.ForServer(); expired(p) != "Expired." || p.Tag() != language.English {
			t.Errorf("%q: %q in %s, want English", locale, expired(p), p.Tag())
		}
	}
}

// TestLocalesForInteraction: an interaction's printer is its Discord locale, then the server's,
// then English, per message; a code outside DiscordTag's table, one the catalog lacks, or none
// starts at the server's.
func TestLocalesForInteraction(t *testing.T) {
	t.Parallel()
	l := NewLocales(load(t), newShared("pt-BR"))
	tests := []struct {
		locale discord.Locale
		id     string
		want   string
	}{
		{discord.LocaleGerman, "host.expired", "Abgelaufen."},
		{discord.LocaleFrench, "host.expired", "Expirou."},     // fr isn't shipped
		{"xx-YY", "host.expired", "Expirou."},                  // not a Discord code
		{"", "host.expired", "Expirou."},                       // a ping's
		{discord.LocaleGerman, "host.error", "Error. Logged."}, // neither de nor pt-BR has it
		{discord.LocalePortugueseBR, "host.refused", "Refused: x"},
		{discord.LocaleEnglishGB, "host.expired", "Expired."}, // English before the server's
	}
	for _, tt := range tests {
		p := l.ForInteraction(interaction(t, tt.locale))
		got := p.Render(tt.id, "", []msgfmt.Arg{{Name: "input", Value: "x"}})
		if got != tt.want {
			t.Errorf("%q %s: %q, want %q", string(tt.locale), tt.id, got, tt.want)
		}
	}
	// Per message: pt-BR lacks host.refused, so the server's German has it.
	l = NewLocales(load(t), newShared("de"))
	p := l.ForInteraction(interaction(t, discord.LocalePortugueseBR))
	if got := p.Render("host.refused", "", []msgfmt.Arg{{Name: "input", Value: "x"}}); got != "Abgelehnt: x" {
		t.Errorf("pt-BR then de: %q", got)
	}
	if got := expired(p); got != "Expirou." {
		t.Errorf("pt-BR then de, a pt-BR message: %q", got)
	}
}

// TestLocalesForRequestServer: the server locale comes after the request's tags.
func TestLocalesForRequestServer(t *testing.T) {
	t.Parallel()
	l := NewLocales(load(t), newShared("de"))
	for header, want := range map[string]string{
		"fr": "Abgelaufen.", "": "Abgelaufen.", "pt-BR, de;q=0.5": "Expirou.", "en-XA": "Expired.",
	} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
		if header != "" {
			r.Header.Set("Accept-Language", header)
		}
		if got := expired(l.ForRequest(r)); got != want {
			t.Errorf("%q: %q, want %q", header, got, want)
		}
	}
}

// TestLocalesDescriptions: a description is localised for each Discord code whose catalog has
// the message itself; English codes and a message only English has get nothing.
func TestLocalesDescriptions(t *testing.T) {
	t.Parallel()
	l := NewLocales(load(t), newShared("de"))
	got := l.Descriptions(core.Msg{ID: "host.expired", Pattern: "Expired."})
	want := map[discord.Locale]string{discord.LocaleGerman: "Abgelaufen.", discord.LocalePortugueseBR: "Expirou."}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("host.expired: %v, want %v", got, want)
	}
	got = l.Descriptions(core.Msg{ID: "host.refused", Pattern: "Refused: {input}", Args: []core.Arg{{Name: "input", Value: "x"}}})
	if want := map[discord.Locale]string{discord.LocaleGerman: "Abgelehnt: x"}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("host.refused: %v, want %v", got, want)
	}
	if got := l.Descriptions(core.Msg{ID: "host.error", Pattern: "Error. Logged."}); got != nil {
		t.Errorf("host.error (English only): %v, want nil", got)
	}
	if got := l.Descriptions(core.Literal("Ping")); got != nil {
		t.Errorf("literal: %v, want nil", got)
	}
}

// TestShippedManifest: every shipped locale's tag parses as itself, matches itself and has its
// own name, the label shared.locale shows for it.
func TestShippedManifest(t *testing.T) {
	t.Parallel()
	c, err := Load(locales.FS)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range c.Locales() {
		tag, err := language.Parse(l.Tag.String())
		if err != nil || tag != l.Tag {
			t.Errorf("%s: parses as %s, %v", l.Tag, tag, err)
		}
		if m, ok := c.Match(l.Tag); !ok || m != l.Tag {
			t.Errorf("%s: matches %s, %v", l.Tag, m, ok)
		}
		if l.Name == "" {
			t.Errorf("%s: no name", l.Tag)
		}
	}
}

// The benchmarks behind ADR 0007's scale notes (the i18n-bot split): a printer is built per
// output, never cached.

func BenchmarkPrinterServer(b *testing.B) {
	c, err := Load(fixture())
	if err != nil {
		b.Fatal(err)
	}
	l := NewLocales(c, newShared("de"))
	b.ReportAllocs()
	for b.Loop() {
		_ = l.ForServer()
	}
}

func BenchmarkPrinterInteraction(b *testing.B) {
	c, err := Load(fixture())
	if err != nil {
		b.Fatal(err)
	}
	l := NewLocales(c, newShared("pt-BR"))
	i := interaction(b, discord.LocaleGerman)
	b.ReportAllocs()
	for b.Loop() {
		_ = l.ForInteraction(i)
	}
}

func BenchmarkRenderPlural(b *testing.B) {
	c, err := Load(fixture())
	if err != nil {
		b.Fatal(err)
	}
	p := c.Printer(language.German)
	args := []msgfmt.Arg{{Name: "copies", Value: 1234}}
	b.ReportAllocs()
	for b.Loop() {
		_ = p.Render("antispam.dup_title", "", args)
	}
}
