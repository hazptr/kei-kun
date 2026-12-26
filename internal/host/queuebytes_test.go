package host_test

import (
	"context"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/clocktest"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/logtest"
)

// The byte bound of ADR 0014 G9, on one shard of 1250 slots and 3 MiB, the default split.

const (
	kib       = 1 << 10
	mib       = 1 << 20
	slots     = 1250
	shardSize = 3 * mib
)

// messageID is the message an event is about, for sizes keyed by message.
func messageID(ev any) snowflake.ID {
	switch e := ev.(type) {
	case *events.GuildMessageCreate:
		return e.MessageID
	case *events.GuildMessageDelete:
		return e.MessageID
	default:
		return 0
	}
}

// del is a delete of message id in channel ch.
func del(id, ch snowflake.ID) *events.GuildMessageDelete {
	return discordtest.GuildMessageDelete(nil, discordtest.GuildID, ch, id)
}

// blockedOwner registers an owner on one shard whose handler blocks every event until release
// closes: subscribed to creates and deletes (both classes), or creates alone. Message 1 is
// the event it runs first; started is closed once it does.
type blockedOwner struct {
	h        *host.Host
	logs     *logtest.Log
	clk      *clocktest.Clock
	started  chan struct{}
	release  chan struct{}
	handled  atomic.Int64
	sizeCall atomic.Int64
}

func newBlockedOwner(t *testing.T, bothClasses bool, size func(ev any) int64) *blockedOwner {
	t.Helper()
	h, l, clk := newHost(t, host.Config{Shards: 1, MaxQueue: slots, MaxQueueBytes: shardSize})
	o := &blockedOwner{h: h, logs: l, clk: clk, started: make(chan struct{}), release: make(chan struct{})}
	host.SetSize(h, func(ev any) int64 {
		o.sizeCall.Add(1)
		return size(ev)
	})
	block := func() {
		if o.handled.Add(1) == 1 {
			close(o.started)
		}
		<-o.release
	}
	mustRegister(t, h, &listener{name: "own", listen: func(s *core.Subscriptions) {
		core.On(s, func(e *events.GuildMessageCreate) snowflake.ID { return e.ChannelID },
			func(context.Context, *events.GuildMessageCreate) error {
				block()
				return nil
			})
		if bothClasses {
			core.On(s, func(e *events.GuildMessageDelete) snowflake.ID { return e.ChannelID },
				func(context.Context, *events.GuildMessageDelete) error {
					block()
					return nil
				})
		}
	}})
	start(t, h)
	h.OnEvent(msg(1, 1, 1))
	wait(t, o.started, "the first event")
	return o
}

func (o *blockedOwner) stats(t *testing.T) core.HostStats {
	t.Helper()
	return healthOf(t, o.h, "own").Host
}

// finish releases the handler and shuts down: every byte is released.
func (o *blockedOwner) finish(t *testing.T) {
	t.Helper()
	close(o.release)
	shutdown(t, o.h)
	if got := o.stats(t).QueuedBytes; got != 0 {
		t.Errorf("QueuedBytes after shutdown = %d, want 0", got)
	}
}

func TestContentStopsAtThreeQuartersOfTheSlots(t *testing.T) {
	t.Parallel()
	o := newBlockedOwner(t, true, func(any) int64 { return 1 })
	for id := range snowflake.ID(2000) {
		o.h.OnEvent(msg(id+2, 1, 1))
	}
	if got := o.stats(t); got.Queued != 937 || got.Dropped != 2000-937 || got.DroppedProtected != 0 {
		t.Errorf("after creates: %+v, want 937 queued (⌊¾ × 1250⌋), the rest dropped, none protected", got)
	}
	for id := range snowflake.ID(400) {
		o.h.OnEvent(del(id+10_000, 1))
	}
	got := o.stats(t)
	if got.Queued != slots || got.DroppedProtected != 400-(slots-937) || got.Dropped != 2000-937+got.DroppedProtected {
		t.Errorf("after deletes: %+v, want 1250 queued (every slot), %d protected drops", got, 400-(slots-937))
	}
	if got.QueuedBytes != slots+1 { // the running event counts
		t.Errorf("QueuedBytes = %d, want %d", got.QueuedBytes, slots+1)
	}
	o.finish(t)
}

