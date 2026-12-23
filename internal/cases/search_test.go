package cases_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
)

// The search tests' people.
const (
	searchMember = snowflake.ID(1215000000000000101)
	searchOther  = snowflake.ID(1215000000000000102)
	searchMod    = snowflake.ID(1215000000000000103)
	searchOwner  = snowflake.ID(1215000000000000104)
	otherGuild   = snowflake.ID(1215000000000000999)
)

// seedSearch opens ten cases in the test guild, case n opened at day(n-1), day(0) being 20 days
// before the database's now() (so every case is in Active's window), and one
// in another guild, and returns the test guild's:
//
//	1 warn    member  mod    bot       "Spam links"
//	2 timeout member  mod    antispam  "flood"          running
//	3 note    member  owner  bot       "100% sure_thing"
//	4 timeout other   mod    bot       "flood again"    over
//	5 ban     other   owner  dashboard "raid"
//	6 kick    member  mod    audit     (no reason)
//	7 warn    other   mod    bot       "日本語の理由"
//	8 timeout member  owner  bot       "back\slash"     running
//	9 unban   other   owner  bot       "appeal"
//	10 warn   member  mod    bot       "spam again"
func seedSearch(tb testing.TB, e env) ([]cases.Case, func(n int, extra ...time.Duration) *time.Time) {
	tb.Helper()
	var now time.Time
	if err := e.pool.QueryRow(tb.Context(), "SELECT now()").Scan(&now); err != nil {
		tb.Fatal(err)
	}
	day := dayFrom(now.Add(-20 * 24 * time.Hour).Truncate(time.Hour))
	specs := []cases.New{
		{Action: "warn", TargetID: searchMember, ModeratorID: searchMod, Reason: "Spam links"},
		{Action: "timeout", TargetID: searchMember, ModeratorID: searchMod, Reason: "flood", Source: cases.SourceAntispam},
		{Action: "note", TargetID: searchMember, ModeratorID: searchOwner, Reason: "100% sure_thing"},
		{Action: "timeout", TargetID: searchOther, ModeratorID: searchMod, Reason: "flood again"},
		{Action: "ban", TargetID: searchOther, ModeratorID: searchOwner, Reason: "raid", Source: cases.SourceDashboard},
		{Action: "kick", TargetID: searchMember, ModeratorID: searchMod},
		{Action: "warn", TargetID: searchOther, ModeratorID: searchMod, Reason: "日本語の理由"},
		{Action: "timeout", TargetID: searchMember, ModeratorID: searchOwner, Reason: `back\slash`},
		{Action: "unban", TargetID: searchOther, ModeratorID: searchOwner, Reason: "appeal"},
		{Action: "warn", TargetID: searchMember, ModeratorID: searchMod, Reason: "spam again"},
	}
	out := make([]cases.Case, 0, len(specs))
	ctx := tb.Context()
	for i, c := range specs {
		c.GuildID = discordtest.GuildID
		got := e.create(tb, c)
		if _, err := e.pool.Exec(ctx, `UPDATE cases SET created_at = $2 WHERE id = $1`, got.ID, *day(i)); err != nil {
			tb.Fatal(err)
		}
		out = append(out, got)
	}
	// An audit case needs its entry, which Create doesn't take.
	if _, err := e.pool.Exec(ctx, `UPDATE cases SET source = 'audit', audit_entry_id = 42 WHERE id = $1`, out[5].ID); err != nil {
		tb.Fatal(err)
	}
	// Expiries on the database's clock, which Active compares with.
	if _, err := e.pool.Exec(ctx, `UPDATE cases SET expires_at = CASE id
		WHEN $1 THEN now() + interval '1 hour' WHEN $2 THEN now() - interval '1 hour' WHEN $3 THEN now() + interval '1 day' END
		WHERE id IN ($1, $2, $3)`, out[1].ID, out[3].ID, out[7].ID); err != nil {
		tb.Fatal(err)
	}
	e.create(tb, cases.New{GuildID: otherGuild, Action: "warn", TargetID: searchMember, ModeratorID: searchMod, Reason: "spam"})
	return out, day
}

// dayFrom returns day: n days after base, plus extra.
func dayFrom(base time.Time) func(n int, extra ...time.Duration) *time.Time {
	return func(n int, extra ...time.Duration) *time.Time {
		t := base.Add(time.Duration(n) * 24 * time.Hour)
		for _, d := range extra {
			t = t.Add(d)
		}
		return &t
	}
}

