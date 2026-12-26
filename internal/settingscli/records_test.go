package settingscli

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/settings/settingstest"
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
		Name: "ladder", Module: "ladder",
		Default: func() ladder { return ladder{Shadow: true, Steps: []step{{Action: "warn"}}} },
		Fields: []settings.Field[ladder]{
			settings.Bool("shadow", func(l *ladder) *bool { return &l.Shadow }, settings.Opts{Section: "escalation"}),
			settings.Records("steps", func(l *ladder) *[]step { return &l.Steps }, []settings.Field[step]{
				settings.Enum("action", func(s *step) *mode { return &s.Action },
					[]settings.Choice{{Value: "warn"}, {Value: "timeout"}}, settings.Opts{}),
				settings.Duration("span", func(s *step) *time.Duration { return &s.Span }, settings.Opts{}),
			}, settings.Opts{Section: "escalation", MaxItems: 5}),
		},
	}
}

// TestRecordsCLI: set, show and history of a records field against the database.
func TestRecordsCLI(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	reg := settings.NewRegistry(pool, 1, settingstest.English(t, nil), slog.New(slog.DiscardHandler))
	if _, _, err := settings.Register(t.Context(), reg, ladderSpec()); err != nil {
		t.Fatal(err)
	}
	g, _ := reg.Group("ladder")
	open := func(context.Context) ([]Editor, func(), error) { return []Editor{g}, func() {}, nil }
	run := func(args ...string) (int, string, string) {
		var o, e strings.Builder
		code := Run(t.Context(), args, open, noBot, &o, &e)
		return code, o.String(), e.String()
	}

	code, out, errOut := run("set", "ladder", "steps", "warn; timeout span=60m")
	want := "ladder saved: revision 2\n  steps = 'warn span=0; timeout span=1h'\n" + RestartHint + "\n"
	if code != ExitOK || out != want || errOut != "" {
		t.Errorf("set = %d, %q, %q; want %q", code, out, errOut, want)
	}
	code, out, _ = run("set", "ladder", "steps", "warn span=0;timeout span=1h")
	if code != ExitOK || out != "ladder unchanged (revision 2)\n"+RestartHint+"\n" {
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
	if code, out, _ = run("set", "ladder", "shadow", "false"); code != ExitOK || !strings.Contains(out, "ladder saved: revision 3\n") {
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

type source struct {
	URL     string
	Channel snowflake.ID
	Note    string
}

// feeds is a test group with records of string and channel fields.
type feeds struct{ Sources []source }

func (feeds) Validate() error { return nil }

func feedsSpec() settings.Spec[feeds] {
	return settings.Spec[feeds]{
		Name: "feeds", Module: "feeds",
		Default: func() feeds { return feeds{} },
		Fields: []settings.Field[feeds]{
			settings.Records("sources", func(f *feeds) *[]source { return &f.Sources }, []settings.Field[source]{
				settings.String("url", func(s *source) *string { return &s.URL }, settings.Opts{NaturalKey: true}),
				settings.Channel("channel", func(s *source) *snowflake.ID { return &s.Channel }, settings.Opts{}),
				settings.String("note", func(s *source) *string { return &s.Note }, settings.Opts{Optional: true}),
			}, settings.Opts{Section: "sources", MaxItems: 3}),
		},
	}
}

// TestRecordsCLIQuoted: set, show and history of records holding quoted strings.
func TestRecordsCLIQuoted(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	reg := settings.NewRegistry(pool, 1, settingstest.English(t, nil), slog.New(slog.DiscardHandler))
	if _, _, err := settings.Register(t.Context(), reg, feedsSpec()); err != nil {
		t.Fatal(err)
	}
	g, _ := reg.Group("feeds")
	open := func(context.Context) ([]Editor, func(), error) { return []Editor{g}, func() {}, nil }
	run := func(args ...string) (int, string, string) {
		var o, e strings.Builder
		code := Run(t.Context(), args, open, noBot, &o, &e)
		return code, o.String(), e.String()
	}

	code, out, errOut := run("set", "feeds", "sources", `'https://example.org/?a=b;c' channel=5 note='a b'; https://example.net/`)
	text := `'https://example.org/?a=b;c' channel=5 note='a b'; 'https://example.net/' channel='' note=''`
	want := "feeds saved: revision 2\n  sources = \"" + text + "\"\n" + RestartHint + "\n"
	if code != ExitOK || out != want || errOut != "" {
		t.Errorf("set = %d, %q, %q; want %q", code, out, errOut, want)
	}
	// The text show prints, read back by a shell, is the same value.
	if code, out, _ = run("set", "feeds", "sources", text); code != ExitOK || out != "feeds unchanged (revision 2)\n"+RestartHint+"\n" {
		t.Errorf("set again = %d, %q", code, out)
	}
	code, _, errOut = run("set", "feeds", "sources", `'https://example.org/ note=x`)
	if want := "kei-kun settings: refused, feeds unchanged:\n  sources.1: has an unclosed quote\n"; code != ExitFailed || errOut != want {
		t.Errorf("open quote = %d, %q; want %q", code, errOut, want)
	}
	code, _, errOut = run("set", "feeds", "sources", `x; 'https://example.org/'/x`)
	if want := "kei-kun settings: refused, feeds unchanged:\n  sources.2: has text after a closing quote in \"'https://example.org/'/x\"\n"; code != ExitFailed || errOut != want {
		t.Errorf("after quote = %d, %q; want %q", code, errOut, want)
	}
	code, out, _ = run("show", "feeds")
	row := `  sources  "` + text + `"  string channel=channel note=string  max 3`
	if code != ExitOK || !strings.Contains(out, row+"\n") {
		t.Errorf("show = %d:\n%s\nwant a row\n%s", code, out, row)
	}
	code, out, _ = run("history", "feeds")
	if code != ExitOK || !strings.Contains(out, `  sources: '' -> "`+text+`"`+"\n") {
		t.Errorf("history = %d:\n%s", code, out)
	}
	// A value holding an escaped quote and a backslash prints in single quotes, '\'' for each quote.
	esc := `'https://example.net/' channel='' note='it\'s \\ x'`
	if code, out, _ = run("set", "feeds", "sources", esc); code != ExitOK || !strings.Contains(out, "feeds saved: revision 3\n") {
		t.Errorf("set escaped = %d, %q", code, out)
	}
	code, out, _ = run("show", "feeds")
	quoted := `''\''https://example.net/'\'' channel='\'''\'' note='\''it\'\''s \\ x'\'''`
	if code != ExitOK || !strings.Contains(out, "  sources  "+quoted+"  ") {
		t.Errorf("show escaped = %d:\n%s\nwant %s", code, out, quoted)
	}
	if code, out, _ = run("set", "feeds", "sources", esc); code != ExitOK || out != "feeds unchanged (revision 3)\n"+RestartHint+"\n" {
		t.Errorf("set escaped again = %d, %q", code, out)
	}
	var stored string
	if err := pool.QueryRow(t.Context(), `SELECT value->'sources'->0->>'note' FROM guild_settings WHERE grp = 'feeds'`).Scan(&stored); err != nil || stored != `it's \ x` {
		t.Errorf("stored note %q, %v", stored, err)
	}
}
