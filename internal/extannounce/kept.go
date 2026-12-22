package extannounce

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"golang.org/x/sync/semaphore"
)

// Bounds of the posts whose changes stay decoded in memory. Decoded, a post takes at most
// about 3.5 times its stored JSON (TestScaleKeptLists), so together at most about 14 MiB; four
// updates of a whole repository of 1,700 packages fit.
const (
	maxKeptPosts = 4
	maxKeptJSON  = 4 << 20
)

// keptPost is a post's changes as its list shows them.
type keptPost struct {
	id  int64
	url string
	pub *publish
	raw int // bytes of its stored JSON
}

// keptPosts holds the changes of the posts opened last, so many members paging one post cost one
// read and decode. One post is read at a time. A row doesn't change while its button exists, so
// nothing is invalidated but by the daily purge (clear).
type keptPosts struct {
	reading *semaphore.Weighted

	mu     sync.Mutex
	posts  []keptPost // the one used last first
	clears uint64
}

func newKeptPosts() *keptPosts { return &keptPosts{reading: semaphore.NewWeighted(1)} }

// get is post id, from memory or by read, waiting for its turn to read until ctx ends. False
// when read finds none, which isn't kept.
func (k *keptPosts) get(ctx context.Context, id int64, read func(context.Context, int64) (keptPost, bool, error)) (keptPost, bool, error) {
	if p, _, ok := k.held(id); ok {
		return p, true, nil
	}
	if err := k.reading.Acquire(ctx, 1); err != nil {
		return keptPost{}, false, fmt.Errorf("wait to read post %d: %w", id, err)
	}
	defer k.reading.Release(1)
	p, clears, ok := k.held(id) // read by the one before
	if ok {
		return p, true, nil
	}
	p, ok, err := read(ctx, id)
	if err != nil || !ok {
		return keptPost{}, false, err
	}
	k.keep(p, clears)
	return p, true, nil
}

// held is post id if it is in memory, now the one used last, and the clears so far.
func (k *keptPosts) held(id int64) (keptPost, uint64, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	i := slices.IndexFunc(k.posts, func(p keptPost) bool { return p.id == id })
	if i < 0 {
		return keptPost{}, k.clears, false
	}
	p := k.posts[i]
	copy(k.posts[1:i+1], k.posts[:i])
	k.posts[0] = p
	return p, k.clears, true
}

// keep adds p in front, dropping the ones not used for longest past the bounds. A post read
// before a clear isn't kept: its row may be gone.
func (k *keptPosts) keep(p keptPost, clears uint64) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if clears != k.clears {
		return
	}
	k.posts = slices.Insert(k.posts, 0, p)
	raw := 0
	for i := range k.posts {
		raw += k.posts[i].raw
		if i > 0 && raw > maxKeptJSON || i == maxKeptPosts {
			k.posts = slices.Delete(k.posts, i, len(k.posts)) // clears the slots, so the posts are freed
			break
		}
	}
}

// clear drops every post: the purge deleted rows.
func (k *keptPosts) clear() {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.posts = nil
	k.clears++
}
