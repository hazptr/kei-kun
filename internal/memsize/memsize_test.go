package memsize

import (
	"fmt"
	"runtime"
	"strconv"
	"testing"
	"time"
)

// TestCycleWithFanOutStops: a value with two pointers back to itself would take 2^64 visits
// under the depth bound alone; the visit budget stops it and keeps what it counted.
func TestCycleWithFanOutStops(t *testing.T) {
	t.Parallel()
	type node struct{ a, b *node }
	n := &node{}
	n.a, n.b = n, n
	size := New().Of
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
	size := New().Of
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
