package mod

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/auditlog"
	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/logpost"
	"github.com/hazptr/kei-kun/internal/people/peopletest"
)

// otherBot is another moderation bot.
const otherBot = snowflake.ID(1215000000000000040)

// switched is the module's settings, which a test changes.
type switched struct{ off atomic.Bool }

func (s *switched) Current() Settings { return Settings{NativeCases: !s.off.Load()} }

// nativeEnv is a banEnv with native cases on.
type nativeEnv struct {
	banEnv
	set *switched
}

func newNativeEnv(t *testing.T, o envOpts) nativeEnv {
	t.Helper()
	set := &switched{}
	o.own = set
	return nativeEnv{banEnv: newBanEnvWith(t, o), set: set}
}

// started is newNativeEnv after its first reading, from which on it knows how far it read.
func started(t *testing.T) nativeEnv {
	t.Helper()
	e := newNativeEnv(t, envOpts{})
	e.read(t)
	e.clock.Advance(nativeOverlap)
	return e
}

func (e nativeEnv) restarted() nativeEnv {
	e.banEnv = e.banEnv.restarted()
	return e
}

// read takes a step of the job.
func (e nativeEnv) read(t *testing.T) {
	t.Helper()
	e.mod.nativeStep(t.Context())
}

// entry is the n-th audit log entry made at.
func entry(kind discord.AuditLogEvent, target, by snowflake.ID, at time.Time, n int) discord.AuditLogEntry {
	return discord.AuditLogEntry{ID: snowflake.New(at) + snowflake.ID(n), ActionType: kind, TargetID: &target, UserID: by}
}

// bans are n bans by another bot of the users from 1000 on, a millisecond apart from at.
func bans(at time.Time, n int) []discord.AuditLogEntry {
	out := make([]discord.AuditLogEntry, n)
	for i := range out {
		out[i] = entry(discord.AuditLogEventMemberBanAdd, snowflake.ID(1000+i), otherBot, at.Add(time.Duration(i)*time.Millisecond), 0)
	}
	return out
}

func (e nativeEnv) event(entry discord.AuditLogEntry) {
	e.host.OnEvent(discordtest.AuditLogEntry(e.client, discordtest.GuildID, entry))
}

// wantEntries checks that each of entries has exactly one case, and that the cases are numbered from 1
// without a gap.
func (e nativeEnv) wantEntries(t *testing.T, entries []discord.AuditLogEntry) {
	t.Helper()
	rows, err := e.pool.Query(t.Context(), `SELECT number, audit_entry_id FROM cases ORDER BY number`)
	if err != nil {
		t.Fatal(err)
	}
	type numbered struct {
		Number int
		Entry  int64
	}
	got, err := pgx.CollectRows(rows, pgx.RowToStructByPos[numbered])
	if err != nil {
		t.Fatal(err)
	}
	want := map[int64]bool{}
	for i := range entries {
		want[db.ID64(entries[i].ID)] = true
	}
	for i, c := range got {
		if c.Number != i+1 {
			t.Fatalf("case %d after case %d: a number skipped", c.Number, i)
		}
		if !want[c.Entry] {
			t.Errorf("case %d of entry %d: a second one, or not to be recorded", c.Number, c.Entry)
		}
		delete(want, c.Entry)
	}
	if len(want) > 0 {
		t.Errorf("%d of %d entries without a case", len(want), len(entries))
	}
}

func auditReads(e nativeEnv) int {
	n := 0
	for _, m := range e.rest.Methods() {
		if m == discordtest.MethodGetAuditLog {
			n++
		}
	}
	return n
}

// TestNativeOnce: one entry arriving by event, by the event's replay and by reading the log, before
// and after a restart, in every order: one case, one number, one post.
func TestNativeOnce(t *testing.T) {
	t.Parallel()
	ways := []string{"event", "replay", "read", "restart and read"}
	var orders [][]string
	var permute func(done, left []string)
	permute = func(done, left []string) {
		if len(left) == 0 {
			orders = append(orders, slices.Clone(done))
			return
		}
		for i := range left {
			permute(append(slices.Clone(done), left[i]), slices.Delete(slices.Clone(left), i, i+1))
		}
	}
	permute(nil, ways)
	for _, order := range orders {
		t.Run(strings.Join(order, ", "), func(t *testing.T) {
			t.Parallel()
			e := started(t)
			ban := entry(discord.AuditLogEventMemberBanAdd, memberID, staffID, e.clock.Now(), 0)
			e.rest.AddAuditEntries(ban)
			for i, way := range order {
				switch way {
				case "event", "replay":
					if err := e.mod.onAudit(t.Context(), discordtest.AuditLogEntry(e.client, discordtest.GuildID, ban)); err != nil {
						t.Fatal(err)
					}
				case "restart and read":
					e = e.restarted()
					e.read(t)
				default:
					e.clock.Advance(nativeEvery)
					e.read(t)
				}
				if n := e.countCases(t); n != 1 {
					t.Fatalf("%d cases after %q", n, order[:i+1])
				}
			}
			if err := e.antispamCase(t.Context()); err != nil {
				t.Fatal(err)
			}
			if c := e.getCase(t, 2); c.Source != cases.SourceAntispam {
				t.Errorf("case 2 %+v, want the next one: the entry took one number", c)
			}
			if n := e.casePosts(t); n != 1 {
				t.Errorf("%d posts, want one", n)
			}
		})
	}
}

