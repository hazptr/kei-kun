package github

import (
	"slices"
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

// ready reports whether ch may get a reply at now, counting nothing.
func (l *replyLimit) ready(ch snowflake.ID, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	t, ok := l.last[ch]
	return !ok || now.Sub(t) >= showEvery
}

// release gives back the reply counted for ch at at, unless a later one took its place: the
// reply it allowed found nothing to show.
func (l *replyLimit) release(ch snowflake.ID, at time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if t, ok := l.last[ch]; ok && t.Equal(at) {
		delete(l.last, ch)
	}
}

// The references' own limits (§6) and the missing-permissions pause, all in memory.
const (
	// refEvery is how often the same reference may be answered in the same channel.
	refEvery = 10 * time.Minute
	// memberRefs references per memberWindow per member, across channels; staff are exempt.
	memberRefs   = 10
	memberWindow = 10 * time.Minute
	// pauseFor is how long a channel gets no reply after Discord refused one for permissions.
	pauseFor = time.Hour
	// maxRefEntries, maxMembers and maxPaused bound the maps: past them, expired entries are
	// dropped; a reference or member that still finds no room gets no reply, and a pause
	// replaces the one ending soonest.
	maxRefEntries = 10000
	maxMembers    = 10000
	maxPaused     = 1000
)

// chanRef is a reference answered in a channel (a thread is its own).
type chanRef struct {
	ch  snowflake.ID
	ref refKey
}

// refLimits are the references' limits: per reference and channel, per member, and the
// channels paused for missing permissions. Together with the channel reply limit, which it
// takes last, so a message refused by any limit counts against none.
type refLimits struct {
	mu      sync.Mutex
	refs    map[chanRef]time.Time        // when each was last answered
	members map[snowflake.ID][]time.Time // each member's references in the window, oldest first
	paused  map[snowflake.ID]time.Time   // until when
}

func newRefLimits() *refLimits {
	return &refLimits{refs: map[chanRef]time.Time{}, members: map[snowflake.ID][]time.Time{}, paused: map[snowflake.ID]time.Time{}}
}

// admit applies the limits to a message in ch by author with refs at now: the references not
// answered in ch within refEvery, then, unless staff, cut to the room left under memberRefs. None
// left, a paused channel or a channel over its reply limit (replies) admits nothing and counts
// nothing. Admitted, the references, the member's count and the channel's reply are counted.
func (l *refLimits) admit(ch, author snowflake.ID, refs []refKey, staff bool, now time.Time, replies *replyLimit,
) ([]refKey, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	refs, times, ok := l.candidates(ch, author, refs, staff, now)
	if !ok || !l.roomForRefs(len(refs), now) || !replies.allow(ch, now) {
		return nil, false
	}
	for _, r := range refs {
		l.refs[chanRef{ch, r}] = now
	}
	if !staff {
		for range refs {
			times = append(times, now)
		}
		l.members[author] = times
	}
	return refs, true
}

// mayAdmit reports whether admit could admit any of refs now, counting nothing: the step asks
// before its database read, so a message the in-memory limits refuse costs no statement.
func (l *refLimits) mayAdmit(ch, author snowflake.ID, refs []refKey, staff bool, now time.Time, replies *replyLimit) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, _, ok := l.candidates(ch, author, refs, staff, now)
	return ok && replies.ready(ch, now)
}

// candidates are the references of refs admit would take in ch for author at now, and the
// member's references in the window; false when none (or ch is paused). l.mu must be held.
func (l *refLimits) candidates(ch, author snowflake.ID, refs []refKey, staff bool, now time.Time,
) ([]refKey, []time.Time, bool) {
	if until, ok := l.paused[ch]; ok && now.Before(until) {
		return nil, nil, false
	}
	refs = l.fresh(ch, refs, now)
	var times []time.Time
	if !staff {
		var room int
		times, room = l.memberRoom(author, now)
		refs = refs[:min(len(refs), room)]
	}
	return refs, times, len(refs) > 0
}

