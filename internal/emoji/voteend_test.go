package emoji

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// newEndEnv is a vote on cat, dog, fox and owl that adds winners by itself, and deletes its poll if del.
func newEndEnv(t *testing.T, winners int, del bool) *voteEnv {
	t.Helper()
	e := newVoteEnv(t, envOpts{})
	e.mustStore(member(3), "fox", 102)
	e.mustStore(member(4), "owl", 103)
	e.ids = e.waitingIDs()
	v := decode[Vote](t, e.post(PathVotes, 0, StartVote{IDs: e.ids, Days: 3, Winners: winners, DeletePoll: del}), http.StatusOK)
	if v.Winners != winners || v.DeletePoll != del || v.Adding || v.PollDeleted {
		t.Fatalf("started %+v", v)
	}
	return e
}

// ended is the vote's end, with its final votes for cat, dog, fox and owl.
func (e *voteEnv) ended(votes ...int) {
	e.t.Helper()
	e.clk.Advance(3 * 24 * time.Hour)
	e.atNow()
	e.rest.SetPollVotes(e.polls()[0].ID, true, votes...)
}

// step is one round of the job that ends the votes.
func (e *voteEnv) step() time.Duration {
	e.t.Helper()
	wait, err := e.m.endStep(e.t.Context())
	if err != nil {
		e.t.Fatal(err)
	}
	return wait
}

// server are the names of the server's emoji.
func (e *voteEnv) server() []string {
	list := e.rest.Emojis(discordtest.GuildID)
	out := make([]string, len(list))
	for i := range list {
		out[i] = list[i].Name
	}
	return out
}

// last is the last vote as the page has it.
func (e *voteEnv) last() Vote {
	e.t.Helper()
	got := decode[Suggestions](e.t, e.get(PathSuggestions, CapAdd), http.StatusOK)
	if got.Last == nil {
		e.t.Fatalf("no result: %+v", got)
	}
	return *got.Last
}

// result is each candidate of the last vote with what became of it.
func (e *voteEnv) result() string {
	e.t.Helper()
	list := e.last().Candidates
	out := make([]string, 0, len(list))
	for _, c := range list {
		s := c.Name
		if c.Added {
			s += "+"
		}
		if c.Reason != "" {
			s += "(" + c.Reason + ")"
		}
		out = append(out, s)
	}
	return strings.Join(out, " ")
}

func (e *voteEnv) checkResult(what, want string) {
	e.t.Helper()
	if got := e.result(); got != want {
		e.t.Errorf("%s: %s, want %s", what, got, want)
	}
}

// failing makes every call of method fail with err, made or not, until set(nil, nil).
func failing(method string, err error) func(int, string) error {
	return func(_ int, m string) error {
		if m == method {
			return err
		}
		return nil
	}
}

func (e *voteEnv) problems() []core.Msg {
	list := e.m.Health(e.t.Context()).Problems
	out := make([]core.Msg, len(list))
	for i := range list {
		out[i] = list[i].Text
	}
	return out
}

func (e *voteEnv) checkHealth(what string, want ...core.Msg) {
	e.t.Helper()
	if got := e.problems(); !slices.EqualFunc(got, want, func(a, b core.Msg) bool { return a.ID == b.ID }) {
		e.t.Errorf("%s: health %v, want %v", what, got, want)
	}
}

