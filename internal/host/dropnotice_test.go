package host_test

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/dropnote"
	"github.com/hazptr/kei-kun/internal/gwext"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/logtest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// The tests of drop notices (ADR 0014 G17) run in a synctest bubble with the host's clock on
// the bubble's time, which also drives the drop period's timer.

// observer is a listener that is told of its dropped protected events.
type observer struct {
	*listener
	dropped func(ctx context.Context, d core.EventDrops)
}

var _ core.DropObserver = (*observer)(nil)

func (m *observer) EventsDropped(ctx context.Context, d core.EventDrops) { m.dropped(ctx, d) }

// notice is one EventsDropped call: what it was told, when, on which goroutine and whether its
// context had ended.
type notice struct {
	d      core.EventDrops
	at     time.Time
	gid    string
	ctxErr error
}

// notices records the EventsDropped calls; step, if set, is told of each one.
type notices struct {
	mu   sync.Mutex
	all  []notice
	step func(string)
}

func (n *notices) record(ctx context.Context, d core.EventDrops) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.all = append(n.all, notice{d: d, at: time.Now(), gid: goroutineID(), ctxErr: ctx.Err()})
	if n.step != nil {
		n.step("observer")
	}
}

func (n *notices) list() []notice {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.all)
}

// goroutineID is the calling goroutine's number, from its stack's header.
func goroutineID() string {
	b := make([]byte, 64)
	b = b[:runtime.Stack(b, false)]
	return strings.Fields(string(b))[1]
}

// steps records the order of calls across goroutines.
type steps struct {
	mu  sync.Mutex
	all []string
}

func (s *steps) add(step string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.all = append(s.all, step)
}

func (s *steps) list() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.all)
}

// dropFixture is a host whose module "obs" observes its drops, subscribed to message creates
// (content), deletes, bulk deletes, joins, leaves and audit entries (protected). Every handler
// call waits for release, so with one shard of 4 slots, once fill has run, every create and
// every protected event is dropped.
type dropFixture struct {
	h       *host.Host
	logs    *logtest.Log
	notices *notices
	release chan struct{}
	handled func() int
}

func newDropFixture(t *testing.T, mods ...core.Module) *dropFixture {
	t.Helper()
	h, l, _ := newHost(t, host.Config{Shards: 1, MaxQueue: 4})
	host.SetClock(h, time.Now)
	f := &dropFixture{h: h, logs: l, notices: &notices{}, release: make(chan struct{})}
	var mu sync.Mutex
	n := 0
	f.handled = func() int {
		mu.Lock()
		defer mu.Unlock()
		return n
	}
	wait := func(context.Context) error {
		<-f.release // a database outage: the handler doesn't return
		mu.Lock()
		defer mu.Unlock()
		n++
		return nil
	}
	obs := &observer{listener: &listener{name: "obs", listen: func(s *core.Subscriptions) {
		key := func(bot.Event) snowflake.ID { return 1 }
		core.On(s, func(e *events.GuildMessageCreate) snowflake.ID { return key(e) },
			func(ctx context.Context, _ *events.GuildMessageCreate) error { return wait(ctx) })
		core.On(s, func(e *events.GuildMessageDelete) snowflake.ID { return key(e) },
			func(ctx context.Context, _ *events.GuildMessageDelete) error { return wait(ctx) })
		core.On(s, func(e *gwext.GuildMessageDeleteBulk) snowflake.ID { return key(e) },
			func(ctx context.Context, _ *gwext.GuildMessageDeleteBulk) error { return wait(ctx) })
		core.On(s, func(e *events.GuildMemberJoin) snowflake.ID { return key(e) },
			func(ctx context.Context, _ *events.GuildMemberJoin) error { return wait(ctx) })
		core.On(s, func(e *events.GuildMemberLeave) snowflake.ID { return key(e) },
			func(ctx context.Context, _ *events.GuildMemberLeave) error { return wait(ctx) })
		core.On(s, func(e *events.GuildAuditLogEntryCreate) snowflake.ID { return key(e) },
			func(ctx context.Context, _ *events.GuildAuditLogEntryCreate) error { return wait(ctx) })
	}}, dropped: f.notices.record}
	mustRegister(t, h, append([]core.Module{obs}, mods...)...)
	start(t, h)
	return f
}

