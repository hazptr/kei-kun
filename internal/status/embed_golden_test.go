package status

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
)

func row(label string, mode core.Mode, h core.Health) core.ModuleHealth {
	return core.ModuleHealth{Module: strings.ToLower(label), Label: core.Literal(label), Mode: mode, State: h.Worst(), Health: h}
}

func headline(label string, v core.Value) []core.Group {
	return []core.Group{{Figures: []core.Figure{
		{Label: core.Literal(label), Value: v, Headline: true},
		{Label: core.Literal("Not shown"), Value: core.Count(1)},
	}}}
}

// wellRows are a report without a problem: features in each mode, with silent switches and every kind of
// headline, and services.
func wellRows() []core.ModuleHealth {
	at := started().Add(time.Hour)
	features := []core.Value{
		core.Count(12345),
		core.Ratio{N: 12, Of: 50},
		core.At(at),
		core.At{},
		core.Literal("~12 *x*"),
		core.Link{Text: core.Literal("Posted [1]"), URL: "https://discord.com/channels/1/2"},
		core.ChannelID(5),
		core.RoleID(6), core.UserID(7),
		core.List{core.UserID(7), core.Literal("a"), core.MsgHealthMore(2)},
	}
	rows := []core.ModuleHealth{row("Binding", "", core.Health{}), row("Log posts", "", core.Health{Groups: headline("Sent", core.Count(3))})}
	for i, v := range features {
		rows = append(rows, row(fmt.Sprintf("F%d", i), core.ModeOn, core.Health{Groups: headline("Value", v)}))
	}
	return append(rows,
		row("Tags", core.ModeShadow, core.Health{Silent: []string{"github.hints", "tags.x"}, Groups: headline("Tags", core.Count(47))}),
		row("Levels", core.ModeOff, core.Health{}), row("Emoji", core.ModeOff, core.Health{}), row("Commands", "", core.Health{}))
}

// problemRows are a report with each kind of problem in a service and features, a Down one after
// Degraded ones.
func problemRows() []core.ModuleHealth {
	at := started().Add(time.Hour)
	return []core.ModuleHealth{
		row("Permissions", "", core.Health{Problems: []core.Problem{
			{State: core.StateDegraded, Text: core.Literal("Missing: Kick Members"), Fix: &core.Fix{Invite: "https://discord.com/oauth2/authorize?x=1"}},
			{State: core.StateDegraded, Text: core.Literal("Not in the server"), Fix: &core.Fix{Invite: "https://discord.com/oauth2/authorize?x=1", Join: true}},
		}}),
		row("Levels", core.ModeOn, core.Health{Problems: []core.Problem{
			{State: core.StateDegraded, Subject: core.ChannelID(5), Text: core.MsgHealthMissingPermissions(), Retry: at},
			{State: core.StateDegraded, Subject: core.Literal("@everyone <@1> *x*"), Text: core.Literal("# a_b\n- https://x.example"), Fix: core.FixSetting("levels", "rewards")},
		}}),
		row("Mod log", core.ModeShadow, core.Health{Problems: []core.Problem{{State: core.StateDown, Text: core.Literal("Cache unreadable")}}}),
		row("Status", "", core.Health{}),
	}
}

// longRows are 25 modules with a dozen problems each, every text at its longest, each character one that
// escaping doubles.
func longRows() []core.ModuleHealth {
	long := core.Literal(strings.Repeat("*", 1000))
	rows := make([]core.ModuleHealth, 25)
	for i := range rows {
		var h core.Health
		for range 12 {
			h.Add(core.Problem{
				State: core.StateDegraded, Subject: long, Text: long, Retry: started(),
				Fix: &core.Fix{Invite: "https://discord.com/oauth2/authorize?" + strings.Repeat("x", 200)},
			})
		}
		h.Groups = headline(strings.Repeat("_", 1000), core.NewList([]core.Value{long, long}))
		rows[i] = row(fmt.Sprintf("M%d%s", i, strings.Repeat("x", 1000)), core.ModeOn, h)
	}
	return rows
}

// render is e as the goldens hold it.
func render(e discord.Embed) string {
	var b strings.Builder
	fmt.Fprintf(&b, "title: %s\ncolour: %#x\n", e.Title, e.Color)
	for _, f := range e.Fields {
		fmt.Fprintf(&b, "\n[%s] inline %v\n%s\n", f.Name, f.Inline != nil && *f.Inline, f.Value)
	}
	if e.Footer != nil {
		fmt.Fprintf(&b, "\nfooter: %s\n", e.Footer.Text)
	}
	return b.String()
}