// TestVoteAddsWinners: which emoji a vote adds once it is over, without anyone on the page: the first ones by
// votes, none without a vote, none of those tied over the last places.
func TestVoteAddsWinners(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		winners int
		votes   []int
		server  []string
		result  string
	}{
		{"none", 0, []int{5, 3, 0, 0}, []string{}, "cat dog fox owl"},
		{"the first", 1, []int{3, 5, 1, 0}, []string{"dog"}, "dog+ cat fox owl"},
		{"the first two", 2, []int{3, 5, 1, 0}, []string{"dog", "cat"}, "dog+ cat+ fox owl"},
		{"two tied for one", 1, []int{5, 5, 1, 0}, []string{}, "cat(Tied.) dog(Tied.) fox owl"},
		{"tied for the last of two", 2, []int{4, 5, 4, 4}, []string{"dog"}, "dog+ cat(Tied.) fox(Tied.) owl(Tied.)"},
		{"tied, but all have a place", 2, []int{4, 1, 4, 1}, []string{"cat", "fox"}, "cat+ fox+ dog owl"},
		{"fewer with votes than places", 4, []int{0, 2, 0, 0}, []string{"dog"}, "dog+ cat fox owl"},
		{"nobody voted", 2, nil, []string{}, "cat dog fox owl"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newEndEnv(t, c.winners, false)
			if wait := e.step(); wait != tidyEvery {
				t.Errorf("waits %v while the vote runs", wait)
			}
			e.ended(c.votes...)
			for range 2 { // and again, which changes nothing
				if wait := e.step(); wait != tidyEvery {
					t.Errorf("waits %v after the end", wait)
				}
				if got := e.server(); !slices.Equal(got, c.server) {
					t.Errorf("added %v, want %v", got, c.server)
				}
				e.checkResult("result", c.result)
			}
			if v := e.last(); v.Adding || v.URL == "" || v.PollDeleted || len(e.polls()) != 1 {
				t.Errorf("vote %+v, %d polls", v, len(e.polls()))
			}
			if n := count(e.methods(), discordtest.MethodCreateMessage); n != 1 {
				t.Errorf("%d messages, want the poll alone", n)
			}
			e.checkHealth("after it")
		})
	}
}

// TestVoteAddSays: the mod log and Discord's audit log say that it was the vote, and nobody is pinged.
func TestVoteAddSays(t *testing.T) {
	t.Parallel()
	e := newEndEnv(t, 1, false)
	e.ended(5)
	e.step()
	cat := e.rest.Emojis(discordtest.GuildID)[0]
	posts := e.posts.all()
	if want := msgLogAddedVote(mention(cat), "cat").English(); len(posts) != 1 || posts[0].channel != modLog || posts[0].post.Content != want {
		t.Errorf("mod log %+v, want %q", posts, want)
	}
	i := slices.IndexFunc(e.rest.Calls(), func(c discordtest.Call) bool { return c.Method == discordtest.MethodCreateEmoji })
	if got := e.rest.Calls()[i].Reason; got != "Added by vote: cat" {
		t.Errorf("reason %q", got)
	}
}

// TestVoteEndWaits: the job sleeps until the vote's end, reads the count until it is final, ever less often, and
// adds nothing before; Stop and a start wake it.
func TestVoteEndWaits(t *testing.T) {
	t.Parallel()
	e := newEndEnv(t, 1, false)
	woken := func(what string) {
		t.Helper()
		select {
		case <-e.m.voted:
		default:
			t.Errorf("%s doesn't wake the job", what)
		}
	}
	woken("a start")
	e.clk.Advance(3*24*time.Hour - time.Minute)
	if wait := e.step(); wait != time.Minute || count(e.methods(), discordtest.MethodGetMessage) != 0 {
		t.Errorf("waits %v before the end, calls %v", wait, e.methods())
	}
	e.rest.SetPollVotes(e.polls()[0].ID, false, 5)
	e.clk.Advance(time.Minute)
	for _, c := range []struct{ since, wait time.Duration }{
		{0, countEvery}, {time.Minute, 15 * time.Second}, {time.Hour, 15 * time.Minute}, {30 * time.Hour, time.Hour},
	} {
		e.clk.Advance(e.polls()[0].Poll.Expiry.Add(c.since).Sub(e.clk.Now()))
		if wait := e.step(); wait != c.wait || len(e.server()) != 0 {
			t.Errorf("%v after the end: waits %v, want %v; server %v", c.since, wait, c.wait, e.server())
		}
	}

	e = newEndEnv(t, 1, false)
	e.step()
	woken("a start")
	e.atNow()
	e.post(PathVoteStop, e.page().Vote.ID, struct{}{})
	woken("a stop")
	e.rest.SetPollVotes(e.polls()[0].ID, true, 5)
	e.step()
	e.checkResult("stopped", "cat+ dog fox owl")
}

