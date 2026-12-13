package host_test

import (
	"fmt"
	"runtime"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"

	"github.com/hazptr/kei-kun/internal/host"
)

// measuredHeap is the heap one event of s holds: n decoded copies kept alive, HeapAlloc
// after GC, divided by n.
func measuredHeap(tb testing.TB, s shape, n int) float64 {
	tb.Helper()
	payloads := make([][]byte, n+1)
	c := newCorpSeed(7)
	for i := range payloads {
		payloads[i] = s.payload(tb, c)
	}
	keep := make([]bot.Event, n)
	var before, after runtime.MemStats
	// The decoder's state is pooled and survives one collection: a decode of the same size
	// first, so it is alive on both sides of the measurement instead of on one.
	s.wrap(tb, payloads[n])
	runtime.GC()
	runtime.ReadMemStats(&before)
	for i := range keep {
		keep[i] = s.wrap(tb, payloads[i])
	}
	runtime.GC()
	runtime.ReadMemStats(&after)
	runtime.KeepAlive(keep)
	runtime.KeepAlive(payloads) // freed in between, they would count against the copies
	return float64(int64(after.HeapAlloc)-int64(before.HeapAlloc)) / float64(n)
}

//nolint:paralleltest // measures the heap: a parallel test's allocations would count
func TestEstimateAgainstHeap(t *testing.T) {
	size := host.Sizer()
	for _, s := range corpus() {
		est := float64(size(s.build(t)))
		n := min(max(32, int(2<<20/max(est, 1))), 300)
		heap := measuredHeap(t, s, n)
		if r := est / heap; r < 0.9 || r > 1.5 {
			// Memory another goroutine frees meanwhile (an earlier test's hosts winding down,
			// under -count) skews one measurement: take the median of three.
			m := []float64{heap, measuredHeap(t, s, n), measuredHeap(t, s, n)}
			slices.Sort(m)
			heap = m[1]
		}
		ratio := est / heap
		t.Logf("%-55s %-26s est %9.0f heap %9.0f ratio %.2f", s.name, s.event, est, heap, ratio)
		if ratio < 0.9 || ratio > 1.5 {
			t.Errorf("%s: estimate %.0f B, heap %.0f B: ratio %.2f, want 0.9 to 1.5", s.name, est, heap, ratio)
		}
	}
}

// TestEventMaxCoversTheCorpus: each supported event's largest estimate, which Register checks
// every owner's shards against (so the real registrations can't take an event too big for an
// empty shard), covers the event's worst instance in the corpus.
func TestEventMaxCoversTheCorpus(t *testing.T) {
	t.Parallel()
	size := host.Sizer()
	worst := make(map[string]int64)
	for _, s := range corpus() {
		worst[s.event] = max(worst[s.event], size(s.build(t)))
	}
	for event, limit := range host.EventMax() {
		if worst[event] == 0 {
			t.Errorf("no %s in the corpus", event)
		}
		if worst[event] > limit {
			t.Errorf("the worst %s is %d B, past its largest estimate %d B", event, worst[event], limit)
		}
		t.Logf("%-25s worst %7.1f KiB of %4d KiB", event, float64(worst[event])/kib, limit/kib)
	}
}

// BenchmarkEstimate is the estimate of the raid reply, 166 KiB of heap and 174 KiB estimated
// at implementation (ADR 0014 G9: under 100 µs); TestScaleEstimateSpeed holds it there.
func BenchmarkEstimate(b *testing.B) {
	size := host.Sizer()
	ev := raidReplyShape().build(b)
	size(ev) // the type cache
	b.ReportAllocs()
	for b.Loop() {
		size(ev)
	}
}

// TestCycleWithFanOutStops: a value with two pointers back to itself would take 2^64 visits
// under the depth bound alone; the visit budget stops it and keeps what it counted.
func TestCycleWithFanOutStops(t *testing.T) {
	t.Parallel()
	type node struct{ a, b *node }
	n := &node{}
	n.a, n.b = n, n
	size := host.Sizer()
	done := make(chan int64, 1)
	go func() { done <- size(n) }()
	select {
	case got := <-done:
		if got <= 0 {
			t.Errorf("size = %d, want what it counted before the budget", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("size of a self-referencing value didn't return")
	}
}

// TestCorpusWithinVisitBudget: every corpus event takes a small part of the visit budget, so
// the budget cuts no real event's estimate short.
func TestCorpusWithinVisitBudget(t *testing.T) {
	t.Parallel()
	for _, s := range corpus() {
		if n := host.Visits(s.build(t)); n > host.MaxVisits/10 {
			t.Errorf("%s: %d visits, more than a tenth of the budget (%d)", s.name, n, host.MaxVisits)
		}
	}
}

// mapHeap is the heap one value of mk holds: n of them kept alive, HeapAlloc after GC.
func mapHeap(n int, mk func() any) float64 {
	keep := make([]any, n)
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	for i := range keep {
		keep[i] = mk()
	}
	runtime.GC()
	runtime.ReadMemStats(&after)
	runtime.KeepAlive(keep)
	return float64(int64(after.HeapAlloc)-int64(before.HeapAlloc)) / float64(n)
}

//nolint:paralleltest // measures the heap: a parallel test's allocations would count
func TestMapEstimateAgainstHeap(t *testing.T) {
	size := host.Sizer()
	for _, n := range []int{0, 1, 8, 9, 100, 900, 1000, 5000} {
		shapes := []struct {
			name string
			mk   func() any
		}{
			{"map[uint64]uint64", func() any {
				m := make(map[uint64]uint64)
				for i := range n {
					m[uint64(i)] = uint64(i)
				}
				return &m
			}},
			{"map[string]string", func() any {
				m := make(map[string]string)
				for i := range n {
					// Keys of 16 bytes and more: past the tiny allocator, which the race
					// detector turns off.
					m[fmt.Sprintf("key-%012d", i)] = "a value of some length " + strconv.Itoa(i)
				}
				return &m
			}},
			{"map[uint64][200]byte", func() any {
				m := make(map[uint64][200]byte)
				for i := range n {
					m[uint64(i)] = [200]byte{}
				}
				return &m
			}},
		}
		for _, s := range shapes {
			est := float64(size(s.mk()))
			heap := mapHeap(max(4, 100_000/(n+1)), s.mk)
			ratio := est / heap
			t.Logf("%-22s %5d entries: est %8.0f heap %8.0f ratio %.2f", s.name, n, est, heap, ratio)
			if ratio < 0.9 || ratio > 1.1 {
				t.Errorf("%s of %d: estimate %.0f B, heap %.0f B: ratio %.2f, want 0.9 to 1.1", s.name, n, est, heap, ratio)
			}
		}
	}
}
