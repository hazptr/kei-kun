package dashboard

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/webapi"
)

// limitStart is when the rate-limiter tests begin.
func limitStart() time.Time { return time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC) }

// takeN takes n requests of user against b at now, returning how many were allowed.
func takeN(l *userLimiter, user snowflake.ID, b bucket, now time.Time, n int) int {
	allowed := 0
	for range n {
		if ok, _, _ := l.take(user, b, now); ok {
			allowed++
		}
	}
	return allowed
}

func TestBucketFor(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		kind  webapi.Kind
		files bool
		want  bucket
	}{
		{"read", webapi.KindRead, false, bucketRead},
		{"query", webapi.KindQuery, false, bucketRead},
		{"change", webapi.KindChange, false, bucketChange},
		{"file", webapi.KindRead, true, bucketFile},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := bucketFor(tt.kind, tt.files); got != tt.want {
				t.Errorf("bucketFor(%v, %v) = %d, want %d", tt.kind, tt.files, got, tt.want)
			}
		})
	}
}

// TestUserLimiterBuckets: each bucket has its own cap per user in the window; a spent one
// refuses with the wait until the window ends, and leaves the others and other users alone.
func TestUserLimiterBuckets(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		bucket bucket
		cap    int
	}{
		{"reads", bucketRead, 240},
		{"changes", bucketChange, 30},
		{"files", bucketFile, 600},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			l := newUserLimiter()
			now := limitStart()
			if got := takeN(l, 1, tt.bucket, now, tt.cap); got != tt.cap {
				t.Fatalf("allowed %d of the cap %d", got, tt.cap)
			}
			later := now.Add(20 * time.Second)
			ok, wait, _ := l.take(1, tt.bucket, later)
			if ok || wait != 40*time.Second {
				t.Errorf("past the cap: ok %v, wait %v; want refused, 40s", ok, wait)
			}
			for b := range numBuckets {
				if b == tt.bucket {
					continue
				}
				if ok, _, _ := l.take(1, b, later); !ok {
					t.Errorf("bucket %d refused after bucket %d was spent", b, tt.bucket)
				}
			}
			if ok, _, _ := l.take(2, tt.bucket, later); !ok {
				t.Error("another user refused")
			}
		})
	}
}

// TestUserLimiterWindow: the window is fixed: it starts at the first request, ends a minute
// later whatever came between, and the next request starts a new one; a clock stepping back
// starts one too. The wait is at least a second.
func TestUserLimiterWindow(t *testing.T) {
	t.Parallel()
	l := newUserLimiter()
	start := limitStart()
	takeN(l, 1, bucketChange, start, userChangeCap)
	end := start.Add(limitWindow)
	if ok, wait, _ := l.take(1, bucketChange, end.Add(-time.Millisecond)); ok || wait != time.Second {
		t.Errorf("just before the end: ok %v, wait %v; want refused, 1s", ok, wait)
	}
	if got := takeN(l, 1, bucketChange, end, userChangeCap+1); got != userChangeCap {
		t.Errorf("next window allowed %d, want %d", got, userChangeCap)
	}
	if ok, wait, _ := l.take(1, bucketChange, end.Add(30*time.Second)); ok || wait != 30*time.Second {
		t.Errorf("mid next window: ok %v, wait %v; want refused, 30s", ok, wait)
	}
	if got := takeN(l, 1, bucketChange, start, userChangeCap); got != userChangeCap {
		t.Errorf("after the clock stepped back allowed %d, want %d", got, userChangeCap)
	}
}

