package i18n

import (
	"testing"
	"testing/fstest"
	"time"

	"golang.org/x/text/language"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/locales"
)

// coreCatalog is the shipped English core and common namespaces with a German test catalog that
// reorders the arguments, quotes its own way and lacks most messages.
func coreCatalog(t *testing.T) *Catalog {
	t.Helper()
	fsys := fstest.MapFS{
		"locales.json": file(`[{"tag": "en", "name": "English"}, {"tag": "de", "name": "Deutsch"}]`),
		"de/core.json": file(`{
			"above_zero_when": "wenn {setting} {value} ist, muss {field} über 0 liegen",
			"between_duration": "{field}: {low} bis {high}",
			"not_id": "{field}: {input} ist keine ID",
			"not_choice": "{field}: nur {choices}",
			"field_text": "{field}: {text}",
			"list": "{head} / {tail}"
		}`),
		"de/common.json": file(`{"quoted": "„{text}“"}`),
	}
	for _, ns := range []string{"core", "common"} {
		data, err := locales.FS.ReadFile("en/" + ns + ".json")
		if err != nil {
			t.Fatal(err)
		}
		fsys["en/"+ns+".json"] = &fstest.MapFile{Data: data}
	}
	c, err := Load(fsys)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return c
}

// label is a Namer as an editor's: a setting as <key>, a value as [value]; "gone" has no name.
func label(key, value string) (core.Msg, bool) {
	switch {
	case key == "gone":
		return core.Msg{}, false
	case value == "":
		return core.Literal("<" + key + ">"), true
	default:
		return core.Literal("[" + value + "]"), true
	}
}

// TestPrinterFieldError: a translation places the arguments by name, in its own order; the
// setting, other settings and each value render as the Namer names them, a list joined by the
// locale's core.list, input in the locale's quotes, a role or channel ID named through the
// Namer, a message the locale lacks in English; a field error about no setting leaves out its
// subject without a double space, wherever the locale puts it.
func TestPrinterFieldError(t *testing.T) {
	t.Parallel()
	c := coreCatalog(t)
	de, en := c.Printer(language.German), c.Printer()
	tests := []struct {
		err      core.FieldError
		de, en   string
		nilRefEN string
	}{
		{
			core.ErrAboveZeroWhen("delete", "action", "softban"),
			"wenn <action> [softban] ist, muss <delete> über 0 liegen",
			"<delete>: must be above 0 when <action> is [softban]",
			"delete: must be above 0 when action is softban",
		},
		{
			core.ErrAboveZeroWhen("", "action", "softban"),
			"wenn <action> [softban] ist, muss über 0 liegen",
			"must be above 0 when <action> is [softban]",
			"must be above 0 when action is softban",
		},
		{
			core.ErrBetween("wait", time.Second, 28*duration.Day-time.Minute),
			"<wait>: 1s bis 27d23h59m", "<wait>: must be between 1s and 27d23h59m", "wait: must be between 1s and 27d23h59m",
		},
		{core.ErrBetween("count", 1, 2000), "<count>: must be between 1 and 2,000", "<count>: must be between 1 and 2,000", "count: must be between 1 and 2,000"},
		{core.ErrNotID("role", `x"y`), `<role>: „x\"y“ ist keine ID`, `<role>: must be an ID, not "x\"y"`, `role: must be an ID, not "x\"y"`},
		{core.ErrNotChoice("mode", "a", "b", "c"), "<mode>: nur [a] / [b] / [c]", "<mode>: must be one of [a], [b], [c]", "mode: must be one of a, b, c"},
		{core.ErrNotChoice("gone", "a", "b"), "gone: nur a / b", "gone: must be one of a, b", "gone: must be one of a, b"},
		{core.ErrTooLong("note", 1), "<note>: must be at most 1 character", "<note>: must be at most 1 character", "note: must be at most 1 character"},
		{core.ErrListedTwice("roles", 1<<62), "<roles>: lists [4611686018427387904] twice", "<roles>: lists [4611686018427387904] twice", "roles: lists 4611686018427387904 twice"},
		{core.ErrText("count", "{x} it's"), "<count>: {x} it's", "<count>: {x} it's", "count: {x} it's"},
		{core.TextError("group: {x}"), "group: {x}", "group: {x}", "group: {x}"},
		{core.ErrUnset(""), "must be set", "must be set", "must be set"},
		{core.ErrAboveZero("count").WithField("grp.count"), "<grp.count>: must be above 0", "<grp.count>: must be above 0", "grp.count: must be above 0"},
	}
	for _, tt := range tests {
		id := tt.err.Msg().ID
		if got := de.FieldError(tt.err, label); got != tt.de {
			t.Errorf("de: FieldError(%s) = %q, want %q", id, got, tt.de)
		}
		if got := en.FieldError(tt.err, label); got != tt.en {
			t.Errorf("en: FieldError(%s) = %q, want %q", id, got, tt.en)
		}
		if got := en.FieldError(tt.err, nil); got != tt.nilRefEN {
			t.Errorf("en: FieldError(%s, nil) = %q, want %q", id, got, tt.nilRefEN)
		}
	}
}

