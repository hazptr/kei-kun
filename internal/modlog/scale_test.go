package modlog

import (
	"encoding/json"
	"math"
	"math/rand/v2"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// TestScalePurgePlans checks the purge batches' plans, and a bulk delete's, on tables seeded to
// production size (ADR 0013 §15.4): each reads its rows through the primary key, never the whole
// table, however many rows are past the cutoff. Seeding is slow, so it runs only with KEIKUN_TEST_SCALE set
// (`make test-scale`). It moves to testdb's plan helpers when those land.
func TestScalePurgePlans(t *testing.T) {
	t.Parallel()
	if os.Getenv("KEIKUN_TEST_SCALE") == "" {
		t.Skip("KEIKUN_TEST_SCALE not set; run `make test-scale`")
	}
	pool := testdb.Pool(t)
	ctx := t.Context()
	const rows = 750_000
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := pool.Exec(ctx, `
		INSERT INTO message_log (guild_id, kind, message_id, channel_id, cached, content, sent_at, at)
		SELECT 1, 'deleted', g, 2, true, 'some deleted text', $1::timestamptz + g * interval '1 second',
		       $1::timestamptz + g * interval '1 second'
		FROM generate_series(1, $2) AS g`, base, rows); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO message_cache (message_id, guild_id, channel_id, author_id, content, created_at)
		SELECT $1::bigint + g * 4194304000, 1, 2, 3, 'some text', $2::timestamptz + g * interval '1 second'
		FROM generate_series(1, $3) AS g`, int64(snowflake.New(base)), base, rows); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO member_events (guild_id, user_id, kind, username, names_folded, event_at, at)
		SELECT 1, g, 'joined', 'someone', 'someone', $1::timestamptz + g * interval '1 second', $1::timestamptz + g * interval '1 second'
		FROM generate_series(1, $2) AS g`, base, rows); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `ANALYZE message_log; ANALYZE message_cache; ANALYZE member_events`); err != nil {
		t.Fatal(err)
	}
	// Nine tenths of each table past the cutoff: the case that turned IN (...) into a hash join
	// over a sequential scan.
	cutoff := base.Add(rows * 9 / 10 * time.Second)
	tests := []struct {
		name, query, table, index string
		below                     int64
	}{
		{"message log", "purgeMessageLogBatch", "message_log", "message_log_pkey", rows * 9 / 10},
		{"message cache", "purgeMessagesBatch", "message_cache", "message_cache_pkey", int64(snowflake.New(cutoff))},
		{"member events", "purgeMemberEventsBatch", "member_events", "member_events_pkey", rows * 9 / 10},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(ctx) }() // EXPLAIN ANALYZE deletes; keep the table
			var out []byte
			if err := tx.QueryRow(ctx, "EXPLAIN (ANALYZE, FORMAT JSON) "+generatedQuery(t, tt.query),
				tt.below, purgeBatch).Scan(&out); err != nil {
				t.Fatal(err)
			}
			// The batch's ids, then the batch's rows: twice the batch.
			checkPlan(t, out, tt.table, tt.index, 2*float64(purgeBatch))
			t.Logf("plan:\n%s", out)
		})
	}
	// A bulk delete of 100 cached messages (Discord's most) takes them through the primary key,
	// whatever the cache's size: it runs on a handler's 2 s bound (ADR 0014 §3). The messages are
	// past the cutoff, so the purge plans above, run alongside, lock none of them.
	t.Run("bulk delete", func(t *testing.T) {
		t.Parallel()
		ids := make([]int64, 100)
		sent := make([]time.Time, len(ids))
		for i := range ids {
			g := int64(rows - 200 + i)
			ids[i] = int64(snowflake.New(base)) + g*4194304000
			sent[i] = base.Add(time.Duration(g) * time.Second)
		}
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }() // EXPLAIN ANALYZE deletes; keep the table
		var out []byte
		if err := tx.QueryRow(ctx, "EXPLAIN (ANALYZE, FORMAT JSON) "+generatedQuery(t, "deleteMessages"),
			ids, nil, true, int64(0), int64(1), int64(2), sent).Scan(&out); err != nil {
			t.Fatal(err)
		}
		checkPlan(t, out, "message_cache", "message_cache_pkey", 2*float64(len(ids)))
		t.Logf("plan:\n%s", out)
	})
}

