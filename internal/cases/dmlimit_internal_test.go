package cases

import (
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/clocktest"
)

// TestCoolOffRestarts: a second 40003 restarts the cool-off, which then ends ten minutes after
// the second.
func TestCoolOffRestarts(t *testing.T) {
	t.Parallel()
	c := clocktest.New(time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC))
	l := newDMLimit(c.Now)
	l.coolOff()
	c.Advance(4 * time.Minute)
	second := c.Now()
	l.coolOff()
	if want := second.Add(dmCoolOff); !l.coolUntil.Equal(want) {
		t.Errorf("cool-off ends %v, want %v", l.coolUntil, want)
	}
	c.Set(second.Add(dmCoolOff - time.Nanosecond))
	if got := l.take(DMModerator); got != skipCoolOff {
		t.Errorf("take before the end = %q, want %q", got, skipCoolOff)
	}
	// After the end both buckets are empty until a refill.
	c.Set(second.Add(dmCoolOff))
	if got := l.take(DMModerator); got != skipNoToken {
		t.Errorf("take at the end = %q, want %q", got, skipNoToken)
	}
	c.Advance(dmRefill)
	if got := l.take(DMAutomatic); got != "" {
		t.Errorf("take a refill later = %q, want a token", got)
	}
}

// TestCoolOffClockBack: a clock that steps back during a cool-off doesn't stretch it beyond
// dmCoolOff from the new time.
func TestCoolOffClockBack(t *testing.T) {
	t.Parallel()
	c := clocktest.New(time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC))
	l := newDMLimit(c.Now)
	l.coolOff()
	c.Advance(-time.Hour)
	if got := l.take(DMAutomatic); got != skipCoolOff {
		t.Errorf("take = %q, want %q", got, skipCoolOff)
	}
	if want := c.Now().Add(dmCoolOff); !l.coolUntil.Equal(want) {
		t.Errorf("cool-off ends %v, want %v (clamped)", l.coolUntil, want)
	}
}

func TestDMClassString(t *testing.T) {
	t.Parallel()
	if DMAutomatic.String() != "automatic" || DMModerator.String() != "moderator" {
		t.Errorf("classes = %q, %q", DMAutomatic, DMModerator)
	}
}
