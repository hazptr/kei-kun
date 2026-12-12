package settingscli

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/testdb"
)

type step struct {
	Action mode
	Span   time.Duration
}

// ladder is a test group with a records field.
type ladder struct {
	Shadow bool
	Steps  []step
}

// Validate: a timeout step needs a span.
func (l ladder) Validate() error {
	for n, s := range l.Steps {
		if s.Action == "timeout" && s.Span <= 0 {
			return core.ErrAboveZero(core.ItemField("steps", n+1, "span"))
		}
	}
	return nil
}

func ladderSpec() settings.Spec[ladder] {
	return settings.Spec[ladder]{
		Name: "ladder", Module: "ladder", Title: "Ladder",
		Default: func() ladder { return ladder{Shadow: true, Steps: []step{{Action: "warn"}}} },
		Fields: []settings.Field[ladder]{
			settings.Shadow(func(l *ladder) *bool { return &l.Shadow }),
			settings.Records("steps", func(l *ladder) *[]step { return &l.Steps }, []settings.Field[step]{
				settings.Enum("action", func(s *step) *mode { return &s.Action },
					[]settings.Choice{{Value: "warn", Label: "Warning"}, {Value: "timeout", Label: "Timeout"}}, settings.Opts{Label: "Action"}),
				settings.Duration("span", func(s *step) *time.Duration { return &s.Span }, settings.Opts{Label: "Duration"}),
			}, settings.Opts{Label: "Steps", Section: "Escalation", MaxItems: 5}),
		},
	}
}

// TestRecordsCLI: set, show and history of a records field against the database.
func TestRecordsCLI(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	reg := settings.NewRegistry(pool, 1, slog.New(slog.DiscardHandler))
	if _, _, err := settings.Register(t.Context(), reg, ladderSpec(), nil); err != nil {
		t.Fatal(err)
	}
	g, _ := reg.Group("ladder")
	open := func(context.Context) ([]Editor, func(), error) { return []Editor{g}, func() {}, nil }
	run := func(args ...string) (int, string, string) {
		var o, e strings.Builder
		code := Run(t.Context(), args, open, &o, &e)
		return code, o.String(), e.String()
	}

	code, out, errOut := run("set", "ladder", "steps", "warn; timeout span=60m")
	want := "ladder saved: version 2\n  steps = 'warn span=0; timeout span=1h'\n" + RestartHint + "\n"
	if code != ExitOK || out != want || errOut != "" {
		t.Errorf("set = %d, %q, %q; want %q", code, out, errOut, want)
	}
	code, out, _ = run("set", "ladder", "steps", "warn span=0;timeout span=1h")
	if code != ExitOK || out != "ladder unchanged (version 2)\n" {
		t.Errorf("set again = %d, %q", code, out)
	}
	code, _, errOut = run("set", "ladder", "steps", "warn; timeout span=x")
	if want := "kei-kun settings: refused, ladder unchanged:\n  steps.2.span: must be a duration (30s, 1h30m, 7d)\n"; code != ExitFailed || errOut != want {
		t.Errorf("bad set = %d, %q; want %q", code, errOut, want)
	}
	code, _, errOut = run("set", "ladder", "steps", "warn; timeout")
	if want := "kei-kun settings: refused, ladder unchanged:\n  steps.2.span: must be above 0\n"; code != ExitFailed || errOut != want {
		t.Errorf("invalid set = %d, %q; want %q", code, errOut, want)
	}

	code, out, _ = run("show", "ladder")
	row := "  steps   'warn span=0; timeout span=1h'  warn|timeout span=duration  max 5"
	if code != ExitOK || !strings.Contains(out, row+"\n") || strings.Contains(out, "dropped keys") {
		t.Errorf("show = %d:\n%s\nwant a row\n%s", code, out, row)
	}
	code, _, errOut = run("set", "ladder", "steps", "warn span=1m span=2m")
	if want := "kei-kun settings: refused, ladder unchanged:\n  steps.1: sets \"span\" twice\n"; code != ExitFailed || errOut != want {
		t.Errorf("set twice = %d, %q; want %q", code, errOut, want)
	}
	// Stored keys no item field knows are listed until a write removes them.
	if _, err := pool.Exec(t.Context(), `UPDATE guild_settings SET value = jsonb_set(value, '{steps,0,note}', '"x"')
		WHERE grp = 'ladder'`); err != nil {
		t.Fatal(err)
	}
	if code, out, _ = run("show", "ladder"); code != ExitOK || !strings.Contains(out, "  dropped keys: steps.1.note\n") {
		t.Errorf("show with a dropped key = %d:\n%s", code, out)
	}
	if code, out, _ = run("set", "ladder", "shadow", "false"); code != ExitOK || !strings.Contains(out, "ladder saved: version 3\n") {
		t.Errorf("set shadow = %d:\n%s", code, out)
	}
	if code, out, _ = run("show", "ladder"); code != ExitOK || strings.Contains(out, "dropped keys") {
		t.Errorf("show after the write = %d:\n%s", code, out)
	}
	code, out, _ = run("history", "ladder")
	if code != ExitOK || !strings.Contains(out, "  steps: 'warn span=0' -> 'warn span=0; timeout span=1h'\n") ||
		!strings.Contains(out, "  steps = 'warn span=0'\n") {
		t.Errorf("history = %d:\n%s", code, out)
	}
}
