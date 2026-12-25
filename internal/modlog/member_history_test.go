package modlog

import (
	"context"
	"encoding/json"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/logpost"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// eventRow is one member_events row as the tests read it back, without its id and at.
type eventRow struct {
	GuildID      int64
	UserID       int64
	Kind         string
	Username     string
	GlobalName   *string
	Nick         *string
	Avatar       *string
	Flags        *int32
	Pending      *bool
	ModeratorID  *int64
	AuditEntryID *int64
	Reason       *string
	Before       *memberNames
	EventAt      time.Time
}

// memberEvents reads every member_events row, oldest first.
func memberEvents(tb testing.TB, q dbtx) []eventRow {
	tb.Helper()
	rows, err := q.Query(tb.Context(), `
		SELECT guild_id, user_id, kind, username, global_name, nick, avatar, flags, pending, moderator_id,
		       audit_entry_id, reason, before, event_at
		FROM member_events ORDER BY id`)
	if err != nil {
		tb.Fatalf("read member events: %v", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (eventRow, error) {
		var e eventRow
		var before []byte
		scanErr := r.Scan(&e.GuildID, &e.UserID, &e.Kind, &e.Username, &e.GlobalName, &e.Nick, &e.Avatar, &e.Flags, &e.Pending,
			&e.ModeratorID, &e.AuditEntryID, &e.Reason, &before, &e.EventAt)
		if scanErr == nil && before != nil {
			scanErr = json.Unmarshal(before, &e.Before)
		}
		e.EventAt = e.EventAt.UTC()
		return e, scanErr
	})
	if err != nil {
		tb.Fatalf("read member events: %v", err)
	}
	return out
}

func int32Ptr(v int32) *int32 { return &v }

// TestMemberEventsRecorded drives each member and audit event through the module, with the log
// channels set and with all of them unset: the rows are the same either way.
func TestMemberEventsRecorded(t *testing.T) {
	t.Parallel()
	user := discord.User{ID: authorID, Username: authorName, GlobalName: strPtr("One"), Avatar: strPtr("abc")}
	entryAt := sentAt(100)
	entryID := snowflake.New(entryAt)
	target := authorID
	audit := func(action discord.AuditLogEvent, moderator snowflake.ID, reason *string) func(c *bot.Client) bot.Event {
		return func(c *bot.Client) bot.Event {
			return discordtest.AuditLogEntry(c, guildID, discord.AuditLogEntry{
				ID: entryID, ActionType: action, TargetID: &target, UserID: moderator, Reason: reason,
			})
		}
	}
	base := eventRow{GuildID: int64(guildID), UserID: int64(authorID), Username: authorName, GlobalName: strPtr("One"), Avatar: strPtr("abc"), EventAt: clock()}
	fromAudit := func(kind string, moderator snowflake.ID, reason *string) eventRow {
		return eventRow{
			GuildID: int64(guildID), UserID: int64(authorID), Kind: kind, ModeratorID: int64Ptr(moderator),
			AuditEntryID: int64Ptr(entryID), Reason: reason, EventAt: entryAt,
		}
	}
	tests := []struct {
		name  string
		event func(c *bot.Client) bot.Event
		want  []eventRow
	}{
		{
			name: "join",
			event: func(c *bot.Client) bot.Event {
				return discordtest.MemberJoin(c, guildID, discord.Member{User: user, Flags: discord.MemberFlagDidRejoin, Pending: true})
			},
			want: []eventRow{func() eventRow {
				r := base
				r.Kind, r.Flags, r.Pending = EventJoined, int32Ptr(int32(discord.MemberFlagDidRejoin)), boolPtr(true)
				return r
			}()},
		},
		{
			name: "leave, cached member",
			event: func(c *bot.Client) bot.Event {
				return discordtest.MemberLeave(c, guildID, user, discord.Member{User: user, Nick: strPtr("nick")})
			},
			want: []eventRow{func() eventRow { r := base; r.Kind, r.Nick = EventLeft, strPtr("nick"); return r }()},
		},
		{
			name:  "leave, uncached member",
			event: func(c *bot.Client) bot.Event { return discordtest.MemberLeave(c, guildID, user, discord.Member{}) },
			want:  []eventRow{func() eventRow { r := base; r.Kind = EventLeft; return r }()},
		},
		{
			name: "nickname change",
			event: func(c *bot.Client) bot.Event {
				return discordtest.MemberUpdate(c, guildID, discord.Member{User: user}, discord.Member{User: user, Nick: strPtr("nick")})
			},
			want: []eventRow{func() eventRow {
				r := base
				r.Kind, r.Nick = EventRenamed, strPtr("nick")
				r.Before = &memberNames{Username: authorName, GlobalName: strPtr("One")}
				return r
			}()},
		},
		{
			name: "role change only",
			event: func(c *bot.Client) bot.Event {
				return discordtest.MemberUpdate(c, guildID, discord.Member{User: user}, discord.Member{User: user, RoleIDs: []snowflake.ID{roleA}})
			},
		},
		{
			name: "update of an uncached member",
			event: func(c *bot.Client) bot.Event {
				return discordtest.MemberUpdate(c, guildID, discord.Member{}, discord.Member{User: user, Nick: strPtr("nick")})
			},
		},
		{
			name:  "kick",
			event: audit(discord.AuditLogEventMemberKick, moderatorID, strPtr("rude")),
			want:  []eventRow{fromAudit(EventKicked, moderatorID, strPtr("rude"))},
		},
		{
			name:  "ban",
			event: audit(discord.AuditLogEventMemberBanAdd, moderatorID, nil),
			want:  []eventRow{fromAudit(EventBanned, moderatorID, nil)},
		},
		{
			name:  "unban",
			event: audit(discord.AuditLogEventMemberBanRemove, moderatorID, strPtr("appeal")),
			want:  []eventRow{fromAudit(EventUnbanned, moderatorID, strPtr("appeal"))},
		},
		{
			name:  "ban by the bot",
			event: audit(discord.AuditLogEventMemberBanAdd, discordtest.SelfID, strPtr("spam")),
			want:  []eventRow{fromAudit(EventBanned, discordtest.SelfID, strPtr("spam"))},
		},
		{
			name: "timeout",
			event: func(c *bot.Client) bot.Event {
				return discordtest.AuditLogEntry(c, guildID, discord.AuditLogEntry{
					ID: entryID, ActionType: discord.AuditLogEventMemberUpdate, TargetID: &target, UserID: moderatorID,
					Changes: []discord.AuditLogChange{{Key: discord.AuditLogChangeKeyCommunicationDisabledUntil, NewValue: json.RawMessage("null")}},
				})
			},
		},
	}
	for _, tt := range tests {
		for _, logsOn := range []bool{true, false} {
			name := tt.name + ", log channels set"
			if !logsOn {
				name = tt.name + ", log channels unset"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				cfg := baseConfig()
				if !logsOn {
					cfg.Channels = logChannels{}
				}
				h := newHarness(t, cfg)
				h.svc.OnEvent(tt.event(h.client))
				if got := memberEvents(t, h.db); (len(got) != 0 || len(tt.want) != 0) && !reflect.DeepEqual(got, tt.want) {
					t.Errorf("member events =\n %+v\nwant\n %+v", got, tt.want)
				}
				if !logsOn && len(h.rest.Calls()) != 0 {
					t.Errorf("REST calls %v with every log channel unset, want none", h.rest.Methods())
				}
				if n := h.logs.errors(); n != 0 {
					t.Errorf("%d error logs", n)
				}
			})
		}
	}
}

// TestAuditByTheBotRecordedNotPosted: the bot's own kick is recorded but still kept out of the
// mod log, where the acting module posts its case.
func TestAuditByTheBotRecordedNotPosted(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	target := authorID
	h.svc.OnEvent(discordtest.AuditLogEntry(h.client, guildID, discord.AuditLogEntry{
		ID: snowflake.New(sentAt(100)), ActionType: discord.AuditLogEventMemberKick, TargetID: &target, UserID: discordtest.SelfID,
	}))
	checkPosts(t, h, nil)
	if got := memberEvents(t, h.db); len(got) != 1 || got[0].Kind != EventKicked || got[0].ModeratorID == nil ||
		*got[0].ModeratorID != int64(discordtest.SelfID) {
		t.Errorf("member events = %+v, want the bot's kick", got)
	}
}

// TestAuditReplayed: an audit entry delivered twice (a resumed gateway session) writes one row,
// and posts twice as it did before rows were recorded.
func TestAuditReplayed(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	h.client.Caches.AddMember(discord.Member{User: discord.User{ID: authorID, Username: authorName}, GuildID: guildID})
	target := authorID
	entry := discord.AuditLogEntry{
		ID: snowflake.New(sentAt(100)), ActionType: discord.AuditLogEventMemberBanAdd, TargetID: &target, UserID: moderatorID,
	}
	h.svc.OnEvent(discordtest.AuditLogEntry(h.client, guildID, entry))
	h.svc.OnEvent(discordtest.AuditLogEntry(h.client, guildID, entry))
	if got := memberEvents(t, h.db); len(got) != 1 || got[0].Kind != EventBanned {
		t.Errorf("member events = %+v, want one ban", got)
	}
	if got := h.rest.Created(); len(got) != 2 {
		t.Errorf("%d posts, want the ban posted for each delivery as before", len(got))
	}
	if n := h.logs.errors(); n != 0 {
		t.Errorf("%d error logs", n)
	}
}

// TestKickTimeline: a kick gives a left row from the remove event and a kicked row from the
// audit entry, in either order; the read merges them (ADR 0013 §7).
func TestKickTimeline(t *testing.T) {
	t.Parallel()
	user := discord.User{ID: authorID, Username: authorName}
	target := authorID
	entryAt := clock().Add(-5 * time.Second) // the kick, seconds before the remove event arrives
	leave := func(c *bot.Client) bot.Event {
		return discordtest.MemberLeave(c, guildID, user, discord.Member{User: user})
	}
	kick := func(c *bot.Client) bot.Event {
		return discordtest.AuditLogEntry(c, guildID, discord.AuditLogEntry{
			ID: snowflake.New(entryAt), ActionType: discord.AuditLogEventMemberKick, TargetID: &target, UserID: moderatorID,
		})
	}
	for _, tt := range []struct {
		name  string
		order []func(c *bot.Client) bot.Event
		kinds []string
	}{
		{"leave first", []func(c *bot.Client) bot.Event{leave, kick}, []string{EventLeft, EventKicked}},
		{"audit entry first", []func(c *bot.Client) bot.Event{kick, leave}, []string{EventKicked, EventLeft}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, baseConfig())
			for _, ev := range tt.order {
				h.svc.OnEvent(ev(h.client))
			}
			got := memberEvents(t, h.db)
			if len(got) != len(tt.kinds) {
				t.Fatalf("member events = %+v, want %v", got, tt.kinds)
			}
			for i, k := range tt.kinds {
				if got[i].Kind != k {
					t.Errorf("row %d kind %s, want %s", i, got[i].Kind, k)
				}
			}
			// The read pairs a left with a kick or ban whose event_at is within 60 s of it.
			if d := got[0].EventAt.Sub(got[1].EventAt).Abs(); d > time.Minute {
				t.Errorf("left and kicked %v apart, want within the 60 s merge window", d)
			}
		})
	}
}

