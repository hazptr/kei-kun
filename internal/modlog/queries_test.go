package modlog

import (
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/testdb"
)

// ts returns a timestamp Postgres round-trips exactly (microsecond precision, UTC).
func ts(t time.Time) time.Time { return t.UTC().Truncate(time.Microsecond) }

// logCount counts message_log rows of a message.
func logCount(tb testing.TB, q dbtx, id snowflake.ID) int {
	tb.Helper()
	var n int
	if err := q.QueryRow(tb.Context(), `SELECT count(*) FROM message_log WHERE message_id = $1`, int64(id)).Scan(&n); err != nil {
		tb.Fatal(err)
	}
	return n
}

func TestQueryUpsertAndDelete(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	ctx := t.Context()
	created := ts(time.Now().Add(-time.Minute))
	m := CachedMessage{
		MessageID: snowflake.New(created), GuildID: 1, ChannelID: 2, ParentID: 7, AuthorID: 3, AuthorTag: "before",
		AuthorName: "Before", AuthorAvatar: "avatars/3/abc", AuthorBot: true, Content: "hello", CreatedAt: created,
		Attachments: []Attachment{{
			ID: 9, Filename: "a.png", URL: "https://cdn/a.png", ProxyURL: "https://media/a.png",
			Size: 10, ContentType: "image/png",
		}},
	}
	if err := upsertMessage(ctx, pool, m); err != nil {
		t.Fatal(err)
	}
	// A repeated create replaces content, attachments and the author's names, and
	// nothing else.
	edited := ts(time.Now())
	upd := m
	upd.ChannelID, upd.ParentID, upd.AuthorID, upd.AuthorBot, upd.CreatedAt = 20, 0, 30, false, edited
	upd.AuthorTag, upd.AuthorName, upd.AuthorAvatar = "after", "After", ""
	upd.Content, upd.Attachments = "edited", nil
	if err := upsertMessage(ctx, pool, upd); err != nil {
		t.Fatal(err)
	}
	var row string
	if err := pool.QueryRow(ctx, `SELECT concat_ws('|', message_id, guild_id, channel_id, parent_id, author_id, author_name,
		coalesce(author_avatar, 'NULL')) FROM message_cache`).Scan(&row); err != nil {
		t.Fatal(err)
	}
	if want := m.MessageID.String() + "|1|2|7|3|After|NULL"; row != want {
		t.Errorf("row %s, want %s", row, want)
	}
	got, ok, err := deleteMessage(ctx, pool, m.MessageID, deleted{guildID: 1, channelID: 2}, record{on: true})
	if err != nil || !ok {
		t.Fatalf("delete: ok=%v err=%v", ok, err)
	}
	got.CreatedAt = got.CreatedAt.UTC()
	want := CachedMessage{AuthorID: m.AuthorID, AuthorTag: "after", AuthorBot: true, CreatedAt: created}
	want.Content, want.Attachments = "edited", []Attachment{}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("read back:\n got %+v\nwant %+v", got, want)
	}
	// The cached author is a bot: no row.
	if n := logCount(t, pool, m.MessageID); n != 0 {
		t.Errorf("%d message log rows for a bot's message, want none", n)
	}
	if _, ok, err := deleteMessage(ctx, pool, m.MessageID, deleted{guildID: 1, channelID: 2}, record{}); ok || err != nil {
		t.Errorf("second delete: ok=%v err=%v, want not cached", ok, err)
	}
}

func TestQueryDeleteRecords(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	ctx := t.Context()
	const self = 99
	at := deleted{guildID: 1, channelID: 2, parentID: 5}
	base := ts(time.Now().Add(-time.Hour))
	tests := []struct {
		name   string
		author snowflake.ID // 0: not cached
		on     bool
		want   int
	}{
		{"cached", 3, true, 1},
		{"cached, off", 3, false, 0},
		{"own message", self, true, 0},
		{"not cached", 0, true, 1},
		{"not cached, off", 0, false, 0},
	}
	for i, tt := range tests {
		id := snowflake.New(base.Add(time.Duration(i) * time.Second))
		if tt.author != 0 {
			if err := upsertMessage(ctx, pool, CachedMessage{MessageID: id, GuildID: 1, ChannelID: 2, AuthorID: tt.author, CreatedAt: id.Time()}); err != nil {
				t.Fatal(err)
			}
		}
		if _, _, err := deleteMessage(ctx, pool, id, at, record{on: tt.on, selfID: self}); err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if n := logCount(t, pool, id); n != tt.want {
			t.Errorf("%s: %d rows, want %d", tt.name, n, tt.want)
		}
	}
}

