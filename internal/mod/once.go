package mod

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/disgoorg/snowflake/v2"
)

// maxOnce is how many requests a onceStore remembers, the oldest forgotten first: at most some
// 0.6 MB, with 512 four-byte characters each.
const maxOnce = 256

// onceKey is a request that may be sent again: the viewer and the ID its dialog gave it.
type onceKey struct {
	viewer snowflake.ID
	id     string
}

// onceAsk is what a request asks for.
type onceAsk struct {
	action  string
	user    string // the target, as in the path
	options Options
}

// onceEntry is a request running, or done.
type onceEntry struct {
	ask  onceAsk
	done chan struct{} // closed once it ended
	// ok and out are set before done is closed: whether it did something, and what.
	ok  bool
	out Outcome
}

// onceStore does each keyed action once. It lives in memory: after a restart a request sent again
// is a new one.
type onceStore struct {
	mu      sync.Mutex
	entries map[onceKey]*onceEntry
	order   []onceKey // oldest first
}

func newOnceStore() *onceStore { return &onceStore{entries: make(map[onceKey]*onceEntry)} }

// do runs fn, unless a request with key did it already, or is about to: then it waits for that one
// and returns its outcome, same telling whether it asked for the same. One that failed did nothing
// and is forgotten, so the next runs fn.
func (s *onceStore) do(ctx context.Context, key onceKey, ask onceAsk, fn func() (Outcome, error)) (out Outcome, same bool, err error) {
	for {
		e, first := s.enter(key, ask)
		if first {
			out, err = s.run(key, e, fn)
			return out, true, err
		}
		select {
		case <-e.done:
		case <-ctx.Done():
			return Outcome{}, false, fmt.Errorf("wait for the first request: %w", ctx.Err())
		}
		if e.ok {
			return e.out, e.ask == ask, nil
		}
	}
}

// run is fn as the entry e; whatever ends it, a panic too, wakes who waits for it.
func (s *onceStore) run(key onceKey, e *onceEntry, fn func() (Outcome, error)) (Outcome, error) {
	defer func() {
		if !e.ok {
			s.forget(key, e)
		}
		close(e.done)
	}()
	out, err := fn()
	e.out, e.ok = out, err == nil
	return out, err
}

// enter returns key's entry, a new one (first) when it has none.
func (s *onceStore) enter(key onceKey, ask onceAsk) (e *onceEntry, first bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if known, ok := s.entries[key]; ok {
		return known, false
	}
	if len(s.order) == maxOnce {
		delete(s.entries, s.order[0])
		s.order = slices.Delete(s.order, 0, 1)
	}
	e = &onceEntry{ask: ask, done: make(chan struct{})}
	s.entries[key] = e
	s.order = append(s.order, key)
	return e, true
}

// forget drops e, unless it made room for others already.
func (s *onceStore) forget(key onceKey, e *onceEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.entries[key] != e {
		return
	}
	delete(s.entries, key)
	s.order = slices.DeleteFunc(s.order, func(k onceKey) bool { return k == key })
}