// fill starts one create (it waits for release) and queues three more creates (content's
// three quarters of the shard) and a delete (the last slot).
func (f *dropFixture) fill() {
	f.h.OnEvent(msg(1, 1, 1))
	synctest.Wait()
	for id := range snowflake.ID(3) {
		f.h.OnEvent(msg(id+2, 1, 1))
	}
	f.h.OnEvent(deleted(100))
}

func deleted(id snowflake.ID) bot.Event {
	return discordtest.GuildMessageDelete(nil, discordtest.GuildID, 1, id)
}

func joined(id snowflake.ID) bot.Event {
	return discordtest.MemberJoin(nil, discordtest.GuildID, discord.Member{User: discord.User{ID: id}})
}

func left(id snowflake.ID) bot.Event {
	return discordtest.MemberLeave(nil, discordtest.GuildID, discord.User{ID: id}, discord.Member{})
}

func bulk(id snowflake.ID) bot.Event {
	return discordtest.BulkDelete(nil, discordtest.GuildID, 1, id, id+1)
}

func audited(id snowflake.ID) bot.Event {
	return discordtest.AuditLogEntry(nil, discordtest.GuildID, discord.AuditLogEntry{ID: id})
}

// TestDropNoticePerPeriod: an observing owner's protected drops are reported once their period
// closes, a minute after the last, with the counts per type and the span, on a goroutine other
// than the gateway loop's and on a live context; content drops are not; the next report comes
// no sooner than 10 minutes after the previous one.
func TestDropNoticePerPeriod(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newDropFixture(t)
		f.fill()
		t0 := time.Now()
		f.h.OnEvent(msg(10, 1, 1)) // content: dropped, not noted
		f.h.OnEvent(deleted(101))
		f.h.OnEvent(deleted(102))
		f.h.OnEvent(joined(103))
		gateway := goroutineID()
		if got := healthOf(t, f.h, "obs").Host; got.Dropped != 4 || got.DroppedProtected != 3 {
			t.Fatalf("stats %+v, want 4 dropped, 3 protected", got)
		}

		time.Sleep(dropnote.Quiet - time.Second)
		synctest.Wait()
		if n := len(f.notices.list()); n != 0 {
			t.Fatalf("%d notices before the quiet minute, want none", n)
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		got := f.notices.list()
		want := core.EventDrops{Since: t0, Last: t0, Events: map[string]int64{"GuildMessageDelete": 2, "GuildMemberJoin": 1}}
		if len(got) != 1 || !sameDrops(got[0].d, want) {
			t.Fatalf("notices %+v, want one with %+v", got, want)
		}
		if got[0].gid == gateway || got[0].ctxErr != nil {
			t.Errorf("observer ran on goroutine %s (the gateway loop's is %s), context error %v; want another, live",
				got[0].gid, gateway, got[0].ctxErr)
		}
		first := got[0].at

		// A drop a minute later opens the next period; it reports 10 minutes after the first
		// report, not at its own quiet minute.
		time.Sleep(time.Minute)
		t2 := time.Now()
		f.h.OnEvent(deleted(104))
		time.Sleep(time.Until(first.Add(dropnote.Spacing)) - time.Second)
		synctest.Wait()
		if n := len(f.notices.list()); n != 1 {
			t.Fatalf("%d notices before the spacing passed, want 1", n)
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		got = f.notices.list()
		want = core.EventDrops{Since: t2, Last: t2, Events: map[string]int64{"GuildMessageDelete": 1}}
		if len(got) != 2 || !sameDrops(got[1].d, want) || got[1].at.Sub(first) < dropnote.Spacing {
			t.Fatalf("notices %+v, want a second with %+v at least 10 minutes after the first", got, want)
		}

		// Content drops alone report nothing.
		for id := range snowflake.ID(5) {
			f.h.OnEvent(msg(id+20, 1, 1))
		}
		time.Sleep(time.Hour)
		synctest.Wait()
		if n := len(f.notices.list()); n != 2 {
			t.Errorf("%d notices after content drops, want still 2", n)
		}
		close(f.release)
		shutdown(t, f.h)
		if n := len(f.notices.list()); n != 2 {
			t.Errorf("%d notices after Shutdown with nothing open or discarded, want still 2", n)
		}
	})
}