// TestVoteFromBefore: a vote started without the new fields, by an older page or before the update, adds nothing
// and keeps its poll.
func TestVoteFromBefore(t *testing.T) {
	t.Parallel()
	e := newVoteEnv(t, envOpts{})
	decode[Vote](t, e.post(PathVotes, 0, map[string]any{"ids": e.ids, "days": 3}), http.StatusOK)
	var defaults string
	if err := e.pool.QueryRow(t.Context(), `INSERT INTO emoji_votes (guild_id, channel_id, started_at, ends_at) VALUES (1, 1, now(), now())
		RETURNING winners || ' ' || adding || ' ' || delete_poll`).Scan(&defaults); err != nil || defaults != "0 false false" {
		t.Errorf("a row from before: %q, %v", defaults, err)
	}
	e.ended(5, 1)
	e.step()
	e.checkResult("from before", "cat dog")
	if len(e.server()) != 0 || len(e.polls()) != 1 {
		t.Errorf("server %v, %d polls", e.server(), len(e.polls()))
	}
}

// TestVoteAddsRefused: an emoji the server can't take stays with the reason, nothing takes its place, and it isn't
// tried again by itself; staff can add it.
func TestVoteAddsRefused(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name        string
		set, repair func(*voteEnv)
		want        string
	}{
		{
			"no slot", func(e *voteEnv) { e.rest.SetEmojis(discordtest.GuildID, emojis("s", 50, false, 5000)) },
			func(e *voteEnv) { e.rest.SetEmojis(discordtest.GuildID, nil) }, "cat(No free static slots.) dog(No free static slots.) fox owl",
		},
		{"name taken", func(e *voteEnv) {
			e.rest.SetEmojis(discordtest.GuildID, []discord.Emoji{{ID: 5000, Name: "Cat", Available: true}})
		}, func(e *voteEnv) { e.rest.SetEmojis(discordtest.GuildID, nil) }, "cat(Name in use.) dog+ fox owl"},
		{"image refused", func(e *voteEnv) {
			e.api.set(failing(discordtest.MethodCreateEmoji, discordtest.ErrInvalidForm), nil)
		}, func(e *voteEnv) { e.api.set(nil, nil) }, "cat(Image refused.) dog(Image refused.) fox owl"},
		{"no permission", func(e *voteEnv) {
			e.api.set(failing(discordtest.MethodCreateEmoji, discordtest.RESTError(http.StatusForbidden, rest.JSONErrorCodeLackPermissionsToPerformAction)), nil)
		}, func(e *voteEnv) { e.api.set(nil, nil) }, "cat(Missing permission: Create Expressions.) dog(Missing permission: Create Expressions.) fox owl"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newEndEnv(t, 2, false)
			e.ended(5, 4, 3)
			c.set(e)
			if wait := e.step(); wait != tidyEvery || e.last().Adding {
				t.Errorf("waits %v, vote %+v", wait, e.last())
			}
			e.checkResult("refused", c.want)
			c.repair(e)
			e.clk.Advance(2 * slotsFresh)
			e.atNow()
			before := len(e.server())
			e.step()
			if len(e.server()) != before {
				t.Errorf("tried again: %v", e.server())
			}
			decode[Added](t, e.post(PathSuggestionAdd, e.ids[0], AddWinner{}), http.StatusOK)
			if got := e.last().Candidates[0]; !got.Added || got.Reason != "" {
				t.Errorf("added by staff: %+v", got)
			}
		})
	}
}