// TestNativeAtOnce: the entries' events, each twice, and the reading at the same time as the bot's own
// cases and temporary bans of the same users: one case each, no number skipped, nobody stuck. On a
// busy host an event may wait for the reading past its time; the job then reads its entry again.
func TestNativeAtOnce(t *testing.T) {
	t.Parallel()
	e := started(t)
	const n = 120
	all := bans(e.clock.Now(), n)
	e.rest.AddAuditEntries(all...)
	for i := range n / 4 {
		if _, err := e.pool.Exec(t.Context(), `INSERT INTO scheduled_actions (guild_id, action, target_id, run_at, wake_at)
			SELECT $1, 'unban', $2, now() + interval '9 years', now() + interval '9 years'`,
			db.ID64(discordtest.GuildID), 1000+i*4); err != nil {
			t.Fatal(err)
		}
	}
	events := append(slices.Clone(all), all...)
	rand.Shuffle(len(events), func(i, j int) { events[i], events[j] = events[j], events[i] })
	work := make(chan discord.AuditLogEntry)
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			for entry := range work {
				err := e.mod.onAudit(t.Context(), discordtest.AuditLogEntry(e.client, discordtest.GuildID, entry))
				if err != nil && !errors.Is(err, context.DeadlineExceeded) {
					t.Error(err)
				}
			}
		})
	}
	wg.Go(func() {
		e.clock.Advance(nativeEvery)
		e.read(t)
	})
	for _, entry := range events {
		work <- entry
	}
	close(work)
	wg.Wait()
	for range 5 { // each with a new minute's requests
		if !e.mod.native.missed.Load() && len(e.mod.native.readings) == 0 {
			break
		}
		e.clock.Advance(time.Minute)
		e.read(t)
	}
	e.wantEntries(t, all)
	if n := e.mod.native.failed.Load(); n != 0 {
		t.Errorf("the reading failed %d times", n)
	}
	var asleep int
	if err := e.pool.QueryRow(t.Context(), `SELECT count(*) FROM scheduled_actions WHERE wake_at > now() + interval '1 year'`).Scan(&asleep); err != nil || asleep != 0 {
		t.Errorf("%d temporary bans not looked at (err %v)", asleep, err)
	}
}

// TestNativeSameMoment: an entry whose case another transaction is opening: whoever comes second waits
// for it, takes no number if it commits and opens the case if it doesn't. A page goes on with the rest.
func TestNativeSameMoment(t *testing.T) {
	t.Parallel()
	for _, way := range []string{"event", "read"} {
		for _, commits := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, commits %v", way, commits), func(t *testing.T) {
				t.Parallel()
				e := started(t)
				all := bans(e.clock.Now(), 3)
				tx, err := e.pool.Begin(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback(context.WithoutCancel(t.Context())) //nolint:errcheck // committed or not
				a, _ := auditlog.Parse(all[0])
				_, ok, err := e.mod.openNative(t.Context(), tx, all[0].ID, a)
				if err != nil || !ok {
					t.Fatal(ok, err)
				}
				e.rest.AddAuditEntries(all...)
				e.clock.Advance(nativeEvery)
				done := make(chan struct{})
				go func() {
					defer close(done)
					if way == "event" {
						e.event(all[0])
						return
					}
					e.read(t)
				}()
				e.waitBlocked(t)
				if commits {
					err = tx.Commit(t.Context())
				} else {
					err = tx.Rollback(t.Context())
				}
				if err != nil {
					t.Fatal(err)
				}
				<-done
				want, posts := all, 3
				if way == "event" {
					want, posts = all[:1], 1
				}
				if commits { // the other's to post
					posts--
				}
				e.wantEntries(t, want)
				if n := e.casePosts(t); n != posts {
					t.Errorf("%d posts, want %d", n, posts)
				}
			})
		}
	}
}