// sameDrops compares two notices; a nil Events equals an empty one.
func sameDrops(a, b core.EventDrops) bool {
	return a.Since.Equal(b.Since) && a.Last.Equal(b.Last) && a.Discarded == b.Discarded && maps.Equal(a.Events, b.Events)
}

// TestDropNoticeOnlyObservers: an owner without the capability, and the chain, record nothing;
// the observer hears only of its own drops.
func TestDropNoticeOnlyObservers(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		plain := &listener{name: "plain", listen: func(s *core.Subscriptions) {
			core.On(s, func(*events.GuildMessageDelete) snowflake.ID { return 1 },
				func(context.Context, *events.GuildMessageDelete) error {
					<-release
					return nil
				})
		}}
		f := newDropFixture(t, plain)
		f.fill() // plain: 100 runs and waits
		synctest.Wait()
		for id := range snowflake.ID(6) {
			f.h.OnEvent(deleted(id + 200)) // plain: 4 queued, then 2 dropped; obs: all 6 dropped
		}
		if got := healthOf(t, f.h, "plain").Host; got.DroppedProtected != 2 {
			t.Fatalf("plain dropped %d protected, want 2", got.DroppedProtected)
		}
		if host.HasDropPeriod(f.h, "plain") || !host.HasDropPeriod(f.h, "obs") {
			t.Errorf("drop periods: plain %v, obs %v; want only the observer's",
				host.HasDropPeriod(f.h, "plain"), host.HasDropPeriod(f.h, "obs"))
		}
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		got := f.notices.list()
		if len(got) != 1 || got[0].d.Events["GuildMessageDelete"] != 6 {
			t.Errorf("notices %+v, want one with obs's 6 deletes", got)
		}
		close(release)
		close(f.release)
		shutdown(t, f.h)
	})
}

// TestDropNoticeCapability: "drop notices" is listed for an observer that gets a drop period,
// not for one without subscriptions, which has nothing to drop.
func TestDropNoticeCapability(t *testing.T) {
	t.Parallel()
	h, l, _ := newHost(t, host.Config{})
	none := func(context.Context, core.EventDrops) {}
	mustRegister(t, h,
		&observer{listener: &listener{name: "subscribed", listen: func(s *core.Subscriptions) {
			core.On(s, func(*events.GuildMessageDelete) snowflake.ID { return 1 },
				func(context.Context, *events.GuildMessageDelete) error { return nil })
		}}, dropped: none},
		&observer{listener: &listener{name: "unsubscribed", listen: func(*core.Subscriptions) {}}, dropped: none})
	start(t, h)
	caps := map[string]string{}
	for _, r := range l.At(slog.LevelInfo, "module registered") {
		caps[r.Attrs["module"]] = r.Attrs["capabilities"]
	}
	if caps["subscribed"] != "[listener drop notices]" || caps["unsubscribed"] != "[listener]" {
		t.Errorf("capabilities %v, want drop notices for the subscribed observer only", caps)
	}
	if host.HasDropPeriod(h, "unsubscribed") {
		t.Error("the observer without subscriptions has a drop period")
	}
}

