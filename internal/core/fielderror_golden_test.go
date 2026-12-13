package core_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
)

// TestFieldErrorsGolden: every constructor's field error, and the duration bounds at each unit,
// as the CLI and the logs write it (Error), in English by key (English) and through the shipped
// English printer (FieldError, no names), against testdata/fielderrors.golden (GOLDEN_UPDATE=1
// rewrites it).
func TestFieldErrorsGolden(t *testing.T) {
	t.Parallel()
	errs := constructed()
	for _, d := range []time.Duration{
		0, 999 * time.Millisecond, 1500 * time.Millisecond, 59 * time.Second, 90 * time.Minute,
		23*time.Hour + 59*time.Minute, duration.Day, duration.Week, duration.MaxTimeout,
	} {
		errs = append(errs, core.ErrAtLeast("wait", d), core.ErrBetween("wait", d, d+time.Hour))
	}
	p := i18ntest.Catalog(t).Printer()
	var b strings.Builder
	for i, e := range errs {
		fmt.Fprintf(&b, "%d %s\n  cli:     %q\n  english: %q\n  printer: %q\n",
			i, e.Msg().ID, e.Error(), e.English(), p.FieldError(e, nil))
	}
	golden(t, filepath.Join("testdata", "fielderrors.golden"), b.String())
}

// golden compares got with the file at p, or writes it with GOLDEN_UPDATE=1.
func golden(t *testing.T, p, got string) {
	t.Helper()
	if os.Getenv("GOLDEN_UPDATE") == "1" {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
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
