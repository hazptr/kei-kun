package reports

import (
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"
)

func TestLimits(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	at := func(minutes int) time.Time { return start.Add(time.Duration(minutes) * time.Minute) }

	t.Run("member", func(t *testing.T) {
		t.Parallel()
		var l limits
		for i := range maxByMember {
			if !l.report(anna, start) {
				t.Fatalf("report %d refused", i+1)
			}
		}
		if l.report(anna, at(9)) {
			t.Error("a sixth report after 9 minutes")
		}
		if !l.report(ben, at(9)) {
			t.Error("another member refused")
		}
		if !l.report(anna, at(11)) {
			t.Error("refused after 11 minutes")
		}
	})
	t.Run("server", func(t *testing.T) {
		t.Parallel()
		var l limits
		for i := range maxPosts {
			if !l.post(start) {
				t.Fatalf("post %d refused", i+1)
			}
		}
		if l.post(at(9)) {
			t.Error("a post too many after 9 minutes")
		}
		l.unpost()
		if !l.post(at(9)) {
			t.Error("a post taken back still counts")
		}
		if !l.post(at(11)) {
			t.Error("refused after 11 minutes")
		}
	})
	t.Run("waiting", func(t *testing.T) {
		t.Parallel()
		var l limits
		for range maxWaiting {
			if !l.enter() {
				t.Fatal("refused")
			}
		}
		if l.enter() {
			t.Error("one too many waits")
		}
		l.leave()
		if !l.enter() {
			t.Error("refused after one left")
		}
	})
	t.Run("remembered", func(t *testing.T) {
		t.Parallel()
		var l limits
		for i := range maxRemembered {
			if !l.report(snowflake.ID(i+1), start) {
				t.Fatalf("report %d refused", i+1)
			}
		}
		if l.report(anna, at(9)) || len(l.sent) != maxRemembered {
			t.Error("remembers more than its bound")
		}
		if !l.report(anna, at(11)) || len(l.sent) != 1 {
			t.Error("the old ones aren't forgotten")
		}
	})
	t.Run("ping", func(t *testing.T) {
		t.Parallel()
		var l limits
		if !l.mayPing(start) {
			t.Error("the first ping refused")
		}
		l.ping(start)
		if l.mayPing(at(4)) || !l.mayPing(at(5)) {
			t.Error("not one ping in 5 minutes")
		}
	})
}

// TestForget: what is over goes at its time, not with the next report.
func TestForget(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	var l limits
	var c copies
	l.report(anna, start)
	l.report(ben, start.Add(5*time.Minute))
	c.put(anna, subject{}, start)
	c.put(ben, subject{}, start.Add(5*time.Minute))
	for _, tt := range []struct{ minutes, left int }{{9, 2}, {10, 1}, {15, 0}} {
		now := start.Add(time.Duration(tt.minutes) * time.Minute)
		l.forget(now)
		c.forget(now)
		if len(l.sent) != tt.left || len(c.list) != tt.left {
			t.Errorf("after %d minutes %d members and %d copies, want %d", tt.minutes, len(l.sent), len(c.list), tt.left)
		}
	}
}

func TestCopies(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	about := func(n string) subject { return subject{name: n} }
	var c copies
	first := c.put(anna, about("first"), now)
	second := c.put(anna, about("second"), now)
	if _, ok := c.take(first, anna, now); ok {
		t.Error("a member's earlier copy is still there")
	}
	if _, ok := c.take(second, ben, now); ok {
		t.Error("another member took it")
	}
	if got, ok := c.take(second, anna, now.Add(9*time.Minute)); !ok || got.name != "second" {
		t.Errorf("took %+v, %v", got, ok)
	}
	if _, ok := c.take(second, anna, now); ok {
		t.Error("taken twice")
	}
	old := c.put(anna, about("old"), now)
	if _, ok := c.take(old, anna, now.Add(copyAge)); ok {
		t.Error("taken after its time")
	}
	for i := range maxCopies {
		c.put(snowflake.ID(i+1), about("many"), now)
	}
	if _, ok := c.take(old, anna, now); ok || len(c.list) != maxCopies {
		t.Errorf("%d copies, the oldest among them: %v", len(c.list), ok)
	}
}