// waitBlocked waits until a statement of this test's waits for a lock.
func (e nativeEnv) waitBlocked(t *testing.T) {
	t.Helper()
	for range 2000 {
		var n int
		if err := e.pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity
			WHERE wait_event_type = 'Lock' AND datname = current_database() AND query LIKE '%CreateAuditCase%'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("nothing waits")
}

// TestNativeStops: the reading of three pages stopped before and after each request and between the
// cases of a page: the next start reads the rest, one case each.
func TestNativeStops(t *testing.T) {
	t.Parallel()
	const n = 2*nativePage + 20
	run := func(t *testing.T, stop int) (points int) {
		t.Helper()
		e := started(t)
		all := bans(e.clock.Now(), n)
		e.rest.AddAuditEntries(all...)
		e = e.restarted()
		points = len(e.crashing(stop, func() { e.read(t) }))
		if stop >= 0 {
			e.wantPrefix(t)
			e = e.restarted()
			e.clock.Advance(time.Second)
			e.read(t)
		}
		e.wantEntries(t, all)
		return points
	}
	points := run(t, -1)
	for stop := 0; stop < points; stop += 23 { // not a divisor of a page's points: both sides of a request, and within pages
		t.Run(fmt.Sprint(stop), func(t *testing.T) { t.Parallel(); run(t, stop) })
	}
}

// wantPrefix checks that a stop left whole pages.
func (e nativeEnv) wantPrefix(t *testing.T) {
	t.Helper()
	if n := e.countCases(t); n%nativePage != 0 && n != 2*nativePage+20 {
		t.Errorf("%d cases after a stop, want whole pages", n)
	}
}

// TestNativeDowntime: what happened while the bot was down has cases after its start, up to 7 days
// back; the mod log is told once what is older. A new server's past has none, and a quiet one's
// cursors don't grow old.
func TestNativeDowntime(t *testing.T) {
	t.Parallel()
	t.Run("hours", func(t *testing.T) {
		t.Parallel()
		e := started(t)
		all := bans(e.clock.Now().Add(time.Hour), 3)
		e.rest.AddAuditEntries(all...)
		e.clock.Advance(5 * time.Hour)
		e = e.restarted()
		e.read(t)
		e.wantEntries(t, all)
		if lines := e.logLines(t); len(lines) != 0 {
			t.Errorf("mod log %q", lines)
		}
	})
	t.Run("weeks", func(t *testing.T) {
		t.Parallel()
		e := started(t)
		e.rest.AddAuditEntries(bans(e.clock.Now().Add(time.Hour), 3)...)
		e.clock.Advance(9 * 24 * time.Hour)
		floor := e.clock.Now().Add(-nativeMaxAge)
		all := bans(floor.Add(time.Minute), 3)
		e.rest.AddAuditEntries(all...)
		want := []string{fmt.Sprintf("Actions in Discord before <t:%d:f>: no cases.", floor.Unix())}
		for range 2 {
			e = e.restarted()
			e.read(t)
			e.wantEntries(t, all)
			if lines := e.logLines(t); !slices.Equal(lines, want) {
				t.Errorf("mod log %q, want %q", lines, want)
			}
			e.clock.Advance(time.Hour)
		}
	})
	t.Run("new server", func(t *testing.T) {
		t.Parallel()
		e := newNativeEnv(t, envOpts{})
		e.rest.AddAuditEntries(bans(testNow().Add(-time.Hour), 3)...)
		e.read(t)
		if n := e.countCases(t); n != 0 {
			t.Errorf("%d cases from before", n)
		}
		all := bans(testNow().Add(time.Second), 1) // its event lost
		e.rest.AddAuditEntries(all...)
		e.clock.Advance(nativeEvery)
		e.read(t)
		e.wantEntries(t, all)
	})
	t.Run("resumed", func(t *testing.T) { // the module was off meanwhile
		t.Parallel()
		e := started(t)
		e.rest.AddAuditEntries(bans(e.clock.Now().Add(time.Hour), 3)...)
		e.clock.Advance(5 * time.Hour)
		e = e.restarted()
		if err := e.mod.Resume(t.Context()); err != nil {
			t.Fatal(err)
		}
		e.read(t)
		all := bans(e.clock.Now().Add(time.Second), 1)
		e.rest.AddAuditEntries(all...)
		e.clock.Advance(nativeEvery)
		e.read(t)
		e.wantEntries(t, all)
	})
	t.Run("quiet server", func(t *testing.T) {
		t.Parallel()
		e := started(t)
		for range 10 * 24 {
			e.clock.Advance(time.Hour)
			e.read(t)
		}
		e.clock.Advance(6 * 24 * time.Hour)
		e = e.restarted()
		e.read(t)
		if lines := e.logLines(t); len(lines) != 0 {
			t.Errorf("mod log %q", lines)
		}
	})
}

// TestNativeBudget: 1,000 entries a minute, the types in turn, until all are read.
func TestNativeBudget(t *testing.T) {
	t.Parallel()
	e := started(t)
	all := bans(e.clock.Now(), 2350)
	all = append(all, entry(discord.AuditLogEventMemberBanRemove, memberID, staffID, e.clock.Now(), 1))
	e.rest.AddAuditEntries(all...)
	e.clock.Advance(nativeEvery)
	before := auditReads(e)
	e.read(t)
	if n := auditReads(e) - before; n != nativePages {
		t.Errorf("%d requests at once, want %d", n, nativePages)
	}
	first := e.countCases(t)
	if first > nativePages*nativePage {
		t.Errorf("%d cases in the first minute", first)
	}
	var unbans int
	if err := e.pool.QueryRow(t.Context(), `SELECT count(*) FROM cases WHERE action = 'unban'`).Scan(&unbans); err != nil || unbans != 1 {
		t.Errorf("%d unbans in the first minute (err %v), want it beside the bans", unbans, err)
	}
	e.clock.Advance(59 * time.Second)
	e.read(t)
	if n := e.countCases(t); n != first {
		t.Errorf("%d cases more within the minute", n-first)
	}
	for minutes := 2; e.countCases(t) < len(all); minutes++ {
		if minutes > 4 {
			t.Fatalf("%d of %d cases after 4 minutes", e.countCases(t), len(all))
		}
		e.clock.Advance(time.Minute)
		e.read(t)
	}
	e.wantEntries(t, all)
}

// TestNativeOverlap: an entry that shows up in the log after a newer one was read has its case, up to
// a minute late.
func TestNativeOverlap(t *testing.T) {
	t.Parallel()
	for late, want := range map[time.Duration]int{50 * time.Second: 2, 70 * time.Second: 1} {
		t.Run(late.String(), func(t *testing.T) {
			t.Parallel()
			e := started(t)
			at := e.clock.Now().Add(10 * time.Minute)
			e.clock.Advance(11 * time.Minute)
			e.rest.AddAuditEntries(entry(discord.AuditLogEventMemberBanAdd, memberID, staffID, at, 0))
			e.mod.native.missed.Store(true)
			e.read(t)
			e.rest.AddAuditEntries(entry(discord.AuditLogEventMemberBanAdd, staffID, otherBot, at.Add(-late), 0))
			e.mod.native.missed.Store(true)
			e.read(t)
			if n := e.countCases(t); n != want {
				t.Errorf("%d cases, want %d", n, want)
			}
		})
	}
}

// TestNativeLost: a dropped event and a failed handler have the log read at once; a gap nothing
// reports, within nativeEvery.
func TestNativeLost(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		lose func(t *testing.T, e nativeEnv, ban discord.AuditLogEntry)
		wait time.Duration
	}{
		{"dropped", func(_ *testing.T, e nativeEnv, _ discord.AuditLogEntry) {
			e.mod.EventsDropped(t.Context(), core.EventDrops{Events: map[string]int64{"GuildAuditLogEntryCreate": 1}})
		}, 0},
		{"handler failed", func(t *testing.T, e nativeEnv, ban discord.AuditLogEntry) {
			t.Helper()
			e.p.set(func(string) error { return errors.New("no database") })
			if err := e.mod.onAudit(t.Context(), discordtest.AuditLogEntry(e.client, discordtest.GuildID, ban)); err == nil {
				t.Error("no error")
			}
			e.p.set(nil)
		}, 0},
		{"gap", func(*testing.T, nativeEnv, discord.AuditLogEntry) {}, nativeEvery},
		{"others dropped", func(_ *testing.T, e nativeEnv, _ discord.AuditLogEntry) {
			e.mod.EventsDropped(t.Context(), core.EventDrops{Events: map[string]int64{"GuildMessageCreate": 1}})
		}, nativeEvery},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newNativeEnv(t, envOpts{})
			e.read(t)
			all := bans(testNow().Add(time.Second), 1)
			e.rest.AddAuditEntries(all...)
			tt.lose(t, e, all[0])
			if tt.wait > 0 {
				e.clock.Advance(tt.wait - time.Second)
				e.read(t)
				if n := e.countCases(t); n != 0 {
					t.Errorf("%d cases early", n)
				}
				e.clock.Advance(time.Second)
			}
			e.read(t)
			e.wantEntries(t, all)
		})
	}
}

