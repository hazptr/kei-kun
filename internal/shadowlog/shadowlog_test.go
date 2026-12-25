package shadowlog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/shadowlog/internal/queries"
	"github.com/hazptr/kei-kun/internal/testdb"
)

const (
	guildID = discordtest.GuildID

	openCh    = snowflake.ID(1)  // everyone sees it
	staffCh   = snowflake.ID(2)  // only staffRole
	thread    = snowflake.ID(3)  // public, under openCh
	private   = snowflake.ID(4)  // private, under openCh
	orphan    = snowflake.ID(5)  // its parent isn't cached
	inStaff   = snowflake.ID(6)  // public, under staffCh
	voice     = snowflake.ID(10) // everyone sees it, only staffRole may connect
	noHistory = snowflake.ID(11) // everyone sees it, only staffRole reads its history
	uncached  = snowflake.ID(9)
	staffRole = snowflake.ID(30)
	keeper    = snowflake.ID(31) // Manage Threads
)

// t0 is when the tests' entries are made, on Postgres' precision.
var t0 = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC) //nolint:gochecknoglobals // a constant time

func testCaches(tb testing.TB) cache.Caches {
	tb.Helper()
	c := discordtest.Caches()
	c.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: guildID}})
	c.AddRole(discord.Role{ID: guildID, GuildID: guildID, Permissions: discord.PermissionViewChannel | discord.PermissionReadMessageHistory | discord.PermissionConnect})
	c.AddRole(discord.Role{ID: staffRole, GuildID: guildID, Name: "Staff"})
	c.AddRole(discord.Role{ID: keeper, GuildID: guildID, Name: "Keeper", Permissions: discord.PermissionManageThreads})
	text := func(id snowflake.ID, extra string) {
		var ch discord.GuildTextChannel
		if err := json.Unmarshal(fmt.Appendf(nil, `{"id":"%d","type":0,"guild_id":"%d","name":"c%d"%s}`, id, guildID, id, extra), &ch); err != nil {
			tb.Fatal(err)
		}
		c.AddChannel(ch)
	}
	text(openCh, "")
	only := func(p discord.Permissions) string {
		return fmt.Sprintf(`,"permission_overwrites":[{"id":"%d","type":0,"allow":"0","deny":"%d"},{"id":"%d","type":0,"allow":"%[2]d","deny":"0"}]`, guildID, p, staffRole)
	}
	text(staffCh, only(discord.PermissionViewChannel))
	text(noHistory, only(discord.PermissionReadMessageHistory))
	var vc discord.GuildVoiceChannel
	if err := json.Unmarshal(fmt.Appendf(nil, `{"id":"%d","type":2,"guild_id":"%d","name":"v"%s}`, voice, guildID, only(discord.PermissionConnect)), &vc); err != nil {
		tb.Fatal(err)
	}
	c.AddChannel(vc)
	for _, th := range []struct {
		id, parent snowflake.ID
		typ        discord.ChannelType
	}{
		{thread, openCh, discord.ChannelTypeGuildPublicThread},
		{private, openCh, discord.ChannelTypeGuildPrivateThread},
		{orphan, 77, discord.ChannelTypeGuildPublicThread},
		{inStaff, staffCh, discord.ChannelTypeGuildPublicThread},
	} {
		var ch discord.GuildThread
		if err := json.Unmarshal(fmt.Appendf(nil, `{"id":"%d","type":%d,"guild_id":"%d","parent_id":"%d","name":"t%d"}`, th.id, th.typ, guildID, th.parent, th.id), &ch); err != nil {
			tb.Fatal(err)
		}
		c.AddChannel(ch)
	}
	return c
}

// idNames names everyone by their ID.
type idNames struct{}

func (idNames) Resolve(_ context.Context, ids []snowflake.ID, _ map[snowflake.ID]people.Person) map[snowflake.ID]people.Person {
	out := map[snowflake.ID]people.Person{}
	for _, id := range ids {
		out[id] = people.Person{Name: "u" + id.String()}
	}
	return out
}

