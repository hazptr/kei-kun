package cases

import (
	"testing"
	"time"
)

// clock is a settable clock for the limiter's own tests.
type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

// TestCoolOffRestarts: a second 40003 restarts the cool-off, which then ends ten minutes after
// the second.
func TestCoolOffRestarts(t *testing.T) {
	t.Parallel()
	c := &clock{t: time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)}
	l := newDMLimit(c.now)
	l.coolOff()
	c.t = c.t.Add(4 * time.Minute)
	second := c.t
	l.coolOff()
	if want := second.Add(dmCoolOff); !l.coolUntil.Equal(want) {
		t.Errorf("cool-off ends %v, want %v", l.coolUntil, want)
	}
	c.t = second.Add(dmCoolOff - time.Nanosecond)
	if got := l.take(DMModerator); got != skipCoolOff {
		t.Errorf("take before the end = %q, want %q", got, skipCoolOff)
	}
	// After the end both buckets are empty until a refill.
	c.t = second.Add(dmCoolOff)
	if got := l.take(DMModerator); got != skipNoToken {
		t.Errorf("take at the end = %q, want %q", got, skipNoToken)
	}
	c.t = c.t.Add(dmRefill)
	if got := l.take(DMAutomatic); got != "" {
		t.Errorf("take a refill later = %q, want a token", got)
	}
}

// TestCoolOffClockBack: a clock that steps back during a cool-off doesn't stretch it beyond
// dmCoolOff from the new time.
func TestCoolOffClockBack(t *testing.T) {
	t.Parallel()
	c := &clock{t: time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)}
	l := newDMLimit(c.now)
	l.coolOff()
	c.t = c.t.Add(-time.Hour)
	if got := l.take(DMAutomatic); got != skipCoolOff {
		t.Errorf("take = %q, want %q", got, skipCoolOff)
	}
	if want := c.t.Add(dmCoolOff); !l.coolUntil.Equal(want) {
		t.Errorf("cool-off ends %v, want %v (clamped)", l.coolUntil, want)
	}
}

func TestDMClassString(t *testing.T) {
	t.Parallel()
	if DMAutomatic.String() != "automatic" || DMModerator.String() != "moderator" {
		t.Errorf("classes = %q, %q", DMAutomatic, DMModerator)
	}
}