// TestNativeFailures: a failed request is tried again after a while, twice as long each time, with
// nothing lost.
func TestNativeFailures(t *testing.T) {
	t.Parallel()
	e := started(t)
	all := bans(e.clock.Now(), 3)
	e.rest.AddAuditEntries(all...)
	e.p.set(func(point string) error {
		if point == before+discordtest.MethodGetAuditLog {
			return discordtest.RESTError(http.StatusServiceUnavailable, 0)
		}
		return nil
	})
	e.clock.Advance(nativeEvery)
	var waits []time.Duration
	last := e.clock.Now()
	for range 20 * 60 {
		failed := e.mod.native.failed.Load()
		e.read(t)
		if e.mod.native.failed.Load() != failed {
			waits = append(waits, e.clock.Now().Sub(last))
			last = e.clock.Now()
		}
		e.clock.Advance(time.Second)
	}
	if want := []time.Duration{0, time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute}; !slices.Equal(waits, want) {
		t.Errorf("tried after %v, want %v", waits, want)
	}
	if n := e.mod.native.failed.Load(); n < failingAfter {
		t.Errorf("%d failures, want Health to say so", n)
	}
	e.p.set(nil)
	e.clock.Advance(nativeEvery)
	e.read(t)
	e.wantEntries(t, all)
	if n := e.mod.native.failed.Load(); n != 0 {
		t.Errorf("%d failures after a reading", n)
	}
}

