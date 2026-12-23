package posthere

import (
	"sync"
	"time"

	"github.com/disgoorg/snowflake/v2"
)

const (
	// every is the cooldown (ADR 0033 §6): one post per every in a channel, and one by a member.
	every = 30 * time.Second
	// maxHeld bounds the cooldowns held, two a post: past it ended ones are dropped, and with none
	// ended nothing is posted.
	maxHeld = 2000
)

// held is what a cooldown is of: a channel (a thread is its own) or a member.
type held struct {
	member bool
	id     snowflake.ID
}

// limits is the shared cooldown. In memory: a restart forgets it.
type limits struct {
	mu    sync.Mutex
	until map[held]time.Time
}

func newLimits() *limits { return &limits{until: map[held]time.Time{}} }

// take starts the cooldowns of a post in ch by member at now and returns when they end; false
// while one runs, with when the later one ends, and then starts neither.
func (l *limits) take(ch, member snowflake.ID, now time.Time) (time.Time, bool) {
	c, m := held{id: ch}, held{member: true, id: member}
	l.mu.Lock()
	defer l.mu.Unlock()
	end := l.until[c]
	if t := l.until[m]; t.After(end) {
		end = t
	}
	if now.Before(end) {
		return end, false
	}
	next := now.Add(every)
	if len(l.until)+2 > maxHeld {
		for k, t := range l.until {
			if !now.Before(t) {
				delete(l.until, k)
			}
		}
	}
	if len(l.until)+2 > maxHeld {
		return next, false
	}
	l.until[c], l.until[m] = next, next
	return next, true
}

// release gives back the cooldowns take started until until, unless later ones took their place.
func (l *limits) release(ch, member snowflake.ID, until time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, k := range []held{{id: ch}, {member: true, id: member}} {
		if t, ok := l.until[k]; ok && t.Equal(until) {
			delete(l.until, k)
		}
	}
}
