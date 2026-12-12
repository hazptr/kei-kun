// Package i18ntest is the pseudo-locale check for module tests (ADR 0007 §10): render a module's
// output with Pseudo and fail on text that bypassed the catalog with NoEnglish. Test-only.
package i18ntest

import (
	"sync"
	"testing"

	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/locales"
)

// pseudo loads the shipped catalogs once per test binary; the printer is immutable.
//
//nolint:gochecknoglobals // a per-process cache in a test-only package, never mutated after the first call
var pseudo = sync.OnceValues(func() (*i18n.Printer, error) {
	c, err := i18n.Load(locales.FS)
	if err != nil {
		return nil, err //nolint:wrapcheck // Load's errors name the file and key; Pseudo adds the context
	}
	return c.Pseudo(), nil
})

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