func features() []FeatureInfo {
	return []FeatureInfo{
		{Name: "tags", Label: msgKindTag(), Group: "tags"},
		{Name: "levels", Label: msgKindLevelUp(), Group: "levels"},
		{Name: "plain", Label: msgKindDelete()},
	}
}

func newService(tb testing.TB, pool *pgxpool.Pool, now func() time.Time) *Service {
	tb.Helper()
	return New(Deps{
		Pool: pool, GuildID: guildID, Caches: testCaches(tb), People: idNames{},
		Locales: i18ntest.Fixed{Printer: i18ntest.Catalog(tb).Printer()}, Features: features(), Now: now, Log: slog.New(slog.DiscardHandler),
	})
}

func at(t time.Time) func() time.Time { return func() time.Time { return t } }

// downPool is a pool whose every statement fails.
func downPool(tb testing.TB) *pgxpool.Pool {
	tb.Helper()
	p, err := pgxpool.New(tb.Context(), "postgres://nobody@127.0.0.1:1/none?connect_timeout=1")
	if err != nil {
		tb.Fatal(err)
	}
	p.Close()
	return p
}

// TestRecord: what waits of an entry, by where it happened: a member's words, and the answer to them,
// only where @everyone reads; what the bot itself would post everywhere.
func TestRecord(t *testing.T) {
	t.Parallel()
	id := func(v snowflake.ID) *int64 { return new(int64(v)) }
	for _, tt := range []struct {
		name    string
		ch      snowflake.ID
		message snowflake.ID
		want    row
	}{
		{"open", openCh, 8, row{Channel: id(openCh), Place: id(openCh), Message: id(8), Content: "hello", Detail: Detail{Name: "n", Text: "answer"}}},
		{"staff", staffCh, 8, row{Channel: id(staffCh), Place: id(staffCh), Message: id(8), Detail: Detail{Name: "n", Private: true}}},
		{"staff, no message", staffCh, 0, row{Channel: id(staffCh), Place: id(staffCh), Content: "hello", Detail: Detail{Name: "n", Text: "answer"}}},
		{"thread", thread, 8, row{Channel: id(thread), Place: id(openCh), Message: id(8), Content: "hello", Detail: Detail{Name: "n", Text: "answer"}}},
		{"private thread", private, 8, row{Channel: id(private), Place: id(openCh), PrivateThread: true, Message: id(8), Detail: Detail{Name: "n", Private: true}}},
		{"thread of staff", inStaff, 8, row{Channel: id(inStaff), Place: id(staffCh), Message: id(8), Detail: Detail{Name: "n", Private: true}}},
		{"voice", voice, 8, row{Channel: id(voice), Place: id(voice), Message: id(8), Detail: Detail{Name: "n", Private: true}}},
		{"no history", noHistory, 8, row{Channel: id(noHistory), Place: id(noHistory), Message: id(8), Detail: Detail{Name: "n", Private: true}}},
		{"uncached", uncached, 8, row{Channel: id(uncached), Place: id(uncached), Message: id(8), Detail: Detail{Name: "n", Private: true}}},
		{"no channel", 0, 0, row{Content: "hello", Detail: Detail{Name: "n", Text: "answer"}}},
	} {
		s := newService(t, nil, at(t0))
		s.For("tags").Record(t.Context(), Entry{
			Kind: KindTag, Channel: tt.ch, Message: tt.message, Content: "hello", Users: []snowflake.ID{0, 7}, Detail: Detail{Name: "n", Text: "answer"},
		})
		tt.want.Module, tt.want.Kind, tt.want.At, tt.want.Users = "tags", KindTag, t0, []int64{7}
		if !reflect.DeepEqual(s.waiting, []row{tt.want}) {
			t.Errorf("%s: %+v\nwant %+v", tt.name, s.waiting, tt.want)
		}
	}
}