func caseNumbers(cs []cases.Case) []int {
	out := make([]int, 0, len(cs))
	for i := range cs {
		out = append(out, cs[i].Number)
	}
	return out
}

func TestSearch(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	_, day := seedSearch(t, e)
	tests := []struct {
		name string
		f    cases.Filter
		want []int
	}{
		{"all", cases.Filter{}, []int{10, 9, 8, 7, 6, 5, 4, 3, 2, 1}},
		{"member", cases.Filter{Targets: []snowflake.ID{searchMember}}, []int{10, 8, 6, 3, 2, 1}},
		{
			"members, one twice",
			cases.Filter{Targets: []snowflake.ID{searchOther, searchMember, searchOther}},
			[]int{10, 9, 8, 7, 6, 5, 4, 3, 2, 1},
		},
		{"moderator", cases.Filter{Moderators: []snowflake.ID{searchOwner}}, []int{9, 8, 5, 3}},
		{"moderators", cases.Filter{Moderators: []snowflake.ID{searchOwner, searchMod}}, []int{10, 9, 8, 7, 6, 5, 4, 3, 2, 1}},
		{"action", cases.Filter{Actions: []string{"warn"}}, []int{10, 7, 1}},
		{"actions", cases.Filter{Actions: []string{"warn", "ban", "warn"}}, []int{10, 7, 5, 1}},
		{"source", cases.Filter{Sources: []string{cases.SourceAntispam}}, []int{2}},
		{"sources", cases.Filter{Sources: []string{cases.SourceAudit, cases.SourceDashboard}}, []int{6, 5}},
		{"active", cases.Filter{Active: true}, []int{8, 2}},
		{"active timeouts", cases.Filter{Active: true, Actions: []string{"timeout", "warn"}}, []int{8, 2}},
		{"active, no timeouts", cases.Filter{Active: true, Actions: []string{"warn"}}, []int{}},
		{"active member", cases.Filter{Active: true, Targets: []snowflake.ID{searchOther}}, []int{}},
		{"from", cases.Filter{From: day(7)}, []int{10, 9, 8}},
		{"to", cases.Filter{To: day(2)}, []int{2, 1}},
		{"range", cases.Filter{From: day(2), To: day(5)}, []int{5, 4, 3}},
		{"range between cases", cases.Filter{From: day(2, time.Hour), To: day(3, -time.Hour)}, []int{}},
		{"range after the last", cases.Filter{From: day(20)}, []int{}},
		{"range before the first", cases.Filter{To: day(-1)}, []int{}},
		{"text", cases.Filter{Text: "spam"}, []int{10, 1}},
		{"text, case", cases.Filter{Text: "FLOOD"}, []int{4, 2}},
		{"text with %", cases.Filter{Text: "100% sure"}, []int{3}},
		{"text, % literal", cases.Filter{Text: "%", Targets: []snowflake.ID{searchMember}}, []int{3}},
		{"text, _ literal", cases.Filter{Text: "sure_thing"}, []int{3}},
		{"text, _ not a wildcard", cases.Filter{Text: "Spam_links"}, []int{}},
		{"text with backslash", cases.Filter{Text: `back\sla`}, []int{8}},
		{"text, CJK", cases.Filter{Text: "日本語"}, []int{7}},
		{"short text with a member", cases.Filter{Text: "ag", Targets: []snowflake.ID{searchOther}}, []int{4}},
		{"no run of three, with a member", cases.Filter{Text: "m a", Targets: []snowflake.ID{searchMember}}, []int{10}},
		{"punctuation with a member", cases.Filter{Text: "---", Targets: []snowflake.ID{searchMember}}, []int{}},
		{"short CJK with a range", cases.Filter{Text: "理由", From: day(0), To: day(90)}, []int{7}},
		{"text with a moderator", cases.Filter{Text: "again", Moderators: []snowflake.ID{searchMod}}, []int{10, 4}},
		{"text with a range", cases.Filter{Text: "spam", From: day(5), To: day(30)}, []int{10}},
		{"text with an action", cases.Filter{Text: "flood", Actions: []string{"timeout"}, Sources: []string{cases.SourceBot}}, []int{4}},
		{"member and moderator", cases.Filter{Targets: []snowflake.ID{searchMember}, Moderators: []snowflake.ID{searchOwner}}, []int{8, 3}},
		{"member, action, range", cases.Filter{
			Targets: []snowflake.ID{searchMember}, Actions: []string{"timeout", "warn"}, From: day(1), To: day(9),
		}, []int{8, 2}},
		{"moderator and action", cases.Filter{Moderators: []snowflake.ID{searchMod}, Actions: []string{"timeout"}}, []int{4, 2}},
		{"action and source", cases.Filter{Actions: []string{"timeout"}, Sources: []string{cases.SourceBot}}, []int{8, 4}},
		{"before", cases.Filter{Before: 4}, []int{3, 2, 1}},
		{"before the first", cases.Filter{Before: 1}, []int{}},
		{"before past the last", cases.Filter{Before: 1 << 40}, []int{10, 9, 8, 7, 6, 5, 4, 3, 2, 1}},
		{"before with a range", cases.Filter{Before: 4, From: day(2), To: day(5)}, []int{3}},
		{"limit", cases.Filter{Limit: 3}, []int{10, 9, 8}},
		{"limit, member", cases.Filter{Limit: 2, Targets: []snowflake.ID{searchMember, searchOther}}, []int{10, 9}},
		{"limit, actions", cases.Filter{Limit: 2, Actions: []string{"warn", "timeout"}}, []int{10, 8}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if tt.f.Limit == 0 {
				tt.f.Limit = cases.MaxSearchLimit
			}
			got, err := e.svc.Search(t.Context(), e.pool, discordtest.GuildID, tt.f)
			if err != nil {
				t.Fatal(err)
			}
			if got == nil || !slices.Equal(caseNumbers(got), tt.want) {
				t.Errorf("numbers %v, want %v", caseNumbers(got), tt.want)
			}
		})
	}
}

