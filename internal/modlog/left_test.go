package modlog

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"
)

func TestLeftUsersHitAndMiss(t *testing.T) {
	t.Parallel()
	l := newLeftUsers(4, time.Minute)
	now := clock()
	l.put(1, leftAs("one"), now)
	if name, ok := l.name(1, now.Add(time.Minute)); !ok || name != "one" {
		t.Errorf("name(1) = %q, %v; want one", name, ok)
	}
	if name, ok := l.name(2, now); ok || name != "" {
		t.Errorf("name(2) = %q, %v; want a miss", name, ok)
	}
	l.put(1, leftAs("renamed"), now.Add(time.Second))
	if name, _ := l.name(1, now.Add(time.Second)); name != "renamed" || l.len() != 1 {
		t.Errorf("after a second leave: name %q, len %d; want renamed, 1", name, l.len())
	}
}

func TestLeftUsersBounds(t *testing.T) {
	t.Parallel()
	now := clock()
	t.Run("count", func(t *testing.T) {
		t.Parallel()
		l := newLeftUsers(3, time.Hour)
		for i := 1; i <= 5; i++ {
			l.put(snowflake.ID(i), leftAs(fmt.Sprint(i)), now)
		}
		if l.len() != 3 {
			t.Errorf("len = %d, want 3", l.len())
		}
		for i, want := range map[snowflake.ID]bool{1: false, 2: false, 3: true, 4: true, 5: true} {
			if _, ok := l.name(i, now); ok != want {
				t.Errorf("name(%d) found %v, want %v", i, ok, want)
			}
		}
	})
	t.Run("a repeat leave counts as new", func(t *testing.T) {
		t.Parallel()
		l := newLeftUsers(2, time.Hour)
		l.put(1, leftAs("1"), now)
		l.put(2, leftAs("2"), now)
		l.put(1, leftAs("1"), now)
		l.put(3, leftAs("3"), now)
		if _, ok := l.name(1, now); !ok {
			t.Error("1 evicted, want 2 (the oldest)")
		}
		if _, ok := l.name(2, now); ok {
			t.Error("2 kept, want it evicted")
		}
	})
	t.Run("age", func(t *testing.T) {
		t.Parallel()
		l := newLeftUsers(10, time.Minute)
		l.put(1, leftAs("1"), now)
		l.put(2, leftAs("2"), now.Add(30*time.Second))
		if _, ok := l.name(1, now.Add(time.Minute+time.Second)); ok {
			t.Error("1 found past the TTL")
		}
		if l.len() != 1 {
			t.Errorf("len = %d after reading an expired user, want 1", l.len())
		}
		l.put(3, leftAs("3"), now.Add(2*time.Minute))
		if l.len() != 1 {
			t.Errorf("len = %d, want the expired user dropped by put", l.len())
		}
		if _, ok := l.name(3, now.Add(2*time.Minute)); !ok {
			t.Error("3 not found")
		}
	})
}

func TestLeftUsersConcurrent(t *testing.T) {
	t.Parallel()
	const maxUsers = 64
	l := newLeftUsers(maxUsers, time.Hour)
	now := clock()
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Go(func() {
			for i := range 500 {
				id := snowflake.ID(g*1000 + i%100)
				l.put(id, leftAs("x"), now)
				l.name(id, now)
				l.name(id+1, now)
			}
		})
	}
	wg.Wait()
	if n := l.len(); n != maxUsers {
		t.Errorf("len = %d, want %d", n, maxUsers)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.byID) != l.order.Len() {
		t.Errorf("index has %d users, list %d", len(l.byID), l.order.Len())
	}
}

// leftAs is a person known by username only.
func leftAs(username string) person { return person{Names: memberNames{Username: username}} }

// len is the number of users held.
func (l *leftUsers) len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.order.Len()
}

// len is the number of parked actions.
func (q *pendingActions) len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.order.Len()
}

// name is the username of userID if they left within the TTL before now.
func (l *leftUsers) name(userID snowflake.ID, now time.Time) (string, bool) {
	who, ok := l.person(userID, now)
	return who.Names.Username, ok
}