// TestVoteAddsAgain: a rate limit, an outage and an unclear answer are tried again after a wait, and add nothing
// twice.
func TestVoteAddsAgain(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name          string
		before, after func(int, string) error
		wait          time.Duration
		creates       int
	}{
		{"rate limited", failing(discordtest.MethodCreateEmoji, tooMany("600", "")), nil, 10 * time.Minute, 1},
		{"the list fails", failing(discordtest.MethodGetEmojis, errDown()), nil, addAgain, 1},
		{"not made, unclear", failing(discordtest.MethodCreateEmoji, errDown()), nil, addAgain, 1},
		{"made, then all is down", nil, func(n int, m string) error {
			if m == discordtest.MethodCreateEmoji || m == discordtest.MethodGetEmojis && n > 3 { // the poll, the list, the create
				return errDown()
			}
			return nil
		}, addAgain, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newEndEnv(t, 1, true)
			e.ended(5, 4)
			e.api.set(c.before, c.after)
			if wait := e.step(); wait != c.wait {
				t.Errorf("waits %v, want %v", wait, c.wait)
			}
			if !e.last().Adding || len(e.polls()) != 1 {
				t.Errorf("vote %+v, %d polls", e.last(), len(e.polls()))
			}
			e.checkResult("held up", "cat dog fox owl")
			e.checkHealth("at first")
			e.clk.Advance(stuckAfter)
			e.step()
			e.checkHealth("stuck", msgHealthVoteNotAdded())
			e.api.set(nil, nil)
			e.clk.Advance(c.wait)
			e.atNow()
			e.step()
			e.checkHealth("after it")
			e.checkResult("in the end", "cat+ dog fox owl")
			if got := e.server(); len(got) != 1 || len(e.polls()) != 0 {
				t.Errorf("server %v, %d polls", got, len(e.polls()))
			}
			if n := len(e.posts.all()); n != 1 {
				t.Errorf("%d mod-log lines", n)
			}
		})
	}
}

// TestVoteAddsPaused: woken while Discord's rate limit pauses the emoji writes, the job asks nothing about the
// server's emoji, and waits for the rest of the pause.
func TestVoteAddsPaused(t *testing.T) {
	t.Parallel()
	e := newEndEnv(t, 1, false)
	e.ended(5)
	e.api.set(failing(discordtest.MethodCreateEmoji, tooMany("600", "")), nil)
	e.step()
	e.api.set(nil, nil)
	before := count(e.methods(), discordtest.MethodGetEmojis)
	e.clk.Advance(4 * time.Minute)
	if wait := e.step(); wait != 6*time.Minute || count(e.methods(), discordtest.MethodGetEmojis) != before {
		t.Errorf("waits %v, calls %v", wait, e.methods())
	}
}

// TestVoteAddsLate: a vote that ended over a day ago adds nothing by itself: the module was Off, or Discord away.
func TestVoteAddsLate(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		off  time.Duration
		want string
	}{
		{"a day", addWithin - time.Second, "cat+ dog(Tied.) fox(Tied.) owl"},
		{"longer", addWithin, "cat(Vote ended over a day ago.) dog(Tied.) fox(Tied.) owl"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newEndEnv(t, 2, true)
			e.ended(5, 4, 4)
			next := e.restart()
			next.self.ready.Store(true)
			next.clk.Advance(c.off)
			next.atNow()
			next.step()
			next.checkResult("back on", c.want)
			if len(next.polls()) != 0 {
				t.Error("the poll wasn't deleted")
			}
		})
	}
}

// TestVoteAddsWithStaff: what staff add by hand while the vote can't comes on top of its winners, and one they
// added isn't added again.
func TestVoteAddsWithStaff(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		staff int
		want  string
		n     int
	}{
		{"another one", 2, "cat+ dog+ fox+ owl", 3},
		{"a winner", 0, "cat+ dog+ fox owl", 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newEndEnv(t, 2, false)
			e.ended(5, 4, 3)
			e.api.set(failing(discordtest.MethodCreateEmoji, errDown()), nil)
			e.step()
			e.api.set(nil, nil)
			decode[Added](t, e.post(PathSuggestionAdd, e.ids[c.staff], AddWinner{Name: "picked"}), http.StatusOK)
			e.clk.Advance(addAgain)
			e.atNow()
			e.step()
			e.checkResult(c.name, c.want)
			if len(e.server()) != c.n {
				t.Errorf("server %v", e.server())
			}
		})
	}
	t.Run("at once", func(t *testing.T) {
		t.Parallel()
		e := newEndEnv(t, 1, false)
		e.ended(5)
		e.page() // the count
		done := make(chan struct{})
		go func() {
			defer close(done)
			e.post(PathSuggestionAdd, e.ids[0], AddWinner{Name: "picked"})
		}()
		e.step()
		<-done
		if len(e.server()) != 1 || !e.last().Candidates[0].Added {
			t.Errorf("server %v, %s", e.server(), e.result())
		}
	})
}