func TestSearchCases(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	seeded, _ := seedSearch(t, e)
	got, err := e.svc.Search(t.Context(), e.pool, discordtest.GuildID, cases.Filter{Limit: cases.MaxSearchLimit})
	if err != nil {
		t.Fatal(err)
	}
	// Every column, as Get reads it.
	for i, c := range got {
		want, _, getErr := e.svc.Get(t.Context(), e.pool, discordtest.GuildID, c.Number)
		if getErr != nil {
			t.Fatal(getErr)
		}
		if !casesEqual(c, want) {
			t.Errorf("case %d: %+v, want %+v", c.Number, c, want)
		}
		if seeded[len(seeded)-1-i].ID != c.ID {
			t.Errorf("row %d is case id %d, want %d", i, c.ID, seeded[len(seeded)-1-i].ID)
		}
	}
	// The other guild's case is its own.
	other, err := e.svc.Search(t.Context(), e.pool, otherGuild, cases.Filter{Limit: 10, Text: "spam"})
	if err != nil || len(other) != 1 || other[0].GuildID != otherGuild {
		t.Errorf("other guild: %+v %v", other, err)
	}
}

// casesEqual compares two cases through what Search and Get both read.
func casesEqual(a, b cases.Case) bool {
	return a.ID == b.ID && a.Number == b.Number && a.Action == b.Action && a.TargetID == b.TargetID &&
		a.ModeratorID == b.ModeratorID && a.Reason == b.Reason && a.Source == b.Source && a.CreatedAt.Equal(b.CreatedAt) &&
		(a.ExpiresAt == nil) == (b.ExpiresAt == nil) && a.AuditEntryID == b.AuditEntryID && a.DM == b.DM &&
		a.Active == b.Active
}

func TestSearchPages(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	_, day := seedSearch(t, e)
	for _, f := range []cases.Filter{
		{},
		{Targets: []snowflake.ID{searchMember, searchOther}},
		{Moderators: []snowflake.ID{searchMod}},
		{Actions: []string{"warn", "timeout"}},
		{Text: "ag", Targets: []snowflake.ID{searchMember, searchOther}},
		{From: day(1), To: day(8)},
		{Text: "pam"},
	} {
		all := f
		all.Limit = cases.MaxSearchLimit
		want, err := e.svc.Search(t.Context(), e.pool, discordtest.GuildID, all)
		if err != nil {
			t.Fatal(err)
		}
		var got []int
		f.Limit = 2
		for range 20 {
			page, err := e.svc.Search(t.Context(), e.pool, discordtest.GuildID, f)
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, caseNumbers(page)...)
			if len(page) < f.Limit {
				break
			}
			f.Before = page[len(page)-1].Number
		}
		if !slices.Equal(got, caseNumbers(want)) {
			t.Errorf("%+v: pages %v, want %v", f, got, caseNumbers(want))
		}
	}
}

func TestSearchRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	day := dayFrom(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC))
	tests := []struct {
		name string
		f    cases.Filter
		is   error // nil: any error
	}{
		{"no limit", cases.Filter{Limit: 0}, nil},
		{"limit too high", cases.Filter{Limit: cases.MaxSearchLimit + 1}, nil},
		{"negative cursor", cases.Filter{Limit: 1, Before: -1}, nil},
		{"unknown action", cases.Filter{Limit: 1, Actions: []string{"mute"}}, cases.ErrUnknownAction},
		{"unknown source", cases.Filter{Limit: 1, Sources: []string{"cli"}}, cases.ErrUnknownSource},
		{"text too long", cases.Filter{Limit: 1, Text: strings.Repeat("あ", cases.MaxText+1)}, nil},
		{"short text alone", cases.Filter{Limit: 1, Text: "ab"}, cases.ErrTextShort},
		{"short text, moderator", cases.Filter{Limit: 1, Text: "a", Moderators: []snowflake.ID{searchMod}}, cases.ErrTextShort},
		{"short text, open range", cases.Filter{Limit: 1, Text: "ab", From: day(0)}, cases.ErrTextShort},
		{"short text, range over 90 days", cases.Filter{Limit: 1, Text: "理由", From: day(0), To: day(91)}, cases.ErrTextShort},
		{"punctuation only", cases.Filter{Limit: 1, Text: "---"}, cases.ErrTextShort},
		{"no run of three", cases.Filter{Limit: 1, Text: "a b"}, cases.ErrTextShort},
		{"no run of three, longer", cases.Filter{Limit: 1, Text: "ab-cd ef gh"}, cases.ErrTextShort},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := e.svc.Search(t.Context(), e.pool, discordtest.GuildID, tt.f)
			if err == nil || (tt.is != nil && !errors.Is(err, tt.is)) || got != nil {
				t.Errorf("%v %v, want %v", got, err, tt.is)
			}
		})
	}
}

// TestSearchReadOnly: Search runs inside db.Read, as the dashboard calls it.
func TestSearchReadOnly(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	_, day := seedSearch(t, e)
	var got []cases.Case
	err := db.Read(t.Context(), e.pool, func(q db.DBTX) error {
		var err error
		got, err = e.svc.Search(t.Context(), q, discordtest.GuildID, cases.Filter{
			Limit: 5, Text: "spam", From: day(0), To: day(10), Targets: []snowflake.ID{searchMember},
		})
		return err
	})
	if err != nil || !slices.Equal(caseNumbers(got), []int{10, 1}) {
		t.Errorf("%v %v", caseNumbers(got), err)
	}
}

func TestSourceDashboard(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	c := e.create(t, cases.New{
		GuildID: discordtest.GuildID, Action: "untimeout", TargetID: searchMember, ModeratorID: searchMod,
		Source: cases.SourceDashboard,
	})
	if c.Source != cases.SourceDashboard {
		t.Errorf("source %q", c.Source)
	}
	if !slices.Contains(cases.Sources(), cases.SourceDashboard) {
		t.Errorf("Sources() %v", cases.Sources())
	}
	// Strikes count only anti-spam's cases.
	n, err := e.svc.CountRecent(t.Context(), e.pool, discordtest.GuildID, searchMember, cases.SourceAntispam, time.Hour)
	if err != nil || n != 0 {
		t.Errorf("anti-spam count %d %v", n, err)
	}
	n, err = e.svc.CountRecent(t.Context(), e.pool, discordtest.GuildID, searchMember, cases.SourceDashboard, time.Hour)
	if err != nil || n != 1 {
		t.Errorf("dashboard count %d %v", n, err)
	}
	// The CHECK still refuses anything else.
	if _, err := e.pool.Exec(t.Context(), `UPDATE cases SET source = 'cli' WHERE id = $1`, c.ID); err == nil {
		t.Error("source cli accepted")
	}
}

// openedAt sets case id's opening time to now() - ago and, when expires is set, its expiry to
// now() + *expires.
func openedAt(tb testing.TB, e env, id int64, ago time.Duration, expires *time.Duration) {
	tb.Helper()
	var exp *int64
	if expires != nil {
		us := expires.Microseconds()
		exp = &us
	}
	if _, err := e.pool.Exec(tb.Context(), `UPDATE cases SET created_at = now() - $2::bigint * interval '1 microsecond',
		expires_at = CASE WHEN $3::bigint IS NULL THEN expires_at ELSE now() + $3::bigint * interval '1 microsecond' END
		WHERE id = $1`, id, ago.Microseconds(), exp); err != nil {
		tb.Fatal(err)
	}
}

