package antispam

import (
	"sync"
	"time"
)

// dropWarnEvery spaces the warnings about what a bound forgot; health stays Degraded as long,
// as for the action queue's drops.
const dropWarnEvery = time.Minute

// overflow counts what one of anti-spam's memory bounds (the detector's posts, recent's settled
// claims) forgot early. The warning comes at most once per dropWarnEvery, and health stays
// Degraded as long after the last one.
type overflow struct {
	mu       sync.Mutex
	total    int64
	unwarned int64
	last     time.Time     // when the bound last forgot something
	warnedAt time.Time     // when the last warning was logged
	kept     time.Duration // the detector's: the age of the oldest post kept, at the last eviction
}

// add counts n more forgotten at now, kept being the detector's window left. It returns the
// count to warn about now, 0 if a warning came less than dropWarnEvery ago.
func (o *overflow) add(n int, kept time.Duration, now time.Time) int64 {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.total += int64(n)
	o.unwarned += int64(n)
	o.last, o.kept = now, kept
	return o.takeWarnLocked(now)
}

// takeWarn returns what add held back once dropWarnEvery has passed since the last warning.
func (o *overflow) takeWarn(now time.Time) int64 {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.takeWarnLocked(now)
}

func (o *overflow) takeWarnLocked(now time.Time) int64 {
	if o.unwarned == 0 || now.Sub(o.warnedAt) < dropWarnEvery {
		return 0
	}
	n := o.unwarned
	o.unwarned, o.warnedAt = 0, now
	return n
}

// state returns the total, whether the bound forgot something less than dropWarnEvery before
// now, and the detector's window left then.
func (o *overflow) state(now time.Time) (total int64, recent bool, kept time.Duration) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.total, o.total > 0 && now.Sub(o.last) < dropWarnEvery, o.kept
}
