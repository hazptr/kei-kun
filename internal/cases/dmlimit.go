package cases

import (
	"sync"
	"time"
)

// DMClass is who caused a DM, for the rate limit.
type DMClass int

const (
	// DMAutomatic is a feature acting on its own (anti-spam). The zero value.
	DMAutomatic DMClass = iota
	// DMModerator is a moderator's command (/warn, /timeout, …): it has a reserved bucket.
	DMModerator
)

// String names the class for logs: automatic or moderator.
func (c DMClass) String() string {
	if c == DMModerator {
		return "moderator"
	}
	return "automatic"
}

// The DM rate limit (ADR 0008 §5): an automatic DM takes a token from the shared bucket, a
// moderator's from the reserve, then from the shared one. A 40003 refusal pauses every DM for
// dmCoolOff; both buckets come out of it empty.
const (
	dmSharedTokens  = 10
	dmReserveTokens = 5
	dmRefill        = 5 * time.Second // one token back per bucket
	dmCoolOff       = 10 * time.Minute
)

// Why take refused a token, for the log.
const (
	skipNoToken = "no_token"
	skipCoolOff = "cool_off"
)

// bucket is a token bucket that gets one token back every dmRefill, up to size.
type bucket struct {
	size   int
	tokens int
	at     time.Time // when the last token came back, or when it was last full
}

// refill adds the tokens due by now. A clock that stepped back restarts the count from now.
func (b *bucket) refill(now time.Time) {
	if now.Before(b.at) {
		b.at = now
		return
	}
	if n := int(now.Sub(b.at) / dmRefill); n > 0 {
		b.tokens = min(b.size, b.tokens+n)
		b.at = b.at.Add(time.Duration(n) * dmRefill)
	}
	if b.tokens == b.size {
		b.at = now
	}
}

// take uses one token, reporting false when there is none.
func (b *bucket) take() bool {
	if b.tokens == 0 {
		return false
	}
	b.tokens--
	return true
}

// empty drops every token; the next comes back dmRefill after at.
func (b *bucket) empty(at time.Time) {
	b.tokens = 0
	b.at = at
}

// dmLimit is the bot's one DM rate limit. Safe for concurrent use; a restart starts it full.
type dmLimit struct {
	now       func() time.Time
	mu        sync.Mutex
	shared    bucket
	reserve   bucket
	cooling   bool      // a cool-off was started and take hasn't seen it end
	coolUntil time.Time // DMs are paused before it
}

func newDMLimit(now func() time.Time) *dmLimit {
	t := now()
	return &dmLimit{
		now:     now,
		shared:  bucket{size: dmSharedTokens, tokens: dmSharedTokens, at: t},
		reserve: bucket{size: dmReserveTokens, tokens: dmReserveTokens, at: t},
	}
}

// take uses a token for a DM of class. It returns "" when it did, else why not: skipCoolOff
// during a cool-off, skipNoToken without a token. The first take after a cool-off ends finds both
// buckets empty, refilling from the cool-off's end.
func (l *dmLimit) take(class DMClass) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if l.cooling {
		// A clock that stepped back mustn't stretch the cool-off past its length.
		if l.coolUntil.Sub(now) > dmCoolOff {
			l.coolUntil = now.Add(dmCoolOff)
		}
		if now.Before(l.coolUntil) {
			return skipCoolOff
		}
		l.cooling = false
		l.shared.empty(l.coolUntil)
		l.reserve.empty(l.coolUntil)
	}
	l.shared.refill(now)
	l.reserve.refill(now)
	if class == DMModerator && l.reserve.take() {
		return ""
	}
	if l.shared.take() {
		return ""
	}
	return skipNoToken
}

// coolOff pauses every DM for dmCoolOff from now; a later call restarts it.
func (l *dmLimit) coolOff() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cooling = true
	l.coolUntil = l.now().Add(dmCoolOff)
}