// TestPrinterText: a Literal as it is in every locale; a message by ID in the reader's locale;
// a nested message, a Ref and a duration rendered and passed on; the English pattern for a
// message no catalog has.
func TestPrinterText(t *testing.T) {
	t.Parallel()
	c := coreCatalog(t)
	de := c.Printer(language.German)
	outer := core.Msg{ID: "core.field_text", Pattern: "{field} {text}", Args: []core.Arg{
		{Name: "field", Value: core.KeyRef("k")}, {Name: "text", Value: core.MsgNotChoice(core.KeyRef("m"), core.ValueRef("m", "a"))},
	}}
	tests := []struct {
		msg  core.Msg
		want string
	}{
		{core.Literal("{x} it's"), "{x} it's"},
		{core.MsgNotID(core.KeyRef("role"), "x"), "role: „x“ ist keine ID"},
		{outer, "k: m: nur a"},
		{core.MsgNotChoice(core.KeyRef("m"), core.ValueRef("m", "a", "b", "c")), "m: nur a / b / c"},
		// core's duration bounds are value durations: settings syntax (duration.Format) in
		// every locale.
		{core.MsgBetweenDuration(core.KeyRef("w"), time.Second, time.Hour), "w: 1s bis 1h"},
		{core.MsgAboveZero(core.KeyRef("n")), "n: must be above 0"},
		{core.Msg{ID: "core.nope", Pattern: "{d} {r}", Args: []core.Arg{
			{Name: "d", Value: 90 * time.Minute}, {Name: "r", Value: core.ValueRef("k", "a", "b")},
		}}, "1h30m a, b"}, // English throughout: the outer message falls back to its pattern, a duration of no declared format to value
	}
	for _, tt := range tests {
		if got := de.Text(tt.msg); got != tt.want {
			t.Errorf("Text(%s) = %q, want %q", tt.msg.ID, got, tt.want)
		}
	}
}

// TestPrinterEnglishFieldError: the English printer renders every core message as core does
// (FieldError.English), so a printer's English and core's agree.
func TestPrinterEnglishFieldError(t *testing.T) {
	t.Parallel()
	en := coreCatalog(t).Printer()
	for _, e := range []core.FieldError{
		core.TextError("t"), core.ErrText("k", "t"), core.ErrUnset("k"), core.ErrNotBool("k"), core.ErrNotInt("k"),
		core.ErrNotDuration("k"), core.ErrNotString("k"), core.ErrNotIDOrNull("k"), core.ErrNotIDList("k"),
		core.ErrBlank("k"), core.ErrPadded("k"), core.ErrControl("k"), core.ErrTooLong("k", 2000),
		core.ErrNotChoice("k", "a", "b"), core.ErrNotID("k", `x"y`), core.ErrListNotID("k", "it's"),
		core.ErrContainsZero("k"), core.ErrListedTwice("k", 5), core.ErrAboveZero("k"), core.ErrAtLeast("k", 1),
		core.ErrAtLeast("k", time.Second), core.ErrBetween("k", 0, 100000), core.ErrBetween("k", 0, time.Hour),
		core.ErrAboveZeroWhen("k", "s", "v"),
	} {
		if got, want := en.FieldError(e, nil), e.Error(); got != want {
			t.Errorf("FieldError(%s) = %q, want %q", e.Msg().ID, got, want)
		}
	}
}