// TestNativeWaits: no request before the bot knows its ID, whose entries it would take for others', or
// during a global rate limit.
func TestNativeWaits(t *testing.T) {
	t.Parallel()
	e := newNativeEnv(t, envOpts{global: fixedLimit{testNow().Add(time.Minute)}})
	e.read(t)
	deps := e.deps
	deps.Self, deps.Global = noSelf{}, nil
	m := New(deps)
	m.nativeStep(t.Context())
	if n := auditReads(e); n != 0 {
		t.Errorf("%d requests, want none", n)
	}
	ban := entry(discord.AuditLogEventMemberBanAdd, memberID, discordtest.SelfID, testNow(), 0)
	if err := m.onAudit(t.Context(), discordtest.AuditLogEntry(e.client, discordtest.GuildID, ban)); err != nil || e.countCases(t) != 0 {
		t.Errorf("%d cases (err %v) before the bot knows its ID", e.countCases(t), err)
	}
	e.clock.Advance(time.Minute)
	e.read(t)
	if auditReads(e) == 0 {
		t.Error("nothing read after the limit")
	}
}

// TestNativeSwitch: with the setting off nothing has a case, also not once it is on again, or after a
// stop in between; from then on everything has.
func TestNativeSwitch(t *testing.T) {
	t.Parallel()
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprintf("restart %v", restart), func(t *testing.T) {
			t.Parallel()
			e := started(t)
			e.set.off.Store(true)
			requests := auditReads(e)
			for i := range 3 {
				e.read(t)
				ban := entry(discord.AuditLogEventMemberBanAdd, snowflake.ID(2000+i), staffID, e.clock.Now(), 0)
				e.rest.AddAuditEntries(ban)
				e.event(ban)
				e.clock.Advance(nativeEvery)
			}
			if restart {
				e = e.restarted()
				e.read(t)
			}
			if n := auditReads(e); n != requests {
				t.Errorf("%d requests while off", n-requests)
			}
			e.clock.Advance(time.Second)
			e.set.off.Store(false)
			e.read(t)
			if n := e.countCases(t); n != 0 {
				t.Errorf("%d cases from while it was off", n)
			}
			all := bans(e.clock.Now().Add(time.Second), 2)
			e.rest.AddAuditEntries(all...)
			e.event(all[1])
			e.clock.Advance(nativeEvery)
			e.read(t)
			e.wantEntries(t, all)
		})
	}
}

// TestNativeKinds: what each kind of entry becomes, by event and by reading, and which have no case.
func TestNativeKinds(t *testing.T) {
	t.Parallel()
	at := testNow().Add(2 * time.Minute)
	until := at.Add(time.Hour)
	timeout := func(by snowflake.ID, n int, change string) discord.AuditLogEntry {
		e := entry(discord.AuditLogEventMemberUpdate, memberID, by, at, n)
		e.Changes = []discord.AuditLogChange{{Key: discord.AuditLogChangeKeyCommunicationDisabledUntil, NewValue: []byte(change)}}
		return e
	}
	reason := func(e discord.AuditLogEntry, s string) discord.AuditLogEntry { e.Reason = &s; return e }
	set := fmt.Sprintf("%q", until.Format(time.RFC3339))
	for _, tt := range []struct {
		name string
		in   discord.AuditLogEntry
		want *cases.Case // nil for none
	}{
		{
			"ban", reason(entry(discord.AuditLogEventMemberBanAdd, memberID, staffID, at, 1), "spam"),
			&cases.Case{Action: "ban", ModeratorID: staffID, Reason: "spam"},
		},
		{"unban", entry(discord.AuditLogEventMemberBanRemove, memberID, staffID, at, 1), &cases.Case{Action: "unban", ModeratorID: staffID}},
		{
			"kick by another bot", reason(entry(discord.AuditLogEventMemberKick, memberID, otherBot, at, 1), "[someone] raid"),
			&cases.Case{Action: "kick", ModeratorID: otherBot, Reason: "[someone] raid"},
		},
		{"timeout", timeout(staffID, 1, set), &cases.Case{Action: "timeout", ModeratorID: staffID, ExpiresAt: &until}},
		{"timeout removed", timeout(staffID, 1, "null"), &cases.Case{Action: "untimeout", ModeratorID: staffID}},
		{"nobody named", entry(discord.AuditLogEventMemberBanAdd, memberID, 0, at, 1), &cases.Case{Action: "ban"}},
		{
			"odd reason", reason(entry(discord.AuditLogEventMemberKick, memberID, staffID, at, 1), "a\x00b"+strings.Repeat("é", cases.MaxReason)),
			&cases.Case{Action: "kick", ModeratorID: staffID, Reason: "ab" + strings.Repeat("é", cases.MaxReason-3) + "…"},
		},
		{"the bot's own ban", entry(discord.AuditLogEventMemberBanAdd, memberID, discordtest.SelfID, at, 1), nil},
		{"the bot's own timeout", timeout(discordtest.SelfID, 1, set), nil},
		{"nickname", entry(discord.AuditLogEventMemberUpdate, memberID, staffID, at, 1), nil},
		{"prune", entry(discord.AuditLogEventMemberPrune, memberID, staffID, at, 1), nil},
	} {
		for _, way := range []string{"event", "read"} {
			t.Run(tt.name+"/"+way, func(t *testing.T) {
				t.Parallel()
				e := started(t)
				e.clock.Advance(2 * nativeEvery)
				if way == "event" {
					e.event(tt.in)
				} else {
					e.rest.AddAuditEntries(tt.in)
					e.read(t)
				}
				if tt.want == nil {
					if n := e.countCases(t); n != 0 {
						t.Errorf("%d cases, want none", n)
					}
					return
				}
				c := e.getCase(t, 1)
				if c.Action != tt.want.Action || c.ModeratorID != tt.want.ModeratorID || c.Reason != tt.want.Reason || c.TargetID != memberID ||
					c.Source != cases.SourceAudit || c.AuditEntryID != tt.in.ID || !c.At().Equal(at) ||
					(c.ExpiresAt == nil) != (tt.want.ExpiresAt == nil) || c.ExpiresAt != nil && !c.ExpiresAt.Equal(*tt.want.ExpiresAt) {
					t.Errorf("case %+v, want %+v", c, tt.want)
				}
				posts := e.modLogPosts(t)
				if len(posts) != 1 || posts[0][0].Timestamp == nil || !posts[0][0].Timestamp.Equal(at) {
					t.Fatalf("posts %+v, want one, of the entry's time", posts)
				}
				mod, _ := field(posts[0][0], "Moderator")
				if want := "Unknown"; (tt.want.ModeratorID == 0) != (mod == want) {
					t.Errorf("post's moderator %q", mod)
				}
			})
		}
	}
	t.Run("another server", func(t *testing.T) {
		t.Parallel()
		e := started(t)
		if err := e.mod.onAudit(t.Context(), discordtest.AuditLogEntry(e.client, 5, bans(at, 1)[0])); err != nil || e.countCases(t) != 0 {
			t.Errorf("%d cases, err %v", e.countCases(t), err)
		}
	})
}