// TestEmbedGolden: the /status embed in English, all well, with problems and with 25 modules failing at
// the longest texts, and the gateway ping at each unit's boundaries, against testdata/*.golden
// (GOLDEN_UPDATE=1 rewrites them).
func TestEmbedGolden(t *testing.T) {
	t.Parallel()
	en := i18ntest.Catalog(t).Printer()
	for name, rows := range map[string][]core.ModuleHealth{"well": wellRows(), "problems": problemRows(), "long": longRows()} {
		e := Embed(en, "v1.2", started(), 42*time.Millisecond+400*time.Microsecond, rows, testSilent)
		withinLimits(t, name, e)
		golden(t, filepath.Join("testdata", name+".golden"), render(e))
	}
	var b strings.Builder
	for _, ping := range []time.Duration{
		0, 400 * time.Microsecond, 999 * time.Millisecond, 999*time.Millisecond + 600*time.Microsecond,
		1500 * time.Millisecond, 59 * time.Second, 90 * time.Minute, 23*time.Hour + 59*time.Minute + 59*time.Second,
		25 * time.Hour,
	} {
		f := Embed(en, "v1.2", started(), ping, nil, nil).Fields[1]
		fmt.Fprintf(&b, "ping %s: %q = %q\n", ping, f.Name, f.Value)
	}
	golden(t, filepath.Join("testdata", "ping.golden"), b.String())
}

// TestEmbedManyProblems: at most maxProblems modules get a field, the rest are counted; the figures of
// a module with problems stay in Features.
func TestEmbedManyProblems(t *testing.T) {
	t.Parallel()
	rows := make([]core.ModuleHealth, 25)
	for i := range rows {
		rows[i] = row(fmt.Sprintf("M%d", i), core.ModeOn, core.Health{Problems: []core.Problem{{State: core.StateDown, Text: core.Literal("x")}}})
	}
	e := Embed(i18ntest.Catalog(t).Printer(), "v", started(), 0, rows, nil)
	withinLimits(t, "short", e)
	if n := len(e.Fields); n != 2+maxProblems+1 || e.Footer == nil || e.Footer.Text != "and 10 more modules" {
		t.Errorf("%d fields, footer %+v", n, e.Footer)
	}
	if v := e.Fields[len(e.Fields)-1].Value; strings.Count(v, "\n") != 24 {
		t.Errorf("features %q, want all 25", v)
	}
}

// withinLimits checks e against Discord's limits, in UTF-16 units.
func withinLimits(t *testing.T, name string, e discord.Embed) {
	t.Helper()
	n := discordfmt.Units(e.Title)
	if e.Footer != nil {
		n += discordfmt.Units(e.Footer.Text)
	}
	for _, f := range e.Fields {
		if v := discordfmt.Units(f.Value); v == 0 || v > 1024 || discordfmt.Units(f.Name) > 256 {
			t.Errorf("%s: field %q of %d units", name, f.Name, v)
		}
		n += discordfmt.Units(f.Name) + discordfmt.Units(f.Value)
	}
	if n > 6000 || len(e.Fields) > 25 {
		t.Errorf("%s: %d units in %d fields", name, n, len(e.Fields))
	}
}

// TestEmbedPseudo: the embed's own text comes from the catalog in en-XA; the report's here is
// numbers and catalog messages.
func TestEmbedPseudo(t *testing.T) {
	t.Parallel()
	bad := row("1", core.ModeShadow, core.Health{
		Problems: []core.Problem{
			{State: core.StateDegraded, Text: core.MsgHealthNoStatus(), Fix: &core.Fix{Invite: "x"}},
			{State: core.StateDown, Subject: core.MsgHealthNever(), Text: core.MsgHealthNoStatus(), Fix: &core.Fix{Invite: "x", Join: true}},
		},
		Groups: []core.Group{{Figures: []core.Figure{{Label: core.MsgHealthNever(), Value: core.At{}, Headline: true}}}},
	})
	rows := append(slices.Repeat([]core.ModuleHealth{bad}, maxProblems+1),
		row("2", "", core.Health{}), row("3", core.ModeOff, core.Health{}))
	for i := range rows {
		rows[i].Label = core.MsgHealthNever() // any catalog message
	}
	e := Embed(i18ntest.Pseudo(t), "v1.2", started(), 90*time.Minute, rows, testSilent)
	if e.Footer == nil {
		t.Fatal("no footer")
	}
	texts := []string{e.Title, e.Footer.Text}
	for i, f := range e.Fields {
		texts = append(texts, f.Name)
		if i > 0 { // the first is a timestamp
			texts = append(texts, strings.NewReplacer("[", "", "](x)", "", "**", "").Replace(f.Value))
		}
	}
	i18ntest.NoEnglish(t, texts...)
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