// TestSearchActiveWindow: Active looks only at cases opened within ActiveWindow; with none there,
// nothing is running.
func TestSearchActiveWindow(t *testing.T) {
	t.Parallel()
	ahead := time.Hour
	timeout := cases.New{GuildID: discordtest.GuildID, Action: "timeout", TargetID: searchMember, ModeratorID: searchMod}
	old := newEnv(t)
	c := old.create(t, timeout)
	openedAt(t, old, c.ID, cases.ActiveWindow+24*time.Hour, &ahead) // past the window, still "running"
	got, err := old.svc.Search(t.Context(), old.pool, discordtest.GuildID, cases.Filter{Limit: 10, Active: true})
	if err != nil || len(got) != 0 {
		t.Errorf("no case in the window: %v %v", caseNumbers(got), err)
	}
	e := newEnv(t)
	for i, ago := range []time.Duration{cases.ActiveWindow + 24*time.Hour, 48 * time.Hour, 24 * time.Hour} {
		n := timeout
		if i == 2 {
			n.Action = "warn"
		}
		c := e.create(t, n)
		openedAt(t, e, c.ID, ago, &ahead)
	}
	for _, f := range []cases.Filter{
		{Limit: 10, Active: true},
		{Limit: 10, Active: true, Targets: []snowflake.ID{searchMember}},
		{Limit: 10, Active: true, Moderators: []snowflake.ID{searchMod}},
		{Limit: 10, Active: true, Text: "", Sources: []string{cases.SourceBot}},
	} {
		got, err := e.svc.Search(t.Context(), e.pool, discordtest.GuildID, f)
		if err != nil || !slices.Equal(caseNumbers(got), []int{2}) {
			t.Errorf("%+v: %v %v, want [2]", f, caseNumbers(got), err)
		}
	}
}

// TestSearchRangeExact: a case whose opening time is out of step with its number, inside the
// range's number bounds, isn't returned for a range it wasn't opened in.
func TestSearchRangeExact(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for _, ago := range []time.Duration{9 * 24 * time.Hour, 24 * time.Hour, 8 * 24 * time.Hour} {
		c := e.create(t, cases.New{GuildID: discordtest.GuildID, Action: "warn", TargetID: searchMember, ModeratorID: searchMod, Reason: "spam"})
		openedAt(t, e, c.ID, ago, nil)
	}
	var now time.Time
	if err := e.pool.QueryRow(t.Context(), "SELECT now()").Scan(&now); err != nil {
		t.Fatal(err)
	}
	from, to := now.Add(-10*24*time.Hour), now.Add(-7*24*time.Hour)
	for _, f := range []cases.Filter{
		{Limit: 10, From: &from, To: &to},
		{Limit: 10, From: &from, To: &to, Text: "spam"},
		{Limit: 10, From: &from, To: &to, Targets: []snowflake.ID{searchMember}},
	} {
		got, err := e.svc.Search(t.Context(), e.pool, discordtest.GuildID, f)
		if err != nil || !slices.Equal(caseNumbers(got), []int{3, 1}) {
			t.Errorf("%+v: %v %v, want [3 1]", f, caseNumbers(got), err)
		}
	}
}

// TestTimeoutsEnding: each member's timeout case with the end asked for, a newer case with another end
// or none aside; a member without one is left out.
func TestTimeoutsEnding(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	all, _ := seedSearch(t, e)
	end := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	timeout := func(guild, target snowflake.ID, end time.Time) int {
		return e.create(t, cases.New{GuildID: guild, Action: "timeout", TargetID: target, ModeratorID: searchMod, ExpiresAt: &end}).Number
	}
	timeout(discordtest.GuildID, searchMember, end)
	want := timeout(discordtest.GuildID, searchMember, end.Add(400*time.Millisecond))
	timeout(discordtest.GuildID, searchMember, end.Add(-time.Hour)) // recorded late
	timeout(discordtest.GuildID, searchOther, end.Add(2*time.Second))
	timeout(otherGuild, searchMod, end)
	got, err := e.svc.TimeoutsEnding(t.Context(), e.pool, discordtest.GuildID,
		map[snowflake.ID]time.Time{searchMember: end, searchOther: end, searchMod: end})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[searchMember].Number != want {
		t.Errorf("%+v, want case %d", got, want)
	}
	byID, err := e.svc.ByIDs(t.Context(), e.pool, []int64{all[0].ID, all[2].ID, 1 << 40})
	if err != nil {
		t.Fatal(err)
	}
	if len(byID) != 2 || byID[all[0].ID].Number != 1 || byID[all[2].ID].Reason != "100% sure_thing" {
		t.Errorf("%+v, want cases 1 and 3", byID)
	}
}
