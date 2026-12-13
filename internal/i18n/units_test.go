package i18n

import (
	"slices"
	"testing"
	"testing/fstest"
	"time"

	"golang.org/x/text/language"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/locales"
)

// unitsCatalog is the shipped English common namespace, a test namespace with a message per
// Duration format (and one of a format the printer doesn't know, one with none) and a Size, and a German test
// catalog with the test messages and some of common's duration and size messages: its own pair,
// narrow minutes, long hours and days, KiB, the last two with German digits.
func unitsCatalog(t *testing.T) *Catalog {
	t.Helper()
	data, err := locales.FS.ReadFile("en/common.json")
	if err != nil {
		t.Fatal(err)
	}
	durationMeta := func(format string) string {
		return `{"description": "d", "placeholders": {"d": {"type": "Duration", "format": "` + format + `"}}}`
	}
	fsys := fstest.MapFS{
		"locales.json":   file(`[{"tag": "en", "name": "English"}, {"tag": "de", "name": "Deutsch"}]`),
		"en/common.json": &fstest.MapFile{Data: data},
		"en/t.json": file(`{
			"narrow": "{d}", "@narrow": ` + durationMeta("narrow") + `,
			"long": "{d}", "@long": ` + durationMeta("long") + `,
			"value": "{d}", "@value": ` + durationMeta("value") + `,
			"odd": "{d}", "@odd": ` + durationMeta("short") + `,
			"bare": "{d}", "@bare": {"description": "d", "placeholders": {"d": {"type": "Duration"}}},
			"size": "{s}", "@size": {"description": "d", "placeholders": {"s": {"type": "Size"}}}
		}`),
		"de/t.json": file(`{"narrow": "{d}", "long": "{d}", "value": "{d}", "size": "{s}"}`),
		"de/common.json": file(`{
			"duration.pair": "{big} und {small}",
			"duration.narrow.minute": "{n, number} Min.",
			"duration.long.hour": "{n, plural, one {# Stunde} other {# Stunden}}",
			"duration.long.day": "{n, plural, one {# Tag} other {# Tage}}",
			"size.kib": "{n, number} KiB"
		}`),
	}
	c, err := Load(fsys)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return c
}

func msgOf(id, name string, v any) core.Msg {
	return core.Msg{ID: core.MsgID(id), Pattern: "{" + name + "}", Args: []core.Arg{{Name: name, Value: v}}}
}

// TestPrinterDuration: a Duration placeholder renders in the format English declares, per unit
// and at each unit's boundary: narrow and long in the two largest non-zero units, truncated,
// milliseconds only under a second, zero (and less than a millisecond, and negative) as 0
// seconds; value, a format the printer doesn't know and none (Load accepts both), as
// duration.Format writes it. In German each unit and the pair come from its catalog where it
// has them, from English where not.
func TestPrinterDuration(t *testing.T) {
	t.Parallel()
	c := unitsCatalog(t)
	en, de := c.Printer(), c.Printer(language.German)
	tests := []struct {
		d                time.Duration
		narrow, long     string
		deNarrow, deLong string
	}{
		{0, "0 s", "0 seconds", "0 s", "0 seconds"},
		{400 * time.Microsecond, "0 s", "0 seconds", "0 s", "0 seconds"},
		{-time.Minute, "0 s", "0 seconds", "0 s", "0 seconds"},
		{time.Millisecond, "1 ms", "1 millisecond", "1 ms", "1 millisecond"},
		{999 * time.Millisecond, "999 ms", "999 milliseconds", "999 ms", "999 milliseconds"},
		{999*time.Millisecond + 900*time.Microsecond, "999 ms", "999 milliseconds", "999 ms", "999 milliseconds"},
		{time.Second, "1 s", "1 second", "1 s", "1 second"},
		{1500 * time.Millisecond, "1 s", "1 second", "1 s", "1 second"},
		{12*time.Second + 345*time.Millisecond, "12 s", "12 seconds", "12 s", "12 seconds"},
		{59 * time.Second, "59 s", "59 seconds", "59 s", "59 seconds"},
		{59*time.Second + 999*time.Millisecond, "59 s", "59 seconds", "59 s", "59 seconds"},
		{time.Minute, "1 min", "1 minute", "1 Min.", "1 minute"},
		{10 * time.Minute, "10 min", "10 minutes", "10 Min.", "10 minutes"},
		{90 * time.Minute, "1 h 30 min", "1 hour 30 minutes", "1 h und 30 Min.", "1 Stunde und 30 minutes"},
		{2 * time.Hour, "2 h", "2 hours", "2 h", "2 Stunden"},
		{time.Hour + 5*time.Millisecond, "1 h", "1 hour", "1 h", "1 Stunde"},
		{23*time.Hour + 59*time.Minute, "23 h 59 min", "23 hours 59 minutes", "23 h und 59 Min.", "23 Stunden und 59 minutes"},
		{23*time.Hour + 59*time.Minute + 59*time.Second, "23 h 59 min", "23 hours 59 minutes", "23 h und 59 Min.", "23 Stunden und 59 minutes"},
		{duration.Day, "1 d", "1 day", "1 d", "1 Tag"},
		{duration.Day + 5*time.Minute + 30*time.Second, "1 d 5 min", "1 day 5 minutes", "1 d und 5 Min.", "1 Tag und 5 minutes"},
		{duration.Week, "7 d", "7 days", "7 d", "7 Tage"},
		{1234 * time.Minute, "20 h 34 min", "20 hours 34 minutes", "20 h und 34 Min.", "20 Stunden und 34 minutes"},
		{1234 * duration.Day, "1,234 d", "1,234 days", "1,234 d", "1.234 Tage"},
	}
	for _, tt := range tests {
		for _, r := range []struct {
			p        *Printer
			lang, id string
			want     string
		}{
			{en, "en", "t.narrow", tt.narrow},
			{en, "en", "t.long", tt.long},
			{de, "de", "t.narrow", tt.deNarrow},
			{de, "de", "t.long", tt.deLong},
			{en, "en", "t.value", duration.Format(tt.d)},
			{de, "de", "t.value", duration.Format(tt.d)},
			{en, "en", "t.odd", duration.Format(tt.d)},
			{en, "en", "t.bare", duration.Format(tt.d)},
		} {
			if got := r.p.Text(msgOf(r.id, "d", tt.d)); got != r.want {
				t.Errorf("%s: %s(%s) = %q, want %q", r.lang, r.id, tt.d, got, r.want)
			}
		}
	}
}

