package privacy_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/privacy"
	"github.com/hazptr/kei-kun/internal/testdb"
)

const table = "cases" // any table

func part(running bool, k core.Kept) privacy.Part {
	k.Tables, k.What, k.Why = []string{table}, core.Literal("the thing"), core.Literal("the reason")
	return privacy.Part{Running: running, Declare: func() core.Privacy {
		return core.Privacy{Reads: []core.Msg{core.Literal("the reading")}, Seen: []core.Msg{core.Literal("the showing")}, Keeps: []core.Kept{k}}
	}}
}

// looks answers the look for rows and counts them; err fails it.
type looks struct {
	held bool
	n    int
	err  error
}

func (l *looks) QueryRow(context.Context, string, ...any) pgx.Row { l.n++; return l }

func (l *looks) Scan(dest ...any) error {
	for _, d := range dest {
		*d.(*bool) = l.held //nolint:forcetypeassert,errcheck // the look scans bools only
	}
	return l.err
}

func TestLines(t *testing.T) {
	t.Parallel()
	week := core.Literal("a week")
	for _, c := range []struct {
		name          string
		running, held bool
		kept          core.Kept
		want          string // the time shown; "" no line
	}{
		{"running", true, false, core.Kept{Until: week, ByFeature: true}, "a week"},
		{"running, deleted when asked", true, false, core.Kept{}, "Until you ask us to delete it"},
		{"running, about staff, never deleted", true, false, core.Kept{Staff: true}, "No end"},
		{"running, stores nothing now", true, false, core.Kept{Until: week, Idle: true}, ""},
		{"running, stores nothing now but has some", true, true, core.Kept{Until: week, Idle: true}, "a week"},
		{"off", false, false, core.Kept{Until: week, ByFeature: true}, ""},
		{"off with rows its job would delete", false, true, core.Kept{Until: week, ByFeature: true}, "Until you ask us to delete it, while this feature is off"},
		{"off with rows deleted without it", false, true, core.Kept{Until: week}, "a week"},
		{"off with public rows its job would delete", false, true, core.Kept{Until: week, ByFeature: true, Public: true}, "No end"},
		{"running, public, deleted by nothing", true, false, core.Kept{Public: true}, "No end"},
		{"off, deleted when asked", false, true, core.Kept{}, "Until you ask us to delete it"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := service(t, &looks{held: c.held}, time.Now, part(c.running, c.kept))
			page := render(t, s)
			if got := strings.Contains(page, "the thing"); got != (c.want != "") {
				t.Fatalf("listed: %v", got)
			}
			if c.want != "" && !strings.Contains(page, ">"+c.want+"</td>") {
				t.Errorf("no cell %q in %s", c.want, page)
			}
			for _, text := range []string{"the reading", "the showing"} {
				if strings.Contains(page, text) != c.running {
					t.Errorf("%q shown: %v", text, !c.running)
				}
			}
		})
	}
}

// TestLooks: rows are looked for once in five minutes, and not taken for absent when that fails.
func TestLooks(t *testing.T) {
	t.Parallel()
	now := time.Unix(0, 0)
	l := &looks{err: errors.New("down")}
	s := service(t, l, func() time.Time { return now }, part(false, core.Kept{}))
	if _, err := s.Page(t.Context(), i18ntest.Catalog(t).Printer(), "x"); err == nil {
		t.Error("no error while the database is down")
	}
	l.err = nil
	for range 3 {
		render(t, s)
	}
	if l.n != 2 {
		t.Errorf("%d looks, want the failed one and one", l.n)
	}
	l.held, now = true, now.Add(5*time.Minute)
	if !strings.Contains(render(t, s), "the thing") {
		t.Error("new rows not found after five minutes")
	}
}

// TestRows looks into a real database.
func TestRows(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	now := time.Now()
	s := service(t, pool, func() time.Time { return now }, part(false, core.Kept{}))
	if strings.Contains(render(t, s), "the thing") {
		t.Error("listed without a row")
	}
	if _, err := pool.Exec(t.Context(), "INSERT INTO cases (guild_id, number, action, target_id, moderator_id) VALUES (1, 1, 'warn', 2, 3)"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	if !strings.Contains(render(t, s), "the thing") {
		t.Error("not listed with a row")
	}
}

// TestContact: a page only with a contact, which is a link when it is one and text otherwise.
func TestContact(t *testing.T) {
	t.Parallel()
	for contact, want := range map[string]string{
		"":                                 "",
		"Ask the staff <on> the server":    "Contact: Ask the staff &lt;on&gt; the server</p>",
		"privacy@example.org":              `Contact: <a href="mailto:privacy@example.org" rel="noreferrer">privacy@example.org</a></p>`,
		"https://example.org/contact":      `Contact: <a href="https://example.org/contact" rel="noreferrer">https://example.org/contact</a></p>`,
		"discord.gg/abc":                   `Contact: <a href="https://discord.gg/abc" rel="noreferrer">discord.gg/abc</a></p>`,
		"javascript:alert(1)":              "Contact: javascript:alert(1)</p>",
		"https://example.org or the staff": "Contact: https://example.org or the staff</p>",
	} {
		s := privacy.New(privacy.Deps{Shared: core.Fixed(core.Shared{Contact: contact}), DB: &looks{}, Now: time.Now})
		if got := s.Published(); got != (contact != "") {
			t.Errorf("contact %q: published %v", contact, got)
		}
		if page := render(t, s); !strings.Contains(page, want) {
			t.Errorf("contact %q: no %q in %s", contact, want, page)
		}
	}
}

func service(t *testing.T, q interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, now func() time.Time, parts ...privacy.Part,
) *privacy.Service {
	t.Helper()
	return privacy.New(privacy.Deps{Shared: core.Fixed(core.Shared{Contact: "a@example.org"}), DB: q, Now: now, Parts: parts})
}

func render(t *testing.T, s *privacy.Service) string {
	t.Helper()
	page, err := s.Page(t.Context(), i18ntest.Catalog(t).Printer(), "Example")
	if err != nil {
		t.Fatal(err)
	}
	return string(page)
}
