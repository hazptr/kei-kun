package antispam

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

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
// with one-key posts by a million distinct users, and recent at its bound, against ADR 0014
// G9b's memory rows (~22 MiB and ~6 MiB).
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
		d := NewDetector(DupConfig{Channels: 3, Window: 24 * time.Hour})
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
	rd := NewDetector(DupConfig{Channels: 1, Window: time.Minute})
	at := t0()
	for i := range recentMaxSettled + 1013 {
		user := snowflake.ID(i + 1)
		_, run, _ := r.observe(rd, Post{UserID: user, ChannelID: 1, MessageID: user, Keys: keys[:1], At: at}, at,
			func(Verdict) string { return dupReason(3, 30*time.Second) + fmt.Sprint(i) })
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