func TestContentStopsAtThreeQuartersOfTheBytes(t *testing.T) {
	t.Parallel()
	const each = 100 * kib
	o := newBlockedOwner(t, true, func(any) int64 { return each })
	for id := range snowflake.ID(40) {
		o.h.OnEvent(msg(id+2, 1, 1))
	}
	// 2.25 MiB holds 23 events of 100 KiB, the running one among them.
	if got := o.stats(t); got.Queued != 22 || got.QueuedBytes != 23*each || got.Dropped != 40-22 {
		t.Errorf("after creates: %+v, want 22 queued and 23 × 100 KiB held (2.25 MiB)", got)
	}
	for id := range snowflake.ID(20) {
		o.h.OnEvent(del(id+10_000, 1))
	}
	// 3 MiB holds 30.
	if got := o.stats(t); got.Queued != 29 || got.QueuedBytes != 30*each || got.DroppedProtected != 20-7 {
		t.Errorf("after deletes: %+v, want 29 queued and 30 × 100 KiB held (3 MiB), 13 protected drops", got)
	}
	o.finish(t)
}

func TestOneClassOwnerUsesTheWholeShard(t *testing.T) {
	t.Parallel()
	t.Run("slots", func(t *testing.T) {
		t.Parallel()
		o := newBlockedOwner(t, false, func(any) int64 { return 1 })
		for id := range snowflake.ID(2000) {
			o.h.OnEvent(msg(id+2, 1, 1))
		}
		if got := o.stats(t); got.Queued != slots || got.Dropped != 2000-slots {
			t.Errorf("stats = %+v, want every slot used", got)
		}
		o.finish(t)
	})
	t.Run("bytes", func(t *testing.T) {
		t.Parallel()
		const each = 100 * kib
		o := newBlockedOwner(t, false, func(any) int64 { return each })
		for id := range snowflake.ID(40) {
			o.h.OnEvent(msg(id+2, 1, 1))
		}
		if got := o.stats(t); got.Queued != 29 || got.QueuedBytes != 30*each {
			t.Errorf("stats = %+v, want 3 MiB held (30 × 100 KiB)", got)
		}
		o.finish(t)
	})
}

func TestEventLargerThanWhatIsLeftIsDropped(t *testing.T) {
	t.Parallel()
	sizes := map[snowflake.ID]int64{1: shardSize - 10, 2: 11, 3: 10, 4: 1}
	o := newBlockedOwner(t, false, func(ev any) int64 { return sizes[messageID(ev)] })
	o.h.OnEvent(msg(2, 1, 1)) // 11 bytes, 10 left: dropped
	o.h.OnEvent(msg(3, 1, 1)) // fits exactly
	o.h.OnEvent(msg(4, 1, 1)) // nothing left
	if got := o.stats(t); got.Queued != 1 || got.Dropped != 2 || got.QueuedBytes != shardSize {
		t.Errorf("stats = %+v, want message 3 queued, 2 and 4 dropped, the shard's 3 MiB held", got)
	}
	o.finish(t)
}

func TestBytesReleasedAfterTheTask(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		o := newBlockedOwner(t, true, func(any) int64 { return 5 * kib })
		o.h.OnEvent(msg(2, 1, 1))
		o.h.OnEvent(del(3, 1))
		if got := o.stats(t).QueuedBytes; got != 15*kib {
			t.Errorf("QueuedBytes = %d, want 15 KiB (two queued and the running one)", got)
		}
		close(o.release)
		synctest.Wait() // the three tasks have returned
		if got := o.stats(t); got.QueuedBytes != 0 || o.handled.Load() != 3 {
			t.Errorf("stats = %+v after %d handled, want 3 handled and QueuedBytes 0", got, o.handled.Load())
		}
		shutdown(t, o.h)
	})
}

