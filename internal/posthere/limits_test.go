package posthere

import (
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"
)

// TestLimitsBusyServer: 50,000 members asking in 400 channels for ten minutes, 250 a second: every
// channel gets one answer per 30 s, no member two, and what is held follows the channels.
func TestLimitsBusyServer(t *testing.T) {
	t.Parallel()
	const members, channels, seconds, perSecond = 50_000, 400, 600, 250
	l := newLimits()
	start := time.Unix(1_766_000_000, 0)
	last, most := map[held]time.Time{}, 0
	posts := map[snowflake.ID]int{}
	n := 0
	for s := range seconds {
		now := start.Add(time.Duration(s) * time.Second)
		for range perSecond {
			n++
			ch, member := snowflake.ID(1+n*7%channels), snowflake.ID(1_000_000+n*7919%members)
			if _, ok := l.take(ch, member, now); !ok {
				continue
			}
			posts[ch]++
			for _, k := range []held{{id: ch}, {member: true, id: member}} {
				if t0, ok := last[k]; ok && now.Sub(t0) < every {
					t.Fatalf("%+v: posts %s apart", k, now.Sub(t0))
				}
				last[k] = now
			}
		}
		most = max(most, len(l.until))
	}
	if len(posts) != channels {
		t.Errorf("%d channels got an answer, want all %d", len(posts), channels)
	}
	for ch, p := range posts {
		if limit := seconds / int(every/time.Second); p > limit || p < limit/2 {
			t.Errorf("channel %d: %d posts in ten minutes, want at most %d and not far fewer", ch, p, limit)
		}
	}
	if most > maxHeld {
		t.Errorf("held %d, want at most %d", most, maxHeld)
	}
}

// TestLimitsFull: with no room left nothing more is allowed, until cooldowns end; what is held
// never passes the bound.
func TestLimitsFull(t *testing.T) {
	t.Parallel()
	l := newLimits()
	now := time.Unix(1_766_000_000, 0)
	for i := range maxHeld / 2 {
		if _, ok := l.take(snowflake.ID(1+i), snowflake.ID(1+i), now); !ok {
			t.Fatalf("post %d refused", i)
		}
	}
	if until, ok := l.take(9999, 9999, now.Add(time.Second)); ok || !until.After(now) || len(l.until) != maxHeld {
		t.Errorf("full: %v until %v, %d held", ok, until, len(l.until))
	}
	if _, ok := l.take(9999, 9999, now.Add(every)); !ok || len(l.until) != 2 {
		t.Errorf("after they ended: %v, %d held, want the new two", ok, len(l.until))
	}
}

// TestLimitsRelease: a given back cooldown is free at once, a later one's isn't touched.
func TestLimitsRelease(t *testing.T) {
	t.Parallel()
	l := newLimits()
	now := time.Unix(1_766_000_000, 0)
	first, _ := l.take(1, 2, now)
	l.release(1, 2, first)
	later := now.Add(time.Second)
	if _, ok := l.take(1, 2, later); !ok {
		t.Fatal("refused after the release")
	}
	l.release(1, 2, first)
	if _, ok := l.take(1, 3, later); ok {
		t.Error("an old release freed a later cooldown")
	}
}
