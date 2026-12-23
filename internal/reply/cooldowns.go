package reply

import (
	"maps"
	"sync"
	"time"

	"github.com/disgoorg/snowflake/v2"
)

const (
	// PauseFor is how long a channel gets no answers after Discord refused one there for missing
	// access or permissions (Cooldowns.Pause).
	PauseFor = 10 * time.Minute
	// MaxPaused bounds the paused channels held at once.
	MaxPaused = 1000
)

// Cooldowns are quiet times after an answer, by a key of the module's (the channel, a rule in a
// channel), and channels paused for missing permissions. In memory, bounded; a restart forgets
// them. Create it with NewCooldowns; safe for concurrent use.
type Cooldowns[K comparable] struct {
	mu    sync.Mutex
	limit int
	until map[K]time.Time
	held  map[snowflake.ID]time.Time // paused channels, until when
}

// NewCooldowns returns cooldowns holding at most limit keys: past it, ended entries are dropped
// first, and a key that still finds it full gets no answer.
func NewCooldowns[K comparable](limit int) *Cooldowns[K] {
	return &Cooldowns[K]{limit: limit, until: map[K]time.Time{}, held: map[snowflake.ID]time.Time{}}
}

// Allow reports whether key may get an answer in channel ch at now, and if so starts its
// cooldown d (0 or less: none). In a paused channel it never may.
func (c *Cooldowns[K]) Allow(key K, ch snowflake.ID, now time.Time, d time.Duration) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if t, ok := c.held[ch]; ok && now.Before(t) {
		return false
	}
	if t, ok := c.until[key]; ok && now.Before(t) {
		return false
	}
	if d <= 0 {
		return true
	}
	if len(c.until) >= c.limit {
		prune(c.until, now)
	}
	if len(c.until) >= c.limit {
		return false
	}
	c.until[key] = now.Add(d)
	return true
}

// Active reports whether key would get no answer in channel ch at now: its cooldown runs or the channel
// is paused.
func (c *Cooldowns[K]) Active(key K, ch snowflake.ID, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return now.Before(c.held[ch]) || now.Before(c.until[key])
}

// Until is when key's cooldown in channel ch, or ch's pause, ends: the later one, zero without
// either.
func (c *Cooldowns[K]) Until(key K, ch snowflake.ID) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	if t := c.held[ch]; t.After(c.until[key]) {
		return t
	}
	return c.until[key]
}

// Release gives back the cooldown d started for key at at, unless a later one took its place:
// the answer it allowed went out to no one.
func (c *Cooldowns[K]) Release(key K, at time.Time, d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if t, ok := c.until[key]; ok && t.Equal(at.Add(d)) {
		delete(c.until, key)
	}
}

// Forget ends the cooldown of every key match reports true for; paused channels stay paused. match
// runs under the lock: it must not call c.
func (c *Cooldowns[K]) Forget(match func(key K) bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	maps.DeleteFunc(c.until, func(k K, _ time.Time) bool { return match(k) })
}

// Pause holds ch's answers for PauseFor from now.
func (c *Cooldowns[K]) Pause(ch snowflake.ID, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.held) >= MaxPaused {
		prune(c.held, now)
	}
	if len(c.held) < MaxPaused {
		c.held[ch] = now.Add(PauseFor)
	}
}

// Held reports whether ch is paused at now.
func (c *Cooldowns[K]) Held(ch snowflake.ID, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	t, ok := c.held[ch]
	return ok && now.Before(t)
}

// Paused is how many channels are paused at now.
func (c *Cooldowns[K]) Paused(now time.Time) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, t := range c.held {
		if now.Before(t) {
			n++
		}
	}
	return n
}

// prune drops the entries of m that ended by now.
func prune[K comparable](m map[K]time.Time, now time.Time) {
	for k, t := range m {
		if !now.Before(t) {
			delete(m, k)
		}
	}
}