// TestMemberEventWriteFails: a failed write is logged once, as a failed cache write is, and the
// post still goes out.
func TestMemberEventWriteFails(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	if _, err := h.db.Exec(t.Context(), `ALTER TABLE member_events RENAME TO member_events_gone`); err != nil {
		t.Fatal(err)
	}
	u := discord.User{ID: snowflake.New(time.Date(2020, 5, 1, 0, 0, 0, 0, time.UTC)), Username: authorName}
	h.svc.OnEvent(discordtest.MemberJoin(h.client, guildID, discord.Member{User: u}))
	if got := h.rest.Created(); len(got) != 1 || got[0].ChannelID != membersLog {
		t.Errorf("posts = %+v, want the join in the members log", got)
	}
	if n := h.logs.errors(); n != 1 {
		t.Errorf("%d error logs, want the failed write once", n)
	}
}

// seedMemberEvents inserts n rows recorded at the given time.
func seedMemberEvents(tb testing.TB, q dbtx, n int, at time.Time) {
	tb.Helper()
	_, err := q.Exec(tb.Context(), `
		INSERT INTO member_events (guild_id, user_id, kind, names_folded, event_at, at)
		SELECT 1, g, 'joined', '', $2, $2 FROM generate_series(1, $1::int) AS g`, n, at)
	if err != nil {
		tb.Fatalf("seed member events: %v", err)
	}
}