// TestRecordBounds: an entry's texts and lists are cut, and what Postgres can't store is taken out;
// the caller's slices aren't touched.
func TestRecordBounds(t *testing.T) {
	t.Parallel()
	s := newService(t, nil, at(t0))
	users, links := make([]snowflake.ID, 40), make([]Link, 40)
	for i := range users {
		users[i], links[i] = snowflake.ID(i+1), Link{Text: strings.Repeat("é", 200), URL: "https://example.com/" + strings.Repeat("x", 300)}
	}
	s.For("tags").Record(t.Context(), Entry{
		Channel: openCh, Message: 8, Content: "a\x00b\xff" + strings.Repeat("é", 400), Users: users,
		Detail: Detail{Text: strings.Repeat("x", 400), Links: links, Levels: make([]int, 40)},
	})
	w := s.waiting[0]
	if n := len([]rune(w.Content)); n != maxText || !strings.HasPrefix(w.Content, "ab\uFFFDé") {
		t.Errorf("content of %d runes: %q", n, w.Content)
	}
	if len(w.Users) != maxList || len(w.Detail.Links) != maxList || len(w.Detail.Levels) != maxList || len([]rune(w.Detail.Text)) != maxText {
		t.Errorf("%d users, %d links, %d levels, text %d", len(w.Users), len(w.Detail.Links), len(w.Detail.Levels), len(w.Detail.Text))
	}
	if l := w.Detail.Links[0]; len([]rune(l.Text)) != maxName || l.URL != "" || len(links[0].URL) < 300 {
		t.Errorf("link %+v, the caller's %+v", l, links[0])
	}
}

// TestDrops: a module past its share loses its own entries, not another's, and health says so for a
// minute; the count stays.
func TestDrops(t *testing.T) {
	t.Parallel()
	now := t0
	s := newService(t, nil, func() time.Time { return now })
	levels, tags := s.For("levels"), s.For("tags")
	for range maxWaiting + 3 {
		levels.Record(t.Context(), Entry{Kind: KindRoles})
	}
	tags.Record(t.Context(), Entry{Kind: KindTag})
	if len(s.waiting) != maxWaiting+1 || s.waiting[maxWaiting].Module != "tags" {
		t.Errorf("%d waiting", len(s.waiting))
	}
	dropping := s.Health(t.Context())
	if q := dropping.Queues[0]; q.Dropped != 3 || dropping.Worst() != core.StateDegraded {
		t.Errorf("health %+v", dropping)
	}
	now = now.Add(warnEvery)
	after := s.Health(t.Context())
	if after.Worst() != core.StateOK || len(after.Groups) != 1 {
		t.Errorf("a minute later %+v", after)
	}
	failing := newService(t, downPool(t), at(t0))
	failing.For("tags").Record(t.Context(), Entry{Kind: KindTag})
	if err := failing.write(t.Context()); err == nil || len(failing.waiting) != 1 {
		t.Errorf("write %v, %d waiting; want an error and the entry kept", err, len(failing.waiting))
	}
	if err := failing.Close(t.Context()); err == nil || !strings.HasPrefix(err.Error(), "1 entries lost: ") {
		t.Errorf("close: %v", err)
	}
	healthtest.Golden(t, []healthtest.Case{
		{Name: "fresh", Health: newService(t, nil, at(t0)).Health(t.Context())},
		{Name: "dropping", Health: dropping},
		{Name: "a minute after the drop", Health: after},
		{Name: "a write failed", Health: failing.Health(t.Context())},
	})
}