// TestDropNoticeAtShutdown: Shutdown closes the open period and tells the observer
// synchronously once the shards have returned and before Drain; the period's timer then
// reports nothing.
func TestDropNoticeAtShutdown(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		order := &steps{}
		f := newDropFixture(t, &drainer{name: "d", drain: func(context.Context) error {
			order.add("drain")
			return nil
		}})
		f.notices.step = order.add
		f.fill()
		t0 := time.Now()
		f.h.OnEvent(deleted(101))
		f.h.OnEvent(left(102))
		time.Sleep(30 * time.Second) // inside the quiet minute: the period is open
		f.h.OnEvent(audited(103))
		t1 := time.Now()

		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		done := make(chan error)
		go func() { done <- f.h.Shutdown(ctx) }()
		synctest.Wait()
		if s := order.list(); len(s) != 0 {
			t.Fatalf("steps %v while the shard runs, want none", s)
		}
		close(f.release)
		if err := <-done; err != nil {
			t.Fatalf("Shutdown: %v", err)
		}
		if n := f.handled(); n != 5 {
			t.Errorf("%d handled before Shutdown returned, want the 5 running and queued", n)
		}
		if s := order.list(); !slices.Equal(s, []string{"observer", "drain"}) {
			t.Errorf("steps %v, want the observer, then Drain", s)
		}
		got := f.notices.list()
		want := core.EventDrops{Since: t0, Last: t1, Events: map[string]int64{
			"GuildMessageDelete": 1, "GuildMemberLeave": 1, "GuildAuditLogEntryCreate": 1,
		}}
		if len(got) != 1 || !sameDrops(got[0].d, want) || got[0].ctxErr != nil {
			t.Fatalf("notices %+v, want one with %+v on a live context", got, want)
		}
		time.Sleep(time.Hour)
		synctest.Wait()
		if n := len(f.notices.list()); n != 1 {
			t.Errorf("%d notices an hour after Shutdown, want 1: the closed period's timer reports nothing", n)
		}
	})
}

// TestDropNoticeAtShutdownDiscarded: after a missed deadline the shutdown notice carries the
// discard count, with the open period's counts or alone (no span), still before Drain and by
// the deadline.
func TestDropNoticeAtShutdownDiscarded(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		drops bool
		want  func(t0 time.Time) core.EventDrops
	}{
		{"with drops", true, func(t0 time.Time) core.EventDrops {
			return core.EventDrops{Since: t0, Last: t0, Events: map[string]int64{"GuildMemberJoin": 1}, Discarded: 4}
		}},
		{"discard only", false, func(time.Time) core.EventDrops { return core.EventDrops{Discarded: 4} }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				order := &steps{}
				f := newDropFixture(t, &drainer{name: "d", drain: func(context.Context) error {
					order.add("drain")
					return nil
				}})
				f.notices.step = order.add
				f.fill() // one running, stuck; four queued
				t0 := time.Now()
				if tt.drops {
					f.h.OnEvent(joined(101))
				}
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				deadline, _ := ctx.Deadline()
				err := f.h.Shutdown(ctx)
				if !errors.Is(err, context.DeadlineExceeded) || !time.Now().Equal(deadline) {
					t.Errorf("Shutdown = %v at %v past its deadline, want the deadline's error by it", err, time.Since(deadline))
				}
				got := f.notices.list()
				if want := tt.want(t0); len(got) != 1 || !sameDrops(got[0].d, want) || got[0].ctxErr != nil {
					t.Errorf("notices %+v, want one with %+v on a live context", got, want)
				}
				if s := order.list(); !slices.Equal(s, []string{"observer", "drain"}) {
					t.Errorf("steps %v, want the observer, then Drain", s)
				}
				close(f.release)
				synctest.Wait()
			})
		})
	}
}

// TestDropNoticeNothingAtShutdown: with nothing dropped or discarded, Shutdown tells the
// observer nothing, and still drains.
func TestDropNoticeNothingAtShutdown(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		order := &steps{}
		f := newDropFixture(t, &drainer{name: "d", drain: func(context.Context) error {
			order.add("drain")
			return nil
		}})
		f.notices.step = order.add
		f.h.OnEvent(deleted(101))
		close(f.release)
		shutdown(t, f.h)
		if s := order.list(); !slices.Equal(s, []string{"drain"}) {
			t.Errorf("steps %v, want Drain only", s)
		}
	})
}