// TestVoteAddCutOff: staff's add of a winner that was cut off isn't made again.
func TestVoteAddCutOff(t *testing.T) {
	t.Parallel()
	e := newEndEnv(t, 1, false)
	e.ended(5, 4)
	e.page()
	e.api.set(nil, crashAt(discordtest.MethodCreateEmoji, 1))
	crashes(t, func() { e.post(PathSuggestionAdd, e.ids[0], AddWinner{}) })
	next := e.restart()
	next.self.ready.Store(true)
	next.step()
	next.checkResult("after the restart", "cat+ dog fox owl")
	if got := next.server(); !slices.Equal(got, []string{"cat"}) {
		t.Errorf("server %v", got)
	}
	refusal(t, next.post(PathSuggestionAdd, e.ids[0], AddWinner{}), msgVoteAdded())
}

// TestVoteRefusedStays: one refused isn't tried again when another one is.
func TestVoteRefusedStays(t *testing.T) {
	t.Parallel()
	e := newEndEnv(t, 2, false)
	e.ended(5, 4)
	e.rest.SetEmojis(discordtest.GuildID, []discord.Emoji{{ID: 5000, Name: "cat", Available: true}})
	e.api.set(failing(discordtest.MethodCreateEmoji, errDown()), nil)
	e.step()
	e.checkResult("held up", "cat(Name in use.) dog fox owl")
	e.api.set(nil, nil)
	e.rest.SetEmojis(discordtest.GuildID, nil)
	e.clk.Advance(addAgain)
	e.atNow()
	e.step()
	e.checkResult("in the end", "cat(Name in use.) dog+ fox owl")
}

// TestVoteNameOfOthers: an emoji of a winner's name that somebody else made, or the bot before the vote's end,
// isn't taken for the vote's.
func TestVoteNameOfOthers(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		by  snowflake.ID
		age time.Duration
	}{
		"by others":   {otherBot, 0},
		"long before": {discordtest.SelfID, 2 * clockSlack},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEndEnv(t, 1, false)
			e.ended(5, 4)
			e.rest.SetEmojis(discordtest.GuildID, []discord.Emoji{
				{ID: snowflake.New(e.clk.Now().Add(-c.age)), Name: "cat", Creator: &discord.User{ID: c.by}},
			})
			e.step()
			e.checkResult(name, "cat(Name in use.) dog fox owl")
		})
	}
}

// crashAt panics at the nth call of method.
func crashAt(method string, nth int) func(int, string) error {
	n := 0
	return func(_ int, m string) error {
		if m == method {
			n++
			if n == nth {
				panic(errCrash) //nolint:forbidigo // the crash
			}
		}
		return nil
	}
}

func crashes(t *testing.T, f func()) {
	t.Helper()
	defer func() {
		if r := recover(); r != errCrash { //nolint:errorlint // the panic's own value
			t.Errorf("recovered %v", r)
		}
	}()
	f()
}

