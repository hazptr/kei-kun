package welcome

import (
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
)

// TestWho: whom a join and a member update welcome.
func TestWho(t *testing.T) {
	t.Parallel()
	member := func(bot, pending bool) discord.Member {
		return discord.Member{User: discord.User{ID: 1, Bot: bot}, Pending: pending}
	}
	for _, tt := range []struct {
		name string
		m    discord.Member
		want bool
	}{
		{"nothing to accept", member(false, false), true},
		{"rules to accept", member(false, true), false},
		{"bot", member(true, false), false},
	} {
		if got := joined(&tt.m); got != tt.want {
			t.Errorf("join, %s: %v", tt.name, got)
		}
	}
	for _, tt := range []struct {
		name     string
		old, cur discord.Member
		want     bool
	}{
		{"accepted", member(false, true), member(false, false), true},
		{"still pending", member(false, true), member(false, true), false},
		{"never pending", member(false, false), member(false, false), false},
		{"old member not cached", discord.Member{}, member(false, false), false},
		{"a bot", member(true, true), member(true, false), false},
	} {
		if got := accepted(&tt.old, &tt.cur); got != tt.want {
			t.Errorf("update, %s: %v", tt.name, got)
		}
	}
}

// TestRecent: a member back within ten minutes isn't welcomed again, and of more than ten joins in ten
// minutes only ten are.
func TestRecent(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	minute := func(n int) time.Time { return t0.Add(time.Duration(n) * time.Minute) }
	type step struct {
		user snowflake.ID
		at   time.Time
		want verdict
	}
	full := make([]step, 0, maxRecent+3)
	for i := range maxRecent {
		full = append(full, step{snowflake.ID(i + 1), t0.Add(time.Duration(i) * time.Second), verdictPost})
	}
	full = append(full,
		step{11, minute(9), verdictFull},
		step{11, minute(10), verdictPost}, // the oldest is past them
		step{12, minute(10), verdictFull},
	)
	for _, tt := range []struct {
		name  string
		steps []step
	}{
		{"back after 9 minutes", []step{{1, t0, verdictPost}, {1, minute(9), verdictAgain}}},
		{"back after 11 minutes", []step{{1, t0, verdictPost}, {1, minute(11), verdictPost}}},
		{"the eleventh", full},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var r recent
			for i, s := range tt.steps {
				if got := r.take(s.user, s.at); got != s.want {
					t.Errorf("step %d, member %d: %d, want %d", i, s.user, got, s.want)
				}
			}
		})
	}
}

// TestRecentGiveBack: a welcome that was never sent takes no place.
func TestRecentGiveBack(t *testing.T) {
	t.Parallel()
	var r recent
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	for i := range maxRecent {
		r.take(snowflake.ID(i+1), now)
	}
	r.giveBack(3)
	got := []verdict{r.take(4, now), r.take(3, now), r.take(11, now)}
	if want := []verdict{verdictAgain, verdictPost, verdictFull}; !slices.Equal(got, want) {
		t.Errorf("verdicts %v, want %v", got, want)
	}
}

// TestRecentConcurrent: joins at the same moment never pass the limit.
func TestRecentConcurrent(t *testing.T) {
	t.Parallel()
	var (
		r      recent
		posted atomic.Int64
		wg     sync.WaitGroup
	)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	for i := range 5 * maxRecent {
		wg.Go(func() {
			if r.take(snowflake.ID(i+1), now) == verdictPost {
				posted.Add(1)
			}
		})
	}
	wg.Wait()
	if n := posted.Load(); n != maxRecent {
		t.Errorf("%d of %d welcomed, want %d", n, 5*maxRecent, maxRecent)
	}
}
