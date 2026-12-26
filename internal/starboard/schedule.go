package starboard

import (
	"cmp"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/disgoorg/snowflake/v2"
)

// When a message is looked at (ADR 0042 §1): a star makes it due soon, and however many follow, one look
// counts them all. In memory: a star lost with it is counted at the message's next one.

const (
	// lookAfter is how long after a star its message is looked at, so that the ones close by count too.
	lookAfter = 5 * time.Second
	// restFor is the least time between two looks at a message; restLong the one at a message whose post
	// is older than oldPost, which Discord lets be edited only so often.
	restFor  = 30 * time.Second
	restLong = 10 * time.Minute
	oldPost  = time.Hour
	// maxWaiting is how many messages may wait for a look. A star on another is dropped.
	maxWaiting = 2000
	// maxKept bounds the messages held at all, those at rest included: past it one at rest is forgotten,
	// and may be looked at again sooner.
	maxKept = 2 * maxWaiting
	// After a failure that may pass, the next look waits retryFirst, doubled each time up to restLong.
	retryFirst = 10 * time.Second
	// maxFails is how many failures in a row end a message's looks, until its next star.
	maxFails = 5
)

// waiting is a message with stars to count, or at rest after it.
type waiting struct {
	channel snowflake.ID
	at      time.Time // when to look; zero: at rest
	rest    time.Time // no look before then
	// added: a star was given, not only taken back.
	added   bool
	looking bool
	fails   int
}

// look is a message to look at.
type look struct {
	message, channel snowflake.ID
	added            bool
}

// outcome is how a look ended.
type outcome struct {
	rest time.Duration // until the next one at the earliest; 0: restFor
	// failed: look again by itself. keep: however often it fails. again: it couldn't be done yet, which
	// is no failure.
	failed, keep, again bool
}

// schedule holds the messages to look at. It is safe for concurrent use.
type schedule struct {
	mu      sync.Mutex
	kept    map[snowflake.ID]*waiting
	due     int // of kept, those with a look ahead or running
	dropped int64
}

func newSchedule() *schedule { return &schedule{kept: map[snowflake.ID]*waiting{}} }

// note has message looked at after wait: a star was added to it, or taken back. False when there is no
// room.
func (s *schedule) note(message, channel snowflake.ID, added bool, now time.Time, wait time.Duration) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := s.kept[message]
	if ok && (!w.at.IsZero() || w.looking) {
		w.added = w.added || added
		if w.at.IsZero() { // the look that runs may have counted already
			w.at = now.Add(wait)
		}
		return true
	}
	if s.due >= maxWaiting {
		s.dropped++
		return false
	}
	if !ok {
		s.room()
		w = &waiting{}
		s.kept[message] = w
	}
	s.due++
	w.channel, w.added, w.at = channel, added, later(now.Add(wait), w.rest)
	return true
}

// room forgets a message at rest when no more are to be held. The caller holds mu.
func (s *schedule) room() {
	if len(s.kept) < maxKept {
		return
	}
	for id, w := range s.kept {
		if w.at.IsZero() && !w.looking {
			delete(s.kept, id)
			return
		}
	}
}

// take are the messages to look at now, the longest due first, and how long until the next one is, at most
// most. done ends each look.
func (s *schedule) take(now time.Time, most time.Duration) ([]look, time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	wait := most
	var out []look
	at := map[snowflake.ID]time.Time{}
	for id, w := range s.kept {
		switch {
		case w.looking:
		case w.at.IsZero():
			if !now.Before(w.rest) {
				delete(s.kept, id)
			}
		case now.Before(w.at):
			wait = min(wait, w.at.Sub(now))
		default:
			out = append(out, look{message: id, channel: w.channel, added: w.added})
			at[id] = w.at
			w.at, w.added, w.looking = time.Time{}, false, true
		}
	}
	slices.SortFunc(out, func(a, b look) int {
		return cmp.Or(at[a.message].Compare(at[b.message]), cmp.Compare(a.message, b.message))
	})
	return out, wait
}

// done ends the look l.
func (s *schedule) done(l look, o outcome, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := s.kept[l.message]
	if !ok {
		return
	}
	w.looking = false
	rest := o.rest
	if rest == 0 {
		rest = restFor
	}
	if o.failed {
		rest = max(rest, min(retryFirst<<min(w.fails, 10), restLong))
		w.fails++
	} else if !o.again {
		w.fails = 0
	}
	w.rest = now.Add(rest)
	switch {
	case o.again, o.failed && (o.keep || w.fails < maxFails):
		w.added = w.added || l.added
		w.at = w.rest
	case w.at.IsZero():
		s.due--
		w.fails = 0
	default: // stars came during the look
		w.at = later(w.at, w.rest)
	}
}

// waitingNow is how many messages wait for a look or are being looked at, and how many stars were dropped
// since the start.
func (s *schedule) waitingNow() (due int, dropped int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.due, s.dropped
}

func later(a, b time.Time) time.Time {
	if a.Before(b) {
		return b
	}
	return a
}

const (
	// maxHourly is how many messages are posted in an hour at most.
	maxHourly = 10
	hour      = time.Hour
)

// hourly holds back posts past maxHourly in an hour. It is safe for concurrent use.
type hourly struct {
	mu   sync.Mutex
	made []time.Time // in the last hour, at most maxHourly
	full time.Time   // when a message was last held back
}

// load adds the posts of an earlier run.
func (h *hourly) load(made []time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.made = append(h.made, made...)
}

// take reserves a post at now; false when there were enough within the hour. giveBack undoes it.
func (h *hourly) take(now time.Time) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pruneAt(now)
	if len(h.made) >= maxHourly {
		h.full = now
		return false
	}
	h.made = append(h.made, now)
	return true
}

func (h *hourly) giveBack(at time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if i := slices.IndexFunc(h.made, at.Equal); i >= 0 {
		h.made = slices.Delete(h.made, i, i+1)
	}
}

// reached reports whether messages are held back: one was, and there is no room yet.
func (h *hourly) reached(now time.Time) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pruneAt(now)
	return len(h.made) >= maxHourly && !h.full.IsZero() && now.Sub(h.full) < hour
}

func (h *hourly) pruneAt(now time.Time) {
	h.made = slices.DeleteFunc(h.made, func(at time.Time) bool { return now.Sub(at) >= hour })
}

// seen holds the messages Shadow recorded, so that each is once.
type seen struct {
	mu  sync.Mutex
	ids map[snowflake.ID]struct{}
}

// add reports whether message is new. Those too old to be posted are forgotten; the hourly limit bounds the
// rest.
func (s *seen) add(message snowflake.ID, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.ids[message]; ok {
		return false
	}
	if s.ids == nil {
		s.ids = map[snowflake.ID]struct{}{}
	}
	maps.DeleteFunc(s.ids, func(id snowflake.ID, _ struct{}) bool { return tooOld(id, now) })
	s.ids[message] = struct{}{}
	return true
}

func (s *seen) has(message snowflake.ID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.ids[message]
	return ok
}
