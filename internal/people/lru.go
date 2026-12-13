package people

import (
	"container/list"
	"sync"
	"time"

	"github.com/disgoorg/snowflake/v2"
)

// lru remembers earlier lookups: at most max entries, each until its own expiry, the least
// recently used dropped first. Safe for concurrent use.
type lru struct {
	mu   sync.Mutex
	max  int
	ll   *list.List // of *entry, most recently used at the front
	byID map[snowflake.ID]*list.Element
}

// entry is one lookup's answer: the person (Name "" for a negative entry) until a time.
type entry struct {
	p     Person
	until time.Time
}

func newLRU(maxEntries int) *lru {
	return &lru{max: maxEntries, ll: list.New(), byID: make(map[snowflake.ID]*list.Element, maxEntries)}
}

// get returns id's entry if it is there and not expired at now, marking it used; an expired
// entry is dropped.
func (c *lru) get(id snowflake.ID, now time.Time) (Person, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.byID[id]
	if !ok {
		return Person{}, false
	}
	e, _ := el.Value.(*entry) // only *entry goes in
	if !now.Before(e.until) {
		c.ll.Remove(el)
		delete(c.byID, id)
		return Person{}, false
	}
	c.ll.MoveToFront(el)
	return e.p, true
}

// put stores p for id until a time, replacing an earlier entry, and drops the least recently
// used entry once over max.
func (c *lru) put(id snowflake.ID, p Person, until time.Time) {
	p.ID = id
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.byID[id]; ok {
		el.Value = &entry{p: p, until: until}
		c.ll.MoveToFront(el)
		return
	}
	c.byID[id] = c.ll.PushFront(&entry{p: p, until: until})
	if c.ll.Len() > c.max {
		last := c.ll.Back()
		e, _ := last.Value.(*entry) // only *entry goes in
		c.ll.Remove(last)
		delete(c.byID, e.p.ID)
	}
}

// len is the number of entries, expired ones included until a get drops them or they're
// evicted.
func (c *lru) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ll.Len()
}