func TestBytesReleasedOnDiscard(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, _, _ := newHost(t, host.Config{Shards: 1, MaxQueue: slots, MaxQueueBytes: shardSize})
		host.SetSize(h, func(any) int64 { return kib })
		started := make(chan struct{})
		mustRegister(t, h, onMessages("own", func(ctx context.Context, e *events.GuildMessageCreate) error {
			if e.MessageID == 1 {
				close(started)
				<-ctx.Done() // hung until the host gives up on it
			}
			return nil
		}))
		start(t, h)
		for id := range snowflake.ID(100) {
			h.OnEvent(msg(id+1, 1, 1))
		}
		<-started
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := h.Shutdown(ctx); err == nil {
			t.Fatal("Shutdown with a hung handler: nil error, want the deadline")
		}
		synctest.Wait() // the hung call saw its cancelled context and returned
		if got := healthOf(t, h, "own").Host; got.QueuedBytes != 0 || got.Discarded != 99 {
			t.Errorf("stats = %+v, want 99 discarded and QueuedBytes 0", got)
		}
	})
}

func TestZeroKeyRoundRobinAdmitsByBytes(t *testing.T) {
	t.Parallel()
	// Two shards of 2 MiB, each running an event of 1.5 MiB.
	h, _, _ := newHost(t, host.Config{Shards: 2, MaxQueue: 2 * slots, MaxQueueBytes: 4 * mib})
	sizes := map[snowflake.ID]int64{1: 1536 * kib, 2: 1536 * kib, 3: mib}
	host.SetSize(h, func(ev any) int64 {
		if n, ok := sizes[messageID(ev)]; ok {
			return n
		}
		return 400 * kib
	})
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	mustRegister(t, h, &listener{name: "rr", listen: func(s *core.Subscriptions) {
		core.On(s, nil, func(context.Context, *events.GuildMessageCreate) error {
			started <- struct{}{}
			<-release
			return nil
		})
	}})
	start(t, h)
	h.OnEvent(msg(1, 1, 1)) // shard 1, runs
	h.OnEvent(msg(2, 1, 1)) // shard 0, runs
	wait(t, started, "first shard")
	wait(t, started, "second shard")
	h.OnEvent(msg(3, 1, 1)) // 1 MiB: room on neither shard
	if got := healthOf(t, h, "rr").Host; got.Dropped != 1 || got.QueuedBytes != 3*mib {
		t.Errorf("stats = %+v, want the 1 MiB event dropped with no shard having room", got)
	}
	h.OnEvent(msg(4, 1, 1)) // 400 KiB: room on the next shard
	h.OnEvent(msg(5, 1, 1)) // and on the other one
	h.OnEvent(msg(6, 1, 1)) // no room left anywhere
	if got := healthOf(t, h, "rr").Host; got.Queued != 2 || got.Dropped != 2 || got.QueuedBytes != 3*mib+800*kib {
		t.Errorf("stats = %+v, want two 400 KiB events queued (one a shard) and two drops", got)
	}
	close(release)
	shutdown(t, h)
}

func TestSizeComputedOnlyForQueuedEvents(t *testing.T) {
	t.Parallel()
	h, _, _ := newHost(t, host.Config{})
	var calls atomic.Int64
	host.SetSize(h, func(any) int64 {
		calls.Add(1)
		return 1
	})
	done := make(chan string, 10)
	handle := func(name string) func(context.Context, *events.GuildMessageCreate) error {
		return func(context.Context, *events.GuildMessageCreate) error {
			done <- name
			return nil
		}
	}
	step := &trigger{name: "t", on: func(context.Context, *core.Message) (core.Verdict, error) {
		done <- "chain"
		return core.Pass, nil
	}}
	mustRegister(t, h, onMessages("a", handle("a")), onMessages("b", handle("b")), step)
	if err := h.Chain(step); err != nil {
		t.Fatalf("Chain: %v", err)
	}
	start(t, h)

	h.OnEvent(discordtest.GuildMessage(nil, msg(1, 1, 1).Message)) // two subscribers and the chain
	for range 3 {
		wait(t, done, "the create's three owners")
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("size computed %d times for one create queued for three owners, want once", got)
	}
	other := snowflake.ID(99)
	for _, ev := range []bot.Event{
		discordtest.GuildMessage(nil, discord.Message{ID: 2, ChannelID: 1, GuildID: &other}), // another guild
		del(3, 1), // nobody subscribes
		discordtest.MemberJoin(nil, discordtest.GuildID, discord.Member{User: discord.User{ID: 4}}),
	} {
		h.OnEvent(ev)
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("size computed %d times, want no estimate for another guild's event or an unsubscribed type", got-1)
	}
	shutdown(t, h)
}