// TestUserLimiterOverflow: at most limitUsers users get counts of their own in a window; the
// ones after share one overflow counter with the same caps until the window ends, when they
// get their own again.
func TestUserLimiterOverflow(t *testing.T) {
	t.Parallel()
	l := newUserLimiter()
	now := limitStart()
	for u := range snowflake.ID(limitUsers) {
		if ok, _, _ := l.take(u+1, bucketRead, now); !ok {
			t.Fatalf("user %d refused", u+1)
		}
	}
	if n := l.counted(); n != limitUsers {
		t.Fatalf("counted %d users, want %d", n, limitUsers)
	}
	late, later := snowflake.ID(5000), snowflake.ID(5001)
	if got := takeN(l, late, bucketRead, now, userReadCap-10); got != userReadCap-10 {
		t.Fatalf("overflow allowed %d, want %d", got, userReadCap-10)
	}
	if got := takeN(l, later, bucketRead, now, 20); got != 10 {
		t.Errorf("second overflow user allowed %d of the shared rest, want 10", got)
	}
	if ok, _, _ := l.take(late, bucketChange, now); !ok {
		t.Error("overflow's changes refused with only its reads spent")
	}
	if ok, _, _ := l.take(1, bucketRead, now); !ok {
		t.Error("a counted user refused by the overflow")
	}
	if n := l.counted(); n != limitUsers {
		t.Errorf("counted %d users past the cap, want %d", n, limitUsers)
	}
	next := now.Add(limitWindow)
	if got := takeN(l, late, bucketRead, next, userReadCap); got != userReadCap {
		t.Errorf("next window allowed the late user %d, want %d", got, userReadCap)
	}
	if got := takeN(l, later, bucketRead, next, userReadCap); got != userReadCap {
		t.Errorf("next window allowed the later user %d, want %d (own counts)", got, userReadCap)
	}
	if n := l.counted(); n != 2 {
		t.Errorf("counted %d users in the next window, want 2", n)
	}
}

// TestUserLimiterConcurrent: requests of one user from many goroutines are allowed exactly up
// to the cap.
func TestUserLimiterConcurrent(t *testing.T) {
	t.Parallel()
	l := newUserLimiter()
	now := limitStart()
	var allowed atomic.Int64
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			allowed.Add(int64(takeN(l, 1, bucketRead, now, 100)))
		})
	}
	wg.Wait()
	if n := allowed.Load(); n != userReadCap {
		t.Errorf("allowed %d, want %d", n, userReadCap)
	}
}

// TestUserLimiterFirstRefusal: only the first refusal of a user and bucket in a window is the
// one to log; other buckets, other users, the overflow and the next window each get theirs.
// A failed CSRF check is logged once per user and window the same way.
func TestUserLimiterFirstRefusal(t *testing.T) {
	t.Parallel()
	l := newUserLimiter()
	now := limitStart()
	takeN(l, 1, bucketChange, now, userChangeCap)
	firsts := func(user snowflake.ID, b bucket, at time.Time, n int) int {
		count := 0
		for range n {
			if _, _, first := l.take(user, b, at); first {
				count++
			}
		}
		return count
	}
	if got := firsts(1, bucketChange, now, 5); got != 1 {
		t.Errorf("%d first refusals of five, want 1", got)
	}
	takeN(l, 1, bucketRead, now, userReadCap)
	if got := firsts(1, bucketRead, now, 3); got != 1 {
		t.Errorf("reads after changes: %d first refusals, want 1", got)
	}
	takeN(l, 2, bucketChange, now, userChangeCap)
	if got := firsts(2, bucketChange, now, 3); got != 1 {
		t.Errorf("another user: %d first refusals, want 1", got)
	}
	if !l.firstCSRF(1, now) || l.firstCSRF(1, now) {
		t.Error("CSRF failures of one window: want the first logged only")
	}
	if !l.firstCSRF(2, now) {
		t.Error("another user's CSRF failure not logged")
	}
	next := now.Add(limitWindow)
	takeN(l, 1, bucketChange, next, userChangeCap)
	if got := firsts(1, bucketChange, next, 3); got != 1 {
		t.Errorf("next window: %d first refusals, want 1", got)
	}
	if !l.firstCSRF(1, next) {
		t.Error("next window's CSRF failure not logged")
	}

	o := newUserLimiter()
	for u := range snowflake.ID(limitUsers) {
		o.take(u+1, bucketRead, now)
	}
	takeN(o, 5000, bucketChange, now, userChangeCap)
	if _, _, first := o.take(5000, bucketChange, now); !first {
		t.Error("overflow's first refusal not logged")
	}
	if _, _, first := o.take(5001, bucketChange, now); first {
		t.Error("overflow's second user logged again in the window")
	}
}

// counted is how many users have counts of their own in the window.
func (l *userLimiter) counted() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.users)
}
