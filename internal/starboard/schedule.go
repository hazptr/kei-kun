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
	// maxAtOnce is how many looks at messages that aren't up are handed on at once: those at posts
	// come before the others that wait.
	maxAtOnce = 2 * lookWorkers
	// maxChanged is how many more may wait whose post is up: its original changed, or lost reactions.
	maxChanged = 500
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
	soon    time.Time // nor before then at one that changed
	edited  time.Time // when its post was last edited
	// added: a star was given, not only taken back.
	added   bool
	changed bool // more than its stars may have
	looking bool
	fresh   bool // the look that runs is at a message that isn't up
	fails   int
}

// look is a message to look at.
type look struct {
	message, channel snowflake.ID
	added            bool
	edited           time.Time // when its post was last edited, within restLong
}

// outcome is how a look ended.
type outcome struct {
	rest time.Duration // until the next one at the earliest; 0: restFor
	// failed: look again by itself. keep: however often it fails. again: it couldn't be done yet, which
	// is no failure.
	failed, keep, again bool
	edited              bool // the post was
}

// schedule holds the messages to look at. It is safe for concurrent use.
type schedule struct {
	mu      sync.Mutex
	kept    map[snowflake.ID]*waiting
	due     int // of kept, those with a look ahead or running
	dropped int64
}

func newSchedule() *schedule { return &schedule{kept: map[snowflake.ID]*waiting{}} }

// note has message looked at after wait: a star was added to it, or taken back. up: its post is up. False when
// there is no room.
func (s *schedule) note(message, channel snowflake.ID, added, up bool, now time.Time, wait time.Duration) bool {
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
	most := maxWaiting
	if up {
		most += maxChanged
	}
	if s.due >= most {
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

// changed has message, whose post is up, looked at after wait, also when it is at rest: it may have been
// edited or deleted. False when there is no room.
func (s *schedule) changed(message, channel snowflake.ID, now time.Time, wait time.Duration) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := s.kept[message]
	if waits := ok && (!w.at.IsZero() || w.looking); !waits {
		if s.due >= maxWaiting+maxChanged {
			return false
		}
		s.due++
	}
	if !ok {
		s.room()
		w = &waiting{}
		s.kept[message] = w
	}
	w.channel, w.changed = channel, true
	if at := later(now.Add(wait), w.soon); w.at.IsZero() || at.Before(w.at) {
		w.at = at
	}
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

// take are the messages to look at now, those that are up first, then of the others the longest due, so many that at
// most maxAtOnce are being looked at; and how long until the next one is due, at most most. done ends each look.
func (s *schedule) take(now time.Time, most time.Duration, up func(message snowflake.ID) bool) ([]look, time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	wait, room := most, maxAtOnce
	var out []look
	at := map[snowflake.ID]time.Time{}
	for id, w := range s.kept {
		switch {
		case w.looking:
			if w.fresh {
				room--
			}
		case w.at.IsZero():
			if !now.Before(w.rest) {
				delete(s.kept, id)
			}
		case now.Before(w.at):
			wait = min(wait, w.at.Sub(now))
		default:
			out = append(out, look{message: id, channel: w.channel, added: w.added, edited: w.edited})
			at[id] = w.at
			w.fresh = !up(id)
		}
	}
	slices.SortFunc(out, func(a, b look) int {
		return cmp.Or(s.freshLast(a.message, b.message), at[a.message].Compare(at[b.message]), cmp.Compare(a.message, b.message))
	})
	if n := slices.IndexFunc(out, func(l look) bool { return s.kept[l.message].fresh }); n >= 0 {
		out = out[:min(len(out), n+room)] // the end of one wakes the job
	}
	for _, l := range out {
		w := s.kept[l.message]
		w.at, w.added, w.changed, w.looking = time.Time{}, false, false, true
	}
	return out, wait
}

// freshLast orders a message that is up before one that isn't. The caller holds mu.
func (s *schedule) freshLast(a, b snowflake.ID) int {
	switch fresh := s.kept[a].fresh; {
	case fresh == s.kept[b].fresh:
		return 0
	case fresh:
		return 1
	}
	return -1
}

// stirred reports whether message, which is being looked at, got or lost a reaction or was edited since the look
// began.
func (s *schedule) stirred(message snowflake.ID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := s.kept[message]
	return ok && !w.at.IsZero()
}

// behind is how many messages have waited for a look for longer than most.
func (s *schedule) behind(now time.Time, most time.Duration) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, w := range s.kept {
		if !w.looking && !w.at.IsZero() && now.Sub(w.at) > most {
			n++
		}
	}
	return n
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
	w.rest, w.soon = now.Add(rest), now.Add(min(rest, restFor))
	if o.edited {
		w.edited = now
	}
	retry := o.again || o.failed && (o.keep || w.fails < maxFails)
	w.added = w.added || retry && l.added
	switch {
	case !w.at.IsZero(): // stars or a change came during the look
		w.at = w.earliest(w.at)
	case retry:
		w.at = w.rest
	default:
		s.due--
		w.fails = 0
	}
}

// earliest is at, or when w may be looked at if that is later.
func (w *waiting) earliest(at time.Time) time.Time {
	if w.changed {
		return later(at, w.soon)
	}
	return later(at, w.rest)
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

// room reports whether take would succeed; hold notes that a message was held back for want of it.
func (h *hourly) room(now time.Time) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pruneAt(now)
	return len(h.made) < maxHourly
}

func (h *hourly) hold(now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.full = now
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