func TestProtectedDropWarningAndDetail(t *testing.T) {
	t.Parallel()
	o := newBlockedOwner(t, true, func(ev any) int64 {
		if _, ok := ev.(*events.GuildMessageDelete); ok {
			return mib
		}
		return 2 * mib
	})
	// The running create holds 2 MiB: a second create passes 2.25 MiB, a delete of 1 MiB fits
	// 3 MiB, a second delete doesn't.
	o.h.OnEvent(msg(2, 1, 1))
	got := healthOf(t, o.h, "own")
	if healthtest.Text(&got.Health) != "! degraded Too many events: some were missed\n" || got.State != core.StateDegraded {
		t.Errorf("after a content drop: %+v, want Degraded", got.Health)
	}
	o.h.OnEvent(del(3, 1))
	o.h.OnEvent(del(4, 1))
	got = healthOf(t, o.h, "own")
	if got.Host.Dropped != 2 || got.Host.DroppedProtected != 1 {
		t.Errorf("stats = %+v, want 2 dropped, 1 protected", got.Host)
	}
	if healthtest.Text(&got.Health) != "! degraded Too many events: deletes and member events were missed\n" {
		t.Errorf("after a protected drop: %+v", got.Health)
	}

	o.clk.Advance(time.Minute)
	if got := healthOf(t, o.h, "own"); got.State != core.StateOK || len(got.Health.Problems) != 0 {
		t.Errorf("a minute after the last drop: %+v, want OK", got)
	}
	warns := o.logs.At(slog.LevelWarn, "queue full, events dropped")
	if len(warns) != 2 || warns[0].Attrs["dropped"] != "1" || warns[0].Attrs["protected"] != "0" ||
		warns[1].Attrs["dropped"] != "1" || warns[1].Attrs["protected"] != "1" {
		t.Errorf("warnings = %+v, want the first drop (none protected), then the pending one (protected) a minute later", warns)
	}
	o.finish(t)
}

func TestModuleQueueBytesOverridesTheHost(t *testing.T) {
	t.Parallel()
	h, _, _ := newHost(t, host.Config{Shards: 1, MaxQueue: slots})
	host.SetSize(h, func(any) int64 { return 400 * kib })
	started := make(chan struct{})
	release := make(chan struct{})
	mustRegister(t, h, onMessagesLimited("small", core.Limits{QueueBytes: mib},
		func(_ context.Context, e *events.GuildMessageCreate) error {
			if e.MessageID == 1 {
				close(started)
			}
			<-release
			return nil
		}))
	start(t, h)
	h.OnEvent(msg(1, 1, 1))
	<-started
	for id := range snowflake.ID(5) {
		h.OnEvent(msg(id+2, 1, 1))
	}
	if got := healthOf(t, h, "small").Host; got.Queued != 1 || got.QueuedBytes != 800*kib || got.Dropped != 4 {
		t.Errorf("stats = %+v, want 1 MiB to hold the running event and one queued", got)
	}
	close(release)
	shutdown(t, h)
}

// bothClasses is a listener of creates and deletes keyed by channel, with limits.
func bothClasses(name string, lim core.Limits, h func(ctx context.Context, e *events.GuildMessageCreate) error) *limitedListener {
	return &limitedListener{listener: &listener{name: name, listen: func(s *core.Subscriptions) {
		core.On(s, func(e *events.GuildMessageCreate) snowflake.ID { return e.ChannelID }, h)
		core.On(s, func(e *events.GuildMessageDelete) snowflake.ID { return e.ChannelID },
			func(context.Context, *events.GuildMessageDelete) error { return nil })
	}}, lim: lim}
}