func countMemberEvents(tb testing.TB, q dbtx, where string, args ...any) int {
	tb.Helper()
	rows, err := q.Query(tb.Context(), `SELECT count(*) FROM member_events WHERE `+where, args...)
	if err != nil {
		tb.Fatalf("count member events: %v", err)
	}
	n, err := pgx.CollectExactlyOneRow(rows, pgx.RowTo[int])
	if err != nil {
		tb.Fatalf("count member events: %v", err)
	}
	return n
}

func noPause(context.Context) error { return nil }

// purger is a module on pool for the member events purge, with batches of batch and pause
// between them.
func purger(tb testing.TB, pool db.DBTX, batch int32, pause func(context.Context) error) *Module {
	tb.Helper()
	r := &discordtest.Rest{}
	c := discordtest.Client(r)
	log := slog.New(slog.DiscardHandler)
	m := New(Deps{
		Settings: core.Fixed(DefaultSettings()), Shared: core.Fixed(core.Shared{}), DB: pool, Posts: logpost.New(r, clock, log),
		Caches: c.Caches, Self: c, Native: nativeCases(false), Now: clock, Log: log,
	})
	m.batch, m.pause = batch, pause
	return m
}

// TestPruneMemberEvents prunes a backlog of three batches and a remainder behind newer rows,
// with the pause injected.
func TestPruneMemberEvents(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	cutoff := clock().Add(-24 * time.Hour)
	seedMemberEvents(t, pool, 3*50+7, cutoff.Add(-time.Hour))
	seedMemberEvents(t, pool, 20, cutoff.Add(time.Hour))
	pauses := 0
	pause := func(context.Context) error { pauses++; return nil }

	n, err := purger(t, pool, 50, pause).purgeMemberEvents(t.Context(), cutoff)
	if err != nil || n != 157 {
		t.Fatalf("prune = %d, %v; want 157", n, err)
	}
	if pauses != 3 {
		t.Errorf("%d pauses, want one after each full batch", pauses)
	}
	if left := countMemberEvents(t, pool, "true"); left != 20 {
		t.Errorf("%d rows left, want the 20 newer ones", left)
	}
	if n, err := purger(t, pool, 50, pause).purgeMemberEvents(t.Context(), cutoff); err != nil || n != 0 {
		t.Errorf("second prune = %d, %v; want nothing", n, err)
	}
}

