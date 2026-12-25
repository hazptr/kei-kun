package banlock

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/disgoorg/snowflake/v2"
)

// TestLock: one holder per user at a time, whoever waits and gives up, users apart from each
// other, and nothing left afterwards. Run it with -race -count=200.
func TestLock(t *testing.T) {
	t.Parallel()
	errBusy := errors.New("busy")
	b := New()
	held := map[snowflake.ID]*int{1: new(int), 2: new(int)} // guarded by the locks under test
	var wg sync.WaitGroup
	for i := range 60 {
		user := snowflake.ID(1 + i%2)
		wg.Go(func() {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if i%5 == 0 {
				cancel()
			}
			take := func() (func(), error) { return b.Lock(ctx, user) }
			if i%3 == 0 {
				take = func() (func(), error) {
					unlock, ok := b.TryLock(user)
					if !ok {
						return nil, errBusy
					}
					return unlock, nil
				}
			}
			unlock, err := take()
			if err != nil {
				if !errors.Is(err, context.Canceled) && !errors.Is(err, errBusy) {
					t.Errorf("lock: %v", err)
				}
				return
			}
			defer unlock()
			*held[user]++
			if *held[user] != 1 {
				t.Errorf("%d holders of %d", *held[user], user)
			}
			*held[user]--
		})
	}
	wg.Wait()
	if len(b.users) != 0 {
		t.Errorf("%d entries left", len(b.users))
	}
}

// TestLockBusy: a lock held or waited for can't be tried; a waiter who gives up leaves it held.
func TestLockBusy(t *testing.T) {
	t.Parallel()
	b := New()
	unlock, err := b.Lock(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := b.TryLock(1); ok {
		t.Error("tried while held")
	}
	if other, ok := b.TryLock(2); !ok {
		t.Error("another user's lock is busy")
	} else {
		other()
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := b.Lock(ctx, 1); !errors.Is(err, context.Canceled) {
		t.Errorf("wait with an ended context: %v", err)
	}
	if _, ok := b.TryLock(1); ok {
		t.Error("tried while held, after a waiter gave up")
	}
	unlock()
	if again, ok := b.TryLock(1); !ok {
		t.Error("busy after unlock")
	} else {
		again()
	}
}