// TestPrinterSize: a Size renders in bytes under 1 KiB, then in the largest unit in which it
// rounds under 1,024, to a tenth without ".0", per unit and at each boundary; German has KiB
// with its digits, the rest from English.
func TestPrinterSize(t *testing.T) {
	t.Parallel()
	c := unitsCatalog(t)
	en, de := c.Printer(), c.Printer(language.German)
	tests := []struct {
		s      core.Size
		en, de string
	}{
		{0, "0 B", "0 B"},
		{1, "1 B", "1 B"},
		{512, "512 B", "512 B"},
		{1023, "1,023 B", "1,023 B"},
		{1024, "1 KiB", "1 KiB"},
		{2458, "2.4 KiB", "2,4 KiB"},
		{1048524, "1,023.9 KiB", "1.023,9 KiB"}, // 1023.95 KiB less a fraction of a byte
		{1048525, "1 MiB", "1 MiB"},             // 1023.95 KiB and over: a tenth of a KiB rounds to 1,024
		{19 << 20, "19 MiB", "19 MiB"},
		{1<<30 - 1<<10, "1 GiB", "1 GiB"},
		{5<<30 + 1<<29, "5.5 GiB", "5.5 GiB"},
		{3000 << 30, "3,000 GiB", "3,000 GiB"},
		{-5, "-5 B", "-5 B"},
	}
	for _, tt := range tests {
		if got := en.Text(msgOf("t.size", "s", tt.s)); got != tt.en {
			t.Errorf("en: size(%d) = %q, want %q", tt.s, got, tt.en)
		}
		if got := de.Text(msgOf("t.size", "s", tt.s)); got != tt.de {
			t.Errorf("de: size(%d) = %q, want %q", tt.s, got, tt.de)
		}
		if got := tt.s.English(); got != tt.en {
			t.Errorf("Size(%d).English() = %q, want the en printer's %q", tt.s, got, tt.en)
		}
	}
}

// TestPseudoUnits: in en-XA narrow and long durations and sizes come from the catalog, each a
// nested message; a value duration is the same in every locale, so it is left as written.
func TestPseudoUnits(t *testing.T) {
	t.Parallel()
	p := unitsCatalog(t).Pseudo()
	tests := []struct {
		msg  core.Msg
		left []string
	}{
		{msgOf("t.narrow", "d", 90*time.Minute), nil},
		{msgOf("t.long", "d", 90*time.Minute), nil},
		{msgOf("t.narrow", "d", 0), nil},
		{msgOf("t.size", "s", core.Size(2458)), nil},
		{msgOf("t.value", "d", 90*time.Minute), []string{"1h30m"}},
	}
	for _, tt := range tests {
		out := p.Text(tt.msg)
		if left := Leftover(out); !slices.Equal(left, tt.left) {
			t.Errorf("%s: %q left in English in %q, want %q", tt.msg.ID, left, out, tt.left)
		}
	}
}
