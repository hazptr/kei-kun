package cases_test

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// The scale test's seeded cases (ADR 0013 §15.4): the bound server's 250,000 cases, about two
// and a quarter years at 300 a day, after 50,000 of a server the deployment was bound to before.
const (
	scaleCases     = 250_000
	scaleFormer    = 50_000
	scaleGuild     = 7
	scaleOldGuild  = 6
	scaleMembers   = 60_000 // about four cases each
	scaleMods      = 20     // staff, each with about 5,000 cases
	scaleBot       = 9_000  // the bot: the moderator of anti-spam's cases
	scaleStep      = 288 * time.Second
	scaleRareEvery = 5_000 // one case in this many has the rare word in its reason
	scaleAuditBase = 1 << 40
	scaleLimit     = 51 // a page and the case that tells whether another follows
	// Timeouts last 10 minutes to 28 days (Discord's longest), spread over the cases.
	scaleMaxTimeout = 28 * 24 * time.Hour
)

// scaleWords are the reasons' words: common moderation words, a few CJK ones.
func scaleWords() []string {
	return []string{
		"spam", "links", "flood", "raid", "scam", "nitro", "phishing", "advert", "invite", "slur", "harassment",
		"off-topic", "nsfw", "alt", "account", "appeal", "repeat", "warned", "before", "again", "mass", "mention",
		"ping", "caps", "emoji", "honeypot", "message", "channel", "rule", "broken", "toxic", "language", "trolling",
		"ban", "evasion", "bot", "selfbot", "crypto", "giveaway", "fake", "dm", "ads", "server", "promotion",
		"スパム", "荒らし", "宣伝", "违规", "广告", "링크", "도배",
	}
}

// scaleCase is seeded case i (0 to scaleCases-1) of the bound server: its number is i+1.
type scaleCase struct {
	action, source, reason string
	target, moderator      int64
	created                time.Time
	expires                *time.Time
	auditEntry             *int64
}

// scaleCaseAt builds case i, the newest (i = scaleCases-1) opened a minute before newest.
func scaleCaseAt(i int, newest time.Time) scaleCase {
	c := scaleCase{
		target:  int64(1_000_000 + (i*7919)%scaleMembers),
		created: newest.Add(-time.Minute - time.Duration(scaleCases-1-i)*scaleStep),
		source:  "bot",
	}
	switch {
	case i%5 < 3: // anti-spam: three cases in five
		c.source, c.moderator = "antispam", scaleBot
		c.action = []string{"timeout", "timeout", "ban", "softban"}[i%4]
	default:
		c.moderator = int64(100 + i%scaleMods)
		c.action = []string{"warn", "note", "timeout", "untimeout", "kick", "ban", "unban"}[i%7]
		switch i % 50 {
		case 3:
			c.source = "audit"
			e := int64(scaleAuditBase + i)
			c.auditEntry = &e
		case 4:
			c.source = "dashboard"
		}
	}
	if c.action == "timeout" {
		d := 10*time.Minute + time.Duration(i*104729)%(scaleMaxTimeout/time.Second-600)*time.Second
		exp := c.created.Add(d)
		c.expires = &exp
	}
	if i%10 != 9 { // one case in ten has no reason
		words := scaleWords()
		var b strings.Builder
		for w := range 4 + i%17 {
			if w > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(words[(i*31+w*w*17+w)%len(words)])
		}
		if i%scaleRareEvery == 7 {
			b.WriteString(" zyxwvut")
		}
		c.reason = b.String()
	}
	return c
}

