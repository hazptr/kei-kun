package reply

import (
	"log/slog"
	"sync"
	"time"
)

// LogEvery is how often a throttled line is logged at its level; the ones between are counted
// into the next line's "unlogged" and logged at Debug.
const LogEvery = time.Minute

// Throttle limits one kind of log line to one at its level per LogEvery. The zero value is
// ready; safe for concurrent use.
type Throttle struct {
	mu       sync.Mutex
	last     time.Time // the last line at its level; zero before the first
	unlogged int       // lines since then logged at Debug only
}

// Next is how to log the next line, at now, with attrs: at level at most once per LogEvery, with
// how many lines since the previous one went unlogged added; at Debug, attrs as given, otherwise.
func (t *Throttle) Next(now time.Time, level slog.Level, attrs []slog.Attr) (slog.Level, []slog.Attr) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.last.IsZero() && now.Sub(t.last) < LogEvery {
		t.unlogged++
		return slog.LevelDebug, attrs
	}
	unlogged := t.unlogged
	t.last, t.unlogged = now, 0
	return level, append(attrs, slog.Int("unlogged", unlogged))
}