// TestNativeFlood: 500 bans in a minute have 500 cases, five posts and a line for the rest; a stop
// posts the line at once.
func TestNativeFlood(t *testing.T) {
	t.Parallel()
	for _, stop := range []bool{false, true} {
		t.Run(fmt.Sprintf("stop %v", stop), func(t *testing.T) {
			t.Parallel()
			e := started(t)
			all := bans(e.clock.Now(), 500)
			e.rest.AddAuditEntries(all...)
			for i := range all {
				if i%2 == 0 {
					e.event(all[i])
				}
			}
			e.clock.Advance(30 * time.Second)
			e.mod.native.missed.Store(true)
			e.read(t)
			e.wantEntries(t, all)
			e.mod.postGroupLines(t.Context(), false)
			if lines := e.logLines(t); len(lines) != 0 {
				t.Errorf("mod log %q within the minute", lines)
			}
			if stop {
				if err := e.mod.Drain(t.Context()); err != nil {
					t.Fatal(err)
				}
			} else {
				e.clock.Advance(30 * time.Second)
				e.mod.postGroupLines(t.Context(), false)
			}
			if lines, want := e.logLines(t), []string{"Ban: 495 cases, 6 to 500."}; !slices.Equal(lines, want) {
				t.Errorf("mod log %q, want %q", lines, want)
			}
			if n := e.casePosts(t); n != groupPosts {
				t.Errorf("%d posts, want %d", n, groupPosts)
			}
			ban := entry(discord.AuditLogEventMemberBanAdd, memberID, otherBot, e.clock.Now(), 0)
			e.event(ban)
			if n := e.casePosts(t); n != groupPosts+1 {
				t.Errorf("%d posts, want a new minute's first", n)
			}
		})
	}
}

// TestPostGroups: each moderator and action has a group, at most maxGroups of them, the rest one per
// action.
func TestPostGroups(t *testing.T) {
	t.Parallel()
	var g postGroups
	now := testNow()
	number, own := 0, 0
	for i := range 200 {
		for _, action := range []string{"ban", "kick"} {
			for range groupPosts + 1 {
				number++
				if g.own(snowflake.ID(100+i), action, number, now) {
					own++
				}
			}
		}
	}
	if len(g.m) > maxGroups+2 {
		t.Errorf("%d groups", len(g.m))
	}
	if out := g.take(now.Add(groupSpan-time.Second), false); len(out) != 0 {
		t.Errorf("%d groups early", len(out))
	}
	counted := 0
	for _, p := range g.take(now.Add(groupSpan), false) {
		counted += p.cases
	}
	if own != (maxGroups+2)*groupPosts || own+counted != number || len(g.m) != 0 {
		t.Errorf("%d posts and %d counted of %d, %d groups left", own, counted, number, len(g.m))
	}
}

