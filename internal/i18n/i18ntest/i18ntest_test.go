package i18ntest

import (
	"fmt"
	"strings"
	"testing"

	"golang.org/x/text/language"

	"github.com/hazptr/kei-kun/internal/msgfmt"
)

// recorder is a testing.TB that keeps the errors reported to it.
type recorder struct {
	testing.TB
	errors []string
}

func (r *recorder) Helper() {}

func (r *recorder) Errorf(format string, args ...any) {
	r.errors = append(r.errors, fmt.Sprintf(format, args...))
}

func TestNoEnglish(t *testing.T) {
	t.Parallel()
	p := Pseudo(t)
	if Pseudo(t) != p {
		t.Error("Pseudo loaded the catalogs twice")
	}
	if got := p.Tag().String(); got != "en-XA" {
		t.Fatalf("Tag() = %s", got)
	}
	quoted := p.Render("common.quoted", "", []msgfmt.Arg{{Name: "text", Value: "free nitro"}})
	clean := &recorder{TB: t}
	NoEnglish(clean, quoted, quoted+" <@1>", "")
	if clean.errors != nil {
		t.Errorf("catalog text: %q, want no errors", clean.errors)
	}
	literal := &recorder{TB: t}
	missing := p.Render("common.quoted_typo", "", nil)
	NoEnglish(literal, "Refused: "+quoted, missing)
	want := []string{
		fmt.Sprintf("%q in %q", "Refused:", "Refused: "+quoted),
		fmt.Sprintf("%q in %q", "common.quoted_typo", missing),
	}
	if len(literal.errors) != len(want) {
		t.Fatalf("errors: %q, want %d", literal.errors, len(want))
	}
	for i, w := range want {
		if !strings.Contains(literal.errors[i], w) {
			t.Errorf("error %q doesn't name %s", literal.errors[i], w)
		}
	}
}

// TestTranslated: the test locale is listed last and has only its messages; the rest of its
// chain falls back to English.
func TestTranslated(t *testing.T) {
	t.Parallel()
	c := Translated(t, "de", map[string]string{"host.expired": "Abgelaufen."})
	ls := c.Locales()
	if last := ls[len(ls)-1]; last.Tag.String() != "de" || last.Name != "de" {
		t.Errorf("last locale %+v, want de", last)
	}
	p := c.Printer(language.German)
	if got := p.Render("host.expired", "", nil); got != "Abgelaufen." {
		t.Errorf("host.expired = %q", got)
	}
	if got := p.Render("host.error", "", nil); got != "Error. Logged." {
		t.Errorf("host.error = %q, want the English", got)
	}
	if _, ok := Catalog(t).Match(language.German); ok {
		t.Error("Translated changed the shipped catalog")
	}
}
