package cases_test

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
)

// fakeClock is a clock the test moves by hand.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// limitEnv is a Service on a fake clock and REST.
type limitEnv struct {
	svc   *cases.Service
	rest  *discordtest.Rest
	clock *fakeClock
}

func newLimitEnv() limitEnv {
	r := &discordtest.Rest{}
	clock := &fakeClock{t: time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)}
	svc := cases.NewService(nil, core.Fixed(core.Shared{}), nil, r, clock.now, slog.New(slog.DiscardHandler))
	return limitEnv{svc: svc, rest: r, clock: clock}
}

// send sends n DMs of class to user 5 and fails the test unless each is want. It also checks
// that a skipped DM made no REST call.
func (e limitEnv) send(t *testing.T, n int, class cases.DMClass, want cases.DM) {
	t.Helper()
	for i := range n {
		before := len(e.rest.Calls())
		got := e.svc.SendDM(t.Context(), 5, class, discord.Embed{Title: "t"})
		if got != want {
			t.Fatalf("DM %d of %d (class %d) = %q, want %q", i+1, n, class, got, want)
		}
		if want == cases.DMSkipped && len(e.rest.Calls()) != before {
			t.Fatalf("skipped DM made calls: %v", e.rest.Methods()[before:])
		}
	}
}

// TestDMLimitShared: automatic DMs share ten tokens; the eleventh is skipped without a call.
func TestDMLimitShared(t *testing.T) {
	t.Parallel()
	e := newLimitEnv()
	e.send(t, 10, cases.DMAutomatic, cases.DMSent)
	e.send(t, 3, cases.DMAutomatic, cases.DMSkipped)
}

// TestDMLimitReserveUntouched: automatic DMs that empty the shared bucket leave the moderators'
// five reserved tokens.
func TestDMLimitReserveUntouched(t *testing.T) {
	t.Parallel()
	e := newLimitEnv()
	e.send(t, 10, cases.DMAutomatic, cases.DMSent)
	e.send(t, 1, cases.DMAutomatic, cases.DMSkipped)
	e.send(t, 5, cases.DMModerator, cases.DMSent)
	e.send(t, 1, cases.DMModerator, cases.DMSkipped)
}

// TestDMLimitModeratorFallsBack: a moderator DM takes from the shared bucket once its reserve is
// empty, which leaves fewer for automatic DMs.
func TestDMLimitModeratorFallsBack(t *testing.T) {
	t.Parallel()
	e := newLimitEnv()
	e.send(t, 5, cases.DMModerator, cases.DMSent) // the reserve
	e.send(t, 2, cases.DMModerator, cases.DMSent) // shared
	e.send(t, 8, cases.DMAutomatic, cases.DMSent)
	e.send(t, 1, cases.DMAutomatic, cases.DMSkipped)
	e.send(t, 1, cases.DMModerator, cases.DMSkipped)
}

// TestDMLimitRefill: each bucket gets one token back every 5 s, up to its size.
func TestDMLimitRefill(t *testing.T) {
	t.Parallel()
	e := newLimitEnv()
	e.send(t, 10, cases.DMAutomatic, cases.DMSent)
	e.send(t, 5, cases.DMModerator, cases.DMSent)
	e.clock.add(5*time.Second - time.Nanosecond)
	e.send(t, 1, cases.DMAutomatic, cases.DMSkipped)
	e.send(t, 1, cases.DMModerator, cases.DMSkipped)
	e.clock.add(time.Nanosecond)
	e.send(t, 1, cases.DMAutomatic, cases.DMSent)
	e.send(t, 1, cases.DMAutomatic, cases.DMSkipped)
	e.send(t, 1, cases.DMModerator, cases.DMSent) // the reserve's token
	e.send(t, 1, cases.DMModerator, cases.DMSkipped)
	// 12 s more: two tokens each, the partial interval carried over.
	e.clock.add(12 * time.Second)
	e.send(t, 2, cases.DMAutomatic, cases.DMSent)
	e.send(t, 1, cases.DMAutomatic, cases.DMSkipped)
	e.send(t, 2, cases.DMModerator, cases.DMSent) // the reserve's two
	e.send(t, 1, cases.DMModerator, cases.DMSkipped)
	e.clock.add(3 * time.Second) // 15 s since each bucket's last token: the third
	e.send(t, 1, cases.DMAutomatic, cases.DMSent)
	e.send(t, 1, cases.DMModerator, cases.DMSent) // the reserve's carried-over third
	e.send(t, 1, cases.DMModerator, cases.DMSkipped)
	// A long pause fills the buckets, no further.
	e.clock.add(time.Hour)
	e.send(t, 10, cases.DMAutomatic, cases.DMSent)
	e.send(t, 1, cases.DMAutomatic, cases.DMSkipped)
	e.send(t, 5, cases.DMModerator, cases.DMSent)
	e.send(t, 1, cases.DMModerator, cases.DMSkipped)
	// A bucket that was full doesn't bank the time: 5 s after emptying it, one token.
	e.clock.add(5 * time.Second)
	e.send(t, 1, cases.DMAutomatic, cases.DMSent)
	e.send(t, 1, cases.DMAutomatic, cases.DMSkipped)
}

// TestDMLimitNoBanking: time a full bucket spends full doesn't count toward its next token.
func TestDMLimitNoBanking(t *testing.T) {
	t.Parallel()
	e := newLimitEnv()
	e.clock.add(3 * time.Second)
	e.send(t, 10, cases.DMAutomatic, cases.DMSent)
	e.clock.add(2 * time.Second)
	e.send(t, 1, cases.DMAutomatic, cases.DMSkipped)
	e.clock.add(3 * time.Second)
	e.send(t, 1, cases.DMAutomatic, cases.DMSent)
}

