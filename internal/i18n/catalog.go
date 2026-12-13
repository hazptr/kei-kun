// Package i18n holds the message catalogs (ADR 0007): it loads them at start, matches a reader's
// locale to a shipped one and builds printers that render a message in it, falling back per
// message to the next locale of the chain and then to English.
package i18n

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"

	"golang.org/x/text/language"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/msgfmt"
)

const (
	manifest = "locales.json" // the file listing the shipped locales
	pseudo   = "en-XA"        // the pseudo-locale (ADR 0007 §10)
)

// Locale is a shipped locale: its tag and its name in its own language.
type Locale struct {
	Tag  language.Tag
	Name string
}

// Catalog is every shipped locale's messages, parsed. Safe for concurrent use.
type Catalog struct {
	locales []Locale
	byTag   map[string]*messages
}

// messages are one locale's messages by ID, with its renderer.
type messages struct {
	format *msgfmt.Locale
	byID   map[string]*msgfmt.Message
	// source holds each English message's pattern as its file writes it; nil for other locales.
	source map[string]string
	// formats holds, by message ID, the format of each Duration placeholder English declares
	// (narrow or long; value is the default and isn't held); nil for other locales.
	formats map[string]map[string]DurationFormat
}

// Load reads the catalogs from fsys: the manifest locales.json (a list of {"tag", "name"}, which
// must include "en") and, for each locale it lists, <tag>/<namespace>.json, an object of
// "key": "message" pairs whose message IDs are "<namespace>.<key>". Members starting with "@" are
// metadata: "@@locale", when present, names the file's locale, other "@@" members are strings,
// "@key" is an object whose "description", "x-discord", placeholder types and formats are
// strings; English's Duration formats are read for the printer (ADR 0007 §7). An
// empty message outside English is a translation not yet made, as if missing. Directories the
// manifest doesn't list aren't loaded. Every problem found is reported, joined, in file and key
// order.
func Load(fsys fs.FS) (*Catalog, error) {
	locales, err := readManifest(fsys)
	if err != nil {
		return nil, err
	}
	c := &Catalog{locales: locales, byTag: make(map[string]*messages, len(locales))}
	var errs []error
	for _, l := range locales {
		m, err := readLocale(fsys, l.Tag)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		c.byTag[l.Tag.String()] = m
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return c, nil
}

// readManifest reads locales.json, reporting every problem in it.
func readManifest(fsys fs.FS) ([]Locale, error) {
	data, err := fs.ReadFile(fsys, manifest)
	if err != nil {
		return nil, fmt.Errorf("read locale manifest: %w", err)
	}
	var entries []struct {
		Tag  string `json:"tag"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(data, &entries, json.RejectUnknownMembers(true)); err != nil {
		return nil, fmt.Errorf("%s: %w", manifest, err)
	}
	locales := make([]Locale, 0, len(entries))
	seen := map[string]bool{}
	var errs []error
	for _, e := range entries {
		tag, err := language.Parse(e.Tag)
		switch {
		case err != nil || tag.String() != e.Tag:
			errs = append(errs, fmt.Errorf("%s: %q is not a canonical BCP 47 tag", manifest, e.Tag))
			continue
		case e.Tag == pseudo:
			errs = append(errs, fmt.Errorf("%s: %s is the pseudo-locale, never shipped", manifest, e.Tag))
			continue
		case seen[e.Tag]:
			errs = append(errs, fmt.Errorf("%s: %s listed twice", manifest, e.Tag))
			continue
		}
		if e.Name == "" {
			errs = append(errs, fmt.Errorf("%s: %s has no name", manifest, e.Tag))
		}
		seen[e.Tag] = true
		locales = append(locales, Locale{Tag: tag, Name: e.Name})
	}
	if !seen["en"] {
		errs = append(errs, fmt.Errorf("%s: en is not listed", manifest))
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return locales, nil
}

// readLocale reads and parses <tag>/*.json.
func readLocale(fsys fs.FS, tag language.Tag) (*messages, error) {
	files, err := fs.Glob(fsys, tag.String()+"/*.json")
	if err != nil {
		return nil, fmt.Errorf("list locale %s: %w", tag, err)
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("locale %s: no catalog files", tag)
	}
	m := &messages{format: msgfmt.NewLocale(tag), byID: map[string]*msgfmt.Message{}}
	if tag == language.English {
		m.source = map[string]string{}
		m.formats = map[string]map[string]DurationFormat{}
	}
	var errs []error
	for _, file := range files {
		errs = append(errs, m.readFile(fsys, file, tag.String()))
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return m, nil
}

// readFile reads one namespace's file of the locale tag into m.
func (m *messages) readFile(fsys fs.FS, file, tag string) error {
	namespace := strings.TrimSuffix(path.Base(file), ".json")
	if !validNamespace(namespace) {
		return fmt.Errorf("%s: namespace %q is not [a-z0-9-]+", file, namespace)
	}
	data, err := fs.ReadFile(fsys, file)
	if err != nil {
		return fmt.Errorf("read %s: %w", file, err)
	}
	var members map[string]jsontext.Value
	if err := json.Unmarshal(data, &members); err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	var errs []error
	for _, key := range slices.Sorted(maps.Keys(members)) {
		raw := members[key]
		if strings.HasPrefix(key, "@") {
			if err := m.readMetadata(namespace, key, raw, tag); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", file, err))
			}
			continue
		}
		if !validKey(key) {
			errs = append(errs, fmt.Errorf("%s: key %q is not dot-separated [a-z][a-z0-9_]* parts", file, key))
			continue
		}
		var pattern string
		if err := json.Unmarshal(raw, &pattern); err != nil {
			errs = append(errs, fmt.Errorf("%s: %s: not a string: %w", file, key, err))
			continue
		}
		if pattern == "" && tag != "en" {
			continue
		}
		msg, err := msgfmt.Parse(pattern)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %s: %w", file, key, err))
			continue
		}
		m.byID[namespace+"."+key] = msg
		if m.source != nil {
			m.source[namespace+"."+key] = pattern
		}
	}
	return errors.Join(errs...)
}

// readMetadata checks the types of a metadata member of namespace where the loader expects
// strings: "@@" attributes ("@@locale" naming tag), and a message's "@key" object with its
// "description", "x-discord", placeholder types and formats. In English it keeps the narrow and
// long formats of the message's Duration placeholders; i18n-check reports a missing or unknown
// one, which renders as value.
func (m *messages) readMetadata(namespace, key string, raw jsontext.Value, tag string) error {
	if strings.HasPrefix(key, "@@") {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return fmt.Errorf("%s: not a string: %w", key, err)
		}
		if key == "@@locale" && s != tag {
			return fmt.Errorf("@@locale is %q in the directory of %s", s, tag)
		}
		return nil
	}
	var meta struct {
		Description  *string `json:"description"`
		Discord      *string `json:"x-discord"`
		Placeholders map[string]struct {
			Type   *string `json:"type"`
			Format *string `json:"format"`
		} `json:"placeholders"`
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	if m.formats == nil {
		return nil
	}
	for name, p := range meta.Placeholders {
		if p.Type == nil || *p.Type != "Duration" || p.Format == nil {
			continue
		}
		if f := DurationFormat(*p.Format); f == FormatNarrow || f == FormatLong {
			id := namespace + "." + key[1:]
			if m.formats[id] == nil {
				m.formats[id] = map[string]DurationFormat{}
			}
			m.formats[id][name] = f
		}
	}
	return nil
}

// English is the English pattern of the message id as its file writes it, and whether English
// has it: the text of a message that has no accessor (settings text, ADR 0007 §5), for its
// core.Msg. It implements settings.English.
func (c *Catalog) English(id core.MsgID) (pattern string, ok bool) {
	pattern, ok = c.byTag["en"].source[string(id)]
	return pattern, ok
}

// Locales are the shipped locales, in the manifest's order.
func (c *Catalog) Locales() []Locale {
	return append([]Locale(nil), c.locales...)
}

// validNamespace reports whether s is a namespace: [a-z0-9-]+.
func validNamespace(s string) bool {
	return s != "" && strings.IndexFunc(s, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-'
	}) < 0
}

// validKey reports whether s is a message key: one or more [a-z][a-z0-9_]* parts joined by dots.
func validKey(s string) bool {
	for part := range strings.SplitSeq(s, ".") {
		if part == "" || part[0] < 'a' || part[0] > 'z' || strings.IndexFunc(part, func(r rune) bool {
			return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_'
		}) >= 0 {
			return false
		}
	}
	return true
}