func TestQueryEditMessage(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	ctx := t.Context()
	created := ts(time.Now().Add(-time.Minute))
	m := CachedMessage{MessageID: snowflake.New(created), GuildID: 1, ChannelID: 2, AuthorID: 3, Content: "one", CreatedAt: created}

	// Not cached and not fresh: cached now, nothing recorded.
	if _, ok, err := editMessage(ctx, pool, m, record{on: true}, false); ok || err != nil {
		t.Fatalf("first edit: ok=%v err=%v, want not cached", ok, err)
	}
	if n := logCount(t, pool, m.MessageID); n != 0 {
		t.Errorf("%d rows for a stale uncached edit, want none", n)
	}
	cur := m
	cur.Content = "two"
	old, ok, err := editMessage(ctx, pool, cur, record{on: true}, false)
	if err != nil || !ok || old.Content != "one" {
		t.Fatalf("second edit = %+v, %v, %v; want the first text", old, ok, err)
	}
	// Recording off: the cache still moves on.
	cur.Content = "three"
	if old, _, err = editMessage(ctx, pool, cur, record{}, true); err != nil || old.Content != "two" {
		t.Fatalf("third edit = %+v, %v; want the second text", old, err)
	}
	if n := logCount(t, pool, m.MessageID); n != 1 {
		t.Errorf("%d rows, want the second edit's only", n)
	}
	// Uncached and fresh: recorded without the old text.
	other := m
	other.MessageID = snowflake.New(created.Add(time.Second))
	if _, ok, err := editMessage(ctx, pool, other, record{on: true}, true); ok || err != nil {
		t.Fatalf("fresh edit: ok=%v err=%v", ok, err)
	}
	if n := logCount(t, pool, other.MessageID); n != 1 {
		t.Errorf("%d rows for a fresh uncached edit, want 1", n)
	}
}

