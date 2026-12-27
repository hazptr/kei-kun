package starboard

import (
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"
)

var noon = time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC) //nolint:gochecknoglobals // a test constant time

func at(d time.Duration) time.Time { return noon.Add(d) }

// TestSchedule: one look for the stars of 5 seconds, then none for 30, and a star given during a look
// brings another.
func TestSchedule(t *testing.T) {
	t.Parallel()
	const msg, ch = snowflake.ID(1), snowflake.ID(2)
	s := newSchedule()
	take := func(d time.Duration, want int, wantWait time.Duration) []look {
		t.Helper()
		got, wait := s.take(at(d), time.Minute, never)
		if len(got) != want || wait != wantWait {
			t.Fatalf("at %s: %+v, wait %s; want %d, %s", d, got, wait, want, wantWait)
		}
		return got
	}
	s.note(msg, ch, false, false, at(0), lookAfter)
	s.note(msg, ch, true, false, at(4*time.Second), lookAfter) // doesn't postpone it
	take(4*time.Second, 0, time.Second)
	l := take(5*time.Second, 1, time.Minute)[0]
	if l != (look{message: msg, channel: ch, added: true}) {
		t.Fatalf("look %+v", l)
	}
	s.note(msg, ch, false, false, at(6*time.Second), lookAfter)
	take(20*time.Second, 0, time.Minute) // while one runs
	s.done(l, outcome{}, at(20*time.Second))
	take(20*time.Second, 0, 30*time.Second)
	if l = take(50*time.Second, 1, time.Minute)[0]; l.added {
		t.Error("a star taken back counts as given")
	}
	s.done(l, outcome{rest: restLong}, at(50*time.Second))
	s.note(msg, ch, true, false, at(time.Minute), lookAfter)
	take(time.Minute, 0, time.Minute)
	take(50*time.Second+restLong, 1, time.Minute)
	s.done(l, outcome{}, at(11*time.Minute))
	take(12*time.Minute, 0, time.Minute)
	if len(s.kept) != 0 || s.due != 0 {
		t.Errorf("left over: %d messages, %d due", len(s.kept), s.due)
	}
}

// TestScheduleRetries: a failed look is tried again by itself, later each time, 5 times in all; one that must
// not be given up goes on.
func TestScheduleRetries(t *testing.T) {
	t.Parallel()
	for _, keep := range []bool{false, true} {
		s := newSchedule()
		s.note(1, 2, true, false, noon, 0)
		now, tries := noon, 0
		for range 10 {
			got, wait := s.take(now, 24*time.Hour, never)
			if len(got) == 0 && s.due == 0 {
				break
			}
			if len(got) == 0 {
				now = now.Add(wait)
				continue
			}
			if !got[0].added {
				t.Fatal("a retry forgets that a star was given")
			}
			tries++
			s.done(got[0], outcome{failed: true, keep: keep}, now)
		}
		if keep != (s.due == 1) || !keep && tries != maxFails {
			t.Errorf("keep %v: %d tries, %d due", keep, tries, s.due)
		}
		if spent := now.Sub(noon); !keep && spent != 30*time.Second+30*time.Second+40*time.Second+80*time.Second {
			t.Errorf("tried for %s", spent)
		}
	}
}

// TestScheduleAgain: a look that couldn't be made is made again for as long as it takes, at the same pace, and
// doesn't count as a failure.
func TestScheduleAgain(t *testing.T) {
	t.Parallel()
	s := newSchedule()
	s.note(1, 2, true, false, noon, 0)
	now := noon
	for range 2 * maxFails {
		got, _ := s.take(now, time.Hour, never)
		if len(got) != 1 || !got[0].added {
			t.Fatalf("looks %+v at %s", got, now)
		}
		s.done(got[0], outcome{again: true}, now)
		now = now.Add(restFor)
	}
	if s.kept[1].fails != 0 || s.due != 1 {
		t.Errorf("%d failures, %d due", s.kept[1].fails, s.due)
	}
}

// TestScheduleBounds: no more messages wait than may, and those at rest make room.
func TestScheduleBounds(t *testing.T) {
	t.Parallel()
	s := newSchedule()
	for i := range 3 * maxWaiting {
		s.note(snowflake.ID(i+1), 2, true, false, noon, lookAfter)
	}
	if due, dropped := s.waitingNow(); due != maxWaiting || dropped != 2*maxWaiting {
		t.Fatalf("%d wait, %d dropped", due, dropped)
	}
	for round := range 4 {
		now := at(time.Duration(round+1) * time.Minute)
		for i := range maxWaiting {
			s.note(snowflake.ID(10_000*(round+1)+i), 2, true, false, now.Add(-lookAfter), lookAfter)
		}
		n := 0
		for looks, _ := s.take(now, time.Minute, never); len(looks) > 0; looks, _ = s.take(now, time.Minute, never) {
			n += len(looks)
			for _, l := range looks {
				s.done(l, outcome{rest: restLong}, now)
			}
		}
		if n != maxWaiting || len(s.kept) > maxKept {
			t.Fatalf("round %d: %d looks, %d kept", round, n, len(s.kept))
		}
	}
	if s.due != 0 {
		t.Errorf("%d due", s.due)
	}
}

// TestHourly: 10 posts in any hour, those of an earlier run included; a failed one doesn't count.
func TestHourly(t *testing.T) {
	t.Parallel()
	var h hourly
	h.load([]time.Time{at(-50 * time.Minute), at(-2 * time.Hour)})
	for i := range maxHourly - 1 {
		if !h.take(at(time.Duration(i) * time.Second)) {
			t.Fatalf("post %d refused", i)
		}
	}
	if h.reached(noon) {
		t.Error("reached before a message was held back")
	}
	if h.take(at(time.Minute)) || !h.reached(at(time.Minute)) {
		t.Error("an 11th post in an hour")
	}
	if !h.take(at(10 * time.Minute)) {
		t.Error("no room after the first is an hour old")
	}
	if h.take(at(10 * time.Minute)) {
		t.Error("room for two")
	}
	h.giveBack(at(10 * time.Minute))
	if h.reached(at(10*time.Minute)) || !h.take(at(11*time.Minute)) {
		t.Error("a post given back counts")
	}
}

// TestSeen: a message is recorded once, and forgotten when it is too old to be posted.
func TestSeen(t *testing.T) {
	t.Parallel()
	var s seen
	msg := snowflake.New(noon)
	if !s.add(msg, noon) || s.add(msg, noon) || !s.has(msg) {
		t.Error("not once")
	}
	s.add(snowflake.New(at(maxAge)), at(maxAge+time.Hour))
	if s.has(msg) || len(s.ids) != 1 {
		t.Error("an old message is kept")
	}
}

// never says of every message that it isn't up.
func never(snowflake.ID) bool { return false }