// TestPruneMemberEventsAllOld: with no row as new as the cutoff, every row goes.
func TestPruneMemberEventsAllOld(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	cutoff := clock()
	seedMemberEvents(t, pool, 30, cutoff.Add(-time.Hour))
	if n, err := purger(t, pool, 50, noPause).purgeMemberEvents(t.Context(), cutoff); err != nil || n != 30 {
		t.Errorf("prune = %d, %v; want 30", n, err)
	}
	if n, err := purger(t, pool, 50, noPause).purgeMemberEvents(t.Context(), cutoff); err != nil || n != 0 {
		t.Errorf("prune of an empty table = %d, %v; want 0", n, err)
	}
}

// TestPruneMemberEventsContextEnds: the context ending in the pause after the first batch stops
// the loop with that batch deleted and the rest kept for the next run.
func TestPruneMemberEventsContextEnds(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	cutoff := clock()
	seedMemberEvents(t, pool, 3*50, cutoff.Add(-time.Hour))
	ctx, cancel := context.WithCancel(t.Context())
	pause := func(ctx context.Context) error {
		cancel()
		return pauseBetweenBatches(ctx)
	}
	n, err := purger(t, pool, 50, pause).purgeMemberEvents(ctx, cutoff)
	if n != 50 || err == nil {
		t.Errorf("prune = %d, %v; want 50 and the context's error", n, err)
	}
	if left := countMemberEvents(t, pool, "true"); left != 100 {
		t.Errorf("%d rows left, want 100", left)
	}
}