// TestNativeTempban: a temporary ban someone lifts, or lifts and bans again, outside the bot ends as
// lifted or permanent, whether the bot sees the event or reads the log.
func TestNativeTempban(t *testing.T) {
	t.Parallel()
	for _, way := range []string{"event", "read"} {
		for _, again := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, banned again %v", way, again), func(t *testing.T) {
				t.Parallel()
				e := started(t)
				e.tempban(t, time.Hour)
				at := e.clock.Now()
				entries := []discord.AuditLogEntry{entry(discord.AuditLogEventMemberBanRemove, memberID, staffID, at.Add(time.Second), 0)}
				want := "free cancelled tempban:lifted/0 unban(audit)"
				e.rest.Unban(memberID)
				if again {
					entries = append(entries, entry(discord.AuditLogEventMemberBanAdd, memberID, staffID, at.Add(2*time.Second), 0))
					e.rest.SetBan(memberID, "by hand")
				}
				select {
				case <-e.mod.woken:
				default:
				}
				if way == "event" {
					for _, x := range entries {
						e.event(x)
					}
				} else {
					e.rest.AddAuditEntries(entries...)
					e.clock.Advance(nativeEvery)
					e.read(t)
				}
				if len(e.mod.woken) != 1 {
					t.Error("the loop sleeps on")
				}
				e.looks(t)
				if again {
					want = "banned cancelled tempban:permanent/0 unban(audit) ban(audit)"
					// The types are read one after another.
					if way == "read" {
						want = "banned cancelled tempban:permanent/0 ban(audit) unban(audit)"
					}
				}
				e.wantState(t, want)
			})
		}
	}
}

// TestNativeRow: the dashboard shows an audit case at its entry's time, and nobody as its moderator when
// the entry names nobody.
func TestNativeRow(t *testing.T) {
	t.Parallel()
	ppl := &peopletest.Names{}
	e := newNativeEnv(t, envOpts{people: ppl})
	at := testNow().Add(-time.Hour)
	e.event(entry(discord.AuditLogEventMemberBanAdd, memberID, 0, at, 0))
	page := list(t, e.mod, "")
	if len(page.Items) != 1 || page.Items[0].ModeratorID != nil || !page.Items[0].CreatedAt.Equal(at) || page.Items[0].Source != cases.SourceAudit {
		t.Fatalf("rows %+v", page.Items)
	}
	if last := ppl.Last(); !slices.Equal(last, []snowflake.ID{memberID}) {
		t.Errorf("resolved %v, want the member alone", last)
	}
}

// readFails has every request for the audit log fail until the points are reset.
func (e nativeEnv) readFails() {
	e.p.set(func(point string) error {
		if point == before+discordtest.MethodGetAuditLog {
			return discordtest.RESTError(http.StatusForbidden, 0)
		}
		return nil
	})
}

// TestNativeSwitchUnseen: the setting switched off and on while the job waits, after a failure or for a
// global rate limit: what happened in between has no case, what comes after has, also over a restart.
func TestNativeSwitchUnseen(t *testing.T) {
	t.Parallel()
	for _, wait := range []string{"backoff", "rate limit", "backoff and restart"} {
		t.Run(wait, func(t *testing.T) {
			t.Parallel()
			limit := &movedLimit{}
			e := newNativeEnv(t, envOpts{global: limit})
			e.read(t)
			e.clock.Advance(nativeEvery)
			if wait == "rate limit" {
				limit.until = e.clock.Now().Add(8 * time.Minute)
			} else {
				e.readFails()
				for range 4 {
					e.read(t)
					e.clock.Advance(nativeEvery)
				}
				e.read(t)
				e.p.set(nil)
			}
			e.set.off.Store(true)
			e.clock.Advance(time.Second)
			e.read(t)
			e.rest.AddAuditEntries(entry(discord.AuditLogEventMemberBanAdd, memberID, staffID, e.clock.Now(), 0))
			e.clock.Advance(5 * time.Minute)
			e.set.off.Store(false)
			e.read(t)
			if wait == "backoff and restart" {
				e = e.restarted()
			}
			all := bans(e.clock.Now().Add(time.Second), 1)
			e.rest.AddAuditEntries(all...)
			e.clock.Advance(2 * nativeEvery)
			e.read(t)
			e.wantEntries(t, all)
			if n := e.casePosts(t); n != 1 {
				t.Errorf("%d posts, want one", n)
			}
		})
	}
}

// movedLimit is a global rate limit the test sets.
type movedLimit struct{ until time.Time }

func (l *movedLimit) Until() time.Time { return l.until }

// TestNativeSwitchFailed: a cursor that couldn't be moved as the setting came on is moved to then, not to
// when it could be.
func TestNativeSwitchFailed(t *testing.T) {
	t.Parallel()
	e := started(t)
	e.set.off.Store(true)
	e.read(t)
	e.clock.Advance(time.Minute)
	e.set.off.Store(false)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	e.mod.nativeStep(ctx)
	all := bans(e.clock.Now().Add(time.Second), 1) // its event lost
	e.rest.AddAuditEntries(all...)
	e.clock.Advance(time.Minute)
	e.read(t)
	e.read(t)
	e.wantEntries(t, all)
}

