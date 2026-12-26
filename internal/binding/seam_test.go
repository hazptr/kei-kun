package binding_test

import (
	"log/slog"
	"maps"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/binding"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/gwext"
)

// newSeamEnv is newEnv with discordtest.Rest as the guard's REST client, for Forbid.
func newSeamEnv(tb testing.TB, r *discordtest.Rest, bound snowflake.ID, answers ...result) *env {
	tb.Helper()
	e := newEnv(tb, bound, answers...)
	g, err := binding.NewGuard(binding.GuardDeps{
		Log: slog.New(e.logs), Bound: bound, Store: e.store, Check: e.check,
		Rest: r, Caches: e.caches, Members: e.chunk,
	})
	if err != nil {
		tb.Fatal(err)
	}
	e.g = g
	return e
}

// leftGuilds is the servers r was asked to leave, sorted.
func leftGuilds(r *discordtest.Rest) []snowflake.ID {
	var out []snowflake.ID
	for _, c := range r.Calls() {
		if c.Method == discordtest.MethodLeaveGuild {
			out = append(out, c.GuildID)
		}
	}
	slices.Sort(out)
	return out
}

// TestListenerNeverCallsDiscord is the seam test of ADR 0014 §2 for the guard, the client's
// listener: with the job not started, every event it handles, for the bound server and others,
// is recorded without a REST call, an application check, a bind or a member request; the job
// does the leaves, the bind and the member request after the window.
//
// The guard is a bot.EventListener, not a core.Listener, so there is no subscription list to pin:
// its events are the cases of Guard.OnEvent's type switch, and a new case there needs its event
// sent here.
func TestListenerNeverCallsDiscord(t *testing.T) {
	t.Parallel()
	t.Run("bound", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			const bound, joined, readied, available, gone = 1, 2, 3, 4, 5
			r := &discordtest.Rest{}
			e := newSeamEnv(t, r, bound)

			done := r.Forbid(t)
			for _, ev := range []bot.Event{
				sessionEv(),
				readyEv(bound, t0),
				joinEv(joined, t0),
				readyEv(readied, t0),
				availableEv(available, t0),
				joinEv(gone, t0),
				leaveEv(gone), // removed again before the job ran: nothing to leave
				joinEv(bound, t0),
				&events.GuildUnavailable{GenericGuild: &events.GenericGuild{GuildID: bound}},
				availableEv(bound, t0),
				leaveEv(bound),
				joinEv(bound, t0),
				&gwext.GuildMembersChunk{GuildID: bound, Nonce: "n", Count: 1},
				discordtest.MemberJoin(nil, bound, listMember(7)),
				discordtest.MemberLeave(nil, bound, discord.User{ID: 7}, discord.Member{}),
			} {
				e.g.OnEvent(ev)
			}
			synctest.Wait() // nothing the listener might have started still runs in the window
			e.checkQuiet(t)
			done()

			want := map[snowflake.ID]string{
				joined: "leave other_server", readied: "leave other_server", available: "leave other_server",
			}
			if got := binding.Pending(e.g); !maps.Equal(got, want) {
				t.Errorf("pending = %v, want %v", got, want)
			}
			j := e.start(t)
			if got := leftGuilds(r); !slices.Equal(got, []snowflake.ID{joined, readied, available}) {
				t.Errorf("left = %v", got)
			}
			if e.chunk.count() != 1 || e.check.count() != 0 {
				t.Errorf("member requests %d, checks %d; want 1, 0", e.chunk.count(), e.check.count())
			}
			if logged(e.logs, "WARN binding: removed from bound server guild_id=1") != 1 {
				t.Errorf("logs = %q", e.logs.All())
			}
			_ = j.stop()
		})
	})
	t.Run("unbound", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			const early, target, availLate, gone = 5, 6, 7, 8
			r := &discordtest.Rest{}
			e := newSeamEnv(t, r, 0, private(t0))

			done := r.Forbid(t)
			for _, ev := range []bot.Event{
				sessionEv(),
				readyEv(early, t0.Add(-time.Hour)),
				availableEv(early, t0.Add(time.Hour)), // known from READY: ignored
				availableEv(availLate, t0.Add(-time.Hour)),
				joinEv(gone, t0.Add(time.Hour)),
				leaveEv(gone),
				joinEv(target, t0.Add(30*time.Second)),
			} {
				e.g.OnEvent(ev)
			}
			synctest.Wait() // nothing the listener might have started still runs in the window
			e.checkQuiet(t)
			done()

			want := map[snowflake.ID]string{early: "decision", availLate: "decision", target: "decision"}
			if got := binding.Pending(e.g); !maps.Equal(got, want) {
				t.Errorf("pending = %v, want %v", got, want)
			}
			j := e.start(t)
			if ended, err := j.ended(t); !ended || err != nil {
				t.Fatalf("job ended %v with %v, want bound", ended, err)
			}
			if got, err := e.g.Bound(t.Context()); got != target || err != nil {
				t.Errorf("Bound = %d, %v", got, err)
			}
			want = map[snowflake.ID]string{early: "leave joined_before_check", availLate: "leave joined_before_check"}
			if got := binding.Pending(e.g); !maps.Equal(got, want) || len(leftGuilds(r)) != 0 {
				t.Errorf("after the bind: pending = %v, left %v; want %v, none yet", got, leftGuilds(r), want)
			}
			j = e.start(t) // the full host's run, bound
			if got := leftGuilds(r); !slices.Equal(got, []snowflake.ID{early, availLate}) {
				t.Errorf("left = %v", got)
			}
			if logged(e.logs, "reason=joined_before_check") != 2 {
				t.Errorf("logs = %q", e.logs.All())
			}
			_ = j.stop()
		})
	})
}

// checkQuiet fails tb if the guard checked the application, stored a binding or requested
// members: the listener's other slow calls, which Forbid doesn't see.
func (e *env) checkQuiet(tb testing.TB) {
	tb.Helper()
	if e.check.count() != 0 || len(e.store.calls()) != 0 || e.chunk.count() != 0 {
		tb.Errorf("in the listener: checks %d, binds %v, member requests %d; want none",
			e.check.count(), e.store.calls(), e.chunk.count())
	}
}
