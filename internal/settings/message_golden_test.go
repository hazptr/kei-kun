package settings

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/duration"
)

// goldenErrors is every field error constructor with the arguments that render differently:
// group-level and unknown keys, text with braces, apostrophes and markup, large numbers, IDs
// with and without a name, durations.
func goldenErrors() []core.FieldError {
	tricky := "it's {x} '{y}' <t:1:R> 100% #"
	return []core.FieldError{
		core.TextError("bad"), core.TextError(""), core.TextError("bad."), core.TextError(tricky),
		core.ErrText("count", "bad"), core.ErrText("count", tricky), core.ErrText("", "bad"), core.ErrText("gone", "bad"),
		core.ErrUnset("room"), core.ErrUnset(""), core.ErrNotBool("on"), core.ErrNotInt("count"),
		core.ErrNotDuration("wait"), core.ErrNotString("name"), core.ErrNotIDOrNull("role"),
		core.ErrNotIDList("roles"), core.ErrBlank("name"), core.ErrPadded("name"), core.ErrControl("note"),
		core.ErrTooLong("note", 1), core.ErrTooLong("note", 3), core.ErrTooLong("note", 2000), core.ErrTooLong("gone", 1234567),
		core.ErrNotChoice("mode", "a", "b"), core.ErrNotChoice("mode"), core.ErrNotChoice("mode", "a", "z"),
		core.ErrNotChoice("gone", "x"),
		core.ErrNotID("role", `x"y`), core.ErrNotID("role", tricky), core.ErrNotID("role", "a\nb\tc é"),
		core.ErrListNotID("roles", "x"), core.ErrListNotID("rooms", tricky), core.ErrListNotID("", ""),
		core.ErrContainsZero("roles"),
		core.ErrListedTwice("roles", 5), core.ErrListedTwice("roles", 6), core.ErrListedTwice("rooms", 7),
		core.ErrListedTwice("role", 1<<62), core.ErrListedTwice("gone", 5),
		core.ErrAboveZero("count"), core.ErrAboveZero(""),
		core.ErrAtLeast("count", 1), core.ErrAtLeast("count", 2), core.ErrAtLeast("count", 10000), core.ErrAtLeast("count", -3),
		core.ErrAtLeast("wait", time.Second), core.ErrAtLeast("wait", 90*time.Minute),
		core.ErrBetween("count", 0, 1), core.ErrBetween("limit", -1, 100000),
		core.ErrBetween("wait", 0, 7*duration.Day), core.ErrBetween("wait", time.Second, 28*duration.Day-time.Minute),
		core.ErrBetween("wait", 1500*time.Millisecond, time.Hour),
		core.ErrAboveZeroWhen("wait", "mode", "b"), core.ErrAboveZeroWhen("count", "mode", "z"),
		core.ErrAboveZeroWhen("gone", "old", "z"),
		core.ErrNotRecords("steps"), core.ErrAtMostItems("steps", 1), core.ErrAtMostItems("steps", 25),
		core.ErrNotAssignment(core.Item("steps", 2), "10m"), core.ErrNotAssignment(core.Item("steps", 1), tricky),
		core.ErrNoSuchField(core.Item("steps", 1), "note"), core.ErrSetTwice(core.Item("steps", 2), "span"),
		core.ErrBetween(core.ItemField("steps", 2, "span"), time.Second, 28*duration.Day-time.Minute),
		core.ErrNotChoice(core.ItemField("steps", 1, "action"), "warn", "timeout", "ban"),
		core.ErrAboveZeroWhen("wait", core.ItemField("steps", 3, "action"), "timeout"),
		core.ErrAboveZero(core.ItemField("steps", 2, "nope")), core.ErrSetTwice(core.Item("gone", 2), "x"),
		core.ErrUnterminatedQuote(core.Item("steps", 2)), core.ErrAfterQuote(core.Item("steps", 1), `'a'b`),
		core.ErrAfterQuote(core.Item("steps", 1), tricky),
		core.ErrDoubleQuote(core.Item("steps", 1), `"x"`), core.ErrNeedsQuotes(core.Item("steps", 1), "https://x/?a=b"),
		core.ErrSameKey(core.ItemField("steps", 2, "action"), 1),
	}
}

// TestMessagesGolden: the CLI's and logs' text (Error), the subjectless form (health fields, the
// API's field errors) and the dashboard's (FormMessage, with and without names) of every
// constructor, against testdata/messages.golden (GOLDEN_UPDATE=1 rewrites it).
func TestMessagesGolden(t *testing.T) {
	t.Parallel()
	fields := append(resolved(t, sampleSpec()), resolved(t, ladderSpec())[1])
	p := englishPrinter(t)
	names := func(kind Kind, id snowflake.ID) (string, bool) {
		switch {
		case kind == KindRoles && id == 5:
			return "@Mods", true
		case kind == KindChannels && id == 7:
			return "#log", true
		case kind == KindRole && id == 1<<62:
			return "@Big", true
		}
		return "", false
	}
	var b strings.Builder
	for i, e := range goldenErrors() {
		fmt.Fprintf(&b, "%d field=%q\n  cli:       %q\n  english:   %q\n  form:      %q\n  form ids:  %q\n",
			i, e.Field(), e.Error(), e.English(), FormMessage(p, fields, e, names), FormMessage(p, fields, e, nil))
	}
	golden(t, filepath.Join("testdata", "messages.golden"), b.String())
}

// golden compares got with the file at p, or writes it with GOLDEN_UPDATE=1.
func golden(t *testing.T, p, got string) {
	t.Helper()
	if os.Getenv("GOLDEN_UPDATE") == "1" {
		if err := os.WriteFile(p, []byte(got), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("%s differs:\n%s", p, got)
	}
}
