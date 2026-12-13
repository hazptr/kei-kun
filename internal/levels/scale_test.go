package levels

import (
	"runtime"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/memsize"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// heapAfterGC is the live heap.
func heapAfterGC() uint64 {
	runtime.GC()
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return ms.HeapAlloc
}

func mib(b int64) float64 { return float64(b) / (1 << 20) }

// TestScaleBufferMemory measures the buffer at its bound of 100,000 held members, and the two
// batches of 100,000 rows that coexist while Drain writes a kept batch and the final one, against
// the memory row of ADR 0015 §15 (≤ ~12 MiB: the map ~5 MiB, a batch ~3 MiB, measured): the live heap after GC, and
// memsize's estimate of each.
func TestScaleBufferMemory(t *testing.T) { //nolint:paralleltest // measures the heap, which other tests would skew
	testdb.Scale(t)
	sizer := memsize.New()
	before := heapAfterGC()
	b := newBuffer(maxHeld, 1)
	for i := range maxHeld {
		b.observe(snowflake.ID(1<<40+i), chanA, 1, 60_000, 15, 25)
	}
	if b.observe(1, chanA, 1, 60_000, 15, 25) != awardRefused {
		t.Fatal("the bound admitted a new member")
	}
	mapHeap := int64(heapAfterGC() - before)
	mapEst := sizer.Of(b.m)

	before = heapAfterGC()
	kept := b.take(2, 2, 60_000)
	for i := range maxHeld { // every member earns again after the cooldown
		b.observe(snowflake.ID(1<<40+i), chanA, 60_002, 60_000, 15, 25)
	}
	final := b.take(60_003, 60_003, 60_000)
	batchHeap := int64(heapAfterGC() - before)
	batchEst := sizer.Of(kept) + sizer.Of(final)
	if len(kept.rows) != maxHeld || len(final.rows) != maxHeld || len(b.m) != maxHeld {
		t.Fatalf("%d and %d rows, %d held; want %d each", len(kept.rows), len(final.rows), len(b.m), maxHeld)
	}
	total := mapHeap + batchHeap
	t.Logf("map at %d entries: %.2f MiB heap, %.2f MiB estimated; two batches: %.2f MiB heap, %.2f MiB estimated; "+
		"total %.2f MiB heap", maxHeld, mib(mapHeap), mib(mapEst), mib(batchHeap), mib(batchEst), mib(total))
	if mapHeap > 6<<20 || batchHeap > 7<<20 || total > 12<<20 {
		t.Errorf("map %.2f MiB, batches %.2f MiB, total %.2f MiB; want at most 6, 7 and 12 (ADR 0015 §15)",
			mib(mapHeap), mib(batchHeap), mib(total))
	}
	runtime.KeepAlive(b)
	runtime.KeepAlive(kept)
	runtime.KeepAlive(final)
}

// TestScaleNoAllocHeld sends 1,000 messages a second for 10 s (simulated) from 1,000 held
// members, in channels and in threads under an exempt and an earning parent, through the chain
// step: no allocation per message.
func TestScaleNoAllocHeld(t *testing.T) { //nolint:paralleltest // counts allocations, which other tests would skew
	testdb.Scale(t)
	clk := newClock()
	h := newHarness(t, enabled(), clk.now, maxHeld)
	const members = 1000
	chans := []snowflake.ID{chanA, chanB, thread, threadB, forum}
	msgs := make([]*core.Message, members)
	for i := range msgs {
		msg := discord.Message{
			ChannelID: chans[i%len(chans)], Author: discord.User{ID: snowflake.ID(1<<40 + i)},
			Member: &discord.Member{RoleIDs: []snowflake.ID{plain}},
		}
		msgs[i] = &core.Message{Event: discordtest.GuildMessage(h.client, msg)}
		if _, err := h.m.OnMessage(t.Context(), msgs[i]); err != nil { // held from here on
			t.Fatal(err)
		}
	}
	n := 0
	start := time.Now()
	allocs := testing.AllocsPerRun(10*members, func() {
		clk.add(time.Millisecond)
		if _, err := h.m.OnMessage(t.Context(), msgs[n%members]); err != nil {
			t.Fatal(err)
		}
		n++
	})
	took := time.Since(start) / time.Duration(n)
	t.Logf("%d messages: %.2f allocations and %v each", n, allocs, took)
	if allocs != 0 {
		t.Errorf("%.2f allocations per message from a held member, want 0", allocs)
	}
	if held := h.m.buf.held(); held != members*3/5 {
		t.Errorf("%d held, want %d (members in the exempt forum and its thread earn nothing)", held, members*3/5)
	}
}