// stored is the log's entries, oldest first, as "module kind content".
func stored(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	rows, err := pool.Query(t.Context(), `SELECT module || ' ' || kind || ' ' || content FROM shadow_log ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestWrite: every waiting entry is stored in order, over several statements, and its module's share is
// free again.
func TestWrite(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	s := newService(t, pool, at(t0))
	const n = maxWaiting - 1 // two statements
	r := s.For("tags")
	for i := range n {
		r.Record(t.Context(), Entry{Kind: KindTag, Content: fmt.Sprint(i)})
	}
	if err := s.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	got := stored(t, pool)
	if len(got) != n || got[0] != "tags tag 0" || got[batchSize] != fmt.Sprintf("tags tag %d", batchSize) || got[n-1] != fmt.Sprintf("tags tag %d", n-1) {
		t.Errorf("%d stored: %q", len(got), got[:min(3, len(got))])
	}
	if len(s.waiting) != 0 || s.share["tags"] != 0 {
		t.Errorf("%d waiting, share %d", len(s.waiting), s.share["tags"])
	}
}

// TestWriteStops: a write waiting for another ends with its context.
func TestWriteStops(t *testing.T) {
	t.Parallel()
	s := newService(t, nil, at(t0))
	s.writing <- struct{}{}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.Close(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("close = %v", err)
	}
}

// TestJobStops: the writer ends with its context, an idle one without touching the database.
func TestJobStops(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := newService(t, nil, time.Now)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- s.writeJob(ctx) }()
		time.Sleep(3 * writeEvery)
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
}

// TestJobsStore: the jobs store an entry by themselves, and trim an old one.
func TestJobsStore(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	old := newService(t, pool, at(t0.Add(-Retention-time.Second)))
	old.For("tags").Record(t.Context(), Entry{Kind: KindTag, Content: "old"})
	if err := old.write(t.Context()); err != nil {
		t.Fatal(err)
	}
	s := newService(t, pool, at(t0))
	runJobs(t, s)
	s.For("tags").Record(t.Context(), Entry{Kind: KindTag, Content: "new"})
	deadline := time.Now().Add(30 * time.Second)
	for {
		got := stored(t, pool)
		if reflect.DeepEqual(got, []string{"tags tag new"}) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("stored %q, want the new entry alone", got)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestJobWrites: the writer writes a few entries by the clock and wakeAt of them at once. Its pool is
// closed, so the write shows as the job's error; one cut by the job's end is none.
func TestJobWrites(t *testing.T) {
	t.Parallel()
	pool := downPool(t)
	for _, tt := range []struct {
		entries int
		after   time.Duration
	}{{1, writeEvery}, {wakeAt - 1, writeEvery}, {wakeAt, time.Second}} {
		synctest.Test(t, func(t *testing.T) {
			s := newService(t, pool, time.Now)
			done, start := make(chan error, 1), time.Now()
			bound, end := context.WithTimeout(t.Context(), time.Minute)
			defer end()
			go func() { done <- s.writeJob(bound) }()
			time.Sleep(time.Second)
			for range tt.entries {
				s.For("tags").Record(t.Context(), Entry{Kind: KindTag})
			}
			if err := <-done; err == nil || time.Since(start) != tt.after {
				t.Errorf("%d entries written after %s (%v), want %s", tt.entries, time.Since(start), err, tt.after)
			}
			ctx, cancel := context.WithCancel(t.Context())
			s.writing <- struct{}{} // another writes
			go func() { done <- s.writeJob(ctx) }()
			synctest.Wait()
			cancel()
			if err := <-done; err != nil {
				t.Errorf("a stop while writing: %v", err)
			}
		})
	}
}

// TestJobRhythm: a wake-up between two writes doesn't move the next.
func TestJobRhythm(t *testing.T) {
	t.Parallel()
	pool := downPool(t)
	synctest.Test(t, func(t *testing.T) {
		s := newService(t, pool, time.Now)
		done, start := make(chan error, 1), time.Now()
		go func() { done <- s.writeJob(t.Context()) }()
		time.Sleep(writeEvery / 2)
		s.wake.Signal() // with nothing to write
		synctest.Wait()
		if len(s.wake) != 0 {
			t.Error("not woken")
		}
		s.For("tags").Record(t.Context(), Entry{Kind: KindTag})
		if err := <-done; err == nil || time.Since(start) != writeEvery {
			t.Errorf("written after %s (%v), want %s", time.Since(start), err, writeEvery)
		}
	})
}

// TestConcurrent: entries recorded from many goroutines while others write and read the health are all
// stored once.
func TestConcurrent(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	s := newService(t, pool, at(t0))
	var wg sync.WaitGroup
	for i := range 8 {
		r := s.For([]string{"tags", "levels"}[i%2])
		wg.Go(func() {
			for range 50 {
				r.Record(t.Context(), Entry{Kind: KindTag})
			}
		})
		wg.Go(func() {
			if err := s.write(t.Context()); err != nil {
				t.Error(err)
			}
			s.Health(t.Context())
		})
	}
	wg.Wait()
	if err := s.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := len(stored(t, pool)); n != 400 {
		t.Errorf("%d stored, want 400", n)
	}
}

// TestTrim: by age, a server's the bot has left too, and per module its newest.
func TestTrim(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	now := t0.Add(-Retention - time.Second)
	s := newService(t, pool, func() time.Time { return now })
	add := func(module, content string) {
		s.For(module).Record(t.Context(), Entry{Kind: KindTag, Content: content})
	}
	add("levels", "old")
	before := newService(t, pool, func() time.Time { return now })
	before.d.GuildID = guildID + 1
	before.For("tags").Record(t.Context(), Entry{Kind: KindTag, Content: "of another server"})
	if err := before.write(t.Context()); err != nil {
		t.Fatal(err)
	}
	now = t0.Add(-Retention)
	add("levels", "edge")
	now = t0
	for i := range 5 {
		add("tags", fmt.Sprint(i))
	}
	if err := s.write(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := s.trim(t.Context()); err != nil {
		t.Fatal(err)
	}
	want := []string{"levels tag edge", "tags tag 0", "tags tag 1", "tags tag 2", "tags tag 3", "tags tag 4"}
	if got := stored(t, pool); !reflect.DeepEqual(got, want) {
		t.Errorf("after the trim %q, want %q", got, want)
	}
	if n, err := trimRows(t.Context(), pool, guildID, t0.Add(-Retention), 2); err != nil || n != 3 {
		t.Errorf("trimmed %d, %v; want 3", n, err)
	}
	if got, want := stored(t, pool), []string{"levels tag edge", "tags tag 3", "tags tag 4"}; !reflect.DeepEqual(got, want) {
		t.Errorf("kept %q, want %q", got, want)
	}
}

// TestKinds: every kind has a name of its own, and one of a newer version reads as its code.
func TestKinds(t *testing.T) {
	t.Parallel()
	p := i18ntest.Catalog(t).Printer()
	for k := range kindLabels() {
		if got := p.Text(k.label()); got == "" || got == string(k) {
			t.Errorf("%s has no name: %q", k, got)
		}
	}
	if got := p.Text(Kind("newer").label()); got != "newer" {
		t.Errorf("unknown kind reads %q", got)
	}
}

// TestScaleEntries: the list, a feature's and the trims on a full log: every feature at its most.
func TestScaleEntries(t *testing.T) {
	testdb.Scale(t)
	t.Parallel()
	const (
		modules = 12
		rows    = modules * MaxPerModule
		limit   = 51
	)
	pool := testdb.Pool(t)
	cols := []string{"guild_id", "module", "kind", "at", "channel_id", "place_id", "private_thread", "message_id", "user_ids", "content", "detail"}
	testdb.Seed(t, pool, "shadow_log", cols, rows, func(i int) []any {
		return []any{
			int64(guildID), fmt.Sprintf("m%d", i%modules), "tag", t0.Add(time.Duration(i-rows) * 10 * time.Second), int64(i%50 + 1), int64(i%50 + 1),
			false, int64(i + 1),
			[]int64{int64(i%5000 + 1)},
			"hello", []byte("{}"),
		}
	})
	visible := make([]int64, 25)
	for i := range visible {
		visible[i] = int64(i + 1)
	}
	for _, tt := range []struct {
		name string
		ask  queries.EntriesParams
		most int64 // rows read
	}{
		{"all", queries.EntriesParams{SeesAll: true}, limit},
		{"half the channels", queries.EntriesParams{}, 4 * limit},
		{"a feature", queries.EntriesParams{SeesAll: true, Module: new("m3")}, limit},
		// No index of its own: it reads the log's newest until the page is full, at most all of it.
		{"a member", queries.EntriesParams{SeesAll: true, UserID: new(int64(7))}, rows},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tt.ask.GuildID, tt.ask.Before, tt.ask.MaxRows, tt.ask.FromAt = int64(guildID), rows+1, limit, t0.Add(-Retention)
			tt.ask.Visible, tt.ask.Managed = visible, []int64{}
			if err := db.Read(t.Context(), pool, func(q db.DBTX) error {
				seen := &sqlSpy{DBTX: q}
				if _, err := queries.New().Entries(t.Context(), seen, tt.ask); err != nil {
					return err
				}
				p := testdb.Explain(t, q, seen.sql, seen.args...)
				if read := p.RowsRead("shadow_log"); read > tt.most {
					t.Errorf("read %d rows:\n%s", read, p.JSON)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
	// A bulk delete whose messages have no entries reads none of the log, one with entries only theirs.
	for first, most := range map[int64]int64{rows + 1: 0, 1: 100} {
		ids := make([]int64, 100)
		for i := range ids {
			ids[i] = first + int64(i)
		}
		seen := &sqlSpy{DBTX: pool}
		if err := queries.New().BlankMessages(t.Context(), seen, ids); err != nil {
			t.Fatal(err)
		}
		if p := testdb.Explain(t, pool, seen.sql, seen.args...); p.RowsRead("shadow_log") > most {
			t.Errorf("blanking from %d read %d rows:\n%s", first, p.RowsRead("shadow_log"), p.JSON)
		}
	}
	// A thread with no entries reads none, one of the 50 channels only its own.
	for ch, most := range map[int64]int64{51: 0, 1: rows / 50} {
		seen := &sqlSpy{DBTX: pool}
		if err := queries.New().BlankChannels(t.Context(), seen, []int64{ch}); err != nil {
			t.Fatal(err)
		}
		if p := testdb.Explain(t, pool, seen.sql, seen.args...); p.RowsRead("shadow_log") > most {
			t.Errorf("blanking channel %d read %d rows:\n%s", ch, p.RowsRead("shadow_log"), p.JSON)
		}
	}
}

// TestDeleteMember: after Settle, a deletion takes the entries that waited too, by whom they are about and
// by an ID in the detail, and nobody else's.
func TestDeleteMember(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	s := newService(t, pool, at(t0))
	const gone, other = snowflake.ID(1215000000000000006), snowflake.ID(121500000000000000)
	r := s.For("tags")
	r.Record(t.Context(), Entry{Kind: KindTag, Users: []snowflake.ID{other, gone}})
	r.Record(t.Context(), Entry{Kind: KindTag, Detail: Detail{Text: "hi <@1215000000000000006>"}})
	r.Record(t.Context(), Entry{Kind: KindTag, Users: []snowflake.ID{other}, Detail: Detail{Text: "12150000000000000067"}})
	if err := s.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := DeleteMember(t.Context(), pool, gone); err != nil {
		t.Fatal(err)
	}
	if err := s.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	var n int
	var users []int64
	if err := pool.QueryRow(t.Context(), `SELECT count(*), min(user_ids) FROM shadow_log`).Scan(&n, &users); err != nil {
		t.Fatal(err)
	}
	if n != 1 || len(users) != 1 || users[0] != int64(other) {
		t.Errorf("%d entries, of %v; want the other member's", n, users)
	}
}
