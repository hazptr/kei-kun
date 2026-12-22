package mod

import (
	"context"
	"fmt"
	"sync"

	"github.com/disgoorg/snowflake/v2"
)

// banLocks is the ban lock (ADR 0025 §1): one mutex per user whose ban something reads and then
// changes, held across the Discord calls and what is recorded of them. An entry lives while someone
// holds the user's lock or waits for it.
type banLocks struct {
	mu    sync.Mutex
	users map[snowflake.ID]*banLock
}

type banLock struct {
	held chan struct{} // holds one token while the lock is held
	uses int           // holder and waiters, under banLocks.mu
}

func newBanLocks() *banLocks { return &banLocks{users: make(map[snowflake.ID]*banLock)} }

// lock takes user's lock, waiting for it until ctx ends. The caller calls unlock once.
func (b *banLocks) lock(ctx context.Context, user snowflake.ID) (unlock func(), err error) {
	b.mu.Lock()
	l, ok := b.users[user]
	if !ok {
		l = &banLock{held: make(chan struct{}, 1)}
		b.users[user] = l
	}
	l.uses++
	b.mu.Unlock()
	select {
	case l.held <- struct{}{}:
		return func() { <-l.held; b.leave(user, l) }, nil
	case <-ctx.Done():
		b.leave(user, l)
		return nil, fmt.Errorf("ban lock of %d: %w", user, ctx.Err())
	}
}

// tryLock takes user's lock if nobody holds it or waits for it.
func (b *banLocks) tryLock(user snowflake.ID) (unlock func(), ok bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, busy := b.users[user]; busy {
		return nil, false
	}
	l := &banLock{held: make(chan struct{}, 1), uses: 1}
	l.held <- struct{}{}
	b.users[user] = l
	return func() { <-l.held; b.leave(user, l) }, true
}

// leave drops the entry with its last use.
func (b *banLocks) leave(user snowflake.ID, l *banLock) {
	b.mu.Lock()
	defer b.mu.Unlock()
	l.uses--
	if l.uses == 0 {
		delete(b.users, user)
	}
}
