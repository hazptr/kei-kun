// Package banlock is the ban lock (ADR 0025 §1), shared by the features that ban: whoever reads a user's ban
// and then changes it holds that user's lock, so no other ban lands in between.
package banlock

import (
	"context"
	"fmt"
	"sync"

	"github.com/disgoorg/snowflake/v2"
)

// Locks is one mutex per user whose ban something reads and then changes, held across the Discord calls and
// what is recorded of them. An entry lives while someone holds the user's lock or waits for it.
type Locks struct {
	mu    sync.Mutex
	users map[snowflake.ID]*lock
}

type lock struct {
	held chan struct{} // holds one token while the lock is held
	uses int           // holder and waiters, under Locks.mu
}

// New returns the locks, none held.
func New() *Locks { return &Locks{users: make(map[snowflake.ID]*lock)} }

// Lock takes user's lock, waiting for it until ctx ends. The caller calls unlock once.
func (b *Locks) Lock(ctx context.Context, user snowflake.ID) (unlock func(), err error) {
	b.mu.Lock()
	l, ok := b.users[user]
	if !ok {
		l = &lock{held: make(chan struct{}, 1)}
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

// TryLock takes user's lock if nobody holds it or waits for it.
func (b *Locks) TryLock(user snowflake.ID) (unlock func(), ok bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, busy := b.users[user]; busy {
		return nil, false
	}
	l := &lock{held: make(chan struct{}, 1), uses: 1}
	l.held <- struct{}{}
	b.users[user] = l
	return func() { <-l.held; b.leave(user, l) }, true
}

// leave drops the entry with its last use.
func (b *Locks) leave(user snowflake.ID, l *lock) {
	b.mu.Lock()
	defer b.mu.Unlock()
	l.uses--
	if l.uses == 0 {
		delete(b.users, user)
	}
}
