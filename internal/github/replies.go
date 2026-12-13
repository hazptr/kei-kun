package github

import (
	"sync"
	"time"

	"github.com/disgoorg/snowflake/v2"
)

// The channel reply limit (ADR 0011 §6), shared by references and /issue search's show.
const (
	// showEvery is a channel's reply limit: one reply per channel per 10 s, references and
	// public search answers together.
	showEvery = 10 * time.Second
	// maxLimited bounds the reply limit's map: past it, entries older than showEvery are dropped.
	maxLimited = 1000
)

// replyLimit is a channel's reply limit (§6): one reply per channel per showEvery. A thread is
// its own channel. In memory: a restart forgets it.
type replyLimit struct {
	mu   sync.Mutex
	last map[snowflake.ID]time.Time
}

// allow reports whether ch may get a reply at now, and if so counts it.
func (l *replyLimit) allow(ch snowflake.ID, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if t, ok := l.last[ch]; ok && now.Sub(t) < showEvery {
		return false
	}
	if l.last == nil {
		l.last = map[snowflake.ID]time.Time{}
	}
	if len(l.last) >= maxLimited {
		for id, t := range l.last {
			if now.Sub(t) >= showEvery {
				delete(l.last, id)
			}
		}
	}
	l.last[ch] = now
	return true
}
