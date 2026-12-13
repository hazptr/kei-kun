package dashboard

import (
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/webapi"
)

// bucket is what a signed-in request counts against (ADR 0013 §3, §16).
type bucket int

const (
	// bucketRead: a GET, HEAD or query (webapi.KindRead, webapi.KindQuery).
	bucketRead bucket = iota
	// bucketChange: a change (webapi.KindChange).
	bucketChange
	// bucketFile: a file download (webapi.RawOpts.Files), apart from the reads.
	bucketFile
	numBuckets
)

// Per-user limits (ADR 0013 §3): each bucket's cap in one window (limitWindow).
const (
	userReadCap   = 240
	userChangeCap = 30
	userFileCap   = 600
	// limitUsers bounds the users counted in one window; past it, further users share the
	// overflow counts until the window ends.
	limitUsers = 1024
)

// limit is b's cap.
func (b bucket) limit() int {
	switch b {
	case bucketChange:
		return userChangeCap
	case bucketFile:
		return userFileCap
	default:
		return userReadCap
	}
}

// bucketFor is the bucket of a request of kind k; files marks a file download route.
func bucketFor(k webapi.Kind, files bool) bucket {
	switch {
	case k == webapi.KindChange:
		return bucketChange
	case files:
		return bucketFile
	default:
		return bucketRead
	}
}

// String names the bucket for the log.
func (b bucket) String() string {
	switch b {
	case bucketChange:
		return "change"
	case bucketFile:
		return "file"
	default:
		return "read"
	}
}

// logCSRF is the userCounts.logged bit of a failed CSRF check; bit b is bucket b's refusal.
const logCSRF = int(numBuckets)

// userCounts is one user's (or the overflow's) requests in the window, per bucket, and what
// was logged about them.
type userCounts struct {
	n      [numBuckets]int
	logged uint8 // bit b: bucket b's refusal (or, at logCSRF, a failed CSRF check) logged
}

// userLimiter counts signed-in requests per user in one fixed window on the caller's clock
// (the dashboard's). It holds at most limitUsers users plus the overflow counts, all dropped
// when the window ends.
type userLimiter struct {
	mu       sync.Mutex
	window   window
	users    map[snowflake.ID]userCounts
	overflow userCounts
}

func newUserLimiter() *userLimiter {
	return &userLimiter{users: make(map[snowflake.ID]userCounts, limitUsers)}
}

// take counts one request of user against bucket b at now, reporting false and the wait until
// the window ends (at least a second) when the bucket's cap is spent, and then whether this is
// the first such refusal of user (or the overflow) and b in the window, the one to log. A
// refused request isn't counted. A user first seen once limitUsers are counted shares the
// overflow counts for the rest of the window.
func (l *userLimiter) take(user snowflake.ID, b bucket, now time.Time) (ok bool, wait time.Duration, first bool) {
	l.update(user, now, func(c *userCounts) {
		if c.n[b] < b.limit() {
			c.n[b]++
			ok = true
			return
		}
		wait = l.window.wait(now)
		first = c.markLogged(int(b))
	})
	return ok, wait, first
}

// firstCSRF reports whether a failed CSRF check of user at now is the first in the window
// (user's own, or the overflow's), the one to log.
func (l *userLimiter) firstCSRF(user snowflake.ID, now time.Time) (first bool) {
	l.update(user, now, func(c *userCounts) { first = c.markLogged(logCSRF) })
	return first
}

// update runs f on user's counts in the window at now (the overflow's past limitUsers), under
// the lock, and stores them.
func (l *userLimiter) update(user snowflake.ID, now time.Time, f func(*userCounts)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.window.roll(now) {
		clear(l.users)
		l.overflow = userCounts{}
	}
	c, counted := l.users[user]
	if !counted && len(l.users) >= limitUsers {
		f(&l.overflow)
		return
	}
	f(&c)
	l.users[user] = c
}

// markLogged sets logged bit i, reporting whether it was clear.
func (c *userCounts) markLogged(i int) bool {
	bit := uint8(1) << i
	if c.logged&bit != 0 {
		return false
	}
	c.logged |= bit
	return true
}

// counted is how many users have counts of their own in the window.
func (l *userLimiter) counted() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.users)
}

// takeUser counts a signed-in request of userID, of kind k, against its bucket (bucketFor with
// the route's file flag), reporting the 429 rate_limited refusal when it is spent; the wait
// goes in the request's state for Retry-After. The first refusal of a user and bucket in a
// window is logged at info.
func (d *Dashboard) takeUser(r *http.Request, userID snowflake.ID, k webapi.Kind) *webapi.Error {
	st := stateOf(r)
	b := bucketFor(k, st.files)
	ok, wait, first := d.limiter.take(userID, b, d.now())
	if ok {
		return nil
	}
	if first {
		d.log.InfoContext(r.Context(), "api request rate limited", slog.String("request_id", st.id),
			slog.String("user_id", userID.String()), slog.String("bucket", b.String()), slog.String("route", st.route))
	}
	st.retryAfter = wait
	return errRateLimited()
}

// rateLimited is the 429 rate_limited refusal with Retry-After set on w (setRetryAfter).
func rateLimited(w http.ResponseWriter, wait time.Duration) error {
	setRetryAfter(w, wait)
	return &webapi.Error{Status: http.StatusTooManyRequests, Code: webapi.CodeRateLimited, Msg: msgRateLimited}
}

// setRetryAfter sets Retry-After on w to wait in whole seconds, rounded up.
func setRetryAfter(w http.ResponseWriter, wait time.Duration) {
	w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
}

// errRateLimited is the 429 rate_limited refusal.
func errRateLimited() *webapi.Error {
	return &webapi.Error{Status: http.StatusTooManyRequests, Code: webapi.CodeRateLimited, Msg: msgRateLimited}
}