// TestVoteEndCrash: a crash before or after any call of the end, from the count to the poll's delete, is made good
// by the next run: each winner is added once and the poll is deleted once.
func TestVoteEndCrash(t *testing.T) {
	t.Parallel()
	calls := []struct {
		method string
		nth    int
	}{
		{discordtest.MethodGetMessage, 1},
		{discordtest.MethodGetEmojis, 1},
		{discordtest.MethodCreateEmoji, 1},
		{discordtest.MethodGetEmojis, 2},
		{discordtest.MethodCreateEmoji, 2},
		{discordtest.MethodDeleteMessage, 1},
	}
	for _, c := range calls {
		for _, made := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s %d made %v", c.method, c.nth, made), func(t *testing.T) {
				t.Parallel()
				e := newEndEnv(t, 2, true)
				e.ended(5, 4, 3)
				if made {
					e.api.set(nil, crashAt(c.method, c.nth))
				} else {
					e.api.set(crashAt(c.method, c.nth), nil)
				}
				crashes(t, func() { e.step() })
				next := e.restart()
				if wait := next.step(); wait != identityWait {
					t.Errorf("waits %v before READY", wait)
				}
				next.self.ready.Store(true)
				for range 2 {
					next.step()
					next.checkResult("restarted", "cat+ dog+ fox owl")
					if got := next.server(); !slices.Equal(got, []string{"cat", "dog"}) {
						t.Errorf("server %v", got)
					}
					if v := next.last(); len(next.polls()) != 0 || !v.PollDeleted || v.URL != "" || v.Adding {
						t.Errorf("vote %+v", v)
					}
				}
				want := 1
				if c.method == discordtest.MethodDeleteMessage && made {
					want = 2 // the second finds it gone
				}
				if n := count(next.methods(), discordtest.MethodDeleteMessage); n > want {
					t.Errorf("%d deletes", n)
				}
				if n := len(e.posts.all()) + len(next.posts.all()); n != 2 {
					t.Errorf("%d mod-log lines", n)
				}
			})
		}
	}
}

