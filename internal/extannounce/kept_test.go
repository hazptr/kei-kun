package extannounce

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
)

// heldIDs are the posts in memory, the one used last first.
func (k *keptPosts) heldIDs() []int64 {
	k.mu.Lock()
	defer k.mu.Unlock()
	out := make([]int64, len(k.posts))
	for i := range k.posts {
		out[i] = k.posts[i].id
	}
	return out
}

// reads is a read function counting its calls by post, each post of raw bytes.
type reads struct {
	mu  sync.Mutex
	n   map[int64]int
	raw int
}

func (r *reads) read(_ context.Context, id int64) (keptPost, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.n == nil {
		r.n = map[int64]int{}
	}
	r.n[id]++
	return keptPost{id: id, raw: r.raw}, true, nil
}

// 100 presses at once on 4 posts read each post once.
func TestKeptReadOnce(t *testing.T) {
	t.Parallel()
	k, r := newKeptPosts(), &reads{}
	var wg sync.WaitGroup
	for i := range 100 {
		wg.Go(func() {
			id := int64(i%4 + 1)
			if p, ok, err := k.get(t.Context(), id, r.read); err != nil || !ok || p.id != id {
				t.Errorf("get(%d) = %+v, %v, %v", id, p, ok, err)
			}
		})
	}
	wg.Wait()
	for id := int64(1); id <= 4; id++ {
		if r.n[id] != 1 {
			t.Errorf("post %d read %d times", id, r.n[id])
		}
	}
}

// A fifth post drops the one not used for longest.
func TestKeptDropsOldest(t *testing.T) {
	t.Parallel()
	k, r := newKeptPosts(), &reads{}
	for _, id := range []int64{1, 2, 3, 4, 1, 3, 5} {
		if _, _, err := k.get(t.Context(), id, r.read); err != nil {
			t.Fatal(err)
		}
	}
	if got := k.heldIDs(); !slices.Equal(got, []int64{5, 3, 1, 4}) {
		t.Errorf("held %v, want 2 dropped", got)
	}
	if r.n[1] != 1 || r.n[3] != 1 {
		t.Errorf("reads %v: a held post was read again", r.n)
	}
}

// The stored size bounds them too; the post just opened stays whatever its size.
func TestKeptBytes(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		raw  int
		want []int64
	}{
		{maxKeptJSON / 4, []int64{4, 3, 2, 1}},
		{maxKeptJSON/4 + 1, []int64{4, 3, 2}},
		{maxKeptJSON/2 + 1, []int64{4}},
		{maxKeptJSON + 1, []int64{4}},
	} {
		k, r := newKeptPosts(), &reads{raw: tt.raw}
		for id := int64(1); id <= 4; id++ {
			if _, _, err := k.get(t.Context(), id, r.read); err != nil {
				t.Fatal(err)
			}
		}
		if got := k.heldIDs(); !slices.Equal(got, tt.want) {
			t.Errorf("posts of %d bytes: held %v, want %v", tt.raw, got, tt.want)
		}
	}
}

// What isn't found and what fails isn't kept.
func TestKeptNotFound(t *testing.T) {
	t.Parallel()
	k := newKeptPosts()
	for _, want := range []error{nil, errors.New("down")} {
		_, ok, err := k.get(t.Context(), 1, func(context.Context, int64) (keptPost, bool, error) { return keptPost{}, false, want })
		if ok || !errors.Is(err, want) || len(k.heldIDs()) != 0 {
			t.Errorf("get = %v, %v, holding %v", ok, err, k.heldIDs())
		}
	}
}

// A press waiting for another post's read ends with its context, reading nothing; a post in
// memory doesn't wait.
func TestKeptWaitEnds(t *testing.T) {
	t.Parallel()
	k, r := newKeptPosts(), &reads{}
	if _, _, err := k.get(t.Context(), 9, r.read); err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		_, _, _ = k.get(t.Context(), 1, func(context.Context, int64) (keptPost, bool, error) {
			close(started)
			<-release
			return keptPost{id: 1}, true, nil
		})
	})
	<-started
	ctx, cancel := context.WithCancel(t.Context())
	waited := make(chan struct{})
	wg.Go(func() {
		defer close(waited)
		if _, ok, err := k.get(ctx, 2, r.read); ok || !errors.Is(err, context.Canceled) {
			t.Errorf("waiting get = %v, %v, want its context's end", ok, err)
		}
	})
	if _, ok, err := k.get(ctx, 9, r.read); !ok || err != nil {
		t.Errorf("held post during a read = %v, %v", ok, err)
	}
	cancel()
	<-waited
	close(release)
	wg.Wait()
}

// clear drops every post, and one whose read began before it isn't kept: its row may be gone.
func TestKeptClear(t *testing.T) {
	t.Parallel()
	k, r := newKeptPosts(), &reads{}
	if _, _, err := k.get(t.Context(), 1, r.read); err != nil {
		t.Fatal(err)
	}
	_, ok, err := k.get(t.Context(), 2, func(ctx context.Context, id int64) (keptPost, bool, error) {
		k.clear()
		return r.read(ctx, id)
	})
	if !ok || err != nil || len(k.heldIDs()) != 0 {
		t.Errorf("get over a clear = %v, %v, holding %v", ok, err, k.heldIDs())
	}
}
