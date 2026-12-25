package levels

import (
	"cmp"
	"math"
	"math/rand/v2"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/disgoorg/snowflake/v2"
)

// maxHeld bounds the buffer (ADR 0015 §5): twice the server the design is for. Past it a message
// from a member not already held counts nothing.
const maxHeld = 100_000

// entry is one member's state in the buffer: 24 B. It is held while the member has unsaved counts
// or an award inside the cooldown.
type entry struct {
	last int64        // the last award on the module's steady clock (Module.mono), milliseconds
	ch   snowflake.ID // the channel of the last award (for level-up announcements)
	xp   int32        // unsaved XP
	msgs int32        // unsaved messages
}

// unsaved reports whether e has counts no flush has taken.
func (e *entry) unsaved() bool { return e.xp != 0 || e.msgs != 0 }

// week is the week of e's last award, the wall clock being skew ms ahead of the steady one.
func (e *entry) week(skew int64) week { return weekOf(time.UnixMilli(e.last + skew)) }

// row is one member's counts in a batch.
type row struct {
	user snowflake.ID
	ch   snowflake.ID
	xp   int32
	msgs int32
	// week is the one the XP counts for: their last award's.
	week week
}

// batch is what one flush writes: the rows sorted by user (the order every writer of many xp
// rows locks them in, §12) and its sequence number, 0 until the flush numbers it.
type batch struct {
	n    int64
	rows []row
	// synced is whether its last write queued a level-up sync, for rolesync's wake once it lands.
	synced bool
}

// award is what observe did with a message.
type award int

const (
	awardCounted award = iota // a message counted, no XP: inside the cooldown
	awardGiven                // a message counted and XP given
	awardRefused              // a new member at the bound: nothing counted
)

// buffer is the in-memory map of unsaved counts and cooldowns (§5). Safe for concurrent use.
type buffer struct {
	max int

	mu  sync.Mutex
	m   map[snowflake.ID]entry
	rnd *rand.Rand // the awards' source, used under mu
	// unsaved is the number of entries with unsaved counts, written under mu, read without it.
	unsaved atomic.Int64
}

func newBuffer(maxEntries int, seed uint64) *buffer {
	return &buffer{
		max: maxEntries, m: make(map[snowflake.ID]entry),
		rnd: rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15)), //nolint:gosec // awards need no cryptographic randomness
	}
}

// observe counts a message of user in ch at now (steady ms): one more message and, when the
// cooldown (ms) has passed since their last award, a uniform award in [lo, hi] with ch remembered.
// A member not held while the buffer holds max is refused. No allocation for a held member.
func (b *buffer) observe(user, ch snowflake.ID, now, cooldown int64, lo, hi int) award {
	b.mu.Lock()
	defer b.mu.Unlock()
	e, ok := b.m[user]
	if !ok && len(b.m) >= b.max {
		return awardRefused
	}
	if !e.unsaved() {
		b.unsaved.Add(1)
	}
	e.msgs = addSat(e.msgs, 1)
	got := awardCounted
	if !ok || now-e.last >= cooldown {
		e.xp = addSat(e.xp, int32(lo+b.rnd.IntN(hi-lo+1))) //nolint:gosec // lo and hi are at most 1000 (Validate)
		e.last, e.ch = now, ch
		got = awardGiven
	}
	b.m[user] = e
	return got
}

// addSat is a + d, held at math.MaxInt32 (a counter in memory for over four years of awards).
func addSat(a, d int32) int32 {
	if a > math.MaxInt32-d {
		return math.MaxInt32
	}
	return a + d
}

// take moves every entry's unsaved counts into a batch sorted by user, zeroing them in the map,
// after evicting the entries with nothing unsaved whose cooldown (ms) has passed at now (steady
// ms). skew (ms) is how far the wall clock, which weeks go by, is ahead of the steady one. It returns a
// batch with no rows when nothing is unsaved. The sort runs after the lock is released.
func (b *buffer) take(now, cooldown, skew int64) *batch {
	b.mu.Lock()
	n := 0
	for user, e := range b.m {
		switch {
		case e.unsaved():
			n++
		case now-e.last >= cooldown:
			delete(b.m, user)
		}
	}
	out := &batch{rows: make([]row, 0, n)}
	for user, e := range b.m {
		if !e.unsaved() {
			continue
		}
		out.rows = append(out.rows, row{user: user, ch: e.ch, xp: e.xp, msgs: e.msgs, week: e.week(skew)})
		e.xp, e.msgs = 0, 0
		b.m[user] = e
	}
	b.unsaved.Store(0)
	b.mu.Unlock()
	slices.SortFunc(out.rows, func(a, c row) int { return cmp.Compare(a.user, c.user) })
	return out
}

// unsavedXP is user's XP no flush has taken.
func (b *buffer) unsavedXP(user snowflake.ID) int32 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.m[user].xp
}

// entryOf is user's entry, zero when they aren't held.
func (b *buffer) entryOf(user snowflake.ID) entry {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.m[user]
}

// unsavedMembers is the number of members with unsaved counts.
func (b *buffer) unsavedMembers() int { return int(b.unsaved.Load()) }