// TestDropNoticePanics: an observer's panic, from the period's timer and at Shutdown, is
// recovered, logged with its stack and counted; the host carries on.
func TestDropNoticePanics(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		obs := &observer{listener: &listener{name: "boom", listen: func(s *core.Subscriptions) {
			core.On(s, func(*events.GuildMemberJoin) snowflake.ID { return 1 },
				func(context.Context, *events.GuildMemberJoin) error {
					<-release
					return nil
				})
		}}, dropped: func(context.Context, core.EventDrops) {
			panic("observer bug") //nolint:forbidigo // the panic under test
		}}
		h, l, _ := newHost(t, host.Config{Shards: 1, MaxQueue: 1})
		host.SetClock(h, time.Now)
		mustRegister(t, h, obs)
		start(t, h)
		h.OnEvent(joined(1)) // running
		synctest.Wait()
		h.OnEvent(joined(2)) // queued
		h.OnEvent(joined(3)) // dropped
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		h.OnEvent(joined(4)) // dropped: the next period, open at Shutdown
		close(release)
		shutdown(t, h)
		recs := l.At(slog.LevelError, "drop notice panicked")
		if len(recs) != 2 || recs[0].Attrs["module"] != "boom" || recs[0].Attrs["panic"] != "observer bug" ||
			!strings.Contains(recs[0].Attrs["stack"], "EventsDropped") {
			t.Errorf("records %+v, want two panics of boom's observer with its stack", recs)
		}
		if got := healthOf(t, h, "boom").Host; got.Panics != 2 || got.Handled != 2 {
			t.Errorf("stats %+v, want 2 panics counted and both admitted joins handled", got)
		}
	})
}

// TestDropNoticeRaid: a raid's burst of 20 000 protected drops over 20 seconds, five event
// types, gives one notice a minute after the last drop with every drop counted once, and one
// warning a minute.
func TestDropNoticeRaid(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newDropFixture(t)
		f.fill()
		t0 := time.Now()
		kinds := []func(snowflake.ID) bot.Event{deleted, bulk, joined, left, audited}
		for i := range 20_000 {
			if i > 0 && i%1000 == 0 {
				time.Sleep(time.Second)
			}
			f.h.OnEvent(kinds[i%len(kinds)](snowflake.ID(1000 + i)))
		}
		last := time.Now()
		time.Sleep(time.Until(last.Add(dropnote.Quiet)) + time.Second)
		synctest.Wait()
		got := f.notices.list()
		want := core.EventDrops{Since: t0, Last: last, Events: map[string]int64{
			"GuildMessageDelete": 4000, "GuildMessageDeleteBulk": 4000, "GuildMemberJoin": 4000,
			"GuildMemberLeave": 4000, "GuildAuditLogEntryCreate": 4000,
		}}
		if len(got) != 1 || !sameDrops(got[0].d, want) {
			t.Fatalf("notices %+v, want one with %+v", got, want)
		}
		if n := len(f.logs.At(slog.LevelWarn, "queue full, events dropped")); n != 1 {
			t.Errorf("%d drop warnings for a burst of 20 s, want 1", n)
		}
		time.Sleep(time.Hour)
		synctest.Wait()
		if n := len(f.notices.list()); n != 1 {
			t.Errorf("%d notices an hour later, want 1", n)
		}
		close(f.release)
		shutdown(t, f.h)
	})
}

// TestDropNoticeOutage: a database outage holding the shard for an hour, with protected drops
// 20 s apart for half an hour and 61 s apart for the next, gives reports at least 10 minutes
// apart, at most 6 in the hour, each drop in exactly one report.
func TestDropNoticeOutage(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newDropFixture(t)
		f.fill()
		t0 := time.Now()
		var drops int64
		for id := snowflake.ID(1000); time.Since(t0) < time.Hour; id++ {
			f.h.OnEvent(deleted(id))
			drops++
			if time.Since(t0) < 30*time.Minute {
				time.Sleep(20 * time.Second)
			} else {
				time.Sleep(61 * time.Second)
			}
		}
		time.Sleep(dropnote.Spacing + time.Second) // the last period's report
		synctest.Wait()
		got := f.notices.list()
		var total int64
		inHour := 0
		for i, n := range got {
			total += n.d.Events["GuildMessageDelete"]
			if i > 0 && n.at.Sub(got[i-1].at) < dropnote.Spacing {
				t.Errorf("report %d came %v after the previous, want at least 10 minutes", i, n.at.Sub(got[i-1].at))
			}
			if n.at.Before(t0.Add(time.Hour)) {
				inHour++
			}
			t.Logf("report at +%v: %d deletes", n.at.Sub(t0), n.d.Events["GuildMessageDelete"])
		}
		if total != drops || inHour > 6 || len(got) < 6 {
			t.Errorf("%d reports (%d in the first hour) counting %d drops, want ≤ 6 an hour counting all %d", len(got), inHour, total, drops)
		}
		close(f.release)
		shutdown(t, f.h)
	})
}

