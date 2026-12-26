// Package settingstest gives tests of settings specs and editors an English lookup (a
// settings.English) for specs of their own, whose messages the shipped catalogs don't have, and
// tests of modules a settings source they change. Test-only.
package settingstest

import (
	"strings"
	"sync"
	"testing"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/locales"
)

// English answers every settings message ID: the shipped English (locales.FS) first, so
// Shadow's text is the real one, then patterns, then a pattern derived from the
// ID: a title, section or choice is its key in sentence case ("log_mod" → "Log mod"), a label
// its field's key so, help the label and " help.". It never reports a message missing; a test
// of a missing message builds its own lookup.
func English(tb testing.TB, patterns map[core.MsgID]string) func(id core.MsgID) (pattern string, ok bool) {
	tb.Helper()
	shipped, err := catalog()
	if err != nil {
		tb.Fatalf("load catalogs: %v", err)
	}
	return func(id core.MsgID) (string, bool) {
		if p, ok := shipped.English(id); ok {
			return p, true
		}
		if p, ok := patterns[id]; ok {
			return p, true
		}
		return derived(string(id)), true
	}
}

// catalog loads the shipped catalogs once per test binary; the catalog is immutable.
//
//nolint:gochecknoglobals // a per-process cache in a test-only package, never mutated after the first call
var catalog = sync.OnceValues(func() (*i18n.Catalog, error) { return i18n.Load(locales.FS) })

// derived is the pattern English gives an ID patterns don't have.
func derived(id string) string {
	parts := strings.Split(id, ".")
	last := parts[len(parts)-1]
	switch {
	case last == "title" && len(parts) == 3:
		return sentence(parts[0])
	case last == "label":
		return sentence(parts[len(parts)-2])
	case last == "help":
		return sentence(parts[len(parts)-2]) + " help."
	default:
		return sentence(last)
	}
}

// sentence is a key in sentence case: underscores and hyphens as spaces, the first letter upper case.
func sentence(key string) string {
	s := strings.NewReplacer("_", " ", "-", " ").Replace(key)
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
