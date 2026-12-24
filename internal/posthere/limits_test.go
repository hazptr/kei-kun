package posthere

import (
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"
)

// TestLimitsBusyServer: 50,000 members asking in 400 channels for two minutes, 250 a second: every
// channel gets one answer per 3 s, no member two in 15 s, and what is held follows the channels.
func TestLimitsBusyServer(t *testing.T) {
	t.Parallel()
	const members, channels, seconds, perSecond = 50_000, 400, 120, 250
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
			st, _ := l.take(ch, member, now)
			if st == nil {
				continue
			}
			posts[ch]++
			for i, every := range [2]time.Duration{everyChannel, everyMember} {
				k := st.of[i]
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
		if limit := seconds / int(everyChannel/time.Second); p > limit || p < limit/2 {
			t.Errorf("channel %d: %d posts in two minutes, want at most %d and not far fewer", ch, p, limit)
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
		if st, _ := l.take(snowflake.ID(1+i), snowflake.ID(1+i), now); st == nil {
			t.Fatalf("post %d refused", i)
		}
	}
	if st, until := l.take(9999, 9999, now.Add(time.Second)); st != nil || !until.After(now) || len(l.until) != maxHeld {
		t.Errorf("full: %v until %v, %d held", st, until, len(l.until))
	}
	if st, _ := l.take(9999, 9999, now.Add(everyMember)); st == nil || len(l.until) != 2 {
		t.Errorf("after they ended: %v, %d held, want the new two", st, len(l.until))
	}
}

// TestLimitsRelease: a given back cooldown is free at once, a later one's isn't touched.
func TestLimitsRelease(t *testing.T) {
	t.Parallel()
	l := newLimits()
	now := time.Unix(1_766_000_000, 0)
	first, _ := l.take(1, 2, now)
	l.release(first)
	later := now.Add(time.Second)
	if st, _ := l.take(1, 2, later); st == nil {
		t.Fatal("refused after the release")
	}
	l.release(first)
	if st, _ := l.take(1, 3, later); st != nil {
		t.Error("an old release freed a later cooldown")
	}
}