// TestVoteNotRecorded: an emoji added whose record failed is found on the next try.
func TestVoteNotRecorded(t *testing.T) {
	t.Parallel()
	e := newEndEnv(t, 1, true)
	e.ended(5, 4)
	exec := func(sql string) {
		t.Helper()
		if _, err := e.pool.Exec(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	exec(`ALTER TABLE emoji_suggestions ADD CONSTRAINT broken CHECK (NOT added)`)
	if wait := e.step(); wait != countEvery || len(e.polls()) != 1 || !e.last().Adding {
		t.Errorf("waits %v, %d polls, vote %+v", wait, len(e.polls()), e.last())
	}
	exec(`ALTER TABLE emoji_suggestions DROP CONSTRAINT broken`)
	e.step()
	e.checkResult("recorded", "cat+ dog fox owl")
	if len(e.server()) != 1 || len(e.polls()) != 0 {
		t.Errorf("server %v, %d polls", e.server(), len(e.polls()))
	}
}

// TestVoteEndError: a vote whose end fails for good doesn't end the job, is tried ever less often, and shows in
// health.
func TestVoteEndError(t *testing.T) {
	t.Parallel()
	e := newEndEnv(t, 1, true)
	e.ended(5)
	if _, err := e.pool.Exec(t.Context(), `DELETE FROM emoji_suggestions WHERE id = $1`, e.ids[3]); err != nil { // the poll has one more
		t.Fatal(err)
	}
	if wait := e.step(); wait != countEvery {
		t.Errorf("waits %v", wait)
	}
	e.clk.Advance(30 * time.Hour)
	if wait := e.step(); wait != maxPace {
		t.Errorf("waits %v a day later", wait)
	}
	e.checkHealth("stuck", msgHealthVoteNotCounted())
}

// TestVoteDeletesPoll: the poll goes once the count is stored and the adds are settled, whatever staff still have
// to decide, and the page works without it.
func TestVoteDeletesPoll(t *testing.T) {
	t.Parallel()
	e := newEndEnv(t, 1, true)
	e.rest.SetPollVotes(e.polls()[0].ID, false, 5, 5)
	e.clk.Advance(3 * 24 * time.Hour)
	e.step()
	if len(e.polls()) != 1 {
		t.Fatal("deleted before the final count")
	}
	e.atNow()
	e.rest.SetPollVotes(e.polls()[0].ID, true, 5, 5)
	e.step()
	e.checkResult("tied", "cat(Tied.) dog(Tied.) fox owl")
	if v := e.last(); len(e.polls()) != 0 || !v.PollDeleted || v.URL != "" || v.Candidates[0].Votes != 5 {
		t.Fatalf("vote %+v, %d polls", v, len(e.polls()))
	}
	for range 2 { // a restart and further looks read nothing of it as a vote that is gone
		e = e.restart()
		e.self.ready.Store(true)
		e.step()
		if got := e.page(); got.Last == nil || got.Vote != nil || len(got.Items) != 0 {
			t.Errorf("page %+v", got)
		}
	}
	if n := count(e.methods(), discordtest.MethodDeleteMessage); n != 1 {
		t.Errorf("%d deletes", n)
	}
	c := e.last().Candidates[0]
	if rec := e.get(fmt.Sprintf("/suggestions/%d/image/%s", c.ID, c.Hash), CapAdd); rec.Code != http.StatusOK {
		t.Errorf("image %d", rec.Code)
	}
	decode[Added](t, e.post(PathSuggestionAdd, c.ID, AddWinner{}), http.StatusOK)
	e.checkResult("staff's add", "cat+ dog(Tied.) fox owl")
}

// TestVoteStopDeletesPoll: Stop leads to the same as the end by time.
func TestVoteStopDeletesPoll(t *testing.T) {
	t.Parallel()
	e := newEndEnv(t, 1, true)
	e.atNow()
	id := e.page().Vote.ID
	e.post(PathVoteStop, id, struct{}{})
	e.step()
	if len(e.polls()) != 1 || len(e.server()) != 0 {
		t.Error("went on without the final count")
	}
	e.rest.SetPollVotes(e.polls()[0].ID, true, 1)
	e.step()
	e.checkResult("stopped", "cat+ dog fox owl")
	if len(e.polls()) != 0 {
		t.Error("the poll is there")
	}
}

// TestVotePollNotDeleted: a delete that fails is tried again and shows in health; a poll or channel that is gone is
// done; a poll that was never counted isn't deleted.
func TestVotePollNotDeleted(t *testing.T) {
	t.Parallel()
	for name, err := range map[string]error{
		"down": errDown(), "limited": tooMany("5", ""), "no access": discordtest.RESTError(http.StatusForbidden, rest.JSONErrorCodeMissingAccess),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEndEnv(t, 0, true)
			e.ended(5)
			e.api.set(failing(discordtest.MethodDeleteMessage, err), nil)
			if wait := e.step(); wait != countEvery {
				t.Errorf("waits %v", wait)
			}
			e.checkHealth("at first")
			if v := e.last(); v.PollDeleted || v.URL == "" {
				t.Errorf("vote %+v", v)
			}
			e.clk.Advance(20 * time.Hour)
			if wait := e.step(); wait != maxPace {
				t.Errorf("waits %v", wait)
			}
			e.checkHealth("stuck", msgHealthPollNotDeleted())
			e.api.set(nil, nil)
			e.step()
			e.checkHealth("after it")
			if len(e.polls()) != 0 || !e.last().PollDeleted {
				t.Error("the poll is there")
			}
		})
	}
	for name, err := range map[string]error{"message": discordtest.ErrUnknownMessage, "channel": discordtest.ErrUnknownChannel} {
		t.Run(name+" gone", func(t *testing.T) {
			t.Parallel()
			e := newEndEnv(t, 0, true)
			e.ended(5)
			e.api.set(failing(discordtest.MethodDeleteMessage, err), nil)
			if wait := e.step(); wait != tidyEvery || !e.last().PollDeleted {
				t.Errorf("waits %v, vote %+v", wait, e.last())
			}
		})
	}
	t.Run("never counted", func(t *testing.T) {
		t.Parallel()
		e := newEndEnv(t, 1, true)
		e.ended(5)
		e.api.set(failing(discordtest.MethodGetMessage, errDown()), nil)
		for range 40 {
			e.clk.Advance(e.step())
		}
		e.checkHealth("away", msgHealthVoteNotCounted())
		if len(e.polls()) != 1 || len(e.server()) != 0 || count(e.methods(), discordtest.MethodDeleteMessage) != 0 {
			t.Errorf("server %v, %d polls", e.server(), len(e.polls()))
		}
	})
}

