package antispam

import (
	"context"
	"fmt"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"golang.org/x/text/unicode/norm"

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

func mib(b uint64) float64 { return float64(b) / (1 << 20) }

// perOp runs f n times and returns its time and the bytes it allocated, per call. Scale tests
// run alone, so the process's allocation counter is f's.
func perOp(n int, f func()) (time.Duration, uint64) {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	start := time.Now()
	for range n {
		f()
	}
	took := time.Since(start)
	runtime.ReadMemStats(&after)
	return took / time.Duration(n), (after.TotalAlloc - before.TotalAlloc) / uint64(n)
}

// TestScaleNormalize holds the text key of each adversarial text to 16 KiB allocated and to 3×
// the cost of norm.NFKC.String over 12 000 bytes of U+3000, measured interleaved in this process
// so a loaded host slows both alike (ADR 0014 G9b); 2 ms at most in any case. Before the cut,
// U+FDFA at Nitro length cost about 9× the reference.
func TestScaleNormalize(t *testing.T) { //nolint:paralleltest // times and measures allocations, which other tests would skew
	testdb.Scale(t)
	ref := strings.Repeat("\u3000", 4000)
	for name, text := range adversarialTexts() {
		var bestRef, best time.Duration
		var bytes uint64
		for i := range 5 {
			r, _ := perOp(200, func() { norm.NFKC.String(ref) })
			d, b := perOp(200, func() { MessageKeys(text, nil, 10) })
			if i == 0 || r < bestRef {
				bestRef = r
			}
			if i == 0 || d < best {
				best = d
			}
			bytes = max(bytes, b)
		}
		t.Logf("%-24s %5d bytes in: %6.1f µs (%.2f× the reference, %6.1f µs), %5d B", name, len(text),
			float64(best)/1e3, float64(best)/float64(bestRef), float64(bestRef)/1e3, bytes)
		if best > 3*bestRef || best > 2*time.Millisecond {
			t.Errorf("%s: %s a message, reference %s; want at most 3× and 2 ms", name, best, bestRef)
		}
		if bytes > 16<<10 {
			t.Errorf("%s: %d B a message; want at most 16 KiB", name, bytes)
		}
	}
}

// TestScaleBoundsMemory measures the detector at its bound, with 11-key posts of U+FDFA text and
// with one-key posts by a million distinct users, and recent at its bound, against their
// rows of architecture.md's memory budget, ~22 MiB and ~6 MiB (ADR 0014 G9b).
func TestScaleBoundsMemory(t *testing.T) { //nolint:paralleltest // measures the heap, which other tests would skew
	testdb.Scale(t)
	atts := make([]AttachmentInfo, 10)
	for i := range atts {
		atts[i] = AttachmentInfo{Size: 1000 + i, Width: 512, Height: 512, Placeholder: fmt.Sprintf("thumb%024d", i)}
	}
	keys := MessageKeys(strings.Repeat("\ufdfa", 4000), atts, 10)
	if len(keys) != 11 {
		t.Fatalf("%d keys, want 11", len(keys))
	}
	// fill measures the detector holding n posts of keys, by distinct users.
	fill := func(name string, n int, keys []string) {
		t.Helper()
		before := heapAfterGC()
		d := NewDetector(DupConfig{Channels: 3, Copies: 5, Window: 24 * time.Hour})
		for i := range n {
			d.Observe(Post{
				UserID: snowflake.ID(i + 1), ChannelID: 10, MessageID: snowflake.ID(i + 1), Keys: keys,
				At: t0().Add(time.Duration(i) * time.Millisecond),
			})
		}
		grew := heapAfterGC() - before
		t.Logf("detector, %s: %d kept, %.1f MiB", name, d.tracked(), mib(grew))
		if grew > 25<<20 || d.tracked() != dupMaxPosts {
			t.Errorf("%s: %d kept, %.1f MiB; want %d and at most 25 MiB", name, d.tracked(), mib(grew), dupMaxPosts)
		}
		runtime.KeepAlive(d)
	}
	fill("100 000 posts of 11 keys", dupMaxPosts, keys)
	fill("1 000 000 one-key posts", 1_000_000, []string{"text:hello there"})

	before := heapAfterGC()
	r := newRecent()
	rd := NewDetector(DupConfig{Channels: 1, Copies: 5, Window: time.Minute})
	at := t0()
	for i := range recentMaxSettled + 1013 {
		user := snowflake.ID(i + 1)
		_, run, _ := r.observe(rd, Post{UserID: user, ChannelID: 1, MessageID: user, Keys: keys[:1], At: at}, at,
			func(v Verdict) string { return dupReason(v, rd.cfg) + fmt.Sprint(i) })
		if i < recentMaxSettled {
			r.settleRun(user, run.token, at)
		}
	}
	grew := heapAfterGC() - before
	t.Logf("recent, %d settled and %d pending: %.1f MiB", r.settled.len(), len(r.users)-r.settled.len(), mib(grew))
	if grew > 8<<20 {
		t.Errorf("recent: %.1f MiB, want about 6", mib(grew))
	}
	runtime.KeepAlive(r)
}

// fillActionQueue fills m's queue, not started, as ADR 0014 G9c's scale tests do: full delete
// batches of the corpus's worst message (each delete its own copy) until the low share refuses,
// then honeypot actions of it until the bound refuses. It returns the counter.
func fillActionQueue(t *testing.T, m *Module) int64 {
	t.Helper()
	ctx := t.Context()
	seed := uint64(1000)
	next := func() discord.Message {
		seed++
		return worstMessage(t, seed)
	}
	user := snowflake.ID(1215000000000200000)
	batches := 0
	for drops(m.queue).dropped == 0 {
		user++
		for range maxDeleteBatch {
			msg := next()
			m.queueDelete(ctx, user, pendingDelete{
				guildID: guildID, who: sender{User: msg.Author, Member: msg.Member}, msg: msg,
				reason: honeypotReason, honeypot: true, what: "scale",
			})
			if drops(m.queue).dropped > 0 {
				break
			}
		}
		batches++
	}
	honeypots := 0
	for drops(m.queue).protected == 0 {
		user++
		msg := next()
		token, _ := m.recent.claimHoneypot(user, m.now())
		m.queueHoneypot(ctx, guildID, sender{User: msg.Author, Member: msg.Member}, msg, token)
		honeypots++
	}
	if d := drops(m.queue); d.protWhy != "queue bytes full" {
		t.Fatalf("fill stopped at %q, want the bytes", d.protWhy)
	}
	got := queueBytes(m.queue)
	t.Logf("filled: %d batches, %d honeypot actions, %.1f MiB estimated", batches, honeypots, mib(uint64(got)))
	return got
}

// emptyActionQueue drops what m's queue holds.
func emptyActionQueue(t *testing.T, m *Module) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_ = m.queue.Drain(ctx) // what it abandons is the point
	if got := queueBytes(m.queue); got != 0 {
		t.Errorf("bytes after drain = %d, want 0", got)
	}
}

