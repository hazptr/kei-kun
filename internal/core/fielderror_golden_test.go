package core_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/goldentest"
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
		fmt.Fprintf(&b, "%d %s\n  cli:     %q\n  printer: %q\n",
			i, e.Msg().ID, e.Error(), p.FieldError(e, nil))
	}
	goldentest.Check(t, "fielderrors.golden", b.String())
}
