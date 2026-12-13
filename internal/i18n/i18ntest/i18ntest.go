// Package i18ntest is the shipped catalogs for module tests (ADR 0007): the pseudo-locale check
// (§10: render a module's output with Pseudo and fail on text that bypassed the catalog with
// NoEnglish) and English, the patterns settings text resolves from (CheckSpec). Test-only.
package i18ntest

import (
	"net/http"
	"sync"
	"testing"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/locales"
)

// catalog loads the shipped catalogs once per test binary; the catalog is immutable.
//
//nolint:gochecknoglobals // a per-process cache in a test-only package, never mutated after the first call
var catalog = sync.OnceValues(func() (*i18n.Catalog, error) {
	return i18n.Load(locales.FS)
})

// pseudo builds the en-XA printer once per test binary; the printer is immutable.
//
//nolint:gochecknoglobals // a per-process cache in a test-only package, never mutated after the first call
var pseudo = sync.OnceValues(func() (*i18n.Printer, error) {
	c, err := catalog()
	if err != nil {
		return nil, err
	}
	return c.Pseudo(), nil
})

// Catalog is the shipped catalogs (locales.FS), loaded once per process: Catalog(t).Printer()
// renders in English.
func Catalog(tb testing.TB) *i18n.Catalog {
	tb.Helper()
	c, err := catalog()
	if err != nil {
		tb.Fatalf("load catalogs: %v", err)
	}
	return c
}

// English is the shipped catalogs' English patterns (i18n.Catalog.English, a settings.English),
// loaded once per process: what a module test passes to settings.CheckSpec and settings.Fields.
func English(tb testing.TB) func(id core.MsgID) (pattern string, ok bool) {
	tb.Helper()
	return Catalog(tb).English
}

// Pseudo is the en-XA printer over the shipped catalogs (locales.FS), loaded once per process.
func Pseudo(tb testing.TB) *i18n.Printer {
	tb.Helper()
	p, err := pseudo()
	if err != nil {
		tb.Fatalf("load catalogs: %v", err)
	}
	return p
}

// NoEnglish fails tb once for each leftover (i18n.Leftover) in each text rendered by Pseudo: a
// literal, a missing message or English the catalog doesn't account for.
func NoEnglish(tb testing.TB, texts ...string) {
	tb.Helper()
	for _, text := range texts {
		for _, word := range i18n.Leftover(text) {
			tb.Errorf("not from the catalog in en-XA output: %q in %q", word, text)
		}
	}
}

// Fixed is a locale picker (i18n.Locales' ForRequest) that gives every request Printer: what a
// module's tests inject to render a request's text in English (Catalog(t).Printer()) or en-XA
// (Pseudo(t)) whatever it asks for.
type Fixed struct {
	Printer *i18n.Printer
}

// ForRequest is f.Printer.
func (f Fixed) ForRequest(*http.Request) *i18n.Printer { return f.Printer }
