package modlog

import (
	"container/list"
	"sync"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/auditlog"
)

// parkWait is how long a ban or kick whose target isn't known yet waits for the target's leave:
// Discord may send the audit entry first.
const parkWait = 5 * time.Second

// parked is a mod action waiting for its target's leave.
type parked struct {
	action  auditlog.Action
	channel snowflake.ID
	at      time.Time // when the entry was handled: the post's timestamp
}

// pendingActions holds parked mod actions, at most one per target and max in all, oldest
// first. It is safe for concurrent use. Once closed it parks nothing.
type pendingActions struct {
	max int

	mu     sync.Mutex
	closed bool
	byID   map[snowflake.ID]*list.Element
	order  *list.List // of parked, oldest first
}

func newPendingActions(maxActions int) *pendingActions {
	return &pendingActions{max: maxActions, byID: make(map[snowflake.ID]*list.Element), order: list.New()}
}

// park holds p until its target's leave. ok is false once closed, and p is to be posted now.
// out are the actions that make room, oldest first: an earlier one for the same target, and
// the oldest beyond max; they are to be posted now, without a name.
func (q *pendingActions) park(p parked) (out []parked, ok bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return nil, false
	}
	if el, found := q.byID[p.action.TargetID]; found {
		out = append(out, q.removeLocked(el))
	}
	q.byID[p.action.TargetID] = q.order.PushBack(p)
	for q.order.Len() > q.max {
		out = append(out, q.removeLocked(q.order.Front()))
	}
	return out, true
}

// take removes and returns the action parked for userID.
func (q *pendingActions) take(userID snowflake.ID) (parked, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	el, ok := q.byID[userID]
	if !ok {
		return parked{}, false
	}
	return q.removeLocked(el), true
}

// expired removes and returns the actions parked at or before cutoff, oldest first.
func (q *pendingActions) expired(cutoff time.Time) []parked {
	q.mu.Lock()
	defer q.mu.Unlock()
	var out []parked
	for q.order.Len() > 0 {
		front := q.order.Front()
		if p, _ := front.Value.(parked); p.at.After(cutoff) { // the list holds only parked
			break
		}
		out = append(out, q.removeLocked(front))
	}
	return out
}

// close stops parking and removes and returns every parked action, oldest first.
func (q *pendingActions) close() []parked {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.closed = true
	var out []parked
	for q.order.Len() > 0 {
		out = append(out, q.removeLocked(q.order.Front()))
	}
	return out
}

// len is the number of parked actions.
func (q *pendingActions) len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.order.Len()
}

func (q *pendingActions) removeLocked(el *list.Element) parked {
	p, _ := q.order.Remove(el).(parked) // the list holds only parked
	delete(q.byID, p.action.TargetID)
	return p
}
