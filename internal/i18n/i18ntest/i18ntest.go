// Package i18ntest is the shipped catalogs for module tests (ADR 0007): the pseudo-locale check
// (§10: render a module's output with Pseudo and fail on text that bypassed the catalog with
// NoEnglish), English, the patterns settings text resolves from (CheckSpec), and Translated, the
// shipped catalogs with a partial test locale for tests that text follows the reader's or the
// server's locale, with SharedLocale for a server locale that changes. Test-only.
package i18ntest

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/disgoorg/disgo/discord"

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

// Fixed is a locale picker (i18n.Locales) that gives every output Printer: what a module's
// tests inject to render its text in English (Catalog(t).Printer()) or en-XA (Pseudo(t))
// whatever the reader.
type Fixed struct {
	Printer *i18n.Printer
}

// ForRequest is f.Printer.
func (f Fixed) ForRequest(*http.Request) *i18n.Printer { return f.Printer }

// ForInteraction is f.Printer.
func (f Fixed) ForInteraction(discord.Interaction) *i18n.Printer { return f.Printer }

// ForServer is f.Printer.
func (f Fixed) ForServer() *i18n.Printer { return f.Printer }

// Descriptions is nil: commands without localized descriptions.
func (Fixed) Descriptions(core.Msg) map[discord.Locale]string { return nil }

// LocaleChoices are c's locales as shared.locale's choices (settings.LiteralChoice, given as
// C so this package needn't import settings): each locale's tag and its own name.
func LocaleChoices[C ~struct{ Value, Label string }](c *i18n.Catalog) []C {
	ls := c.Locales()
	out := make([]C, len(ls))
	for i, l := range ls {
		out[i] = C(struct{ Value, Label string }{l.Tag.String(), l.Name})
	}
	return out
}

// ShippedLocales are the shipped locales (Catalog) as shared.locale's choices: LocaleChoices.
func ShippedLocales[C ~struct{ Value, Label string }](tb testing.TB) []C {
	tb.Helper()
	return LocaleChoices[C](Catalog(tb))
}

// SharedLocale is a shared group source (core.Source[core.Shared]) whose locale a test changes
// with Set, as settings.Live swaps the group; every other setting is zero. Safe for concurrent
// use.
type SharedLocale struct{ locale atomic.Pointer[string] }

// NewSharedLocale is a SharedLocale holding locale.
func NewSharedLocale(locale string) *SharedLocale {
	s := &SharedLocale{}
	s.Set(locale)
	return s
}

// Current is the shared group with the locale last set.
func (s *SharedLocale) Current() core.Shared { return core.Shared{Locale: *s.locale.Load()} }

// Set changes the locale; the next Current has it.
func (s *SharedLocale) Set(locale string) { s.locale.Store(&locale) }

// Translated is the shipped catalogs (locales.FS) plus a test locale tag, listed last in the
// manifest with the tag as its name, holding messages (pattern by message ID, "host.error")
// and nothing else, so every other message falls back to English: for tests that a module's
// text follows a reader's or the server's locale. tag must be a canonical BCP 47 tag the
// manifest doesn't list; a message that doesn't parse fails tb.
func Translated(tb testing.TB, tag string, messages map[string]string) *i18n.Catalog {
	tb.Helper()
	fsys := fstest.MapFS{}
	err := fs.WalkDir(locales.FS, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(locales.FS, p)
		if err != nil {
			return fmt.Errorf("read %s: %w", p, err)
		}
		fsys[p] = &fstest.MapFile{Data: data}
		return nil
	})
	if err != nil {
		tb.Fatalf("read catalogs: %v", err)
	}
	manifest := make([]map[string]string, 0, 1)
	if err = json.Unmarshal(fsys["locales.json"].Data, &manifest); err != nil {
		tb.Fatalf("read manifest: %v", err)
	}
	manifest = append(manifest, map[string]string{"tag": tag, "name": tag})
	byNamespace := map[string]map[string]string{}
	for _, id := range slices.Sorted(maps.Keys(messages)) {
		ns, key, ok := strings.Cut(id, ".")
		if !ok {
			tb.Fatalf("message ID %q: want <namespace>.<key>", id)
		}
		if byNamespace[ns] == nil {
			byNamespace[ns] = map[string]string{"@@locale": tag}
		}
		byNamespace[ns][key] = messages[id]
	}
	for ns, file := range byNamespace {
		fsys[tag+"/"+ns+".json"] = &fstest.MapFile{Data: mustJSON(tb, file)}
	}
	fsys["locales.json"] = &fstest.MapFile{Data: mustJSON(tb, manifest)}
	c, err := i18n.Load(fsys)
	if err != nil {
		tb.Fatalf("load catalogs with %s: %v", tag, err)
	}
	return c
}

func mustJSON(tb testing.TB, v any) []byte {
	tb.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		tb.Fatal(err)
	}
	return data
}
