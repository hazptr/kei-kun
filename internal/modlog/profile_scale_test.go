package modlog

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/extmatch"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// The seeded member_events of TestScaleMemberEvents.
const (
	memberScaleOther = 50_000  // rows of a server bound before
	memberScaleRows  = 750_000 // rows of the bound server: about three years at 50,000 members
	memberScaleTotal = memberScaleOther + memberScaleRows
	memberScaleBusy  = 5_100 // rows of one person who joined and left thousands of times
	memberScaleUser  = int64(1_100_000_000_000_000_000)
	memberScaleBusyU = memberScaleUser - 1
	memberScaleRare  = memberScaleUser + 123_456 // the only "Quorrava"
)

// memberScaleName is a username, display name and nickname as people pick them: syllables and
// digits, underscores and dots, display names in title case with some accents, Cyrillic and CJK,
// nicknames for one in seven.
func memberScaleName(rng *rand.Rand) (username string, global, nick *string) {
	syl := []string{"ka", "ri", "to", "mo", "na", "lu", "zen", "shi", "ark", "vel", "dra", "kai", "neo", "xo", "li"}
	word := func(n int) string {
		var b strings.Builder
		for range n {
			b.WriteString(syl[rng.IntN(len(syl))])
		}
		return b.String()
	}
	u := word(2 + rng.IntN(4))
	switch rng.IntN(4) {
	case 0:
		u += "_" + word(1)
	case 1:
		u += string(rune('0'+rng.IntN(10))) + string(rune('0'+rng.IntN(10)))
	case 2:
		u = word(1) + "." + u
	}
	if rng.IntN(10) < 6 {
		g := strings.ToUpper(u[:1]) + word(1+rng.IntN(3))
		switch rng.IntN(10) {
		case 0:
			g += " René"
		case 1:
			g = "Миша " + g
		case 2:
			g += " 夜桜"
		case 3:
			g += " " + strings.ToUpper(word(1)[:1]) + word(2)
		}
		global = &g
	}
	if rng.IntN(7) == 0 {
		n := word(1+rng.IntN(2)) + " | " + word(1)
		nick = &n
	}
	return u, global, nick
}

// TestScaleMemberEvents checks the member history's plans on a seeded member_events (ADR 0013
// §15.4, slice 13): 750,000 rows of the bound server after 50,000 of a server bound before, five
// rows a person (joined, renamed, left, joined, left; every 40th person banned 5 s before their
// last leave), one person
// with 5,100 rows, realistic names. The timeline of a person (newest page and a deep cursor, of
// the busy person and of an ordinary one) reads through member_events_user_idx at most three rows
// a returned row (the row, and the lookups of the merge); the search over recorded names through
// member_events_names_idx, reading at most the rows that match; a person's last names and whether
// they were a member a few rows; the backfill's list of unfolded rows, its partial index empty.
// The table's and indexes' sizes are logged per row (the ADR's Sizing). Times are logged, not
// asserted.
// memberSeed makes the scale test's rows in order, carrying each person's names from their
// join to their later rows.
type memberSeed struct {
	rng          *rand.Rand
	base         time.Time
	step         time.Duration
	username     string
	global, nick *string
}

// row is row i: the busy person's every 147th row of the bound server, else ordinary people's.
func (s *memberSeed) row(i int) (user int64, kind string, at time.Time, moderator *int64, names memberNames) {
	at = s.base.Add(time.Duration(i) * s.step)
	if j := i - memberScaleOther; j >= 0 && j%147 == 0 && j/147 < memberScaleBusy {
		kind, moderator = busyKind(j / 147)
		return memberScaleBusyU, kind, at, moderator, memberNames{Username: "busy_one", GlobalName: new("Busy")}
	}
	user = memberScaleUser + int64(i/5)
	kind = [...]string{EventJoined, EventRenamed, EventLeft, EventJoined, EventLeft}[i%5]
	if i%5 == 0 || i%5 == 1 {
		s.username, s.global, s.nick = memberScaleName(s.rng)
	}
	if user == memberScaleRare {
		s.global = new("Quorrava Night")
	}
	if i%5 == 3 && (i/5)%40 == 0 {
		// A ban 5 s before the leave that follows: a pair the timeline merges.
		kind, at, moderator = EventBanned, at.Add(s.step-5*time.Second), new(int64(42))
	}
	return user, kind, at, moderator, memberNames{Username: s.username, GlobalName: s.global, Nick: s.nick}
}

// busyKind is the busy person's nth row, about 5 hours apart: joined and left by turns, every
// tenth leave a ban (of someone not in the server: unpaired).
func busyKind(n int) (string, *int64) {
	if n%20 == 19 {
		return EventBanned, new(int64(42))
	}
	return []string{EventJoined, EventLeft}[n%2], nil
}

