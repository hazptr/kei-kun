package mod

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/webapi"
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
	user    snowflake.ID
	options Options // trimmed, so what is kept of a request that was done is bounded by its action
}

// onceEntry is a request running, or done.
type onceEntry struct {
	ask  onceAsk
	done chan struct{} // closed once it ended
	// Set before done is closed: how it ended, what it did and why it failed.
	end onceEnd
	out Outcome
	err error
}

// onceEnd is how a request ended, for those with the same key.
type onceEnd int

const (
	onceNothing onceEnd = iota // nothing was asked of Discord or stored: the next one may do it
	onceRefused                // Discord said no: who waited gets that answer, a later one may try again
	onceSettled                // done, or it may be: never again
)

// onceEndOf is the end of a request that failed with err, nil for one that didn't.
func onceEndOf(err error) onceEnd {
	if err == nil {
		return onceSettled
	}
	if e := (*webapi.Error)(nil); errors.As(err, &e) {
		switch e.Code {
		case CodeDiscordNoAnswer:
			return onceSettled
		case CodeDiscordFailed:
			return onceRefused
		}
	}
	return onceNothing
}

// onceStore does each keyed action once. It lives in memory: after a restart a request sent again
// is a new one.
type onceStore struct {
	mu      sync.Mutex
	entries map[onceKey]*onceEntry
	order   []onceKey // oldest first
}

func newOnceStore() *onceStore { return &onceStore{entries: make(map[onceKey]*onceEntry)} }

// do runs fn, unless a request with key did it already, may have (Discord gave no clear answer), or is
// about to: then it waits for that one and returns its outcome and error, same telling whether it
// asked for the same. One that did nothing for certain is forgotten, so the next runs fn; those that
// waited for it do too, unless Discord refused it, which would refuse them, each after a DM.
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
		if e.end != onceNothing {
			return e.out, e.ask == ask, e.err
		}
	}
}

// run is fn as the entry e; whatever ends it, a panic too, wakes who waits for it.
func (s *onceStore) run(key onceKey, e *onceEntry, fn func() (Outcome, error)) (Outcome, error) {
	defer func() {
		if e.end != onceSettled {
			s.forget(key, e)
		}
		close(e.done)
	}()
	e.out, e.err = fn()
	e.end = onceEndOf(e.err)
	return e.out, e.err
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