// checkPlan fails tb unless the plan out reads table through index, never sequentially, and reads
// at most maxRead of its rows.
func checkPlan(tb testing.TB, out []byte, table, index string, maxRead float64) {
	tb.Helper()
	var doc []struct{ Plan planNode }
	if err := json.Unmarshal(out, &doc); err != nil || len(doc) != 1 {
		tb.Fatalf("plan: %v", err)
	}
	var read float64
	usesIndex := false
	for _, n := range doc[0].Plan.all() {
		if n.Relation != table {
			continue
		}
		if strings.HasSuffix(n.Type, "Seq Scan") {
			tb.Errorf("%s scanned sequentially:\n%s", table, out)
		}
		usesIndex = usesIndex || n.Index == index
		read += (n.ActualRows + n.RemovedByFilter) * max(n.Loops, 1)
	}
	if !usesIndex {
		tb.Errorf("plan doesn't use %s:\n%s", index, out)
	}
	if read > maxRead {
		tb.Errorf("read %.0f rows of %s, want at most %.0f:\n%s", read, table, maxRead, out)
	}
}

type planNode struct {
	Type            string     `json:"Node Type"`
	Relation        string     `json:"Relation Name"`
	Index           string     `json:"Index Name"`
	ActualRows      float64    `json:"Actual Rows"`
	Loops           float64    `json:"Actual Loops"`
	RemovedByFilter float64    `json:"Rows Removed by Filter"`
	Plans           []planNode `json:"Plans"`
}

func (n planNode) all() []planNode {
	out := []planNode{n}
	for _, c := range n.Plans {
		out = append(out, c.all()...)
	}
	return out
}

// generatedQuery is the SQL sqlc generated for the named query, so the plan checked is the one
// the purge runs.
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

// The seeded message_log of TestScaleMessagesList.
const (
	scaleOther, scaleRows = 100_000, 1_000_000
	scaleTotal            = scaleOther + scaleRows
	scaleGuild            = 7
	scaleChannels         = 50  // channels 100 to 149; channel 100 the busiest
	scaleLoner            = 160 // the only channel of scaleLonerAuthor
	scaleLonerAuthor      = 60_000
	scaleStep             = 7800 * time.Millisecond
)

// scaleChannel is where seeded row i was written: its channel, and the thread's parent (0 none).
// One row in seven is in channel 100, a fifth of the rest in threads under their channel, and
// every 500th is scaleLonerAuthor's, in scaleLoner.
func scaleChannel(i int) (channel, parent int64) {
	switch {
	case i%500 == 7:
		return scaleLoner, 0
	case i%7 == 1:
		return 100, 0
	case (i/scaleChannels)%5 == 0:
		return int64(900_000 + i%2000), int64(100 + i%scaleChannels)
	default:
		return int64(100 + i%scaleChannels), 0
	}
}

// scaleText is row i's text: words up to a length that averages about 185 bytes, one row in a
// hundred 3,000 characters.
func scaleText(rng *rand.Rand, i int) string {
	words := []string{"hello", "raid", "spam", "link", "ok", "thanks", "lol", "what", "today", "日本語", "мир"}
	n := 10 + rng.IntN(300)
	if rng.IntN(100) == 0 {
		n = 3000
	}
	var b strings.Builder
	b.WriteString(strconv.Itoa(i))
	for j := 0; b.Len() < n; j++ {
		b.WriteByte(' ')
		b.WriteString(words[(i+j*7)%len(words)])
	}
	return b.String()
}