func TestScaleMemberEvents(t *testing.T) {
	testdb.Scale(t)
	t.Parallel()
	pool := testdb.Pool(t)
	const limit = 51
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	step := 3 * 365 * 24 * time.Hour / memberScaleTotal
	seed := memberSeed{rng: rand.New(rand.NewPCG(3, 4)), base: base, step: step}
	common := 0 // rows of the bound server whose folded names contain "kai"
	testdb.Seed(t, pool, "member_events",
		[]string{"guild_id", "user_id", "kind", "username", "global_name", "nick", "moderator_id", "event_at", "at", "names_folded"},
		memberScaleTotal,
		func(i int) []any {
			g := int64(scaleGuild)
			if i < memberScaleOther {
				g = scaleGuild - 1
			}
			user, kind, at, moderator, names := seed.row(i)
			folded := names.folded()
			if g == scaleGuild && strings.Contains(folded, "kai") {
				common++
			}
			return []any{g, user, kind, names.Username, names.GlobalName, names.Nick, moderator, at, at, folded}
		})
	logSizes(t, pool)

	timeline, search, last := generatedQuery(t, "memberTimeline"), generatedQuery(t, "searchDeparted"), generatedQuery(t, "lastNames")
	was, unfolded := generatedQuery(t, "wasMember"), generatedQuery(t, "unfoldedMemberEvents")
	deepAt := base.Add(time.Duration(memberScaleOther+147*200) * step) // 200 of the busy person's rows from their oldest
	ordinary := memberScaleUser + 100_000
	noAt := (*time.Time)(nil)
	tests := []struct {
		name, query, index string
		args               []any
		maxRead            int
	}{
		{"busy person, newest", timeline, "member_events_user_idx", []any{int64(scaleGuild), memberScaleBusyU, noAt, int64(0), int32(limit)}, 3 * limit},
		{"busy person, deep cursor", timeline, "member_events_user_idx", []any{int64(scaleGuild), memberScaleBusyU, &deepAt, int64(1) << 62, int32(limit)}, 3 * limit},
		{"ordinary person", timeline, "member_events_user_idx", []any{int64(scaleGuild), ordinary, noAt, int64(0), int32(limit)}, 3 * 5},
		{"last names", last, "member_events_user_idx", []any{int64(scaleGuild), memberScaleBusyU}, 2},
		{"was a member", was, "member_events_user_idx", []any{int64(scaleGuild), memberScaleBusyU}, 2},
		{"nothing left to fold", unfolded, "member_events_unfolded_idx", []any{purgeBatch}, 0},
		{"rare name", search, "member_events_names_idx", []any{int64(scaleGuild), "%" + extmatch.Normalize("quorrava") + "%", int32(25)}, 5 + 25},
		{"common name", search, "member_events_names_idx", []any{int64(scaleGuild), "%kai%", int32(25)}, common*11/10 + 25},
		{"no match", search, "member_events_names_idx", []any{int64(scaleGuild), "%qqqzzz%", int32(25)}, 25},
	}
	t.Logf("rows whose names contain kai: %d", common)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := db.Read(t.Context(), pool, func(q db.DBTX) error {
				p := testdb.Explain(t, q, tt.query, tt.args...)
				read := p.RowsRead("member_events")
				t.Logf("rows read %d, buffers %d, execution %s ms\n%s", read, p.Buffers(), executionTime(p.JSON), p.JSON)
				if p.SeqScans("member_events") != 0 || !p.UsesIndex(tt.index) || read > int64(tt.maxRead) {
					t.Errorf("seq scans %d, %s used %v, rows read %d (at most %d)\n%s",
						p.SeqScans("member_events"), tt.index, p.UsesIndex(tt.index), read, tt.maxRead, p.JSON)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

// logSizes logs member_events' size, its TOAST's and each index's, in MB and bytes per row.
func logSizes(tb testing.TB, q db.DBTX) {
	tb.Helper()
	ctx := tb.Context()
	var n int64
	if err := q.QueryRow(ctx, `SELECT count(*) FROM member_events`).Scan(&n); err != nil {
		tb.Fatal(err)
	}
	rows, err := q.Query(ctx, `
		SELECT c.relname, pg_relation_size(c.oid)
		FROM pg_class AS c
		WHERE c.oid = 'member_events'::regclass
		   OR c.oid IN (SELECT indexrelid FROM pg_index WHERE indrelid = 'member_events'::regclass)
		   OR c.oid = (SELECT reltoastrelid FROM pg_class WHERE oid = 'member_events'::regclass)
		ORDER BY c.relname`)
	if err != nil {
		tb.Fatal(err)
	}
	defer rows.Close()
	var b strings.Builder
	var total int64
	for rows.Next() {
		var name string
		var size int64
		if err := rows.Scan(&name, &size); err != nil {
			tb.Fatal(err)
		}
		total += size
		fmt.Fprintf(&b, "%s: %.1f MB, %.0f B/row\n", name, float64(size)/(1<<20), float64(size)/float64(n))
	}
	if err := rows.Err(); err != nil {
		tb.Fatal(err)
	}
	tb.Logf("member_events, %d rows:\n%stotal: %.1f MB, %.0f B/row", n, b.String(), float64(total)/(1<<20), float64(total)/float64(n))
}
