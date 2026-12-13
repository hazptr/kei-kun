package i18n_test

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/locales"
)

// shippedMessage is an English message of the shipped catalogs with its placeholders, from its
// metadata.
type shippedMessage struct {
	id           core.MsgID
	placeholders map[string]placeholder
}

// placeholder is a placeholder's type and, for a Duration, its format.
type placeholder struct {
	Type   string `json:"type"`
	Format string `json:"format"`
}

// prose reports whether p is a narrow or long duration, which English writes as value.
func (p placeholder) prose() bool {
	f := i18n.DurationFormat(p.Format)
	return p.Type == "Duration" && (f == i18n.FormatNarrow || f == i18n.FormatLong)
}

// shippedMessages are every message of locales/en, settings and web-* ones included.
func shippedMessages(t *testing.T) []shippedMessage {
	t.Helper()
	files, err := fs.Glob(locales.FS, "en/*.json")
	if err != nil {
		t.Fatal(err)
	}
	var out []shippedMessage
	for _, file := range files {
		data, err := fs.ReadFile(locales.FS, file)
		if err != nil {
			t.Fatal(err)
		}
		var members map[string]jsontext.Value
		if err := json.Unmarshal(data, &members); err != nil {
			t.Fatal(err)
		}
		ns := strings.TrimSuffix(path.Base(file), ".json")
		for _, key := range slices.Sorted(maps.Keys(members)) {
			if strings.HasPrefix(key, "@") {
				continue
			}
			out = append(out, shippedMessage{id: core.MsgID(ns + "." + key), placeholders: placeholders(t, members["@"+key])})
		}
	}
	return out
}

// TestShippedDurationFormats: every shipped Duration placeholder declares a format the printer
// knows, so none falls back to value unnoticed.
func TestShippedDurationFormats(t *testing.T) {
	t.Parallel()
	n := 0
	for _, m := range shippedMessages(t) {
		for _, name := range slices.Sorted(maps.Keys(m.placeholders)) {
			p := m.placeholders[name]
			if p.Type != "Duration" {
				continue
			}
			n++
			if !slices.Contains(i18n.DurationFormats(), i18n.DurationFormat(p.Format)) {
				t.Errorf("%s: placeholder %s has format %q, want one of %v", m.id, name, p.Format, i18n.DurationFormats())
			}
		}
	}
	if n == 0 {
		t.Fatal("no shipped Duration placeholders")
	}
}

// placeholders are the placeholders a message's metadata declares; none without metadata.
func placeholders(t *testing.T, raw jsontext.Value) map[string]placeholder {
	t.Helper()
	var meta struct {
		Placeholders map[string]placeholder `json:"placeholders"`
	}
	if raw != nil {
		if err := json.Unmarshal(raw, &meta); err != nil {
			t.Fatal(err)
		}
	}
	return meta.Placeholders
}

// TestEnglishAgreesWithPrinter: over every shipped message without a narrow or long duration,
// the shipped English printer renders what core.Msg.English writes, with arguments of every
// placeholder type, a count of one and one over a thousand: so the CLI, the logs and
// healthcheck read as the en locale does except in those durations (ADR 0007 §7).
func TestEnglishAgreesWithPrinter(t *testing.T) {
	t.Parallel()
	c := i18ntest.Catalog(t)
	en := c.Printer()
	checked := 0
	for _, m := range shippedMessages(t) {
		if slices.ContainsFunc(slices.Collect(maps.Values(m.placeholders)), placeholder.prose) {
			continue
		}
		pattern, ok := c.English(m.id)
		if !ok {
			t.Fatalf("%s: not in the catalog", m.id)
		}
		for _, n := range []int{1, 1234} {
			msg := core.Msg{ID: m.id, Pattern: pattern}
			for _, name := range slices.Sorted(maps.Keys(m.placeholders)) {
				msg.Args = append(msg.Args, core.Arg{Name: name, Value: argOf(t, m.placeholders[name].Type, n)})
			}
			if got, want := en.Text(msg), msg.English(); got != want {
				t.Errorf("%s (n = %d): printer %q, English %q", m.id, n, got, want)
			}
		}
		checked++
	}
	if checked < 100 {
		t.Errorf("checked %d messages; the shipped catalogs have more", checked)
	}
}

// argOf is an argument of the placeholder type typ, its numbers from n.
func argOf(t *testing.T, typ string, n int) any {
	t.Helper()
	switch typ {
	case "String":
		return "it's {x}"
	case "int":
		return n
	case "num":
		return float64(n) + 0.5
	case "Duration":
		return time.Duration(n) * (90*time.Minute + 30*time.Second)
	case "Size":
		return core.Size(n) * 1048524
	case "Ref":
		return core.ValueRef("k", "a", "b")
	case "Quoted":
		return core.Quoted(`say "hi"`)
	case "Msg":
		return core.MsgList(core.Literal("a"), core.Literal("b"))
	case "ID":
		return snowflake.ID(n) << 40
	}
	t.Fatalf("placeholder type %q", typ)
	return nil
}