// TestScaleCaseSearch checks the case search's plans on the seeded cases (ADR 0013 §15.4): the
// newest page, a member's, a moderator's, an action's, the running timeouts, a date range (its
// number bounds and the page), a rare and a common text, a short text with a member, a text with a
// date range, and a page 200 pages deep. Each reads through its index, never the whole table, at
// most the page or the rows its filter bounds, in the plan for its values and in the generic plan
// a reused statement may get. Every case's rows read are logged.
func TestScaleCaseSearch(t *testing.T) {
	testdb.Scale(t)
	t.Parallel()
	pool := testdb.Pool(t)
	var newest time.Time
	if err := pool.QueryRow(t.Context(), "SELECT now()").Scan(&newest); err != nil {
		t.Fatal(err)
	}
	cols := []string{
		"guild_id", "number", "action", "target_id", "moderator_id", "reason", "source", "created_at",
		"expires_at", "audit_entry_id",
	}
	testdb.Seed(t, pool, "cases", cols, scaleFormer+scaleCases, func(i int) []any {
		if i < scaleFormer { // the former server's, older than all of the bound server's
			c := scaleCaseAt(i, newest.Add(-3*365*24*time.Hour))
			if c.auditEntry != nil { // audit entries are unique across servers
				e := *c.auditEntry + scaleAuditBase
				c.auditEntry = &e
			}
			return []any{
				int64(scaleOldGuild), int32(i + 1), c.action, c.target, c.moderator, nullable(c.reason),
				c.source, c.created, c.expires, c.auditEntry,
			}
		}
		n := i - scaleFormer
		c := scaleCaseAt(n, newest)
		return []any{
			int64(scaleGuild), int32(n + 1), c.action, c.target, c.moderator, nullable(c.reason),
			c.source, c.created, c.expires, c.auditEntry,
		}
	})
	// The trigram index's pending entries go into the index proper, as autovacuum does over time.
	if _, err := pool.Exec(t.Context(), "VACUUM ANALYZE cases"); err != nil {
		t.Fatal(err)
	}
	for _, tt := range scaleQueries(t, newest) {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			// Inside db.Read, as production runs them: each planned for its values.
			if err := db.Read(t.Context(), pool, func(q db.DBTX) error {
				checkScalePlan(t, testdb.Explain(t, q, tt.query, tt.args...), tt)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// scaleQuery is one query of TestScaleCaseSearch and its bounds.
type scaleQuery struct {
	name, query string
	args        []any
	indexes     []string // one of them is used
	maxRead     int      // rows read from cases at most
	maxBuffers  int64    // 0: unbounded (the rows read bound it)
}

// checkScalePlan fails t unless p uses one of tt's indexes, scans no table and stays in tt's
// bounds; it logs the counts and the plan.
func checkScalePlan(t *testing.T, p testdb.Plan, tt scaleQuery) {
	t.Helper()
	read := p.RowsRead("cases")
	used := ""
	for _, ix := range tt.indexes {
		if p.UsesIndex(ix) {
			used = ix
			break
		}
	}
	t.Logf("%s: %s, rows read %d (bound %d), buffers %d\n%s", tt.name, used, read, tt.maxRead, p.Buffers(),
		planTree(p.Root, ""))
	if seq := p.SeqScans("cases"); seq != 0 || used == "" || read > int64(tt.maxRead) ||
		(tt.maxBuffers > 0 && p.Buffers() > tt.maxBuffers) {
		t.Errorf("seq scans %d, index of %v: %q, rows read %d (at most %d), buffers %d (at most %d)\n%s",
			seq, tt.indexes, used, read, tt.maxRead, p.Buffers(), tt.maxBuffers, p.JSON)
	}
}

// scaleFilter is a search's parameters, as Search would pass them once the number bounds are known.
type scaleFilter struct {
	targets, mods    []int64
	actions, sources []string
	active           bool
	pattern          *string
	before, after    int32 // 0: none
}

// args are f's arguments for query kind, in the generated SQL's order.
func (f scaleFilter) args(kind string) []any {
	before, after := f.before, f.after
	if before == 0 {
		before = 1<<31 - 1
	}
	if after == 0 {
		after = 1
	}
	g, none := int64(scaleGuild), (*time.Time)(nil)
	switch kind {
	case "target":
		return []any{f.targets, g, before, after, f.mods, f.actions, f.sources, f.active, none, none, f.pattern, scaleLimit}
	case "moderator":
		return []any{f.mods, g, before, after, f.actions, f.sources, f.active, none, none, f.pattern, scaleLimit}
	case "action":
		return []any{f.actions, g, before, after, f.sources, f.active, none, none, f.pattern, scaleLimit}
	case "text":
		return []any{g, *f.pattern, before, after, f.mods, f.actions, f.sources, f.active, none, none, scaleLimit}
	default:
		return []any{g, before, after, f.mods, f.actions, f.sources, f.active, none, none, f.pattern, scaleLimit}
	}
}

// scaleCounts are what the bounds of TestScaleCaseSearch are computed from.
type scaleCounts struct {
	rangeLo, rangeHi       int // the month's number bounds
	longLo, longHi         int // a 90-day range's number bounds
	windowLo               int // the first case in Active's window
	oldestRunning          int // the oldest running timeout's number
	member, members700     int // cases of the member, of the first 700 members
	windowTimeouts         int // timeouts in Active's window
	windowTimeoutsBelow    int // of them, numbered below oldestRunning
	windowBot              int // the bot's cases in Active's window
	rare, common           int // cases with the rare word (both servers), with the common word
	dashboardWalk          int // the newest cases walked to find a page of dashboard ones
	memberID               int64
	from, to, from90, to90 time.Time
}

// countScale walks the seed once for scaleCounts.
func countScale(newest time.Time) scaleCounts {
	c := scaleCounts{
		memberID: scaleCaseAt(scaleCases-10, newest).target,
		from:     newest.Add(-365 * 24 * time.Hour), to: newest.Add(-335 * 24 * time.Hour),
		from90: newest.Add(-500 * 24 * time.Hour), to90: newest.Add(-410 * 24 * time.Hour),
		rangeLo: scaleCases, longLo: scaleCases, windowLo: scaleCases, oldestRunning: scaleCases,
	}
	window := newest.Add(-29 * 24 * time.Hour)
	in := func(t, from, to time.Time) bool { return !t.Before(from) && t.Before(to) }
	for i := range scaleCases {
		k, n := scaleCaseAt(i, newest), i+1
		if in(k.created, c.from, c.to) {
			c.rangeLo, c.rangeHi = min(c.rangeLo, n), max(c.rangeHi, n)
		}
		if in(k.created, c.from90, c.to90) {
			c.longLo, c.longHi = min(c.longLo, n), max(c.longHi, n)
		}
		if k.target == c.memberID {
			c.member++
		}
		if k.target < 1_000_700 {
			c.members700++
		}
		if !k.created.Before(window) {
			c.windowLo = min(c.windowLo, n)
			if k.moderator == scaleBot {
				c.windowBot++
			}
			if k.action == "timeout" {
				c.windowTimeouts++
			}
		}
		if k.action == "timeout" && k.expires.After(newest) {
			c.oldestRunning = min(c.oldestRunning, n)
		}
		c.rare += strings.Count(k.reason, "zyxwvut")
		if strings.Contains(k.reason, "phishing") {
			c.common++
		}
	}
	for i := c.windowLo - 1; i < c.oldestRunning-1; i++ {
		if scaleCaseAt(i, newest).action == "timeout" {
			c.windowTimeoutsBelow++
		}
	}
	for i, found := scaleCases-1, 0; i >= 0 && found < scaleLimit; i-- {
		c.dashboardWalk++
		if scaleCaseAt(i, newest).source == "dashboard" {
			found++
		}
	}
	// The trigram index also returns the former server's matches, which the guild filter drops.
	for i := range scaleFormer {
		c.rare += strings.Count(scaleCaseAt(i, newest).reason, "zyxwvut")
	}
	return c
}

// scaleQueries are the plans TestScaleCaseSearch checks, with each bound computed from the seed.
func scaleQueries(tb testing.TB, newest time.Time) []scaleQuery {
	tb.Helper()
	q := map[string]string{
		"all": generatedQuery(tb, "searchCases"), "target": generatedQuery(tb, "searchCasesByTarget"),
		"moderator": generatedQuery(tb, "searchCasesByModerator"), "action": generatedQuery(tb, "searchCasesByAction"),
		"text": generatedQuery(tb, "searchCasesByText"),
	}
	ending := generatedQuery(tb, "listTimeoutsEnding")
	c := countScale(newest)
	str := func(s string) *string { return &s }
	staff, members := make([]int64, 0, scaleMods+1), make([]int64, 0, 700)
	for m := range scaleMods {
		staff = append(staff, int64(100+m))
	}
	for m := range 700 {
		members = append(members, int64(1_000_000+m))
	}
	// The index's descent and leaf pages for a page, the heap pages of its rows, with room.
	const pageBuffers = 120
	numberKey, byTarget := []string{"cases_guild_id_number_key"}, []string{"cases_target_idx"}
	byMod, byAction := []string{"cases_moderator_idx"}, []string{"cases_action_idx"}
	trigram := []string{"cases_reason_idx", "cases_guild_id_number_key"}
	window, rng, long := int32(c.windowLo), int32(c.rangeLo), int32(c.longLo)
	page := func(name, kind string, f scaleFilter, indexes []string, maxRead int, buffers int64) scaleQuery {
		return scaleQuery{name, q[kind], f.args(kind), indexes, maxRead, buffers}
	}
	g := int64(scaleGuild)
	return []scaleQuery{
		page("newest", "all", scaleFilter{}, numberKey, scaleLimit, pageBuffers),
		page("cursor 200 pages deep", "all", scaleFilter{before: scaleCases - 200*50}, numberKey, scaleLimit, pageBuffers),
		page("member", "target", scaleFilter{targets: []int64{c.memberID}}, byTarget, c.member, pageBuffers),
		page("700 members", "target", scaleFilter{targets: members}, byTarget, c.members700, 0),
		{"timeouts of 200 members", ending, []any{members[:200], int64(scaleGuild), slices.Repeat([]time.Time{newest}, 200)}, byTarget, c.members700, 0},
		page("moderator", "moderator", scaleFilter{mods: []int64{103}}, byMod, scaleLimit, pageBuffers),
		page("21 moderators", "moderator", scaleFilter{mods: append(slices.Clone(staff), scaleBot)}, byMod, 21*scaleLimit, 0),
		page("action", "action", scaleFilter{actions: []string{"kick"}}, byAction, scaleLimit, pageBuffers),
		page("9 actions", "action", scaleFilter{actions: cases.Actions()}, byAction, len(cases.Actions())*scaleLimit, 0),
		page("source dashboard", "all", scaleFilter{sources: []string{"dashboard"}}, numberKey, c.dashboardWalk, 0),
		// Running timeouts: the walk starts at Active's window (29 days), so even the page past
		// the oldest running timeout reads only the window's timeouts.
		{
			"running timeouts' start", generatedQuery(tb, "caseFirstNumberSince"),
			[]any{g, (29 * 24 * time.Hour).Microseconds()},
			[]string{"cases_created_idx"},
			2, pageBuffers,
		},
		page("active", "action", scaleFilter{actions: []string{"timeout"}, active: true, after: window}, byAction,
			c.windowTimeouts, 0),
		page("active, past the running ones", "action",
			scaleFilter{actions: []string{"timeout"}, active: true, after: window, before: int32(c.oldestRunning)}, byAction,
			c.windowTimeoutsBelow, 0),
		page("active, the bot's", "moderator",
			scaleFilter{mods: []int64{scaleBot}, actions: []string{"timeout"}, active: true, after: window}, byMod,
			c.windowBot, 0),
		// The first case of the range, and the next one (the end of its opening time's ties).
		{"range start", generatedQuery(tb, "caseFirstNumberFrom"), []any{g, c.from}, []string{"cases_created_idx"}, 2, pageBuffers},
		{"range end", generatedQuery(tb, "caseLastNumberBefore"), []any{g, c.to}, []string{"cases_created_idx"}, 2, pageBuffers},
		page("range", "all", scaleFilter{after: rng, before: int32(c.rangeHi + 1)}, numberKey, scaleLimit, pageBuffers),
		page("text, rare", "text", scaleFilter{pattern: str("%zyxwvut%")}, trigram, c.rare, 0),
		// A word in about one reason in five: a page is found within the newest few hundred cases.
		page("text, common", "text", scaleFilter{pattern: str("%phishing%")}, trigram, 20*scaleLimit, 0),
		page("short text with a member", "target", scaleFilter{targets: []int64{c.memberID}, pattern: str("%sp%")},
			byTarget, c.member, pageBuffers),
		page("punctuation with a member", "target", scaleFilter{targets: []int64{c.memberID}, pattern: str("%---%")},
			byTarget, c.member, pageBuffers),
		page("no run of three with a member", "target", scaleFilter{targets: []int64{c.memberID}, pattern: str("%a b%")},
			byTarget, c.member, pageBuffers),
		// No match in 90 days: every case of the range is read, and no more.
		page("punctuation over 90 days", "all", scaleFilter{pattern: str("%---%"), after: long, before: int32(c.longHi + 1)},
			numberKey, c.longHi-c.longLo+1, 0),
		page("text with dates", "text", scaleFilter{pattern: str("%zyxwvut%"), after: rng, before: int32(c.rangeHi + 1)},
			trigram, max(c.rangeHi-c.rangeLo+1, c.rare), 0),
	}
}

// planTree is n and its children one per line: type, index, actual rows times loops, rows removed.
func planTree(n testdb.Node, indent string) string {
	line := indent + n.Type
	if n.Index != "" {
		line += " on " + n.Index
	}
	line += fmt.Sprintf(" rows=%.0f loops=%.0f", n.ActualRows, n.Loops)
	if removed := n.RemovedByFilter + n.RemovedByRecheck; removed > 0 {
		line += fmt.Sprintf(" removed=%.0f", removed)
	}
	for _, c := range n.Plans {
		line += "\n" + planTree(c, indent+"  ")
	}
	return line
}

// nullable stores "" as NULL.
func nullable(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// generatedQuery is the SQL sqlc generated for the named query.
func generatedQuery(tb testing.TB, name string) string {
	tb.Helper()
	src, err := os.ReadFile("internal/queries/queries.sql.go")
	if err != nil {
		tb.Fatal(err)
	}
	m := regexp.MustCompile("(?s)const " + regexp.QuoteMeta(name) + " = `(.*?)`").FindSubmatch(src)
	if m == nil {
		tb.Fatalf("no generated query %s", name)
	}
	return string(m[1])
}