// admitMember is refs cut to the room author has left under memberRefs at now, and counted: the one
// limit a mention has (ADR 0027 §2).
func (l *refLimits) admitMember(author snowflake.ID, refs []refKey, now time.Time) []refKey {
	if len(refs) == 0 {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	times, room := l.memberRoom(author, now)
	refs = refs[:min(len(refs), room)]
	for range refs {
		times = append(times, now)
	}
	if len(refs) > 0 {
		l.members[author] = times
	}
	return refs
}

// unsent gives back what admit counted for refs in ch at at, unless a later message took its
// place: the channel's reply and each reference's entry. The member's count stays: it bounds
// the live lookups one member causes.
func (l *refLimits) unsent(ch snowflake.ID, refs []refKey, at time.Time, replies *replyLimit) {
	l.mu.Lock()
	for _, r := range refs {
		if t, ok := l.refs[chanRef{ch, r}]; ok && t.Equal(at) {
			delete(l.refs, chanRef{ch, r})
		}
	}
	l.mu.Unlock()
	replies.release(ch, at)
}

// fresh are refs not answered in ch within refEvery before now. l.mu must be held.
func (l *refLimits) fresh(ch snowflake.ID, refs []refKey, now time.Time) []refKey {
	out := make([]refKey, 0, len(refs))
	for _, r := range refs {
		if t, ok := l.refs[chanRef{ch, r}]; !ok || now.Sub(t) >= refEvery {
			out = append(out, r)
		}
	}
	return out
}

// memberRoom returns author's references in the window and how many more fit under memberRefs:
// none for a member not yet tracked when the map has no room. l.mu must be held.
func (l *refLimits) memberRoom(author snowflake.ID, now time.Time) ([]time.Time, int) {
	prior, tracked := l.members[author]
	times := recent(prior, now)
	if !tracked && !l.roomForMember(now) {
		return nil, 0
	}
	return times, max(memberRefs-len(times), 0)
}

// recent is times within memberWindow before now.
func recent(times []time.Time, now time.Time) []time.Time {
	i := 0
	for i < len(times) && now.Sub(times[i]) >= memberWindow {
		i++
	}
	return times[i:]
}

// roomForRefs reports whether n more references fit, dropping expired ones when full. l.mu
// must be held.
func (l *refLimits) roomForRefs(n int, now time.Time) bool {
	if len(l.refs)+n <= maxRefEntries {
		return true
	}
	for k, t := range l.refs {
		if now.Sub(t) >= refEvery {
			delete(l.refs, k)
		}
	}
	return len(l.refs)+n <= maxRefEntries
}

// roomForMember reports whether one more member fits, dropping those with nothing in the
// window when full. l.mu must be held.
func (l *refLimits) roomForMember(now time.Time) bool {
	if len(l.members) < maxMembers {
		return true
	}
	for id, times := range l.members {
		if len(recent(times, now)) == 0 {
			delete(l.members, id)
		}
	}
	return len(l.members) < maxMembers
}

// pause stops replies in ch for pauseFor from now.
func (l *refLimits) pause(ch snowflake.ID, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, ok := l.paused[ch]; !ok && len(l.paused) >= maxPaused {
		var soonest snowflake.ID
		for id, until := range l.paused {
			if !now.Before(until) {
				delete(l.paused, id)
			} else if soonest == 0 || until.Before(l.paused[soonest]) {
				soonest = id
			}
		}
		if len(l.paused) >= maxPaused {
			delete(l.paused, soonest)
		}
	}
	l.paused[ch] = now.Add(pauseFor)
}

// isPaused reports whether ch is paused at now.
func (l *refLimits) isPaused(ch snowflake.ID, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	until, ok := l.paused[ch]
	return ok && now.Before(until)
}

// pausedChannels are the channels paused at now, in ID order; expired pauses are dropped.
func (l *refLimits) pausedChannels(now time.Time) []snowflake.ID {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]snowflake.ID, 0, len(l.paused))
	for id, until := range l.paused {
		if now.Before(until) {
			out = append(out, id)
		} else {
			delete(l.paused, id)
		}
	}
	slices.Sort(out)
	return out
}
