package settingstest

import "sync"

// Live is a settings source a test changes while the module under test runs. The zero value holds T's.
type Live[T any] struct {
	mu sync.Mutex
	v  T
}

// NewLive is a source of v.
func NewLive[T any](v T) *Live[T] { return &Live[T]{v: v} }

// Current is the settings as last set.
func (l *Live[T]) Current() T {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.v
}

// Set replaces the settings.
func (l *Live[T]) Set(v T) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.v = v
}

// Change changes the settings with fn.
func (l *Live[T]) Change(fn func(*T)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	fn(&l.v)
}
