package posthere

import (
	"sync"
	"time"

	"github.com/disgoorg/snowflake/v2"
)

const (
	// everyChannel and everyMember are the cooldown (ADR 0033 §6): one post per 3 s in a channel, and
	// one per 15 s by a member.
	everyChannel = 3 * time.Second
	everyMember  = 15 * time.Second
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

// started is one post's cooldowns.
type started struct {
	of  [2]held
	end [2]time.Time
}

// take starts the cooldowns of a post in ch by member at now, and returns them; nil while one runs,
// with when the later one ends, and then starts neither.
func (l *limits) take(ch, member snowflake.ID, now time.Time) (*started, time.Time) {
	st := &started{
		of:  [2]held{{id: ch}, {member: true, id: member}},
		end: [2]time.Time{now.Add(everyChannel), now.Add(everyMember)},
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	end := l.until[st.of[0]]
	if t := l.until[st.of[1]]; t.After(end) {
		end = t
	}
	if now.Before(end) {
		return nil, end
	}
	if len(l.until)+len(st.of) > maxHeld {
		for k, t := range l.until {
			if !now.Before(t) {
				delete(l.until, k)
			}
		}
	}
	if len(l.until)+len(st.of) > maxHeld {
		return nil, now.Add(everyMember)
	}
	for i, k := range st.of {
		l.until[k] = st.end[i]
	}
	return st, time.Time{}
}

// release gives back the cooldowns of st, unless later ones took their place.
func (l *limits) release(st *started) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i, k := range st.of {
		if t, ok := l.until[k]; ok && t.Equal(st.end[i]) {
			delete(l.until, k)
		}
	}
}
