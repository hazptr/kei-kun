package host_test

import (
	"context"
	"log/slog"
	"runtime"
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
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/logtest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// Scale tests of the shard byte bound (ADR 0014 G9), under `make test-scale`: the hard
// cases on a simulated clock (a synctest bubble), with the default limits, the real estimate
// and handlers that sleep their simulated duration. Events are decoded copies of the corpus
// shapes, so the heap they hold is real.

// feed decodes copies of a shape from a few distinct payloads in turn: the decoder interns
// short strings of the payloads it has just seen, and a payload comes round again only after
// enough others to have left that cache.
type feed struct {
	s        shape
	payloads [][]byte
	next     int
}

const feedPayloads = 32

func newFeed(tb testing.TB, s shape) *feed {
	tb.Helper()
	f := &feed{s: s}
	for i := range feedPayloads {
		f.payloads = append(f.payloads, s.payload(tb, newCorpSeed(uint64(100+i))))
	}
	return f
}

// create is a fresh decoded create in channel ch by author.
func (f *feed) create(tb testing.TB, id, ch, author snowflake.ID) *events.GuildMessageCreate {
	tb.Helper()
	ev, ok := f.s.wrap(tb, f.payloads[f.next%len(f.payloads)]).(*events.GuildMessageCreate)
	if !ok {
		tb.Fatalf("%s is not a create", f.s.name)
	}
	f.next++
	ev.MessageID, ev.Message.ID = id, id
	ev.ChannelID, ev.Message.ChannelID = ch, ch
	ev.Message.Author.ID = author
	return ev
}

// scaleHost is a host on the bubble's clock with the default limits: a modlog-shaped owner
// (creates and deletes keyed by channel, joins by user, so both classes) and a chain of one
// step keyed by author, each sleeping its simulated duration per event.
type scaleHost struct {
	h    *host.Host
	logs *logtest.Log

	mu      sync.Mutex
	handled map[snowflake.ID]int64 // events modlog handled, per channel
}

func newScaleHost(t *testing.T, modlog, step time.Duration) *scaleHost {
	t.Helper()
	l := &logtest.Log{}
	h := host.New(host.Config{Locales: i18ntest.Fixed{Printer: i18ntest.Catalog(t).Printer()}, GuildID: discordtest.GuildID, Intents: allIntents}, slog.New(l))
	sh := &scaleHost{h: h, logs: l, handled: make(map[snowflake.ID]int64)}
	work := func(ctx context.Context, ch snowflake.ID) error {
		select {
		case <-ctx.Done():
		case <-time.After(modlog):
		}
		sh.mu.Lock()
		sh.handled[ch]++
		sh.mu.Unlock()
		return nil
	}
	mod := &listener{name: "modlog", listen: func(s *core.Subscriptions) {
		core.On(s, func(e *events.GuildMessageCreate) snowflake.ID { return e.ChannelID },
			func(ctx context.Context, e *events.GuildMessageCreate) error { return work(ctx, e.ChannelID) })
		core.On(s, func(e *events.GuildMessageDelete) snowflake.ID { return e.ChannelID },
			func(ctx context.Context, e *events.GuildMessageDelete) error { return work(ctx, e.ChannelID) })
		core.On(s, func(e *events.GuildMemberJoin) snowflake.ID { return e.Member.User.ID },
			func(ctx context.Context, _ *events.GuildMemberJoin) error { return work(ctx, 0) })
	}}
	chain := &trigger{name: "antispam", on: func(ctx context.Context, _ *core.Message) (core.Verdict, error) {
		select {
		case <-ctx.Done():
		case <-time.After(step):
		}
		return core.Pass, nil
	}}
	mustRegister(t, h, mod, chain)
	if err := h.Chain(chain); err != nil {
		t.Fatalf("Chain: %v", err)
	}
	start(t, h)
	return sh
}

func (sh *scaleHost) row(t *testing.T, name string) core.HostStats {
	t.Helper()
	return healthOf(t, sh.h, name).Host
}

func (sh *scaleHost) handledIn(ch snowflake.ID) int64 {
	sh.mu.Lock()
	defer sh.mu.Unlock()
	return sh.handled[ch]
}

func (sh *scaleHost) stop(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := sh.h.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
}

// heap is HeapAlloc after a collection.
func heap() int64 {
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return int64(m.HeapAlloc)
}

func join(user snowflake.ID) bot.Event {
	return discordtest.MemberJoin(nil, discordtest.GuildID, discord.Member{User: discord.User{ID: user}})
}

// TestScaleRaid: 36 000 creates of the raid reply (600 a second for a minute) and 180 000
// typical ones (3000 a second), plus 20 000 deletes, into a modlog-shaped owner whose handler takes
// 10 ms: memory stays bounded, no protected event is dropped, content drops are counted and
// warned at most once a minute, and the chain beside it admits every create.
//
//nolint:paralleltest // measures the heap: a parallel test's allocations would count
func TestScaleRaid(t *testing.T) {
	testdb.Scale(t)
	big, small := newFeed(t, raidReplyShape()), newFeed(t, typicalShape())
	synctest.Test(t, func(t *testing.T) {
		sh := newScaleHost(t, 10*time.Millisecond, 400*time.Microsecond)
		base, peak := heap(), int64(0)
		const ticks = 6000 // 10 ms each: a minute
		id := snowflake.ID(1)
		for tick := range ticks {
			for i := range 6 + 30 {
				f := small
				if i < 6 {
					f = big
				}
				sh.h.OnEvent(f.create(t, id, snowflake.ID(1+int(id)%64), snowflake.ID(10_000+int(id)%5000)))
				id++
			}
			for range 20_000*(tick+1)/ticks - 20_000*tick/ticks {
				sh.h.OnEvent(del(id, snowflake.ID(1+int(id)%64)))
				id++
			}
			if tick%100 == 99 {
				peak = max(peak, heap()-base)
			}
			time.Sleep(10 * time.Millisecond)
		}
		mod, chain := sh.row(t, "modlog"), sh.row(t, "chain")
		sh.stop(t)
		chain.Handled = sh.row(t, "chain").Handled
		warns := sh.logs.At(slog.LevelWarn, "queue full, events dropped")
		t.Logf("raid: heap growth peak %.1f MiB; modlog %+v; chain %+v; %d warnings", float64(peak)/mib, mod, chain, len(warns))
		if peak > 30*mib {
			t.Errorf("heap grew %.1f MiB, want at most 30", float64(peak)/mib)
		}
		if mod.DroppedProtected != 0 || mod.Dropped == 0 {
			t.Errorf("modlog %+v: want content drops and no protected drop", mod)
		}
		if len(warns) > 2 { // the first drop, then at most one a minute
			t.Errorf("%d warnings in a minute's raid, want at most 2", len(warns))
		}
		if chain.Dropped != 0 || chain.Handled != 216_000 {
			t.Errorf("chain %+v: want every create admitted and handled", chain)
		}
	})
}

// TestScaleResume: a gateway resume replays what was missed in one burst while no handler
// makes progress. 3000 typical events (creates, deletes, joins) are admitted whole; 3000 raid
// replies then stop at 2.25 MiB of content a shard, and the deletes among them are
// all kept.
//
//nolint:paralleltest // shares the heap with TestScaleRaid's measurement; one at a time
func TestScaleResume(t *testing.T) {
	testdb.Scale(t)
	big, small := newFeed(t, raidReplyShape()), newFeed(t, typicalShape())
	synctest.Test(t, func(t *testing.T) {
		sh := newScaleHost(t, time.Hour, 0) // no progress within the test
		id := snowflake.ID(1)
		for i := range 3000 {
			switch i % 10 {
			case 0:
				sh.h.OnEvent(del(id, snowflake.ID(1+i%64)))
			case 1:
				sh.h.OnEvent(join(snowflake.ID(20_000 + i)))
			default:
				sh.h.OnEvent(small.create(t, id, snowflake.ID(1+i%64), snowflake.ID(10_000+i)))
			}
			id++
		}
		typical := sh.row(t, "modlog")
		t.Logf("resume, typical: %+v", typical)
		if typical.Dropped != 0 {
			t.Errorf("typical burst: %+v, want nothing dropped", typical)
		}
		for i := range 3000 {
			if i%10 == 0 {
				sh.h.OnEvent(del(id, snowflake.ID(1+i%64)))
			} else {
				sh.h.OnEvent(big.create(t, id, snowflake.ID(1+i%64), snowflake.ID(10_000+i)))
			}
			id++
		}
		raid := sh.row(t, "modlog")
		t.Logf("resume, raid: %+v (%.1f MiB)", raid, float64(raid.QueuedBytes)/mib)
		if raid.Dropped == 0 || raid.DroppedProtected != 0 {
			t.Errorf("raid burst: %+v, want content dropped and no protected drop", raid)
		}
		// Content is admitted only while a shard holds at most 2.25 MiB; the deletes after it
		// add their own few bytes.
		if raid.QueuedBytes > 8*(2304*kib)+600*kib {
			t.Errorf("held %.1f MiB, want content within 2.25 MiB a shard", float64(raid.QueuedBytes)/mib)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		_ = sh.h.Shutdown(ctx) // the handlers wait an hour: the deadline discards
		synctest.Wait()
		if got := sh.row(t, "modlog").QueuedBytes; got != 0 {
			t.Errorf("QueuedBytes after shutdown = %d, want 0", got)
		}
	})
}

// TestScaleOutage: a database outage makes each modlog handler take db.Bound's 2 s while 10
// events a second arrive for an hour: modlog's memory stays flat at its bound, and the chain,
// with no database work, is untouched.
//
//nolint:paralleltest // measures the heap: a parallel test's allocations would count
func TestScaleOutage(t *testing.T) {
	testdb.Scale(t)
	small := newFeed(t, typicalShape())
	synctest.Test(t, func(t *testing.T) {
		sh := newScaleHost(t, 2*time.Second, 400*time.Microsecond)
		base := heap()
		var peak, half int64
		id := snowflake.ID(1)
		for second := range 3600 {
			for i := range 10 {
				if i == 0 {
					sh.h.OnEvent(del(id, snowflake.ID(1+int(id)%64)))
				} else {
					sh.h.OnEvent(small.create(t, id, snowflake.ID(1+int(id)%64), snowflake.ID(10_000+int(id)%5000)))
				}
				id++
			}
			if second%60 == 59 {
				peak = max(peak, heap()-base)
			}
			if second == 1800 {
				half = sh.row(t, "modlog").QueuedBytes
			}
			time.Sleep(time.Second)
		}
		mod, chain := sh.row(t, "modlog"), sh.row(t, "chain")
		t.Logf("outage: heap growth peak %.1f MiB; modlog %+v (%.1f MiB); chain %+v", float64(peak)/mib, mod,
			float64(mod.QueuedBytes)/mib, chain)
		if peak > 30*mib || mod.QueuedBytes > 24*mib {
			t.Errorf("heap grew %.1f MiB holding %.1f MiB, want at most 30 and 24", float64(peak)/mib, float64(mod.QueuedBytes)/mib)
		}
		if mod.Dropped == 0 || mod.Queued > 8*slots {
			t.Errorf("modlog %+v: want drops once its queues are full", mod)
		}
		if d := mod.QueuedBytes - half; d > half/10 || d < -half/10 { // the mix of creates and deletes held varies
			t.Errorf("held %.1f MiB after 30 minutes and %.1f MiB after 60, want it flat", float64(half)/mib, float64(mod.QueuedBytes)/mib)
		}
		if chain.Dropped != 0 || chain.Queued > 8 {
			t.Errorf("chain %+v: want nothing dropped and nothing backed up", chain)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		_ = sh.h.Shutdown(ctx) // a full queue at 2 s an event can't drain in 10 s
		synctest.Wait()
		if got := sh.row(t, "modlog").QueuedBytes; got != 0 {
			t.Errorf("QueuedBytes after shutdown = %d, want 0", got)
		}
	})
}

// TestScaleShutdown: with every modlog shard full, Shutdown returns by its 10 s deadline. At
// a healthy database (2 ms a handler) the queues drain; at a hung one what is left is
// discarded, counted, and its bytes released.
//
//nolint:paralleltest // shares the heap with the other scale tests; one at a time
func TestScaleShutdown(t *testing.T) {
	testdb.Scale(t)
	small := newFeed(t, typicalShape())
	for _, tt := range []struct {
		name    string
		handler time.Duration
		hung    bool
	}{
		{"healthy", 2 * time.Millisecond, false},
		{"hung", time.Hour, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				sh := newScaleHost(t, tt.handler, 0)
				for i := range 20_000 {
					sh.h.OnEvent(small.create(t, snowflake.ID(i+1), snowflake.ID(1+i%64), snowflake.ID(10_000+i)))
				}
				full := sh.row(t, "modlog")
				began := time.Now()
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				err := sh.h.Shutdown(ctx)
				took := time.Since(began)
				synctest.Wait()
				end := sh.row(t, "modlog")
				t.Logf("shutdown %s: took %v; full %+v; after %+v", tt.name, took, full, end)
				if took > 10*time.Second {
					t.Errorf("Shutdown took %v, past its 10 s deadline", took)
				}
				if (err != nil) != tt.hung {
					t.Errorf("Shutdown error %v, want one only with the hung handler", err)
				}
				if tt.hung && end.Discarded != full.Queued {
					t.Errorf("discarded %d, want the %d queued", end.Discarded, full.Queued)
				}
				if end.QueuedBytes != 0 {
					t.Errorf("QueuedBytes = %d after shutdown, want 0", end.QueuedBytes)
				}
			})
		})
	}
}

