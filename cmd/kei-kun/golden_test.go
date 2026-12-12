package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
)

// TestQualifyGolden: the problems of an invalid group as the bot's start-up error and health
// detail name them (qualified, joined), against testdata/qualify.golden (GOLDEN_UPDATE=1
// rewrites it).
func TestQualifyGolden(t *testing.T) {
	t.Parallel()
	problems := []core.FieldError{
		core.TextError("it's {x} <t:1:R>"), core.TextError(""), core.ErrText("count", "bad '{y}'"), core.ErrText("", "x"),
		core.ErrUnset(""), core.ErrUnset("room"), core.ErrNotBool("on"), core.ErrNotInt("count"),
		core.ErrNotDuration("wait"), core.ErrNotString("name"), core.ErrNotIDOrNull("room"), core.ErrNotIDList("roles"),
		core.ErrBlank("name"), core.ErrPadded("name"), core.ErrControl("name"), core.ErrTooLong("name", 1),
		core.ErrTooLong("name", 2000), core.ErrNotChoice("mode", "a", "b"), core.ErrNotID("room", `x"y`),
		core.ErrListNotID("roles", "it's"), core.ErrContainsZero("roles"), core.ErrListedTwice("roles", 5),
		core.ErrAboveZero("count"), core.ErrAtLeast("count", 10000), core.ErrAtLeast("wait", time.Second),
		core.ErrBetween("count", 1, 2000), core.ErrBetween("wait", time.Second, time.Hour),
		core.ErrAboveZeroWhen("wait", "mode", "b"),
	}
	got := strings.ReplaceAll(joinProblems(qualify("grp", problems)), "; ", "\n") + "\n"
	p := filepath.Join("testdata", "qualify.golden")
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