// TestScaleMessagesList checks the Messages list's plans on a seeded message_log (ADR 0013
// §15.4): 1,000,000 rows of the bound server, about 90 days at 11,000 a day, after 100,000 of a
// server bound before; 50 channels (one busier) with a fifth of their rows in threads, authors
// skewed so a few write most, five edits to three deletes, texts of realistic length. The log
// channels are hidden in every case. Each case runs in the plan for its values (what db.Read
// runs) and in the generic plan: the newest page, a deep cursor, an author (the busiest, and one
// deep), a channel with its threads, a kind, text that matches nothing over 7 and 31 days (alone
// and with an author), one message, the date range's id bounds, and hidden channels (the busiest,
// an author's only channel, every channel). A page reads at most a page of rows (a kind at most a
// page over its share; hidden channels a page plus their rows in the range), a text search at most
// its range's rows; none but the every-channel case scans the table sequentially. Execution times
// are logged, not asserted.
func TestScaleMessagesList(t *testing.T) {
	testdb.Scale(t)
	t.Parallel()
	pool := testdb.Pool(t)
	const (
		limit  = 51 // a page and the row that tells whether there is another
		day    = 24 * time.Hour
		perDay = int(day / scaleStep)
		// The index's descent and leaf pages and the heap pages of 51 scattered rows, with room.
		maxBuffers = 160
	)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	rng := rand.New(rand.NewPCG(1, 2))
	testdb.Seed(t, pool, "message_log",
		[]string{
			"guild_id", "kind", "message_id", "channel_id", "parent_id", "author_id", "author_name", "cached",
			"content", "after", "after_attachments", "sent_at", "at",
		}, scaleTotal,
		func(i int) []any {
			g := int64(scaleGuild)
			if i < scaleOther {
				g = scaleGuild - 1
			}
			ch, p := scaleChannel(i)
			var parent *int64
			if p != 0 {
				parent = &p
			}
			u := rng.Float64()
			author := int64(u*u*u*50_000) + 1
			if ch == scaleLoner {
				author = scaleLonerAuthor
			}
			at := base.Add(time.Duration(i) * scaleStep)
			text := scaleText(rng, i)
			kind, after, afterAtts := "deleted", any(nil), any(nil)
			if i%8 < 5 {
				kind, after, afterAtts = "edited", text+" (edited)", "[]"
			}
			message := int64(1_000_000_000_000_000_000 + i)
			if i%1000 < 3 { // three rows of one message: an edit history
				message -= int64(i % 1000)
			}
			return []any{g, kind, message, ch, parent, author, "someone", true, text, after, afterAtts, at, at}
		})
	end := base.Add(time.Duration(scaleTotal) * scaleStep)
	ids := func(t time.Time) int64 { return int64(t.Sub(base)/scaleStep) + 1 } // the first id at or after t
	week, month := ids(end.Add(-7*day)), ids(end.Add(-31*day))
	// Rows of the last week in channel 100 (threads under it included), and scaleLonerAuthor's.
	var busyWeek, lonerWeek int
	for i := int(week - 1); i < scaleTotal; i++ {
		switch ch, p := scaleChannel(i); {
		case ch == 100 || p == 100:
			busyWeek++
		case ch == scaleLoner:
			lonerWeek++
		}
	}
	quarter := int64(scaleOther + 1) // the bound server's first row: 90 days back
	str := func(s string) *string { return &s }
	noText, noKind := (*string)(nil), (*string)(nil)
	noIDs := []int64(nil)
	logs := []int64{190, 191, 192, 193} // the log channels, holding no rows
	busyHidden := append(slices.Clone(logs), 100)
	lonerHidden := append(slices.Clone(logs), scaleLoner)
	allHidden := append(slices.Clone(logs), scaleLoner)
	for c := range int64(scaleChannels) {
		allHidden = append(allHidden, 100+c)
	}
	miss := str("%nothing matches this%")
	list, byAuthor := generatedQuery(t, "listMessageLog"), generatedQuery(t, "listMessageLogByAuthor")
	byChannel, byMessage := generatedQuery(t, "listMessageLogByChannel"), generatedQuery(t, "listMessageLogByMessage")
	cutoff := generatedQuery(t, "messageLogCutoff")
	const busy, rare = 1, 30_000                                // author 1 writes about 2.7% of rows
	msg := int64(1_000_000_000_000_000_000 + scaleTotal - 1000) // with three rows
	byID := []string{"message_log_pkey", "message_log_guild_idx"}
	tests := []struct {
		name, query string
		index       []string // any of them
		args        []any
		maxRead     int  // rows read from message_log at most
		page        bool // a page's reads: also at most maxBuffers buffers
		seqOK       bool // a sequential scan instead of the index is allowed
	}{
		{"newest", list, byID, []any{int64(scaleGuild), int64(math.MaxInt64), week, logs, noKind, noText, limit}, limit, true, false},
		{"deep cursor", list, byID, []any{int64(scaleGuild), quarter + 200*50, quarter, logs, noKind, noText, limit}, limit, true, false},
		{"kind", list, byID, []any{int64(scaleGuild), int64(math.MaxInt64), week, logs, str("deleted"), noText, limit}, limit * 3, true, false},
		{
			"author", byAuthor,
			[]string{"message_log_author_idx"},
			[]any{[]int64{busy}, int64(scaleGuild), int64(math.MaxInt64), week, logs, noKind, noText, noIDs, limit},
			limit, true, false,
		},
		{
			"author deep cursor", byAuthor,
			[]string{"message_log_author_idx"},
			[]any{[]int64{busy}, int64(scaleGuild), quarter + 200*50, quarter, logs, noKind, noText, noIDs, limit},
			limit, true, false,
		},
		{
			"rare author over 90 days", byAuthor,
			[]string{"message_log_author_idx"},
			[]any{[]int64{rare}, int64(scaleGuild), int64(math.MaxInt64), quarter, logs, noKind, noText, noIDs, limit},
			limit, true, false,
		},
		{
			"two authors", byAuthor,
			[]string{"message_log_author_idx"},
			[]any{[]int64{busy, 2}, int64(scaleGuild), int64(math.MaxInt64), week, logs, noKind, noText, noIDs, limit},
			2 * limit, true, false,
		},
		{
			"channel with threads", byChannel,
			[]string{"message_log_channel_idx"},
			[]any{[]int64{103}, int64(scaleGuild), int64(math.MaxInt64), week, logs, noKind, noText, limit},
			limit, true, false,
		},
		{
			"channel deep cursor", byChannel,
			[]string{"message_log_channel_idx"},
			[]any{[]int64{103}, int64(scaleGuild), quarter + 200*50, quarter, logs, noKind, noText, limit},
			limit, true, false,
		},
		{
			"one message", byMessage,
			[]string{"message_log_message_idx"},
			[]any{msg, int64(scaleGuild), int64(math.MaxInt64), int64(0), logs, noKind, noText, noIDs, noIDs, limit},
			3, true, false,
		},
		{
			"text over 7 days", list, byID,
			[]any{int64(scaleGuild), int64(math.MaxInt64), week, logs, noKind, miss, limit},
			7*perDay + limit, false, false,
		},
		{
			"text over 31 days", list, byID,
			[]any{int64(scaleGuild), int64(math.MaxInt64), month, logs, noKind, miss, limit},
			31*perDay + limit, false, false,
		},
		{
			"text with an author over 31 days", byAuthor,
			[]string{"message_log_author_idx"},
			[]any{[]int64{busy}, int64(scaleGuild), int64(math.MaxInt64), month, logs, noKind, miss, noIDs, limit},
			31*perDay/30 + limit, false, false,
		},
		{
			"text with a channel over 31 days", byChannel,
			[]string{"message_log_channel_idx"},
			[]any{[]int64{103}, int64(scaleGuild), int64(math.MaxInt64), month, logs, noKind, miss, limit},
			31*perDay/scaleChannels + limit, false, false,
		},
		{"range start", cutoff, []string{"message_log_at_idx"}, []any{end.Add(-7 * day)}, 2, true, false},
		{"range end", cutoff, []string{"message_log_at_idx"}, []any{end.Add(-day)}, 2, true, false},
		{
			"newest, busiest channel hidden", list, byID,
			[]any{int64(scaleGuild), int64(math.MaxInt64), week, busyHidden, noKind, noText, limit},
			limit + busyWeek, false, false,
		},
		{
			"author whose rows are all hidden", byAuthor,
			[]string{"message_log_author_idx"},
			[]any{[]int64{scaleLonerAuthor}, int64(scaleGuild), int64(math.MaxInt64), week, lonerHidden, noKind, noText, noIDs, limit},
			limit + lonerWeek, false, false,
		},
		{
			"newest, every channel hidden", list, byID,
			[]any{int64(scaleGuild), int64(math.MaxInt64), week, allHidden, noKind, noText, limit},
			7*perDay + limit, false, true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := db.Read(t.Context(), pool, func(q db.DBTX) error {
				for _, e := range []struct {
					kind    string
					explain func(testing.TB, db.DBTX, string, ...any) testdb.Plan
				}{{"custom", testdb.Explain}, {"generic", testdb.ExplainGeneric}} {
					p := e.explain(t, q, tt.query, tt.args...)
					read := p.RowsRead("message_log")
					t.Logf("%s plan: rows read %d, buffers %d, execution %s ms\n%s", e.kind, read, p.Buffers(),
						executionTime(p.JSON), p.JSON)
					seq := p.SeqScans("message_log")
					uses := slices.ContainsFunc(tt.index, p.UsesIndex)
					if (seq != 0 && !tt.seqOK) || (seq == 0 && !uses) || read > int64(tt.maxRead) ||
						(tt.page && p.Buffers() > maxBuffers) {
						t.Errorf("%s: seq scans %d, %v used %v, rows read %d (at most %d), buffers %d\n%s", e.kind,
							seq, tt.index, uses, read, tt.maxRead, p.Buffers(), p.JSON)
					}
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

// executionTime is the "Execution Time" of a plan's JSON, in milliseconds as Postgres wrote it.
func executionTime(plan string) string {
	m := regexp.MustCompile(`"Execution Time": ([0-9.]+)`).FindStringSubmatch(plan)
	if m == nil {
		return "?"
	}
	return m[1]
}