// TestRegisterRefusesShardsTooSmall: an owner whose empty shard can't admit an event it
// subscribes to at its largest estimate is refused, for its class (content keeps a quarter
// back for an owner of both classes), and so is a chain on shards too small for a create.
func TestRegisterRefusesShardsTooSmall(t *testing.T) {
	t.Parallel()
	noop := func(context.Context, *events.GuildMessageCreate) error { return nil }
	tests := []struct {
		name string
		cfg  host.Config
		mod  core.Module
		want string // "" for accepted
	}{
		{
			"queue bytes below a create",
			host.Config{},
			onMessagesLimited("m", core.Limits{QueueBytes: 64 * kib, Shards: 1}, noop),
			"GuildMessageCreate: its largest estimate (600 KiB) is past the 64 KiB",
		},
		{"one class takes the whole shard", host.Config{}, onMessagesLimited("m", core.Limits{QueueBytes: 700 * kib, Shards: 1}, noop), ""},
		{
			"content keeps a quarter back",
			host.Config{},
			bothClasses("m", core.Limits{QueueBytes: 700 * kib, Shards: 1}, noop),
			"past the 525 KiB",
		},
		{
			"too many shards for the bytes",
			host.Config{},
			onMessagesLimited("m", core.Limits{QueueBytes: 4 * mib, Shards: 8}, noop),
			"past the 512 KiB",
		},
		{"the host's bytes", host.Config{MaxQueueBytes: mib, Shards: 2}, onMessages("m", noop), "past the 512 KiB"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h, _, _ := newHost(t, tt.cfg)
			err := h.Register(tt.mod)
			switch {
			case tt.want == "" && err != nil:
				t.Fatalf("Register: %v, want accepted", err)
			case tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)):
				t.Fatalf("Register: %v, want an error containing %q", err, tt.want)
			}
		})
	}
	h, _, _ := newHost(t, host.Config{MaxQueueBytes: 4 * mib, Shards: 8})
	tag := passTrigger("tag")
	mustRegister(t, h, tag)
	if err := h.Chain(tag); err == nil || !strings.Contains(err.Error(), "chain: event GuildMessageCreate") {
		t.Errorf("Chain on 512 KiB shards: %v, want refused", err)
	}
}

// TestReserveOnOneSlot: three quarters of one slot rounds to none; content still gets the slot.
func TestReserveOnOneSlot(t *testing.T) {
	t.Parallel()
	h, _, _ := newHost(t, host.Config{Shards: 1, MaxQueue: 1})
	host.SetSize(h, func(any) int64 { return kib })
	done := make(chan struct{})
	mustRegister(t, h, bothClasses("own", core.Limits{}, func(context.Context, *events.GuildMessageCreate) error {
		close(done)
		return nil
	}))
	start(t, h)
	h.OnEvent(msg(1, 1, 1))
	<-done
	if got := healthOf(t, h, "own").Host; got.Dropped != 0 {
		t.Errorf("stats = %+v, want the create admitted", got)
	}
	shutdown(t, h)
}

// TestProtectedDropDetailOneClass: an owner of protected events alone (cmdsync) has no
// deletes or member events to name; its detail says protected events.
func TestProtectedDropDetailOneClass(t *testing.T) {
	t.Parallel()
	h, _, _ := newHost(t, host.Config{Shards: 1, MaxQueue: 1})
	host.SetSize(h, func(any) int64 { return kib })
	started, release := make(chan struct{}), make(chan struct{})
	mustRegister(t, h, &listener{name: "own", listen: func(s *core.Subscriptions) {
		core.On(s, func(e *events.GuildMessageDelete) snowflake.ID { return e.ChannelID },
			func(_ context.Context, e *events.GuildMessageDelete) error {
				if e.MessageID == 1 {
					close(started)
				}
				<-release
				return nil
			})
	}})
	start(t, h)
	h.OnEvent(del(1, 1))
	<-started
	h.OnEvent(del(2, 1)) // the one slot
	h.OnEvent(del(3, 1)) // dropped
	got := healthOf(t, h, "own")
	if got.Host.DroppedProtected != 1 ||
		healthtest.Text(&got.Health) != "! degraded Too many events: server events were missed\n" {
		t.Errorf("after a protected drop: %+v, want 1 protected drop, of server events", got)
	}
	close(release)
	shutdown(t, h)
}