func TestQueryDeleteMessages(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	ctx := t.Context()
	base := ts(time.Now().Add(-time.Hour))
	var ids []snowflake.ID
	// Insert newest first, so ordering comes from the query, not insertion order.
	for i := 3; i >= 1; i-- {
		at := base.Add(time.Duration(i) * time.Second)
		id := snowflake.New(at)
		ids = append(ids, id)
		if err := upsertMessage(ctx, pool, CachedMessage{MessageID: id, GuildID: 1, ChannelID: 2, AuthorID: 3, CreatedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	unknown := snowflake.New(base.Add(10 * time.Second))
	at := deleted{guildID: 1, channelID: 2}
	got, err := deleteMessages(ctx, pool, append(slices.Clone(ids), unknown), at, record{on: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d messages, want 3 (the unknown id is not cached)", len(got))
	}
	for i := 1; i < len(got); i++ {
		if !got[i-1].CreatedAt.Before(got[i].CreatedAt) {
			t.Errorf("not oldest first: %v before %v", got[i-1].CreatedAt, got[i].CreatedAt)
		}
	}
	var sent time.Time
	if err := pool.QueryRow(ctx, `SELECT sent_at FROM message_log WHERE message_id = $1 AND bulk AND NOT cached`,
		int64(unknown)).Scan(&sent); err != nil || !sent.Equal(unknown.Time()) {
		t.Errorf("uncached row sent at %v (err %v), want %v from its ID", sent, err, unknown.Time())
	}
	if again, err := deleteMessages(ctx, pool, ids, at, record{}); err != nil || len(again) != 0 {
		t.Errorf("second take = %v, %v; want nothing left", again, err)
	}
	for _, c := range []struct {
		name string
		ids  []snowflake.ID
	}{
		{"nil", nil},
		{"empty", []snowflake.ID{}},
	} {
		got, err := deleteMessages(ctx, pool, c.ids, at, record{on: true})
		if err != nil || len(got) != 0 {
			t.Errorf("%s: = %v, %v; want nothing", c.name, got, err)
		}
	}
}

func TestQueryPurgeMessagesBatch(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	ctx := t.Context()
	cutoff := time.Now().Add(-7 * 24 * time.Hour).Truncate(time.Millisecond)
	at := map[string]time.Time{
		"older":     cutoff.Add(-time.Hour),
		"justolder": cutoff.Add(-time.Millisecond), // a snowflake's precision
		"atcutoff":  cutoff,
		"newer":     cutoff.Add(time.Hour),
	}
	ids := map[string]snowflake.ID{}
	for name, created := range at {
		ids[name] = snowflake.New(created)
		if err := upsertMessage(ctx, pool, CachedMessage{MessageID: ids[name], GuildID: 1, ChannelID: 2, AuthorID: 3, CreatedAt: created}); err != nil {
			t.Fatal(err)
		}
	}
	n, err := purgeMessagesBatch(ctx, pool, cutoff, purgeBatch)
	if err != nil || n != 2 {
		t.Fatalf("purge: n=%d err=%v, want 2", n, err)
	}
	for name, want := range map[string]bool{"older": false, "justolder": false, "atcutoff": true, "newer": true} {
		_, ok, err := deleteMessage(ctx, pool, ids[name], deleted{}, record{})
		if err != nil || ok != want {
			t.Errorf("%s: kept=%v err=%v, want kept=%v", name, ok, err, want)
		}
	}
}

func TestQueryMessageLogCutoff(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	ctx := t.Context()
	now := ts(time.Now())
	if id, err := messageLogCutoff(ctx, pool, now); err != nil || id != 0 {
		t.Errorf("empty table: %d, %v; want 0", id, err)
	}
	insert := func(at time.Time) int64 {
		var id int64
		if err := pool.QueryRow(ctx, `INSERT INTO message_log (guild_id, kind, message_id, channel_id, cached, sent_at, at)
			VALUES (1, 'deleted', 1, 2, false, $1, $1) RETURNING id`, at).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	insert(now.Add(-3 * time.Hour))
	last := insert(now.Add(-2 * time.Hour))
	if id, err := messageLogCutoff(ctx, pool, now); err != nil || id != last+1 {
		t.Errorf("all older: %d, %v; want past the last id %d", id, err, last)
	}
	keep := insert(now)
	insert(now) // the same time: the lower id is the cutoff
	insert(now.Add(time.Hour))
	if id, err := messageLogCutoff(ctx, pool, now); err != nil || id != keep {
		t.Errorf("mixed: %d, %v; want the first row at the cutoff, %d", id, err, keep)
	}
	n, err := purgeMessageLogBatch(ctx, pool, keep, purgeBatch)
	if err != nil || n != 2 {
		t.Errorf("purge below %d: n=%d err=%v, want 2", keep, n, err)
	}
	if n, err := purgeMessageLogBatch(ctx, pool, keep, purgeBatch); err != nil || n != 0 {
		t.Errorf("second purge: n=%d err=%v, want 0", n, err)
	}
	// The row at exactly the cutoff and those after it stay.
	var left int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM message_log WHERE id >= $1`, keep).Scan(&left); err != nil || left != 3 {
		t.Errorf("rows from the cutoff on = %d (err %v), want 3", left, err)
	}
}

func TestQueryEstimateMessages(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	ctx := t.Context()
	for i := range 3 {
		if err := upsertMessage(ctx, pool, CachedMessage{
			MessageID: snowflake.ID(100 + i), GuildID: 1, ChannelID: 2, AuthorID: 3, CreatedAt: ts(time.Now()),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if n, ok, err := estimateMessages(ctx, pool); err != nil || ok {
		t.Errorf("before ANALYZE: %d, %v, %v; want not known yet", n, ok, err)
	}
	if _, err := pool.Exec(ctx, `ANALYZE message_cache`); err != nil {
		t.Fatal(err)
	}
	if n, ok, err := estimateMessages(ctx, pool); err != nil || !ok || n != 3 {
		t.Errorf("estimate = %d, %v, %v; want 3", n, ok, err)
	}
}
