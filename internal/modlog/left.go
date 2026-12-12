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

// leftUsers remembers the names of users who recently left, for mod action posts and member
// history rows whose target a ban or kick has already removed from the member cache. It holds at most max users, none
// older than ttl, and is safe for concurrent use.
type leftUsers struct {
	max int
	ttl time.Duration

	mu    sync.Mutex
	byID  map[snowflake.ID]*list.Element
	order *list.List // of *leftUser, oldest first
}

type leftUser struct {
	id  snowflake.ID
	who person
	at  time.Time
}

func newLeftUsers(maxUsers int, ttl time.Duration) *leftUsers {
	return &leftUsers{max: maxUsers, ttl: ttl, byID: make(map[snowflake.ID]*list.Element), order: list.New()}
}

// put records that userID, who they were, left at now, and drops the users past the bounds.
func (l *leftUsers) put(userID snowflake.ID, who person, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if el, ok := l.byID[userID]; ok {
		u, _ := el.Value.(*leftUser) // the list holds only *leftUser
		u.who, u.at = who, now
		l.order.MoveToBack(el)
	} else {
		l.byID[userID] = l.order.PushBack(&leftUser{id: userID, who: who, at: now})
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

// name returns the username of userID if they left within the TTL before now.
func (l *leftUsers) name(userID snowflake.ID, now time.Time) (string, bool) {
	who, ok := l.person(userID, now)
	return who.Names.Username, ok
}

// person returns who userID was if they left within the TTL before now.
func (l *leftUsers) person(userID snowflake.ID, now time.Time) (person, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	el, ok := l.byID[userID]
	if !ok {
		return person{}, false
	}
	u, _ := el.Value.(*leftUser) // the list holds only *leftUser
	if now.Sub(u.at) > l.ttl {
		l.order.Remove(el)
		delete(l.byID, userID)
		return person{}, false
	}
	return u.who, true
}

// len is the number of users held.
func (l *leftUsers) len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.order.Len()
}
