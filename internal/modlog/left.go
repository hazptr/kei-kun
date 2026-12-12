package modlog

import (
	"container/list"
	"sync"
	"time"

	"github.com/disgoorg/snowflake/v2"
)

// Bounds of the recently-left list: how many users it keeps and for how long. An audit entry
// for a ban or kick arrives within seconds of the leave; the count covers a ban wave.
const (
	leftMax = 1024
	leftTTL = 15 * time.Minute
)

// leftUsers remembers the names of users who recently left, for mod action posts whose target
// a ban or kick has already removed from the member cache. It holds at most max users, none
// older than ttl, and is safe for concurrent use.
type leftUsers struct {
	max int
	ttl time.Duration

	mu    sync.Mutex
	byID  map[snowflake.ID]*list.Element
	order *list.List // of *leftUser, oldest first
}

type leftUser struct {
	id   snowflake.ID
	name string
	at   time.Time
}

func newLeftUsers(maxUsers int, ttl time.Duration) *leftUsers {
	return &leftUsers{max: maxUsers, ttl: ttl, byID: make(map[snowflake.ID]*list.Element), order: list.New()}
}

// put records that userID, named name, left at now, and drops the users past the bounds.
func (l *leftUsers) put(userID snowflake.ID, name string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if el, ok := l.byID[userID]; ok {
		u, _ := el.Value.(*leftUser) // the list holds only *leftUser
		u.name, u.at = name, now
		l.order.MoveToBack(el)
	} else {
		l.byID[userID] = l.order.PushBack(&leftUser{id: userID, name: name, at: now})
	}
	for l.order.Len() > 0 {
		front := l.order.Front()
		u, _ := front.Value.(*leftUser) // the list holds only *leftUser
		if l.order.Len() <= l.max && now.Sub(u.at) <= l.ttl {
			break
		}
		l.order.Remove(front)
		delete(l.byID, u.id)
	}
}

// name returns the name of userID if they left within the TTL before now.
func (l *leftUsers) name(userID snowflake.ID, now time.Time) (string, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	el, ok := l.byID[userID]
	if !ok {
		return "", false
	}
	u, _ := el.Value.(*leftUser) // the list holds only *leftUser
	if now.Sub(u.at) > l.ttl {
		l.order.Remove(el)
		delete(l.byID, userID)
		return "", false
	}
	return u.name, true
}

// len is the number of users held.
func (l *leftUsers) len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.order.Len()
}
