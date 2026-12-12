package settingscli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/settings"
)

// goldenProblems is one problem per field error constructor, as Validate and decoding report
// them.
func goldenProblems() []core.FieldError {
	return []core.FieldError{
		core.TextError("it's {x} <t:1:R>"), core.ErrText("count", "bad '{y}'"), core.ErrUnset("room"),
		core.ErrNotBool("shadow"), core.ErrNotInt("count"), core.ErrNotDuration("wait"), core.ErrNotString("name"),
		core.ErrNotIDOrNull("room"), core.ErrNotIDList("rooms"), core.ErrBlank("name"), core.ErrPadded("name"),
		core.ErrControl("name"), core.ErrTooLong("name", 2000), core.ErrNotChoice("mode", "a", "b"),
		core.ErrNotID("room", `x"y`), core.ErrListNotID("rooms", "it's"), core.ErrContainsZero("rooms"),
		core.ErrListedTwice("rooms", 1<<62), core.ErrAboveZero("count"), core.ErrAtLeast("count", 10000),
		core.ErrAtLeast("wait", time.Second), core.ErrBetween("count", 1, 2000), core.ErrTooLong("name", 1),
		core.ErrBetween("wait", time.Second, 28*duration.Day-time.Minute), core.ErrAboveZeroWhen("wait", "mode", "b"),
		core.ErrNotRecords("steps"), core.ErrAtMostItems("steps", 10), core.ErrNotAssignment(core.Item("steps", 2), "10m"),
		core.ErrNoSuchField(core.Item("steps", 1), "note"), core.ErrSetTwice(core.Item("steps", 2), "span"),
		core.ErrUnterminatedQuote(core.Item("steps", 2)), core.ErrAfterQuote(core.Item("steps", 1), `'a'b`),
		core.ErrDoubleQuote(core.Item("steps", 1), `"x"`), core.ErrNeedsQuotes(core.Item("steps", 1), "https://x/?a=b"),
		core.ErrSameKey(core.ItemField("steps", 2, "span"), 1),
		core.ErrBetween(core.ItemField("steps", 2, "span"), time.Second, 28*duration.Day-time.Minute),
	}
}

// TestProblemsGolden: show's listing of an invalid group and set's refusal, for every
// constructor, against testdata/problems.golden (GOLDEN_UPDATE=1 rewrites it).
func TestProblemsGolden(t *testing.T) {
	t.Parallel()
	ed := newFake(t)
	ed.doc = settings.Doc{
		Exists: true, Version: 2, UpdatedAt: at,
		Values: values(t, `{"count": "x"}`), Problems: goldenProblems(),
	}
	code, out, errOut := runOn(t, []string{"show", "sample"}, ed)
	if code != 0 || errOut != "" {
		t.Fatalf("show = %d, %q", code, errOut)
	}
	refused := failureText(writeFailure("sample", settings.ValidationError{Fields: goldenProblems()}, settings.Doc{}))
	got := out + "\n" + refused + "\n"
	p := filepath.Join("testdata", "problems.golden")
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
		t.Errorf("%s differs:\n%s", p, strings.TrimSpace(got))
	}
}