// TestScaleActionQueueBytes fills the action queue to its byte bound with the corpus's worst
// message and holds the estimate to 0.9–1.5× the heap it took (G9's contract), and the heap to
// 569 MiB (ADR 0014 G9c).
func TestScaleActionQueueBytes(t *testing.T) { //nolint:paralleltest // measures the heap, which other tests would skew
	testdb.Scale(t)
	m, _ := fakeModule(&fakeREST{}, nil, clock)
	before := heapAfterGC()
	est := fillActionQueue(t, m)
	grew := heapAfterGC() - before
	ratio := float64(est) / float64(grew)
	t.Logf("estimate %.1f MiB, heap growth %.1f MiB, ratio %.2f", mib(uint64(est)), mib(grew), ratio)
	if ratio < 0.9 || ratio > 1.5 {
		t.Errorf("estimate %.1f MiB against %.1f MiB of heap: ratio %.2f, want 0.9 to 1.5", mib(uint64(est)), mib(grew), ratio)
	}
	if grew > 569<<20 {
		t.Errorf("heap growth %.1f MiB, want at most 569", mib(grew))
	}
	emptyActionQueue(t, m)
	runtime.KeepAlive(m)
}

// TestScaleActionQueueCollector repeats the fill under the shipped GOMEMLIMIT (1200 MiB), with a
// held 350 MiB ballast for the other memory rows and 150 MiB of garbage a second for a minute,
// and records the collector's cycles and CPU share and the runtime's peak memory, which must stay
// under the container's 1536 MiB (ADR 0014 G9c, operator decision 3).
func TestScaleActionQueueCollector(t *testing.T) { //nolint:paralleltest // sets the process's memory limit
	testdb.Scale(t)
	old := debug.SetMemoryLimit(1200 << 20)
	defer debug.SetMemoryLimit(old)
	ballast := make([][]byte, 350)
	for i := range ballast {
		ballast[i] = make([]byte, 1<<20)
		for j := 0; j < len(ballast[i]); j += 4096 {
			ballast[i][j] = 1 // touched: resident, as the rows it stands for
		}
	}
	m, _ := fakeModule(&fakeREST{}, nil, clock)
	fillActionQueue(t, m)

	samples := []metrics.Sample{
		{Name: "/gc/cycles/total:gc-cycles"},
		{Name: "/cpu/classes/gc/total:cpu-seconds"},
		{Name: "/cpu/classes/total:cpu-seconds"},
		{Name: "/cpu/classes/idle:cpu-seconds"},
		{Name: "/memory/classes/total:bytes"},
	}
	// cpu is the CPU time the process used (the runtime's estimate, idle time taken out).
	read := func() (cycles uint64, gcCPU, cpu float64, total uint64) {
		metrics.Read(samples)
		return samples[0].Value.Uint64(), samples[1].Value.Float64(),
			samples[2].Value.Float64() - samples[3].Value.Float64(), samples[4].Value.Uint64()
	}
	cycles0, gc0, cpu0, peak := read()
	const (
		rate  = 150 << 20 // bytes of garbage a second
		tick  = 10 * time.Millisecond
		chunk = 64 << 10
	)
	var sink [][]byte
	end := time.Now().Add(time.Minute)
	for next := time.Now(); next.Before(end); next = next.Add(tick) {
		sink = sink[:0]
		for range rate / int(time.Second/tick) / chunk {
			sink = append(sink, make([]byte, chunk))
		}
		_, _, _, total := read()
		peak = max(peak, total)
		time.Sleep(time.Until(next.Add(tick)))
	}
	cycles1, gc1, cpu1, total := read()
	peak = max(peak, total)
	share := (gc1 - gc0) / (cpu1 - cpu0)
	t.Logf("a minute at 150 MiB/s of garbage: %d GC cycles, collector %.0f%% of the process's CPU (%.2f cores), peak %.0f MiB",
		cycles1-cycles0, 100*share, (gc1-gc0)/time.Minute.Seconds(), mib(peak))
	if peak >= 1536<<20 {
		t.Errorf("peak %.0f MiB, want under the 1536 MiB container limit", mib(peak))
	}
	emptyActionQueue(t, m)
	runtime.KeepAlive(ballast)
	runtime.KeepAlive(sink)
}
