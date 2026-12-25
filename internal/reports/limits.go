package reports

import (
	"slices"
	"sync"
	"time"

	"github.com/disgoorg/snowflake/v2"
)

// The bounds on reporting, all in memory.
const (
	limitWindow = 10 * time.Minute
	// maxByMember is how many reports a member starts in limitWindow: opening the form counts, sent or
	// not, and so does a refused one, for each may ask Discord about a member.
	maxByMember = 5
	// maxPosts is how many posts all members' reports make in limitWindow.
	maxPosts = 20
	// maxWaiting is how many reports run or wait for the lock at once.
	maxWaiting = 20
	// maxRemembered is how many members' reports are remembered; past it none is taken.
	maxRemembered = 1000
	// pingEvery is the least time between two pings of the role.
	pingEvery = 5 * time.Minute
)

// sentBy is one report of a member.
type sentBy struct {
	member snowflake.ID
	at     time.Time
}

// limits counts the reports.
type limits struct {
	mu      sync.Mutex
	waiting int
	sent    []sentBy    // oldest first
	posts   []time.Time // oldest first
	pinged  time.Time
}

// enter takes a place among the waiting reports; leave gives it back.
func (l *limits) enter() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.waiting >= maxWaiting {
		return false
	}
	l.waiting++
	return true
}

func (l *limits) leave() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.waiting--
}

// report counts a report of member; false over a limit.
func (l *limits) report(member snowflake.ID, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.free(member, now) {
		return false
	}
	l.sent = append(l.sent, sentBy{member: member, at: now})
	return true
}

// forget drops the reports older than the window.
func (l *limits) forget(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.dropOld(now)
}

// dropOld is forget under mu.
func (l *limits) dropOld(now time.Time) {
	l.sent = slices.DeleteFunc(l.sent, func(s sentBy) bool { return now.Sub(s.at) >= limitWindow })
}

// free says whether member has a report left; under mu.
func (l *limits) free(member snowflake.ID, now time.Time) bool {
	l.dropOld(now)
	n := 0
	for _, s := range l.sent {
		if s.member == member {
			n++
		}
	}
	return n < maxByMember && len(l.sent) < maxRemembered
}

// post counts a new post; false when the server has had its number.
func (l *limits) post(now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.posts = slices.DeleteFunc(l.posts, func(at time.Time) bool { return now.Sub(at) >= limitWindow })
	if len(l.posts) >= maxPosts {
		return false
	}
	l.posts = append(l.posts, now)
	return true
}

// unpost takes back the last counted post, which certainly wasn't made.
func (l *limits) unpost() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if n := len(l.posts); n > 0 {
		l.posts = l.posts[:n-1]
	}
}

// mayPing reports whether the role may be pinged again.
func (l *limits) mayPing(now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.pinged.IsZero() || now.Sub(l.pinged) >= pingEvery
}

// ping notes a ping.
func (l *limits) ping(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pinged = now
}