// BenchmarkProtectedDrop is the gateway loop's cost of a protected drop for an observing
// owner: the shard refusing the event, the counters and the drop period's note.
func BenchmarkProtectedDrop(b *testing.B) {
	h, _, _ := newHost(b, host.Config{Shards: 1, MaxQueue: 1})
	mustRegister(b, h, &observer{listener: &listener{name: "obs", listen: func(s *core.Subscriptions) {
		core.On(s, func(*events.GuildMessageDelete) snowflake.ID { return 1 },
			func(context.Context, *events.GuildMessageDelete) error { return nil })
	}}, dropped: func(context.Context, core.EventDrops) {}})
	drop := host.ProtectedDrop(h, "obs")
	drop() // takes the shard's one slot; the host isn't started, so it stays taken
	b.ReportAllocs()
	for b.Loop() {
		drop()
	}
}

// TestScaleDropNoticeSpeed holds the protected drop path with the period under 1 µs (it runs
// on the gateway loop). Timing, so under test-scale only, without the race detector.
//
//nolint:paralleltest // a timing: parallel tests would slow it
func TestScaleDropNoticeSpeed(t *testing.T) {
	testdb.Scale(t)
	r := testing.Benchmark(BenchmarkProtectedDrop)
	t.Logf("protected drop with the period: %v a call, %d allocations", time.Duration(r.NsPerOp()), r.AllocsPerOp())
	if r.NsPerOp() > 1000 {
		t.Errorf("protected drop takes %v, want under 1 µs", time.Duration(r.NsPerOp()))
	}
}

// TestDropNoticeMemory: an observing owner's period holds counts only: opened and given a
// million protected drops of one type it holds at most 16 KiB (its maps, its timer and the
// runtime's own few KiB of noise), from a handful of allocations, none per drop. Not parallel, so no other test's
// allocations land in the measurement.
func TestDropNoticeMemory(t *testing.T) { //nolint:paralleltest // measures the heap: a parallel test's allocations would count
	synctest.Test(t, func(t *testing.T) {
		h, _, _ := newHost(t, host.Config{Shards: 1, MaxQueue: 1})
		host.SetClock(h, time.Now)
		var got []core.EventDrops
		mustRegister(t, h, &observer{listener: &listener{name: "obs", listen: func(s *core.Subscriptions) {
			core.On(s, func(*events.GuildMessageDelete) snowflake.ID { return 1 },
				func(context.Context, *events.GuildMessageDelete) error { return nil })
		}}, dropped: func(_ context.Context, d core.EventDrops) { got = append(got, d) }})
		drop := host.ProtectedDrop(h, "obs")
		drop() // takes the shard's one slot: the drops below open the period
		var before, after runtime.MemStats
		runtime.GC() // twice: the first cycle's finalizers and sweeps settle in the second
		runtime.GC()
		runtime.ReadMemStats(&before)
		for range 1_000_001 {
			drop()
		}
		runtime.GC()
		runtime.ReadMemStats(&after)
		held := int64(after.HeapAlloc) - int64(before.HeapAlloc)
		mallocs := after.Mallocs - before.Mallocs
		t.Logf("a period with a million protected drops holds %d B, from %d allocations", held, mallocs)
		if held > 16<<10 || mallocs > 100 {
			t.Errorf("a period with a million protected drops holds %d B from %d allocations, want at most 16 KiB from at most 100", held, mallocs)
		}
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		if len(got) != 1 || got[0].Events["GuildMessageDelete"] != 1_000_001 || len(got[0].Events) != 1 {
			t.Errorf("notices %+v, want one counting 1 000 001 deletes", got)
		}
	})
}