// TestVotePollDeletedByStaff: a poll deleted before its count is stored ends the vote with nothing added; after
// that the result stays and the winners are added all the same, whoever read the count.
func TestVotePollDeletedByStaff(t *testing.T) {
	t.Parallel()
	t.Run("before the count", func(t *testing.T) {
		t.Parallel()
		e := newEndEnv(t, 1, true)
		e.ended(5)
		e.rest.RemoveMessage(e.polls()[0].ID)
		e.step()
		if got := e.page(); got.Last != nil || got.Vote != nil || len(got.Items) != 4 || len(e.server()) != 0 {
			t.Errorf("page %+v, server %v", got, e.server())
		}
	})
	for name, gone := range map[string]func(*voteEnv){
		"deleted":     func(e *voteEnv) { e.rest.RemoveMessage(e.polls()[0].ID) },
		"not visible": func(e *voteEnv) { e.api.set(failing(discordtest.MethodGetMessage, errDown()), nil) },
	} {
		for _, retry := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s after the count, adds tried before %v", name, retry), func(t *testing.T) {
				t.Parallel()
				e := newEndEnv(t, 1, true)
				e.ended(5, 4)
				if retry {
					e.api.set(failing(discordtest.MethodCreateEmoji, errDown()), nil)
					e.step()
					e.api.set(nil, nil)
				} else {
					e.page()
				}
				gone(e)
				e.clk.Advance(addAgain)
				e.step()
				e.checkResult("in the end", "cat+ dog fox owl")
				if v := e.last(); v.URL != "" || !v.PollDeleted || len(e.waiting()) != 0 {
					t.Errorf("vote %+v", v)
				}
			})
		}
	}
	// Two who look at once: one stores the result, the poll goes, the other finds it gone.
	t.Run("between two looks", func(t *testing.T) {
		t.Parallel()
		e := newEndEnv(t, 0, false)
		stale, _, err := e.m.suggestions.unfinished(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		e.ended(5)
		e.step()
		e.rest.RemoveMessage(e.polls()[0].ID)
		if _, err := e.m.look(t.Context(), &stale); err != nil {
			t.Error(err)
		}
		e.rest.Fail(discordtest.MethodExpirePoll, discordtest.ErrUnknownMessage)
		if ref, err := e.m.expire(t.Context(), &stale); err != nil || ref.Kind != 0 {
			t.Errorf("stop %+v, %v", ref, err)
		}
		e.checkResult("kept", "cat dog fox owl")
		if len(e.waiting()) != 0 {
			t.Errorf("waiting %v", e.waiting())
		}
	})
}

// TestVoteWinnerGone: a winner whose member had their data deleted before it was added gives its place to nobody.
func TestVoteWinnerGone(t *testing.T) {
	t.Parallel()
	e := newEndEnv(t, 1, false)
	e.ended(5, 4)
	e.page()
	if err := DeleteMember(t.Context(), e.pool, member(1)); err != nil {
		t.Fatal(err)
	}
	e.step()
	e.checkResult("without cat", "dog fox owl")
}

// TestVoteEndJob: the module's job ends a vote, woken by Stop.
func TestVoteEndJob(t *testing.T) {
	t.Parallel()
	e := newEndEnv(t, 1, true)
	id := e.page().Vote.ID
	jobs := e.m.Jobs()
	i := slices.IndexFunc(jobs, func(j core.Job) bool { return j.Name == "votes" })
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- jobs[i].Run(ctx) }()
	e.atNow()
	e.rest.SetPollVotes(e.polls()[0].ID, true, 3)
	if rec := e.post(PathVoteStop, id, struct{}{}); rec.Code != http.StatusOK {
		t.Fatal(rec.Body)
	}
	for deadline := time.Now().Add(time.Minute); len(e.polls()) != 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the vote isn't ended")
		}
	}
	cancel()
	if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	if got := e.server(); !slices.Equal(got, []string{"cat"}) {
		t.Errorf("server %v", got)
	}
}

// TestVoteEndWire: the page has what a running vote will do.
func TestVoteEndWire(t *testing.T) {
	t.Parallel()
	e := newEndEnv(t, 3, true)
	b, err := json.Marshal(e.page().Vote)
	if err != nil || !strings.Contains(string(b), `"winners":3,"adding":false,"deletePoll":true,"pollDeleted":false`) {
		t.Errorf("%s, %v", b, err)
	}
	errorOf(t, e.post(PathSuggestionAdd, e.ids[0], AddWinner{}), http.StatusNotFound, webapi.CodeNotFound)
}
