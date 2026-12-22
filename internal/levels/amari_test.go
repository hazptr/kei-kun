package levels

import (
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/disgoorg/snowflake/v2"
)

// The synthetic server and members of the import tests.
const (
	impGuild  = snowflake.ID(1215000000000000010)
	impOther  = snowflake.ID(1215000000000000002)
	impRole   = snowflake.ID(1215000000000000301)
	impRole2  = snowflake.ID(1215000000000000302)
	impRole3  = snowflake.ID(1215000000000000399) // ours alone
	impMember = snowflake.ID(1215000000000000700) // the first; members count up from it
)

// amariRow is one synthetic leaderboard row, written as the export writes it.
type amariRow struct {
	id         snowflake.ID
	exp, level int64
}

// amari is the member impMember+i at exp, at the level Amari's curve gives.
func amari(i int, exp int64) amariRow {
	return amariRow{id: impMember + snowflake.ID(i), exp: exp, level: int64(AmariLevel(exp))}
}

// amariDoc is a synthetic export of guild with rows, complete unless edit changes its
// leaderboard's paging fields (a JSON fragment replacing the default ones).
func amariDoc(guild snowflake.ID, paging string, rows ...amariRow) string {
	var b strings.Builder
	fmt.Fprintf(&b, `{"guild":"%d","guild_name":"Test server","taken_at":"2026-12-22T05:00:00.000Z","source":"x",`, guild)
	fmt.Fprintf(&b, `"rewards":[{"roleID":"%d","level":5},{"roleID":"%d","level":2}],`, impRole, impRole2)
	fmt.Fprintf(&b, `"roles":{"%d":{"id":"%d","name":"Regular","color":"#3498db"},"x":{"name":"junk"}},`, impRole, impRole)
	if paging == "" {
		paging = `"pages_read":1,"pages_available":1,"failed_pages":[],"order_violations":[]`
	}
	fmt.Fprintf(&b, `"leaderboard":{"status":200,"total_count":%d,"per_page":50,%s,"members":[`, len(rows), paging)
	for i, r := range rows {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"id":"%d","username":"user%d","exp":%d,"level":%d,"weeklyExp":3}`, r.id, i, r.exp, r.level)
	}
	b.WriteString(`]},"weekly_leaderboard":{"members":[{"id":"1","exp":1}]}}`)
	return b.String()
}

// readDoc reads doc, which must parse.
func readDoc(t *testing.T, doc string) AmariFile {
	t.Helper()
	f, err := ReadAmari(strings.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// TestAmariCurve: Amari's totals at their boundaries, and AmariLevel against a scan of the curve.
func TestAmariCurve(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		l   int
		cum int64
	}{{0, 0}, {1, 35}, {2, 55}, {3, 115}, {10, 1655}, {48, 44215}} {
		if got := AmariCum(c.l); got != c.cum {
			t.Errorf("AmariCum(%d) = %d, want %d", c.l, got, c.cum)
		}
	}
	for _, c := range []struct {
		exp  int64
		want int
	}{{0, 0}, {34, 0}, {35, 1}, {54, 1}, {55, 2}, {114, 2}, {115, 3}, {1654, 9}, {1655, 10}, {44597, 48}} {
		if got := AmariLevel(c.exp); got != c.want {
			t.Errorf("AmariLevel(%d) = %d, want %d", c.exp, got, c.want)
		}
	}
	for l := 1; l < 5000; l++ {
		if AmariLevel(AmariCum(l)) != l || AmariLevel(AmariCum(l)-1) != l-1 {
			t.Fatalf("level %d: AmariLevel(%d) = %d, AmariLevel(%d) = %d", l, AmariCum(l), AmariLevel(AmariCum(l)),
				AmariCum(l)-1, AmariLevel(AmariCum(l)-1))
		}
	}
	if l := AmariLevel(maxAmariExp); AmariCum(l) > maxAmariExp || AmariCum(l+1) <= maxAmariExp {
		t.Errorf("AmariLevel(max) = %d", l)
	}
}

// TestMapXP: E2 keeps the level and the share of progress, within the level; raw takes the XP;
// both capped.
func TestMapXP(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		mode  string
		level int
		exp   int64
		want  int64
	}{
		{"level 0 start", MapLevels, 0, 0, 0},
		{"level 0 half", MapLevels, 0, 17, 48}, // 17 × 100 / 35
		{"level 0 last", MapLevels, 0, 34, 97},
		{"level 1 start", MapLevels, 1, 35, Cum(1)},
		{"level 1 last", MapLevels, 1, 54, Cum(1) + 19*Need(1)/20},
		{"level 10 start", MapLevels, 10, 1655, Cum(10)},
		{"level 10 half", MapLevels, 10, 1655 + 190, Cum(10) + Need(10)/2},
		{"under the level", MapLevels, 10, 100, Cum(10)},
		{"past the level", MapLevels, 10, 1_000_000, Cum(10) + 379*Need(10)/380},
		{"top level", MapLevels, MaxLevel, AmariCum(MaxLevel), Cum(MaxLevel)},
		{"top level, past the cap", MapLevels, MaxLevel, AmariCum(MaxLevel+1) - 1, MaxXP},
		{"past the top level", MapLevels, MaxLevel + 1, AmariCum(MaxLevel + 1), MaxXP},
		{"raw", MapRaw, 10, 1700, 1700},
		{"raw capped", MapRaw, 99_999, maxAmariExp, MaxXP},
	} {
		if got := MapXP(c.mode, c.level, c.exp); got != c.want {
			t.Errorf("%s: MapXP(%s, %d, %d) = %d, want %d", c.name, c.mode, c.level, c.exp, got, c.want)
		}
	}
	// E2 keeps every level, and the order.
	prev := int64(-1)
	for exp := range int64(20_000) {
		got := MapXP(MapLevels, AmariLevel(exp), exp)
		if Level(got) != AmariLevel(exp) || got < prev {
			t.Fatalf("MapXP at %d exp = %d (level %d, after %d)", exp, got, Level(got), prev)
		}
		prev = got
	}
}

// TestReadAmari: the export's fields; the weekly board, weeklyExp and unknown fields ignored;
// rewards sorted, role names and colours from the roles, a role keyed by a non-ID skipped.
func TestReadAmari(t *testing.T) {
	t.Parallel()
	f := readDoc(t, amariDoc(impGuild, "", amari(0, 120), amari(1, 0)))
	if f.Guild != impGuild || f.GuildName != "Test server" || f.TakenAt != "2026-12-22T05:00:00.000Z" {
		t.Errorf("file = %d %q %q", f.Guild, f.GuildName, f.TakenAt)
	}
	want := []AmariMember{{impMember, "user0", 120, 3}, {impMember + 1, "user1", 0, 0}}
	if !slices.Equal(f.Members, want) {
		t.Errorf("members = %+v", f.Members)
	}
	if !slices.Equal(f.Rewards, []AmariReward{{impRole2, 2}, {impRole, 5}}) {
		t.Errorf("rewards = %+v", f.Rewards)
	}
	if len(f.RoleNames) != 1 || f.RoleNames[impRole] != "Regular" || f.RoleColors[impRole] != 0x3498db {
		t.Errorf("roles = %v %v", f.RoleNames, f.RoleColors)
	}
	if f.Pages != (AmariPages{TotalCount: 2, Read: 1, Available: 1, Members: 2, Recorded: true}) || !f.Pages.Complete() {
		t.Errorf("pages = %+v", f.Pages)
	}
	long := strings.Repeat("é", 150)
	f = readDoc(t, strings.Replace(amariDoc(impGuild, "", amari(0, 1)), `"username":"user0"`, `"username":"`+long+`"`, 1))
	if got := []rune(f.Members[0].Name); len(got) != maxNameRunes {
		t.Errorf("long name cut to %d runes", len(got))
	}
}

// TestReadAmariRefused: what isn't a readable export is ErrAmariFile.
func TestReadAmariRefused(t *testing.T) {
	t.Parallel()
	ok := amariDoc(impGuild, "", amari(0, 100))
	many := make([]amariRow, maxImportRows+1)
	for i := range many {
		many[i] = amari(i, 1)
	}
	for _, c := range []struct{ name, doc string }{
		{"empty", ""},
		{"not JSON", "Amari"},
		{"an array", "[]"},
		{"two objects", ok + ok},
		{"no guild", strings.Replace(ok, `"guild":"1215000000000000010",`, "", 1)},
		{"guild not an ID", strings.Replace(ok, `"guild":"1215000000000000010"`, `"guild":"abc"`, 1)},
		{"guild a number", strings.Replace(ok, `"guild":"1215000000000000010"`, `"guild":1215000000000000010`, 1)},
		{"no leaderboard", `{"guild":"1215000000000000010"}`},
		{"member ID", strings.Replace(ok, `"id":"1215000000000000700"`, `"id":"0"`, 1)},
		{"member ID a number", strings.Replace(ok, `"id":"1215000000000000700"`, `"id":1215000000000000700`, 1)},
		{"no exp", strings.Replace(ok, `"exp":100,`, "", 1)},
		{"no level", strings.Replace(ok, `"level":2,`, "", 1)},
		{"negative exp", strings.Replace(ok, `"exp":100`, `"exp":-1`, 1)},
		{"exp too large", strings.Replace(ok, `"exp":100`, `"exp":1000000000001`, 1)},
		{"fractional exp", strings.Replace(ok, `"exp":100`, `"exp":1.5`, 1)},
		{"negative level", strings.Replace(ok, `"level":2,`, `"level":-1,`, 1)},
		{"listed twice", amariDoc(impGuild, "", amari(0, 100), amari(0, 50))},
		{"reward role", strings.Replace(ok, `{"roleID":"1215000000000000301","level":5}`, `{"roleID":"x","level":5}`, 1)},
		{"reward level", strings.Replace(ok, `{"roleID":"1215000000000000301","level":5}`, `{"roleID":"1215000000000000301","level":0}`, 1)},
		{"too many", amariDoc(impGuild, "", many...)},
		{"too many rewards", strings.Replace(ok, `"rewards":[`, `"rewards":[`+strings.Repeat(`{"roleID":"1215000000000000301","level":1},`, maxAmariRewards), 1)},
		{"too many roles", strings.Replace(ok, `"roles":{`, `"roles":{`+manyRoles(maxAmariRoles), 1)},
		{"failed pages not an array", strings.Replace(ok, `"failed_pages":[]`, `"failed_pages":{}`, 1)},
	} {
		if _, err := ReadAmari(strings.NewReader(c.doc)); !errors.Is(err, ErrAmariFile) {
			t.Errorf("%s: err = %v", c.name, err)
		}
	}
}

// manyRoles is n roles of the file's shape, each followed by a comma.
func manyRoles(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, `"%d":{"name":"r%d","color":"#000000"},`, impRole+snowflake.ID(1000+i), i)
	}
	return b.String()
}

// TestArrayCount: a JSON array's top-level elements, whatever they hold.
func TestArrayCount(t *testing.T) {
	t.Parallel()
	for doc, want := range map[string]int{
		`null`: 0, `[]`: 0, `[ ]`: 0, `[1]`: 1, `[1,2,3]`: 3, `[[1,2],{"a":[3,4]}]`: 2,
		`["a,b","c\",d",{"x":"]"}]`: 3, ` [ {} , [] ] `: 2,
	} {
		var c arrayCount
		if err := json.Unmarshal([]byte(doc), &c); err != nil || int(c) != want {
			t.Errorf("%s: %d, %v; want %d", doc, c, err, want)
		}
	}
	var c arrayCount
	if err := json.Unmarshal([]byte(`{}`), &c); err == nil {
		t.Error("an object counted")
	}
}

// TestReadAmariMemory: a file of mostly failed pages and order violations is counted without
// keeping them: what reading it allocates stays a small multiple of the file. Not parallel: it
// reads the process's allocation count.
func TestReadAmariMemory(t *testing.T) { //nolint:paralleltest // measures allocations
	const n = 2_000_000
	tiny := strings.Repeat("0,", n) + "0"
	doc := amariDoc(impGuild, `"pages_read":1,"pages_available":1,"failed_pages":[`+tiny+`],"order_violations":[`+tiny+`]`, amari(0, 50))
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	f, err := ReadAmari(strings.NewReader(doc))
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatal(err)
	}
	if f.Pages.Failed != n+1 || f.Pages.OrderViolations != n+1 {
		t.Errorf("counted %d failed, %d out of order", f.Pages.Failed, f.Pages.OrderViolations)
	}
	alloc := after.TotalAlloc - before.TotalAlloc
	t.Logf("read %d bytes, allocated %d", len(doc), alloc)
	if alloc > uint64(4*len(doc)) {
		t.Errorf("reading %d bytes allocated %d", len(doc), alloc)
	}
}

// TestPlanImport: each member counted as an insert, a change or unchanged against the XP held;
// the level histogram of Amari, the mapping and now; the top by Amari XP.
func TestPlanImport(t *testing.T) {
	t.Parallel()
	f := readDoc(t, amariDoc(impGuild, "", amari(0, 1655), amari(1, 0), amari(2, 35), amari(3, 40), amari(4, 1655)))
	cur := map[snowflake.ID]int64{
		impMember + 2: Cum(1),    // unchanged
		impMember + 3: 9,         // changed
		impMember + 4: Cum(10),   // unchanged, the same level and XP
		impMember + 9: 1_000_000, // not in the file: not counted
	}
	rows, rep := planImport(&f, impGuild, cur, ImportOptions{DryRun: true})
	if len(rows) != 5 || rep.Rows != 5 || rep.Insert != 1 || rep.Change != 1 || rep.Unchanged != 3 {
		t.Errorf("counts: rows %d, %d insert, %d change, %d unchanged", rep.Rows, rep.Insert, rep.Change, rep.Unchanged)
	}
	if !rep.DryRun || rep.Map != MapLevels || len(rep.Refusals) != 0 || len(rep.Warnings) != 0 || rep.MismatchCount != 0 {
		t.Errorf("report %+v", rep)
	}
	wantLevels := []LevelCount{{0, 1, 1, 3}, {1, 2, 2, 1}, {10, 2, 2, 1}}
	if !slices.Equal(rep.Levels, wantLevels) {
		t.Errorf("levels = %+v, want %+v", rep.Levels, wantLevels)
	}
	top := make([]string, 0, len(rep.Top))
	for _, r := range rep.Top {
		top = append(top, fmt.Sprintf("%d %d→%d L%d", r.User-impMember, r.OldXP, r.NewXP, r.Level))
	}
	want := []string{"0 0→4675 L10", "4 4675→4675 L10", "3 9→138 L1", "2 100→100 L1", "1 0→0 L0"}
	if !slices.Equal(top, want) {
		t.Errorf("top = %q, want %q", top, want)
	}
	if _, raw := planImport(&f, impGuild, cur, ImportOptions{Map: MapRaw}); raw.Map != MapRaw || raw.Top[0].NewXP != 1655 {
		t.Errorf("raw top = %+v", raw.Top[0])
	}
}

// TestPlanImportTop: at most topRows, most Amari XP first, ties by user.
func TestPlanImportTop(t *testing.T) {
	t.Parallel()
	rows := make([]amariRow, 0, 30)
	for i := range 30 {
		rows = append(rows, amari(i, int64(1000-(i/2)*10)))
	}
	f := readDoc(t, amariDoc(impGuild, "", rows...))
	_, rep := planImport(&f, impGuild, nil, ImportOptions{})
	if len(rep.Top) != topRows || rep.Top[0].User != impMember || rep.Top[1].User != impMember+1 || rep.Top[19].User != impMember+19 {
		t.Errorf("top = %+v", rep.Top)
	}
}

// TestPlanImportRefusals: another server's file and a curve mismatch always refuse; an
// incomplete export refuses unless allowed, then warns; mismatches listed up to maxListed.
func TestPlanImportRefusals(t *testing.T) {
	t.Parallel()
	bad := amariRow{id: impMember + 500, exp: 100, level: 7}
	for _, c := range []struct {
		name    string
		doc     string
		o       ImportOptions
		refused []ImportProblem
		warned  []ImportProblem
	}{
		{"complete", amariDoc(impGuild, "", amari(0, 50)), ImportOptions{}, nil, nil},
		{"other server", amariDoc(impOther, "", amari(0, 50)), ImportOptions{}, []ImportProblem{ProblemGuild}, nil},
		{"other server, incomplete allowed", amariDoc(impOther, "", amari(0, 50)), ImportOptions{AllowIncomplete: true}, []ImportProblem{ProblemGuild}, nil},
		{
			"failed page", amariDoc(impGuild, `"pages_read":2,"pages_available":2,"failed_pages":[2],"order_violations":[]`, amari(0, 50)),
			ImportOptions{},
			[]ImportProblem{ProblemIncomplete},
			nil,
		},
		{
			"pages unread", amariDoc(impGuild, `"pages_read":1,"pages_available":2,"failed_pages":[],"order_violations":[]`, amari(0, 50)),
			ImportOptions{},
			[]ImportProblem{ProblemIncomplete},
			nil,
		},
		{
			"order violation", amariDoc(impGuild, `"pages_read":1,"pages_available":1,"failed_pages":[],"order_violations":[{"page":1}]`, amari(0, 50)),
			ImportOptions{},
			[]ImportProblem{ProblemIncomplete},
			nil,
		},
		{
			"no paging record", amariDoc(impGuild, `"pages_available":3`, amari(0, 50)),
			ImportOptions{},
			[]ImportProblem{ProblemIncomplete},
			nil,
		},
		{
			"no total count", strings.Replace(amariDoc(impGuild, "", amari(0, 50)), `"total_count":1,`, "", 1),
			ImportOptions{},
			[]ImportProblem{ProblemIncomplete},
			nil,
		},
		{
			"members short of the total", strings.Replace(amariDoc(impGuild, "", amari(0, 50)), `"total_count":1,`, `"total_count":2,`, 1),
			ImportOptions{},
			[]ImportProblem{ProblemIncomplete},
			nil,
		},
		{
			"incomplete allowed", amariDoc(impGuild, `"pages_read":1,"pages_available":2,"failed_pages":[2],"order_violations":[]`, amari(0, 50)),
			ImportOptions{AllowIncomplete: true},
			nil,
			[]ImportProblem{ProblemIncomplete},
		},
		{"curve", amariDoc(impGuild, "", amari(0, 50), bad), ImportOptions{}, []ImportProblem{ProblemCurve}, nil},
		{
			"everything", amariDoc(impOther, `"pages_read":0,"pages_available":1`, bad),
			ImportOptions{Replace: true},
			[]ImportProblem{ProblemGuild, ProblemIncomplete, ProblemCurve},
			nil,
		},
	} {
		f := readDoc(t, c.doc)
		_, rep := planImport(&f, impGuild, nil, c.o)
		if !slices.Equal(rep.Refusals, append([]ImportProblem{}, c.refused...)) || !slices.Equal(rep.Warnings, append([]ImportProblem{}, c.warned...)) {
			t.Errorf("%s: refused %v, warned %v; want %v, %v", c.name, rep.Refusals, rep.Warnings, c.refused, c.warned)
		}
	}
	f := readDoc(t, amariDoc(impGuild, "", amari(0, 50), bad))
	_, rep := planImport(&f, impGuild, nil, ImportOptions{})
	if rep.MismatchCount != 1 || rep.Mismatches[0] != (Mismatch{User: bad.id, Name: "user1", Exp: 100, Level: 7, Curve: 2}) {
		t.Errorf("mismatches = %d %+v", rep.MismatchCount, rep.Mismatches)
	}
	rows := make([]amariRow, 150)
	for i := range rows {
		rows[i] = amariRow{id: impMember + snowflake.ID(i), exp: 10, level: 1}
	}
	f = readDoc(t, amariDoc(impGuild, "", rows...))
	if _, rep := planImport(&f, impGuild, nil, ImportOptions{}); rep.MismatchCount != 150 || len(rep.Mismatches) != maxListed {
		t.Errorf("listed %d of %d mismatches", len(rep.Mismatches), rep.MismatchCount)
	}
}

// TestRewardMatches: Amari's rewards with our level beside each, then ours Amari lacks.
func TestRewardMatches(t *testing.T) {
	t.Parallel()
	f := readDoc(t, amariDoc(impGuild, "", amari(0, 1)))
	ours := []reward{{role: impRole, level: 6}, {role: impRole3, level: 1}}
	got := rewardMatches(&f, ours)
	want := []RewardMatch{
		{Role: impRole2, Amari: 2},
		{Role: impRole, Name: "Regular", Color: 0x3498db, Amari: 5, Ours: 6},
		{Role: impRole3, Ours: 1},
	}
	if !slices.Equal(got, want) {
		t.Errorf("rewards = %+v, want %+v", got, want)
	}
}
