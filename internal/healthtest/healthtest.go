// Package healthtest checks a module's health reports against a golden file, testdata/health.golden
// in the module's package. cmd/kei-kun's tests read those files: every module that reports has one,
// it shows each of the module's queues, and its fixes name settings that exist. Test-only.
package healthtest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
)

// File is the golden file, in the module's package.
const File = "testdata/health.golden"

// The line prefixes cmd/kei-kun's tests look for.
const (
	QueuePrefix = "queue "
	FixPrefix   = "  fix: "
	PartPrefix  = "  part: "
)

// Case is one report and what it shows.
type Case struct {
	Name   string
	Health core.Health
}

// Golden compares the reports with File (GOLDEN_UPDATE=1 writes it), and fails for a label or a
// problem's text that isn't from the catalog.
func Golden(tb testing.TB, cases []Case) {
	tb.Helper()
	var b strings.Builder
	for i := range cases {
		c := &cases[i]
		fmt.Fprintf(&b, "== %s: %s\n%s\n", c.Name, c.Health.Worst(), Text(&c.Health))
		fromCatalog(tb, &c.Health)
	}
	got := []byte(b.String())
	if os.Getenv("GOLDEN_UPDATE") == "1" {
		if err := os.MkdirAll(filepath.Dir(File), 0o750); err != nil {
			tb.Fatal(err)
		}
		if err := os.WriteFile(File, got, 0o600); err != nil {
			tb.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(File)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		tb.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		tb.Errorf("health reports differ from %s (GOLDEN_UPDATE=1 writes it); got:\n%s", File, got)
	}
}

// fromCatalog fails for each label and problem text of h that is empty or renders as English in
// en-XA.
func fromCatalog(tb testing.TB, h *core.Health) {
	tb.Helper()
	p := i18ntest.Pseudo(tb)
	for i := range h.Problems {
		if h.Problems[i].Text.English() == "" {
			tb.Errorf("problem without a text: %+v", h.Problems[i])
		}
		i18ntest.NoEnglish(tb, p.Text(h.Problems[i].Text))
	}
	for i := range h.Groups {
		for _, f := range h.Groups[i].Figures {
			i18ntest.NoEnglish(tb, p.Text(f.Label))
		}
	}
	for i := range h.Queues {
		i18ntest.NoEnglish(tb, p.Text(h.Queues[i].Label))
	}
}

// Text is h in English, a line each: its problems, silent switches, figures (a headline marked *, a
// technical one ~) and queues.
func Text(h *core.Health) string {
	var b strings.Builder
	for i := range h.Problems {
		b.WriteString(Problem(&h.Problems[i]) + "\n")
	}
	for _, s := range h.Silent {
		b.WriteString("silent " + s + "\n")
	}
	for i := range h.Groups {
		g := &h.Groups[i]
		indent := ""
		if g.Title != nil {
			indent = "  "
			fmt.Fprintf(&b, "[%s] %s\n", Value(g.Title), g.State)
		}
		for _, f := range g.Figures {
			mark := ""
			if f.Headline {
				mark = "* "
			}
			if f.Technical {
				mark = "~ "
			}
			fmt.Fprintf(&b, "%s%s%s: %s\n", indent, mark, f.Label.English(), Value(f.Value))
		}
	}
	for i := range h.Queues {
		q := &h.Queues[i]
		fmt.Fprintf(&b, "%s%s: %d of %d, %s, oldest %s, dropped %d (%d protected), failed %d, expired %d\n", QueuePrefix,
			q.Label.English(), q.Waiting, q.Max, q.Bytes, at(q.OldestAt), q.Dropped, q.DroppedProtected, q.Failed, q.Expired)
	}
	return b.String()
}

// Problem is p in English: its state, subject and text, its next try, and its fix and part on a line each.
func Problem(p *core.Problem) string {
	var b strings.Builder
	b.WriteString("! " + p.State.String() + " ")
	if p.Subject != nil {
		b.WriteString(Value(p.Subject) + ": ")
	}
	b.WriteString(p.Text.English())
	if !p.Retry.IsZero() {
		b.WriteString(", retry " + at(p.Retry))
	}
	switch f := p.Fix; {
	case f == nil:
	case f.Invite != "":
		fmt.Fprintf(&b, "\n  invite: %s (join %t)", f.Invite, f.Join)
	default:
		b.WriteString("\n" + FixPrefix + f.Group + "/" + f.Key)
	}
	if p.Part != "" {
		b.WriteString("\n" + PartPrefix + p.Part)
	}
	return b.String()
}

// Value is v in English.
func Value(v core.Value) string {
	switch v := v.(type) {
	case core.Msg:
		return v.English()
	case core.Count:
		return fmt.Sprint(int64(v))
	case core.Ratio:
		return fmt.Sprintf("%d/%d", v.N, v.Of)
	case core.At:
		return at(time.Time(v))
	case core.Link:
		return v.Text.English() + " <" + v.URL + ">"
	case core.ChannelID:
		return fmt.Sprintf("channel %d", v)
	case core.RoleID:
		return fmt.Sprintf("role %d", v)
	case core.UserID:
		return fmt.Sprintf("member %d", v)
	case core.List:
		parts := make([]string, len(v))
		for i := range v {
			parts[i] = Value(v[i])
		}
		return strings.Join(parts, "; ")
	default:
		return fmt.Sprintf("%T", v)
	}
}

func at(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	return t.UTC().Format(time.RFC3339)
}

// Problems is h's problems in English, "subject: text" each, joined by "; "; "" when it has none.
func Problems(h *core.Health) string {
	parts := make([]string, len(h.Problems))
	for i := range h.Problems {
		p := &h.Problems[i]
		parts[i] = p.Text.English()
		if p.Subject != nil {
			parts[i] = Value(p.Subject) + ": " + parts[i]
		}
	}
	return strings.Join(parts, "; ")
}

// Figure is the value, in English, of h's first figure labelled label, "" when it has none.
func Figure(h *core.Health, label string) string {
	for i := range h.Groups {
		for _, f := range h.Groups[i].Figures {
			if f.Label.English() == label {
				return Value(f.Value)
			}
		}
	}
	return ""
}

// queue is a module's queue of side effects (actionq.Queue).
type queue interface {
	Report(ctx context.Context, h *core.Health, label core.Msg)
}

// Queue is q's part of its module's health: its state, its problem's text and next try ("" when
// OK), and its figures.
func Queue(tb testing.TB, q queue) (state core.State, text string, qh core.QueueHealth) {
	tb.Helper()
	var h core.Health
	q.Report(tb.Context(), &h, core.Literal("Queue"))
	if len(h.Queues) != 1 || len(h.Problems) > 1 || len(h.Groups) != 0 {
		tb.Fatalf("report = %+v, want one queue and at most one problem", h)
	}
	if len(h.Problems) == 1 {
		p := &h.Problems[0]
		if p.Subject == nil || Value(p.Subject) != "Queue" {
			tb.Errorf("problem about %v, want the queue", p.Subject)
		}
		text = p.Text.English()
		if !p.Retry.IsZero() {
			text += ", retry " + at(p.Retry)
		}
	}
	return h.Worst(), text, h.Queues[0]
}