// TestPurgeJobMemberEvents: the hourly purge job removes member events past member_events_ttl.
func TestPurgeJobMemberEvents(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	r := &discordtest.Rest{}
	c := discordtest.Client(r)
	logs := &logRecorder{notify: make(chan slog.Record, 10)}
	log := slog.New(logs)
	ttl := 30 * 24 * time.Hour
	m := New(Deps{
		Settings: core.Fixed(Settings{CacheTTL: time.Hour, LogTTL: 24 * time.Hour, MemberEventsTTL: ttl}),
		Shared:   core.Fixed(core.Shared{}), DB: pool, Posts: logpost.New(r, clock, log), Caches: c.Caches, Self: c,
		Native: nativeCases(false), Now: clock, Copies: CopyConfig{DB: pool}, Log: log,
	})
	seedMemberEvents(t, pool, 4, clock().Add(-ttl-time.Hour))
	seedMemberEvents(t, pool, 2, clock().Add(-ttl+time.Hour))

	if err := m.purge(t.Context()); err != nil {
		t.Fatal(err)
	}
	rec := waitLog(t, logs.notify)
	var rows int64
	rec.Attrs(func(a slog.Attr) bool {
		if a.Key == "rows" {
			rows = a.Value.Int64()
		}
		return true
	})
	if rec.Message != "purged member events" || rows != 4 {
		t.Errorf("log = %q rows=%d, want purged member events, 4", rec.Message, rows)
	}
	if left := countMemberEvents(t, pool, "at > $1", clock().Add(-ttl)); left != 2 || countMemberEvents(t, pool, "true") != 2 {
		t.Errorf("rows left = %d, want only the 2 newer ones", left)
	}
}

// TestAuditTargetCached: a kick whose target is still in the member cache records their names.
func TestAuditTargetCached(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	target := authorID
	h.client.Caches.AddMember(discord.Member{
		User:    discord.User{ID: target, Username: authorName, GlobalName: strPtr("One"), Avatar: strPtr("abc")},
		Nick:    strPtr("nick"),
		GuildID: guildID,
	})
	entryAt := sentAt(100)
	h.svc.OnEvent(discordtest.AuditLogEntry(h.client, guildID, discord.AuditLogEntry{
		ID: snowflake.New(entryAt), ActionType: discord.AuditLogEventMemberKick, TargetID: &target, UserID: moderatorID,
	}))
	want := []eventRow{{
		GuildID: int64(guildID), UserID: int64(target), Kind: EventKicked, Username: authorName, GlobalName: strPtr("One"),
		Nick: strPtr("nick"), Avatar: strPtr("abc"), ModeratorID: int64Ptr(moderatorID),
		AuditEntryID: int64Ptr(snowflake.New(entryAt)), EventAt: entryAt,
	}}
	if got := memberEvents(t, h.db); !reflect.DeepEqual(got, want) {
		t.Errorf("member events =\n %+v\nwant\n %+v", got, want)
	}
}