// TestDMLimitClockBack: a clock that steps back gives no tokens and restarts the count from the
// new time.
func TestDMLimitClockBack(t *testing.T) {
	t.Parallel()
	e := newLimitEnv()
	e.send(t, 10, cases.DMAutomatic, cases.DMSent)
	e.clock.add(-time.Hour)
	e.send(t, 1, cases.DMAutomatic, cases.DMSkipped)
	e.clock.add(5*time.Second - time.Nanosecond)
	e.send(t, 1, cases.DMAutomatic, cases.DMSkipped)
	e.clock.add(time.Nanosecond)
	e.send(t, 1, cases.DMAutomatic, cases.DMSent)
	e.send(t, 1, cases.DMAutomatic, cases.DMSkipped)
}

// TestDMLimitOtherErrors: failures other than 40003 (closed DMs, no shared server, a server
// error) start no cool-off: the next DM goes out.
func TestDMLimitOtherErrors(t *testing.T) {
	t.Parallel()
	e := newLimitEnv()
	for user, err := range map[snowflake.ID]error{
		7: &rest.Error{Code: rest.JSONErrorCodeCannotSendMessagesToThisUser},
		8: &rest.Error{Code: rest.JSONErrorCodeCannotSendMessagesToThisUserDueToHavingNoMutualGuilds},
		9: errors.New("500 Internal Server Error"),
	} {
		e.rest.FailWhere(discordtest.MethodCreateDMChannel, err, func(c discordtest.Call) bool { return c.UserID == user })
	}
	for _, user := range []snowflake.ID{7, 8, 9} {
		if got := e.svc.SendDM(t.Context(), user, cases.DMAutomatic, discord.Embed{}); got != cases.DMFailed {
			t.Fatalf("DM to %d = %q, want failed", user, got)
		}
	}
	e.send(t, 1, cases.DMAutomatic, cases.DMSent)
	e.send(t, 1, cases.DMModerator, cases.DMSent)
}

// TestDMLimitCanceled: a DM whose ctx is already done fails without a call and spends no token.
func TestDMLimitCanceled(t *testing.T) {
	t.Parallel()
	e := newLimitEnv()
	e.send(t, 9, cases.DMAutomatic, cases.DMSent)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	before := len(e.rest.Calls())
	if got := e.svc.SendDM(ctx, 5, cases.DMAutomatic, discord.Embed{}); got != cases.DMFailed {
		t.Fatalf("canceled DM = %q, want failed", got)
	}
	if len(e.rest.Calls()) != before {
		t.Errorf("canceled DM made calls: %v", e.rest.Methods()[before:])
	}
	e.send(t, 1, cases.DMAutomatic, cases.DMSent)
	e.send(t, 1, cases.DMAutomatic, cases.DMSkipped)
}

// TestDMLimitCoolOff: a 40003 is a failed DM that pauses every DM, both classes, reserve
// included, for ten minutes. Both buckets come out of it empty, so DMs resume at the refill
// rate, not in a burst.
func TestDMLimitCoolOff(t *testing.T) {
	t.Parallel()
	e := newLimitEnv()
	const tooFastUser = snowflake.ID(9)
	e.rest.FailWhere(discordtest.MethodCreateDMChannel,
		&rest.Error{Code: rest.JSONErrorCodeOpeningDirectMessagesTooFast, Message: "Opening DMs too fast"},
		func(c discordtest.Call) bool { return c.UserID == tooFastUser })
	if got := e.svc.SendDM(t.Context(), tooFastUser, cases.DMModerator, discord.Embed{}); got != cases.DMFailed {
		t.Fatalf("40003 DM = %q, want failed", got)
	}
	e.send(t, 1, cases.DMAutomatic, cases.DMSkipped)
	e.send(t, 1, cases.DMModerator, cases.DMSkipped)
	e.clock.add(10*time.Minute - time.Nanosecond)
	e.send(t, 1, cases.DMAutomatic, cases.DMSkipped)
	e.send(t, 1, cases.DMModerator, cases.DMSkipped)
	e.clock.add(time.Nanosecond)
	e.send(t, 1, cases.DMAutomatic, cases.DMSkipped)
	e.send(t, 1, cases.DMModerator, cases.DMSkipped)
	e.clock.add(5 * time.Second)
	e.send(t, 1, cases.DMAutomatic, cases.DMSent)
	e.send(t, 1, cases.DMAutomatic, cases.DMSkipped)
	e.send(t, 1, cases.DMModerator, cases.DMSent) // the reserve's first token
	e.send(t, 1, cases.DMModerator, cases.DMSkipped)
}

// TestDMLimitConcurrent: concurrent DMs never take more than the tokens there are.
func TestDMLimitConcurrent(t *testing.T) {
	t.Parallel()
	e := newLimitEnv()
	var wg sync.WaitGroup
	results := make(chan cases.DM, 40)
	for i := range 40 {
		class := cases.DMAutomatic
		if i%2 == 0 {
			class = cases.DMModerator
		}
		wg.Go(func() { results <- e.svc.SendDM(t.Context(), 5, class, discord.Embed{}) })
	}
	wg.Wait()
	close(results)
	sent := 0
	for r := range results {
		if r == cases.DMSent {
			sent++
		}
	}
	if sent != 15 {
		t.Errorf("sent %d of 40, want 15 (10 shared, 5 reserved)", sent)
	}
}