// TestNativeLongFailure: ten days in which the log couldn't be read lose nothing, so the mod log isn't
// told of a gap; the oldest cases are past nativeMaxAge.
func TestNativeLongFailure(t *testing.T) {
	t.Parallel()
	e := started(t)
	e.clock.Advance(nativeEvery)
	e.readFails()
	e.read(t)
	start := e.clock.Now()
	all := append(bans(start.Add(24*time.Hour), 1), bans(start.Add(9*24*time.Hour), 1)...)
	e.rest.AddAuditEntries(all...)
	for range 10 * 24 {
		e.clock.Advance(time.Hour)
		e.read(t)
	}
	e.p.set(nil)
	for range 3 {
		e.clock.Advance(nativeEvery)
		e.read(t)
	}
	e.wantEntries(t, all)
	if lines := e.logLines(t); len(lines) != 0 {
		t.Errorf("mod log %q", lines)
	}
}

// TestNativePermissionBack: once View Audit Log is back the log is read at once, and Health is fine.
func TestNativePermissionBack(t *testing.T) {
	t.Parallel()
	e := started(t)
	role := func(p discord.Permissions) {
		e.client.Caches.AddRole(discord.Role{ID: botRole, GuildID: discordtest.GuildID, Position: 10, Permissions: p})
	}
	role(botPermissions &^ discord.PermissionViewAuditLog)
	e.readFails()
	all := bans(e.clock.Now(), 1)
	e.rest.AddAuditEntries(all...)
	for range 5 {
		e.clock.Advance(nativeEvery)
		e.read(t)
	}
	role(botPermissions)
	e.p.set(nil)
	e.clock.Advance(time.Second)
	e.read(t)
	e.wantEntries(t, all)
	if h := e.mod.Health(t.Context()); len(h.Problems) != 0 {
		t.Errorf("health %+v", h.Problems)
	}
}

// slowPost posts only once a handler's time is over.
type slowPost struct{ caseStore }

func (s slowPost) Post(ctx context.Context, id int64, with logpost.Post) {
	time.Sleep(2100 * time.Millisecond)
	s.caseStore.Post(ctx, id, with)
}

// TestNativePostLate: a case committed at the end of the handler's time still has its post.
func TestNativePostLate(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, envOpts{own: core.Fixed(Settings{NativeCases: true}), wrap: func(s caseStore) caseStore { return slowPost{s} }})
	e.host.OnEvent(discordtest.AuditLogEntry(e.client, discordtest.GuildID, bans(testNow(), 1)[0]))
	if n := e.casePosts(t); n != 1 {
		t.Errorf("%d posts, want one", n)
	}
}

// TestNativeSkipsDashboard: the audit log's entries of an action taken on the dashboard, by event and by
// reading, open no case beside the action's own, nor a second post.
func TestNativeSkipsDashboard(t *testing.T) {
	t.Parallel()
	kinds := map[string][]discord.AuditLogEvent{
		ActionTimeout:   {discord.AuditLogEventMemberUpdate},
		ActionUntimeout: {discord.AuditLogEventMemberUpdate},
		ActionKick:      {discord.AuditLogEventMemberKick},
		ActionBan:       {discord.AuditLogEventMemberBanAdd},
		ActionTempban:   {discord.AuditLogEventMemberBanAdd},
		ActionSoftban:   {discord.AuditLogEventMemberBanAdd, discord.AuditLogEventMemberBanRemove},
		ActionUnban:     {discord.AuditLogEventMemberBanRemove},
	}
	for action, route := range memberRoutes() {
		t.Run(action, func(t *testing.T) {
			t.Parallel()
			e := started(t)
			e.ready(action)
			if got := e.send(t, route); got.status != http.StatusOK {
				t.Fatalf("%+v", got)
			}
			by := func(who snowflake.ID, n int) (out []discord.AuditLogEntry) {
				for i, kind := range kinds[action] {
					a := entry(kind, memberID, who, e.clock.Now(), n+i)
					if kind == discord.AuditLogEventMemberUpdate {
						end := "null"
						if action == ActionTimeout {
							end = fmt.Sprintf("%q", e.clock.Now().Add(time.Hour).Format(time.RFC3339))
						}
						a.Changes = []discord.AuditLogChange{{Key: discord.AuditLogChangeKeyCommunicationDisabledUntil, NewValue: []byte(end)}}
					}
					out = append(out, a)
				}
				return out
			}
			for _, tt := range []struct {
				who  snowflake.ID
				want int
			}{{discordtest.SelfID, 1}, {otherBot, 1 + len(kinds[action])}} { // the second shows the entries would count
				entries := by(tt.who, 10*tt.want)
				e.rest.AddAuditEntries(entries...)
				for _, a := range entries {
					e.event(a)
				}
				e.clock.Advance(nativeEvery)
				e.read(t)
				if n := e.countCases(t); n != tt.want {
					t.Errorf("%d cases after entries by %d, want %d", n, tt.who, tt.want)
				}
			}
		})
	}
}