// TestPruneMemberEventsOutOfOrder: the bound is the ID of the earliest row recorded since the
// cutoff, found once. Older rows with IDs above it (concurrent inserts) stay for a later run,
// and rows inserted while the purge runs are never touched.
func TestPruneMemberEventsOutOfOrder(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	cutoff := clock()
	old, recent := cutoff.Add(-time.Hour), cutoff.Add(time.Minute)
	seedMemberEvents(t, pool, 5, old)                   // below the bound: pruned
	seedMemberEvents(t, pool, 1, recent.Add(time.Hour)) // recorded since the cutoff, but not the earliest
	seedMemberEvents(t, pool, 1, recent)                // the earliest since the cutoff: the bound
	seedMemberEvents(t, pool, 3, old)                   // old, but above the bound: kept this run
	pause := func(ctx context.Context) error {          // old rows arriving mid-purge, above the bound
		_, err := pool.Exec(ctx, `INSERT INTO member_events (guild_id, user_id, kind, names_folded, event_at, at)
			SELECT 1, g, 'joined', '', $1, $1 FROM generate_series(1, 4) AS g`, old)
		return err
	}
	n, err := purger(t, pool, 2, pause).purgeMemberEvents(t.Context(), cutoff)
	if err != nil {
		t.Fatal(err)
	}
	// Five old rows and the newer one below the bound: the newer one is the jitter the
	// bound accepts, in practice rows milliseconds apart.
	if n != 6 {
		t.Errorf("pruned %d, want the 6 rows below the bound", n)
	}
	if left := countMemberEvents(t, pool, "true"); left != 1+3+3*4 {
		t.Errorf("%d rows left, want the bound, the 3 above it and 12 inserted during the purge", left)
	}
	if bound := countMemberEvents(t, pool, "at = $1", recent); bound != 1 {
		t.Errorf("bound row kept %d times, want once", bound)
	}
}

// TestPruneMemberEventsPlan checks the batch statement's plan by shape in the normal suite, on an
// analysed table big enough for the planner to prefer a full scan where it can: the batch's ids
// and the delete both come from the primary key, with no sequential scan. `make test-scale`
// checks it at production size (TestScalePurgePlans).
func TestPruneMemberEventsPlan(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	seedMemberEvents(t, pool, 50000, clock().Add(-time.Hour))
	if _, err := pool.Exec(t.Context(), `ANALYZE member_events`); err != nil {
		t.Fatal(err)
	}
	var out []byte
	if err := pool.QueryRow(t.Context(), "EXPLAIN (FORMAT JSON) "+generatedQuery(t, "purgeMemberEventsBatch"),
		40000, purgeBatch).Scan(&out); err != nil {
		t.Fatal(err)
	}
	var doc []struct{ Plan planNode }
	if err := json.Unmarshal(out, &doc); err != nil || len(doc) != 1 {
		t.Fatalf("plan %s: %v", out, err)
	}
	pkey := 0
	for _, n := range doc[0].Plan.all() {
		if n.Relation == "member_events" && strings.HasSuffix(n.Type, "Seq Scan") {
			t.Errorf("sequential scan of member_events in %s", out)
		}
		if n.Index == "member_events_pkey" {
			pkey++
		}
	}
	if pkey < 2 {
		t.Errorf("%d primary key scans, want the batch's and the delete's: %s", pkey, out)
	}
}

// TestAuditTargetRecentlyLeft: a kick or ban entry whose target the leave already took out of
// the member cache is named from the recently-left list, with the names the leave recorded.
func TestAuditTargetRecentlyLeft(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	user := discord.User{ID: authorID, Username: authorName, GlobalName: strPtr("One"), Avatar: strPtr("abc")}
	h.svc.OnEvent(discordtest.MemberLeave(h.client, guildID, user, discord.Member{User: user, Nick: strPtr("nick")}))
	target := authorID
	entryAt := clock().Add(-5 * time.Second)
	h.svc.OnEvent(discordtest.AuditLogEntry(h.client, guildID, discord.AuditLogEntry{
		ID: snowflake.New(entryAt), ActionType: discord.AuditLogEventMemberBanAdd, TargetID: &target, UserID: moderatorID,
	}))
	got := memberEvents(t, h.db)
	want := eventRow{
		GuildID: int64(guildID), UserID: int64(target), Kind: EventBanned, Username: authorName, GlobalName: strPtr("One"),
		Nick: strPtr("nick"), Avatar: strPtr("abc"), ModeratorID: int64Ptr(moderatorID),
		AuditEntryID: int64Ptr(snowflake.New(entryAt)), EventAt: entryAt,
	}
	if len(got) != 2 || got[0].Kind != EventLeft || !reflect.DeepEqual(got[1], want) {
		t.Errorf("member events =\n %+v\nwant the left row, then\n %+v", got, want)
	}
}