// TestScaleHotChannel: modlog keys messages by channel, so 20 000 messages in one channel fill
// only that channel's shard, while 20 000 over 500 others lose nothing unless they hash to the
// hot shard.
//
//nolint:paralleltest // shares the heap with the other scale tests; one at a time
func TestScaleHotChannel(t *testing.T) {
	testdb.Scale(t)
	small := newFeed(t, typicalShape())
	synctest.Test(t, func(t *testing.T) {
		sh := newScaleHost(t, 10*time.Millisecond, 0)
		const hot = snowflake.ID(1)
		sent := make(map[snowflake.ID]int64)
		id := snowflake.ID(1)
		for i := range 40_000 { // 1000 a second, half of them in the hot channel
			ch := hot
			if i%2 == 1 {
				ch = snowflake.ID(1000 + (i/2)%500)
			}
			sh.h.OnEvent(small.create(t, id, ch, snowflake.ID(10_000+i%5000)))
			sent[ch]++
			id++
			if i%10 == 9 {
				time.Sleep(10 * time.Millisecond)
			}
		}
		sh.stop(t)
		hotShard := host.ShardOf(hot, 8)
		var lostHot, lostOther, lostElsewhere int64
		for ch, n := range sent {
			lost := n - sh.handledIn(ch)
			switch {
			case ch == hot:
				lostHot = lost
			case host.ShardOf(ch, 8) == hotShard:
				lostOther += lost
			default:
				lostElsewhere += lost
			}
		}
		t.Logf("hot channel: lost %d in it, %d on its shard, %d elsewhere; modlog %+v",
			lostHot, lostOther, lostElsewhere, sh.row(t, "modlog"))
		if lostHot == 0 || lostElsewhere != 0 {
			t.Errorf("want drops in the hot channel's shard only")
		}
	})
}

// TestScaleEstimateSpeed holds the estimate of the raid reply under 100 µs (it runs once per
// event on the gateway loop). Timing, so under test-scale only, without the race detector.
//
//nolint:paralleltest // a timing: parallel tests would slow it
func TestScaleEstimateSpeed(t *testing.T) {
	testdb.Scale(t)
	r := testing.Benchmark(BenchmarkEstimate)
	t.Logf("estimate of the raid reply: %v a call", time.Duration(r.NsPerOp()))
	if r.NsPerOp() > 100_000 {
		t.Errorf("estimate takes %v, want under 100 µs", time.Duration(r.NsPerOp()))
	}
}
