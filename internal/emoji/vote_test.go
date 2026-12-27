package emoji

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/emoji/internal/queries"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/testdb"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// voteRest is the REST fake with something going wrong around a call: before runs ahead of each, and one it
// fails isn't made; after runs once it is made, and fails or replaces its answer. n counts from 1.
type voteRest struct {
	*discordtest.Rest
	mu     sync.Mutex
	n      int
	before func(n int, method string) error
	after  func(n int, method string) error
}

func (r *voteRest) around(method string, call func() error) error {
	r.mu.Lock()
	r.n++
	n, before, after := r.n, r.before, r.after
	r.mu.Unlock()
	if before != nil {
		if err := before(n, method); err != nil {
			return err
		}
	}
	if err := call(); err != nil {
		return err
	}
	if after != nil {
		return after(n, method)
	}
	return nil
}

func (r *voteRest) set(before, after func(int, string) error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.n, r.before, r.after = 0, before, after
}

func (r *voteRest) CreateApplicationEmoji(app snowflake.ID, ec discord.EmojiCreate, opts ...rest.RequestOpt) (e *discord.Emoji, err error) {
	err = r.around(discordtest.MethodCreateApplicationEmoji, func() (err error) {
		e, err = r.Rest.CreateApplicationEmoji(app, ec, opts...)
		return err
	})
	return e, err
}

func (r *voteRest) CreateMessage(ch snowflake.ID, mc discord.MessageCreate, opts ...rest.RequestOpt) (m *discord.Message, err error) {
	err = r.around(discordtest.MethodCreateMessage, func() (err error) {
		m, err = r.Rest.CreateMessage(ch, mc, opts...)
		return err
	})
	return m, err
}

func (r *voteRest) DeleteApplicationEmoji(app, id snowflake.ID, opts ...rest.RequestOpt) error {
	return r.around(discordtest.MethodDeleteApplicationEmoji, func() error { return r.Rest.DeleteApplicationEmoji(app, id, opts...) })
}

func (r *voteRest) ExpirePoll(ch, id snowflake.ID, opts ...rest.RequestOpt) (m *discord.Message, err error) {
	err = r.around(discordtest.MethodExpirePoll, func() (err error) {
		m, err = r.Rest.ExpirePoll(ch, id, opts...)
		return err
	})
	return m, err
}

func (r *voteRest) CreateEmoji(guild snowflake.ID, ec discord.EmojiCreate, opts ...rest.RequestOpt) (e *discord.Emoji, err error) {
	err = r.around(discordtest.MethodCreateEmoji, func() (err error) {
		e, err = r.Rest.CreateEmoji(guild, ec, opts...)
		return err
	})
	return e, err
}

func (r *voteRest) GetMessage(ch, id snowflake.ID, opts ...rest.RequestOpt) (m *discord.Message, err error) {
	err = r.around(discordtest.MethodGetMessage, func() (err error) {
		m, err = r.Rest.GetMessage(ch, id, opts...)
		return err
	})
	return m, err
}

func (r *voteRest) DeleteMessage(ch, id snowflake.ID, opts ...rest.RequestOpt) error {
	return r.around(discordtest.MethodDeleteMessage, func() error { return r.Rest.DeleteMessage(ch, id, opts...) })
}

func (r *voteRest) GetEmojis(guild snowflake.ID, opts ...rest.RequestOpt) (l []discord.Emoji, err error) {
	err = r.around(discordtest.MethodGetEmojis, func() (err error) {
		l, err = r.Rest.GetEmojis(guild, opts...)
		return err
	})
	return l, err
}

func (r *voteRest) GetMessages(ch, around, before, after snowflake.ID, limit int, opts ...rest.RequestOpt) (l []discord.Message, err error) {
	err = r.around(discordtest.MethodGetMessages, func() (err error) {
		l, err = r.Rest.GetMessages(ch, around, before, after, limit, opts...)
		return err
	})
	return l, err
}

// voteEnv is suggestEnv with cat (member 1) and dog (member 2) waiting, and no host: the job runs when a
// test calls tidy.
type voteEnv struct {
	*suggestEnv
	api  *voteRest
	ids  []int64
	self *lateSelf // after restart
}

func newVoteEnv(t *testing.T, o envOpts) *voteEnv {
	t.Helper()
	e := &voteEnv{}
	o.rest = func(r *discordtest.Rest) emojiREST { e.api = &voteRest{Rest: r}; return e.api }
	e.suggestEnv = newJoblessEnv(t, o)
	e.atNow()
	e.mustStore(member(1), "cat", 100)
	e.mustStore(member(2), "dog", 101)
	e.ids = e.waitingIDs()
	return e
}

func newJoblessEnv(t *testing.T, o envOpts) *suggestEnv {
	t.Helper()
	clk := newClock()
	if o.pool == nil {
		o.pool = testdb.Pool(t)
	}
	o.now = clk.Now
	e := &suggestEnv{cmdEnv: &cmdEnv{env: newEnv(t, o)}, clk: clk, pool: o.pool}
	e.set.Change(func(s *Settings) { s.VoteChannel = chanA })
	return e
}

// lateSelf is the bot's identity before and after READY.
type lateSelf struct{ ready atomic.Bool }

func (s *lateSelf) ID() snowflake.ID {
	if s.ready.Load() {
		return discordtest.SelfID
	}
	return 0
}

// restart is the bot started again, before READY: a new module on the same Discord, database and clock.
func (e *voteEnv) restart() *voteEnv {
	e.t.Helper()
	next := &voteEnv{ids: e.ids, self: &lateSelf{}}
	next.suggestEnv = newJoblessEnv(e.t, envOpts{pool: e.pool, self: next.self, rest: func(*discordtest.Rest) emojiREST {
		next.api = &voteRest{Rest: e.rest}
		return next.api
	}})
	next.rest = e.rest
	next.clk.Advance(e.clk.Now().Sub(next.clk.Now()))
	return next
}

// atNow makes the next message's ID one of the clock's time.
func (e *voteEnv) atNow() { e.rest.SetNextMessageID(snowflake.New(e.clk.Now())) }

func (e *suggestEnv) waitingIDs() []int64 {
	e.t.Helper()
	list, err := e.m.suggestions.list(e.t.Context())
	if err != nil {
		e.t.Fatal(err)
	}
	out := make([]int64, len(list))
	for i := range list {
		out[i] = list[i].id
	}
	return out
}

// auditHeader has the audit summary of a post in its recorded answer.
const auditHeader = "Test-Audit"

// post serves POST of the route path, id in its place.
func (e *voteEnv) post(path string, id int64, body any) *httptest.ResponseRecorder {
	e.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		e.t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(e.t.Context(), http.MethodPost, "/api/m/emoji/x", strings.NewReader(string(raw)))
	r.Header.Set("Content-Type", "application/json")
	r.SetPathValue("id", fmt.Sprint(id))
	ctx, summary := webapi.WithAuditSlot(webapi.WithViewer(r.Context(), webapi.Viewer{UserID: actorID, Name: "someone", Caps: []core.CapID{CapAdd}}))
	r = r.WithContext(ctx)
	rec := httptest.NewRecorder()
	defer func() { rec.Header().Set(auditHeader, summary()) }()
	if err := e.endpoint(http.MethodPost, path).Serve(rec, r); err != nil {
		var we *webapi.Error
		if !errors.As(err, &we) {
			e.t.Errorf("POST %s: %v", path, err)
			we = &webapi.Error{Status: http.StatusInternalServerError}
		}
		webapi.WriteError(rec, i18ntest.Catalog(e.t).Printer(), we, "")
	}
	return rec
}

func (e *voteEnv) start(ids ...int64) *httptest.ResponseRecorder {
	return e.post(PathVotes, 0, StartVote{IDs: ids, Days: DefaultVoteDays})
}

// started is a vote on cat and dog that runs.
func (e *voteEnv) started() Vote {
	e.t.Helper()
	return decode[Vote](e.t, e.start(e.ids...), http.StatusOK)
}

// page is GET /suggestions once a look at the poll is due.
func (e *voteEnv) page() Suggestions {
	e.t.Helper()
	e.clk.Advance(lookEvery)
	return decode[Suggestions](e.t, e.get(PathSuggestions, CapAdd), http.StatusOK)
}

// polls are the poll messages in the vote channel, oldest first.
func (e *voteEnv) polls() []discord.Message {
	e.t.Helper()
	list, err := e.rest.GetMessages(chanA, 0, 0, 1, 100)
	if err != nil {
		e.t.Fatal(err)
	}
	list = slices.DeleteFunc(list, func(m discord.Message) bool { return m.Poll == nil })
	slices.Reverse(list)
	return list
}

// images are the names of the emoji in the bot's application.
func (e *voteEnv) images() []string {
	list := e.rest.Emojis(discordtest.SelfID)
	out := make([]string, len(list))
	for i, em := range list {
		out[i] = em.Name
	}
	return out
}

// woken runs the job if it was woken.
func (e *voteEnv) woken() {
	e.t.Helper()
	select {
	case <-e.m.tidied:
		if err := e.m.tidy(e.t.Context()); err != nil {
			e.t.Error(err)
		}
	default:
	}
}

// checkClean fails unless nothing of a vote is left once the job ran, if it was woken: no poll, no image, and
// cat and dog wait.
func (e *voteEnv) checkClean(what string) {
	e.t.Helper()
	e.woken()
	if got := e.waiting(); len(e.polls()) != 0 || len(e.images()) != 0 || len(got) != 2 {
		e.t.Errorf("%s: %d polls, images %v, waiting %v", what, len(e.polls()), e.images(), got)
	}
}

// checkRuns fails unless the vote runs, with one poll and its two images.
func (e *voteEnv) checkRuns(what string) {
	e.t.Helper()
	v, ok, err := e.m.suggestions.unfinished(e.t.Context())
	if err != nil {
		e.t.Fatal(err)
	}
	polls := e.polls()
	if !ok || len(polls) != 1 || v.message != polls[0].ID || len(v.candidates) != 2 || len(e.images()) != 2 || len(e.waiting()) != 0 {
		e.t.Errorf("%s: vote %+v (%v), %d polls, images %v, waiting %v", what, v, ok, len(polls), e.images(), e.waiting())
	}
}

func refusal(t *testing.T, rec *httptest.ResponseRecorder, want core.Msg) {
	t.Helper()
	if body := errorOf(t, rec, http.StatusConflict, CodeRefused); body.Message != want.English() {
		t.Errorf("message %q, want %q", body.Message, want.English())
	}
}

// TestVote: a vote from its start to its result and an emoji added: the poll, its images as emoji of the
// application, and a count that isn't final yet never stored as one.
func TestVote(t *testing.T) {
	t.Parallel()
	e := newVoteEnv(t, envOpts{})
	began := e.clk.Now()
	v := e.started()
	e.checkRuns("started")
	poll := e.polls()[0]
	if v.State != VoteRunning || v.URL != discord.MessageURL(discordtest.GuildID, chanA, poll.ID) || !v.EndsAt.Equal(began.Add(3*24*time.Hour)) {
		t.Errorf("vote %+v", v)
	}
	sent := e.rest.Created()[0].Message
	if p := sent.Poll; *p.Question.Text != msgVoteQuestion().English() || p.Duration != 72 || !p.AllowMultiselect || len(p.Answers) != 2 ||
		*p.Answers[0].Text != "cat" || !sent.EnforceNonce || sent.AllowedMentions == nil || sent.Content != "" {
		t.Errorf("sent %+v", sent)
	}
	if a := poll.Poll.Answers[1]; *a.PollMedia.Text != "dog" || *a.PollMedia.Emoji.ID != e.rest.Emojis(discordtest.SelfID)[1].ID {
		t.Errorf("answer %+v", a)
	}

	e.rest.SetPollVotes(poll.ID, false, 2, 5)
	if got := e.page(); got.Vote == nil || got.Vote.State != VoteRunning || got.Vote.Candidates[1].Votes != 0 || got.Last != nil || len(got.Items) != 0 || got.People[member(1)].Name == "" {
		t.Errorf("running %+v", got)
	}
	e.clk.Advance(3 * 24 * time.Hour)
	if got := e.page(); got.Vote == nil || got.Vote.State != VoteCounting || got.Last != nil {
		t.Errorf("counting %+v", got)
	}
	errorOf(t, e.post(PathSuggestionAdd, e.ids[1], AddWinner{}), http.StatusNotFound, webapi.CodeNotFound)
	e.rest.SetPollVotes(poll.ID, true, 0, 5)
	got := e.page()
	if got.Vote != nil || got.Last == nil || got.Last.State != VoteOver || !got.Last.EndsAt.Equal(v.EndsAt) {
		t.Fatalf("over %+v", got)
	}
	if c := got.Last.Candidates; c[0].Name != "dog" || c[0].Votes != 5 || c[1].Votes != 0 || c[1].UserID != member(1) {
		t.Errorf("result %+v", c)
	}

	// The emoji of the result goes to the server with the stored image, once.
	added := decode[Added](t, e.post(PathSuggestionAdd, e.ids[1], AddWinner{Name: " doggo "}), http.StatusOK)
	if c := e.rest.EmojiCreates(); added.Emoji.Name != "doggo" || len(c) != 1 || len(c[0].Image.Data) == 0 || len(e.http.urls()) != 0 {
		t.Errorf("added %+v, creates %d, downloads %v", added, len(e.rest.EmojiCreates()), e.http.urls())
	}
	refusal(t, e.post(PathSuggestionAdd, e.ids[1], AddWinner{}), msgVoteAdded())
	if c := e.page().Last.Candidates; !c[0].Added || c[1].Added {
		t.Errorf("after the add %+v", c)
	}
	if err := e.m.tidy(t.Context()); err != nil || len(e.images()) != 2 {
		t.Errorf("tidied: %v, images %v; a poll shows them after its end", err, e.images())
	}
}

// TestVoteRequest: what POST /votes takes.
func TestVoteRequest(t *testing.T) {
	t.Parallel()
	e := newVoteEnv(t, envOpts{})
	many := make([]int64, MaxCandidates+1)
	for i := range many {
		many[i] = int64(i + 1)
	}
	for _, b := range []StartVote{
		{Days: 3},
		{IDs: many, Days: 3},
		{IDs: []int64{1, 1}, Days: 3},
		{IDs: e.ids, Days: 2},
		{IDs: e.ids},
		{IDs: e.ids, Days: 3, Winners: 3},
		{IDs: e.ids, Days: 3, Winners: -1},
	} {
		errorOf(t, e.post(PathVotes, 0, b), http.StatusBadRequest, webapi.CodeBadRequest)
	}
	e.checkClean("bad requests")
	if v := decode[Vote](t, e.post(PathVotes, 0, StartVote{IDs: e.ids, Days: 7}), http.StatusOK); !v.EndsAt.Equal(e.clk.Now().Add(7 * 24 * time.Hour)) {
		t.Errorf("7 days %+v", v)
	}
}

// TestVoteRefused: what stops a start, before anything is on Discord or by its refusal, leaves nothing.
func TestVoteRefused(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		set  func(*voteEnv)
		want core.Msg
	}{
		{"no channel", func(e *voteEnv) { e.set.Change(func(s *Settings) { s.VoteChannel = 0 }) }, msgVoteNoChannel()},
		{"no Create Polls, known", func(e *voteEnv) { e.cacheChannel(discord.PermissionSendPolls) }, core.MsgMissingPermission("Create Polls")},
		{"no Read Message History, known", func(e *voteEnv) { e.cacheChannel(discord.PermissionReadMessageHistory) }, core.MsgMissingPermission("Read Message History")},
		{"a permission only Discord refuses", func(e *voteEnv) {
			e.rest.Fail(discordtest.MethodCreateMessage, discordtest.RESTError(http.StatusForbidden, rest.JSONErrorCodeLackPermissionsToPerformAction))
		}, msgVoteNoAccess()},
		{"no access", func(e *voteEnv) {
			e.rest.Fail(discordtest.MethodCreateMessage, discordtest.RESTError(http.StatusForbidden, rest.JSONErrorCodeMissingAccess))
		}, msgVoteNoAccess()},
		{"the channel is gone", func(e *voteEnv) { e.rest.Fail(discordtest.MethodCreateMessage, discordtest.ErrUnknownChannel) }, msgVoteChannelGone()},
		{"the poll is refused", func(e *voteEnv) { e.rest.Fail(discordtest.MethodCreateMessage, discordtest.ErrInvalidForm) }, msgVoteRefused()},
		{"an image is refused", func(e *voteEnv) { e.rest.Fail(discordtest.MethodCreateApplicationEmoji, discordtest.ErrInvalidForm) }, msgLine("cat", msgImageRefused())},
		{"rate limited", func(e *voteEnv) { e.rest.Fail(discordtest.MethodCreateApplicationEmoji, tooMany("60", "")) }, msgRateLimited()},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newVoteEnv(t, envOpts{})
			c.set(e)
			refusal(t, e.start(e.ids...), c.want)
			e.checkClean(c.name)
		})
	}
	t.Run("a picked one is gone", func(t *testing.T) {
		t.Parallel()
		e := newVoteEnv(t, envOpts{})
		refusal(t, e.start(e.ids[0], 999), msgVoteChanged())
		e.checkClean("gone")
	})
	t.Run("another runs", func(t *testing.T) {
		t.Parallel()
		e := newVoteEnv(t, envOpts{})
		e.started()
		e.mustStore(member(1), "fox", 102) // whose cat is in the vote
		refusal(t, e.start(e.waitingIDs()...), msgVoteRunning())
		if n := len(e.polls()); n != 1 || len(e.waiting()) != 1 {
			t.Errorf("%d polls, waiting %v", n, e.waiting())
		}
	})
}

// cacheChannel puts the vote channel into the cache, where the bot has all of a vote's permissions but without.
func (e *voteEnv) cacheChannel(without discord.Permissions) {
	e.t.Helper()
	all := discord.PermissionViewChannel | discord.PermissionSendMessages | discord.PermissionReadMessageHistory | discord.PermissionSendPolls
	e.caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: discordtest.GuildID, OwnerID: otherBot}})
	e.caches.AddRole(discord.Role{ID: discordtest.GuildID, GuildID: discordtest.GuildID, Permissions: all.Remove(without)})
	e.caches.AddMember(discord.Member{User: discord.User{ID: discordtest.SelfID}, GuildID: discordtest.GuildID})
	var ch discord.GuildTextChannel
	if err := json.Unmarshal(fmt.Appendf(nil, `{"id":"%d","type":0,"guild_id":"%d","name":"votes"}`, chanA, discordtest.GuildID), &ch); err != nil {
		e.t.Fatal(err)
	}
	e.caches.AddChannel(ch)
}

// The calls of a start on two emoji: two images and the poll.
const startCalls = 3

// errPollExpired is Discord's answer to ending a poll that ended.
func errPollExpired() error {
	return discordtest.RESTError(http.StatusBadRequest, rest.JSONErrorCodePollExpired)
}

// errDown is Discord failing without telling whether the call took effect.
func errDown() error { return discordtest.RESTError(http.StatusBadGateway, 0) }

// TestVoteFails: a start that fails at any call, made or not, clearly or not, leaves nothing, or a vote
// that runs with its one poll.
func TestVoteFails(t *testing.T) {
	t.Parallel()
	at := func(from, to int, err error) func(int, string) error {
		return func(n int, _ string) error {
			if n >= from && n <= to {
				return err
			}
			return nil
		}
	}
	for n := 1; n <= startCalls; n++ {
		for _, c := range []struct {
			name          string
			before, after func(int, string) error
			// runs: the poll is there after all.
			runs bool
		}{
			{"refused", at(n, n, discordtest.RESTError(http.StatusForbidden, 0)), nil, false},
			{"not made, unclear", at(n, n, errDown()), nil, n == startCalls}, // sent again
			{"not made, unclear twice", at(n, n+1, errDown()), nil, false},
			{"made, unclear", nil, at(n, n, errDown()), n == startCalls},
			{"made, unclear twice", nil, at(n, n+1, errDown()), n == startCalls},
			{"made, timed out twice", nil, at(n, n+1, context.DeadlineExceeded), n == startCalls},
		} {
			t.Run(fmt.Sprintf("call %d %s", n, c.name), func(t *testing.T) {
				t.Parallel()
				e := newVoteEnv(t, envOpts{})
				e.api.set(c.before, c.after)
				rec := e.start(e.ids...)
				e.api.set(nil, nil)
				if (rec.Code == http.StatusOK) != c.runs {
					t.Errorf("status %d: %s", rec.Code, rec.Body)
				}
				if c.runs {
					e.checkRuns(c.name)
					return
				}
				e.checkClean(c.name)
				e.clk.Advance(time.Second)
				e.started()
				if len(e.polls()) != 1 {
					t.Errorf("the next start: %d polls", len(e.polls()))
				}
			})
		}
	}
}

// TestVoteUnsettled: when Discord is down for the clean-up too, the vote shows as starting, nothing can be
// started or stopped twice, and the job settles it.
func TestVoteUnsettled(t *testing.T) {
	t.Parallel()
	for _, made := range []bool{true, false} {
		t.Run(fmt.Sprint(made), func(t *testing.T) {
			t.Parallel()
			e := newVoteEnv(t, envOpts{})
			down := func(n int, _ string) error {
				if n >= startCalls {
					return errDown()
				}
				return nil
			}
			if made {
				e.api.set(nil, down)
			} else {
				e.api.set(down, nil)
			}
			errorOf(t, e.start(e.ids...), http.StatusServiceUnavailable, webapi.CodeDiscordUnavailable)
			got := e.page()
			if got.Vote == nil || got.Vote.State != VoteStarting || got.Vote.URL != "" {
				t.Fatalf("page %+v", got.Vote)
			}
			errorOf(t, e.post(PathVoteStop, got.Vote.ID, struct{}{}), http.StatusServiceUnavailable, CodeBusy)
			if err := e.m.tidy(t.Context()); err == nil {
				t.Error("tidied while Discord is down")
			}
			e.api.set(nil, nil)
			if err := e.m.tidy(t.Context()); err != nil {
				t.Fatal(err)
			}
			if made {
				e.checkRuns("settled")
			} else {
				e.checkClean("settled")
			}
		})
	}
}

// errCrash is what a test's crash panics with.
var errCrash = errors.New("crash")

// TestVoteCrash: a crash before or after any call of a start is settled by the next run's job: the poll that
// is there runs, else everything is as before.
func TestVoteCrash(t *testing.T) {
	t.Parallel()
	for n := 1; n <= startCalls; n++ {
		for _, made := range []bool{false, true} {
			t.Run(fmt.Sprintf("call %d made %v", n, made), func(t *testing.T) {
				t.Parallel()
				e := newVoteEnv(t, envOpts{})
				crash := func(i int, _ string) error {
					if i == n {
						panic(errCrash) //nolint:forbidigo // the crash
					}
					return nil
				}
				if made {
					e.api.set(nil, crash)
				} else {
					e.api.set(crash, nil)
				}
				func() {
					defer func() {
						if r := recover(); r != errCrash { //nolint:errorlint // the panic's own value
							t.Errorf("recovered %v", r)
						}
					}()
					e.start(e.ids...)
				}()
				next := e.restart()
				if got := next.page().Vote; got == nil || got.State != VoteStarting {
					t.Errorf("before the job: %+v", got)
				}
				// The job starts before READY: it comes back once the bot knows its own messages.
				if wait, err := next.m.tidyStep(t.Context()); err != nil || wait != identityWait {
					t.Errorf("before READY: %v, %v", wait, err)
				}
				if got := next.page().Vote; got == nil || got.State != VoteStarting {
					t.Errorf("before READY: %+v", got)
				}
				next.self.ready.Store(true)
				for range 2 { // and once more, which changes nothing
					if wait, err := next.m.tidyStep(t.Context()); err != nil || wait != tidyEvery {
						t.Fatal(wait, err)
					}
					if n == startCalls && made {
						next.checkRuns("settled")
					} else {
						next.checkClean("settled")
					}
				}
			})
		}
	}
}

// TestVoteFindsPoll: the poll of a start cut off is found among the channel's messages, past a page of them
// and another vote's poll, and nobody else's is taken for it.
func TestVoteFindsPoll(t *testing.T) {
	t.Parallel()
	e := newVoteEnv(t, envOpts{})
	e.api.set(nil, func(n int, _ string) error {
		if n == startCalls {
			panic(errCrash) //nolint:forbidigo // the crash
		}
		return nil
	})
	func() {
		defer func() { _ = recover() }()
		e.start(e.ids...)
	}()
	poll := e.polls()[0]
	e.rest.RemoveMessage(poll.ID)
	copied := poll
	copied.ID, copied.Author.ID = snowflake.New(e.clk.Now().Add(-time.Second)), actorID
	e.rest.SetMessage(copied)
	other := poll // of another vote
	image := snowflake.ID(999)
	other.ID = copied.ID + 1
	other.Poll = &discord.Poll{Answers: []discord.PollAnswer{{PollMedia: discord.PollMedia{Emoji: &discord.PartialEmoji{ID: &image}}}}}
	e.rest.SetMessage(other)
	for i := range 2 * pageOf {
		e.rest.SetMessage(discord.Message{ID: other.ID + 1 + snowflake.ID(i), ChannelID: chanA, Author: discord.User{ID: actorID}})
	}
	poll.ID = snowflake.New(e.clk.Now().Add(time.Second))
	ends := e.clk.Now().Add(70 * time.Hour)
	poll.Poll.Expiry = &ends
	e.rest.SetMessage(poll)
	next := e.restart()
	next.self.ready.Store(true)
	if err := next.m.tidy(t.Context()); err != nil {
		t.Fatal(err)
	}
	if v, ok, err := next.m.suggestions.unfinished(t.Context()); err != nil || !ok || v.message != poll.ID || !v.ends.Equal(ends) {
		t.Errorf("found %+v, %v, %v", v, ok, err)
	}
}

// TestVoteChannelGone: a start cut off, whose channel is gone or closed since, is one without a poll.
func TestVoteChannelGone(t *testing.T) {
	t.Parallel()
	for name, err := range map[string]error{
		"gone": discordtest.ErrUnknownChannel, "closed": discordtest.RESTError(http.StatusForbidden, rest.JSONErrorCodeMissingAccess),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newVoteEnv(t, envOpts{})
			e.api.set(func(n int, _ string) error {
				if n >= startCalls && n < startCalls+3 { // the poll twice, and the search for it
					return errDown()
				}
				return nil
			}, nil)
			errorOf(t, e.start(e.ids...), http.StatusServiceUnavailable, webapi.CodeDiscordUnavailable)
			e.rest.Fail(discordtest.MethodGetMessages, err)
			if err := e.m.tidy(t.Context()); err != nil {
				t.Fatal(err)
			}
			if got := e.waiting(); len(got) != 2 || len(e.images()) != 0 {
				t.Errorf("waiting %v, images %v", got, e.images())
			}
		})
	}
}

// together calls f n times at once and counts the statuses.
func together(n int, f func() *httptest.ResponseRecorder) map[int]int {
	var (
		wg  sync.WaitGroup
		mu  sync.Mutex
		got = map[int]int{}
	)
	for range n {
		wg.Go(func() {
			rec := f()
			mu.Lock()
			defer mu.Unlock()
			got[rec.Code]++
		})
	}
	wg.Wait()
	return got
}

// TestVoteTogether: staff who press Start vote, Stop or Add at once do it once.
func TestVoteTogether(t *testing.T) {
	t.Parallel()
	e := newVoteEnv(t, envOpts{})
	if got := together(3, func() *httptest.ResponseRecorder { return e.start(e.ids...) }); got[http.StatusOK] != 1 {
		t.Errorf("starts %v", got)
	}
	e.checkRuns("started")
	v := e.page().Vote
	if got := together(3, func() *httptest.ResponseRecorder { return e.post(PathVoteStop, v.ID, struct{}{}) }); got[http.StatusOK] < 1 || got[http.StatusOK]+got[http.StatusServiceUnavailable] != 3 {
		t.Errorf("stops %v", got)
	}
	if n := count(e.methods(), discordtest.MethodExpirePoll); n != 1 {
		t.Errorf("%d polls ended", n)
	}
	e.rest.SetPollVotes(e.polls()[0].ID, true, 1, 2)
	if got := e.page(); got.Last == nil {
		t.Fatalf("no result: %+v", got)
	}
	if got := together(3, func() *httptest.ResponseRecorder { return e.post(PathSuggestionAdd, e.ids[0], AddWinner{}) }); got[http.StatusOK] != 1 {
		t.Errorf("adds %v", got)
	}
	if n := len(e.rest.EmojiCreates()); n != 1 {
		t.Errorf("%d emoji created", n)
	}
}

func count(list []string, s string) (n int) {
	for _, v := range list {
		if v == s {
			n++
		}
	}
	return n
}

// TestVoteLooks: pages opened at once and again within lookEvery read the poll once, and one that is counted
// is read after countEvery.
func TestVoteLooks(t *testing.T) {
	t.Parallel()
	e := newVoteEnv(t, envOpts{})
	e.started()
	e.clk.Advance(lookEvery)
	look := func() *httptest.ResponseRecorder { return e.get(PathSuggestions, CapAdd) }
	together(4, look)
	if n := count(e.methods(), discordtest.MethodGetMessage); n != 1 {
		t.Errorf("%d reads at once", n)
	}
	e.clk.Advance(lookEvery - time.Second)
	look()
	if n := count(e.methods(), discordtest.MethodGetMessage); n != 1 {
		t.Errorf("%d reads within %v", n, lookEvery)
	}
	e.clk.Advance(time.Second)
	look()
	if n := count(e.methods(), discordtest.MethodGetMessage); n != 2 {
		t.Errorf("%d reads after it", n)
	}
	// While Discord counts, which takes it seconds, it is read more often, unless that fails.
	e.clk.Advance(3 * 24 * time.Hour)
	look()
	e.clk.Advance(countEvery)
	e.rest.Fail(discordtest.MethodGetMessage, errDown())
	look()
	e.clk.Advance(countEvery)
	look()
	if n := count(e.methods(), discordtest.MethodGetMessage); n != 4 {
		t.Errorf("%d reads with the counting", n)
	}
}

// TestVoteStop: what Discord answers to Stop, and a stop too late.
func TestVoteStop(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		err    error
		status int
		// ended: the vote is counted now; gone: its suggestions wait again.
		ended, gone bool
	}{
		{"ended", nil, http.StatusOK, true, false},
		{"had ended", errPollExpired(), http.StatusOK, true, false},
		{"the poll is gone", discordtest.ErrUnknownMessage, http.StatusNotFound, false, true},
		{"the channel is gone", discordtest.ErrUnknownChannel, http.StatusNotFound, false, true},
		{"refused", discordtest.RESTError(http.StatusForbidden, rest.JSONErrorCodeMissingAccess), http.StatusConflict, false, false},
		{"down", errDown(), http.StatusServiceUnavailable, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newVoteEnv(t, envOpts{})
			v := e.started()
			if c.err != nil {
				e.rest.Fail(discordtest.MethodExpirePoll, c.err)
			}
			if rec := e.post(PathVoteStop, v.ID, struct{}{}); rec.Code != c.status {
				t.Errorf("status %d: %s", rec.Code, rec.Body)
			}
			got := e.page()
			switch {
			case c.gone:
				if got.Vote != nil || len(got.Items) != 2 {
					t.Errorf("page %+v", got)
				}
			case got.Vote == nil || (got.Vote.State == VoteCounting) != c.ended:
				t.Errorf("vote %+v", got.Vote)
			}
		})
	}
	t.Run("too late", func(t *testing.T) {
		t.Parallel()
		e := newVoteEnv(t, envOpts{})
		v := e.started()
		e.clk.Advance(3 * 24 * time.Hour)
		for range 2 { // while it is counted, and with its result
			if rec := e.post(PathVoteStop, v.ID, struct{}{}); rec.Code != http.StatusOK {
				t.Errorf("status %d: %s", rec.Code, rec.Body)
			}
			e.rest.SetPollVotes(e.polls()[0].ID, true, 1)
			e.page()
		}
		errorOf(t, e.post(PathVoteStop, v.ID+1, struct{}{}), http.StatusNotFound, webapi.CodeNotFound)
		if n := count(e.methods(), discordtest.MethodExpirePoll); n != 0 {
			t.Errorf("%d polls ended", n)
		}
	})
	for name, fail := range map[string]error{"with its result at once": nil, "had ended, with its result at once": errPollExpired()} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newVoteEnv(t, envOpts{})
			v := e.started()
			e.rest.SetPollVotes(e.polls()[0].ID, true, 1)
			if fail != nil {
				e.rest.Fail(discordtest.MethodExpirePoll, fail)
			}
			e.post(PathVoteStop, v.ID, struct{}{})
			if last, ok, err := e.m.suggestions.last(t.Context()); err != nil || !ok || !last.ends.Equal(e.clk.Now()) || last.candidates[0].votes != 1 {
				t.Errorf("last %+v, %v, %v", last, ok, err)
			}
		})
	}
}

// TestVoteEndedOnDiscord: a poll ended in Discord is counted from then on, and the page after a stop reads
// the poll again at once.
func TestVoteEndedOnDiscord(t *testing.T) {
	t.Parallel()
	e := newVoteEnv(t, envOpts{})
	e.started()
	msg := e.polls()[0]
	p, ended := *msg.Poll, e.clk.Now().Add(time.Second)
	p.Expiry = &ended
	msg.Poll = &p
	e.rest.SetMessage(msg)
	if got := e.page().Vote; got == nil || got.State != VoteCounting || !got.EndsAt.Equal(ended) {
		t.Errorf("vote %+v", got)
	}

	e = newVoteEnv(t, envOpts{})
	v := e.started()
	e.page()
	e.post(PathVoteStop, v.ID, struct{}{})
	e.rest.SetPollVotes(e.polls()[0].ID, true, 1)
	if got := decode[Suggestions](t, e.get(PathSuggestions, CapAdd), http.StatusOK); got.Last == nil {
		t.Errorf("right after the stop %+v", got.Vote)
	}
}

// TestVoteViewerGone: what is done with a vote is done when the request ends in the middle of it.
func TestVoteViewerGone(t *testing.T) {
	t.Parallel()
	// gone is a request that ends once the call n of method was made, whose answer err is.
	gone := func(t *testing.T, e *voteEnv, method string, n int, err error) context.Context {
		t.Helper()
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)
		made := 0
		e.api.set(nil, func(_ int, m string) error {
			if m != method {
				return nil
			}
			made++
			if made != n {
				return nil
			}
			cancel()
			return err
		})
		return ctx
	}
	for name, c := range map[string]struct {
		method string
		n      int
		err    error
	}{
		"first image":  {discordtest.MethodCreateApplicationEmoji, 1, nil},
		"second image": {discordtest.MethodCreateApplicationEmoji, 2, nil},
		"poll":         {discordtest.MethodCreateMessage, 1, nil},
		"poll unclear": {discordtest.MethodCreateMessage, 1, errDown()},
	} {
		t.Run("start, "+name, func(t *testing.T) {
			t.Parallel()
			e := newVoteEnv(t, envOpts{})
			if _, ref, err := e.m.startVote(gone(t, e, c.method, c.n, c.err), e.ids, 24*time.Hour, voteEnd{}); err != nil || ref.Kind != 0 {
				t.Errorf("start %+v, %v", ref, err)
			}
			for _, call := range e.rest.Calls() {
				if call.CtxDone {
					t.Errorf("%s made with a context that ended", call.Method)
				}
			}
			e.checkRuns(name)
		})
	}
	for name, answer := range map[string]error{"stop": nil, "stop of an ended one": errPollExpired()} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newVoteEnv(t, envOpts{})
			v := e.started()
			e.rest.SetPollVotes(e.polls()[0].ID, true, 1)
			if ref, err := e.m.stopVote(gone(t, e, discordtest.MethodExpirePoll, 1, answer), v.ID); err != nil || ref.Kind != 0 {
				t.Errorf("stop %+v, %v", ref, err)
			}
			if _, ok, err := e.m.suggestions.last(t.Context()); err != nil || !ok {
				t.Errorf("no result: %v, %v", ok, err)
			}
		})
	}
	t.Run("add", func(t *testing.T) {
		t.Parallel()
		e := newVoteEnv(t, envOpts{})
		e.over()
		if _, ref, err := e.m.addWinner(gone(t, e, discordtest.MethodCreateEmoji, 1, nil), actor(), e.ids[0], ""); err != nil || ref.Kind != 0 {
			t.Errorf("add %+v, %v", ref, err)
		}
		if w, _, err := e.m.suggestions.winner(t.Context(), e.ids[0]); err != nil || !w.added {
			t.Errorf("not marked: %v", err)
		}
	})
}

// TestVotePollDeleted: without its poll or channel a vote is no more: its suggestions wait again for their
// full time, and its images go.
func TestVotePollDeleted(t *testing.T) {
	t.Parallel()
	for name, remove := range map[string]func(*voteEnv){
		"poll":    func(e *voteEnv) { e.rest.RemoveMessage(e.polls()[0].ID) },
		"channel": func(e *voteEnv) { e.rest.Fail(discordtest.MethodGetMessage, discordtest.ErrUnknownChannel) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newVoteEnv(t, envOpts{})
			e.started()
			remove(e)
			e.clk.Advance(4 * 24 * time.Hour)
			got := e.page()
			if got.Vote != nil || got.Last != nil || len(got.Items) != 2 || !got.Items[0].At.Equal(e.clk.Now()) {
				t.Fatalf("page %+v", got)
			}
			select {
			case <-e.m.tidied:
			default:
				t.Error("the job isn't woken")
			}
			if err := e.m.tidy(t.Context()); err != nil || len(e.images()) != 0 {
				t.Errorf("tidied: %v, images %v", err, e.images())
			}
		})
	}
}

// TestVoteUnreadable: a poll the bot can't read keeps its vote; the page says why, also between two looks.
func TestVoteUnreadable(t *testing.T) {
	t.Parallel()
	for want, err := range map[string]error{
		msgVoteNoAccess().English():       discordtest.RESTError(http.StatusForbidden, rest.JSONErrorCodeMissingAccess),
		msgDiscordUnavailable().English(): errDown(),
		msgRateLimited().English():        tooMany("5", ""),
	} {
		t.Run(want, func(t *testing.T) {
			t.Parallel()
			e := newVoteEnv(t, envOpts{})
			e.started()
			e.rest.Fail(discordtest.MethodGetMessage, err)
			for range 2 {
				got := decode[Suggestions](t, e.get(PathSuggestions, CapAdd), http.StatusOK)
				if got.Vote == nil || got.Vote.Problem != want {
					t.Errorf("vote %+v, want %q", got.Vote, want)
				}
			}
			e.checkRuns("unreadable")
		})
	}
}

// over is a vote on cat and dog with its result.
func (e *voteEnv) over() {
	e.t.Helper()
	e.started()
	e.clk.Advance(3 * 24 * time.Hour)
	e.rest.SetPollVotes(e.polls()[len(e.polls())-1].ID, true, 1, 2)
	if got := e.page(); got.Last == nil {
		e.t.Fatalf("no result: %+v", got)
	}
}

// TestVoteAddRefused: an add's refusals leave the emoji to be added, under another name too.
func TestVoteAddRefused(t *testing.T) {
	t.Parallel()
	e := newVoteEnv(t, envOpts{})
	e.over()
	// Added by staff since the suggestion.
	e.rest.SetEmojis(discordtest.GuildID, []discord.Emoji{{ID: 5000, Name: "Cat", Available: true}})
	refusal(t, e.post(PathSuggestionAdd, e.ids[0], AddWinner{}), msgNameInUse("<:Cat:5000>"))
	refusal(t, e.post(PathSuggestionAdd, e.ids[0], AddWinner{Name: "c t"}), msgNameInvalid())
	decode[Added](t, e.post(PathSuggestionAdd, e.ids[0], AddWinner{Name: "cat2"}), http.StatusOK)

	e.rest.SetEmojis(discordtest.GuildID, emojis("s", 50, false, 5000))
	e.clk.Advance(2 * slotsFresh)
	errorOf(t, e.post(PathSuggestionAdd, e.ids[1], AddWinner{}), http.StatusConflict, CodeRefused)
	if c := e.page().Last.Candidates; c[0].Added || !c[1].Added {
		t.Errorf("result %+v", c)
	}
}

// TestVoteAndSuggestions: during a vote its members can suggest something else, nobody its images again, and
// its suggestions can't be declined; after it the image is free.
func TestVoteAndSuggestions(t *testing.T) {
	t.Parallel()
	e := newVoteEnv(t, envOpts{})
	cat := e.started().Candidates[0]
	for _, c := range []struct {
		user snowflake.ID
		name string
		size int
		want stored
	}{
		{member(1), "fox", 102, storedNew},
		{member(1), "cow", 103, storedReplaced},
		{member(1), "kitten", 100, storedKnown},
		{member(3), "cat", 100, storedKnown},
	} {
		if got, err := e.store(c.user, c.name, c.size); err != nil || got != c.want {
			t.Errorf("%s: %v, %v, want %v", c.name, got, err, c.want)
		}
	}
	declined, _ := e.decline(e.ids[0])
	errorOf(t, declined, http.StatusNotFound, webapi.CodeNotFound)
	if rec := e.get(fmt.Sprintf("/suggestions/%d/image/%s", cat.ID, cat.Hash), CapAdd); rec.Code != http.StatusOK {
		t.Errorf("image %d", rec.Code)
	}
	// With the poll gone member 1 has two waiting; their next one replaces both.
	e.rest.RemoveMessage(e.polls()[0].ID)
	if got := e.page(); len(got.Items) != 3 {
		t.Errorf("waiting %+v", got.Items)
	}
	e.mustStore(member(1), "owl", 104)
	if got, want := e.waiting(), []string{member(2).String() + " dog", member(1).String() + " owl"}; !slices.Equal(got, want) {
		t.Errorf("waiting %v, want %v", got, want)
	}
}

// TestVoteDeleteData: Delete data takes a member's suggestions that wait or whose vote is over; one the
// poll shows stays without them, until the vote is over or gone.
func TestVoteDeleteData(t *testing.T) {
	t.Parallel()
	forget := func(e *voteEnv) {
		e.t.Helper()
		if err := DeleteMember(e.t.Context(), e.pool, member(1)); err != nil {
			e.t.Fatal(err)
		}
	}
	t.Run("running", func(t *testing.T) {
		t.Parallel()
		e := newVoteEnv(t, envOpts{})
		e.started()
		e.mustStore(member(1), "fox", 102)
		forget(e)
		got := e.page()
		if len(got.Items) != 0 || got.Vote.Candidates[0].UserID != 0 || got.Vote.Candidates[1].UserID != member(2) || len(got.People) != 1 {
			t.Errorf("page %+v", got)
		}
		e.rest.RemoveMessage(e.polls()[0].ID)
		if got := e.page(); len(got.Items) != 1 || got.Items[0].Name != "dog" {
			t.Errorf("without the poll %+v", got.Items)
		}
	})
	t.Run("over", func(t *testing.T) {
		t.Parallel()
		e := newVoteEnv(t, envOpts{})
		e.over()
		forget(e)
		if c := e.page().Last.Candidates; len(c) != 1 || c[0].Name != "dog" {
			t.Errorf("result %+v", c)
		}
		if err := e.m.tidy(t.Context()); err != nil || len(e.images()) != 1 {
			t.Errorf("tidied: %v, images %v", err, e.images())
		}
	})
	t.Run("at a start", func(t *testing.T) {
		t.Parallel()
		e := newVoteEnv(t, envOpts{})
		var wg sync.WaitGroup
		wg.Go(func() { e.start(e.ids...) })
		wg.Go(func() { forget(e) })
		wg.Wait()
		var n int
		if err := e.pool.QueryRow(t.Context(), "SELECT count(*) FROM emoji_suggestions WHERE user_id = $1", int64(member(1))).Scan(&n); err != nil || n != 0 {
			t.Errorf("%d of the member's left, %v", n, err)
		}
	})
}

// TestVotesKept: a vote and its images go 30 days after its end; a suggestion in one doesn't go sooner.
func TestVotesKept(t *testing.T) {
	t.Parallel()
	e := newVoteEnv(t, envOpts{})
	e.clk.Advance(keepSuggestions - 24*time.Hour) // the suggestions' last day
	e.atNow()
	e.over()
	ended := e.page().Last.EndsAt
	tidy := func(at time.Time) {
		e.t.Helper()
		e.clk.Advance(at.Sub(e.clk.Now()))
		if err := e.m.tidy(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	tidy(ended.Add(keepSuggestions))
	if got := e.page(); got.Last == nil || len(e.images()) != 2 {
		t.Errorf("kept %+v, images %v", got.Last, e.images())
	}
	tidy(ended.Add(keepSuggestions + time.Minute))
	if got := e.page(); got.Last != nil || len(got.Items) != 0 || len(e.images()) != 0 {
		t.Errorf("after it %+v, images %v", got, e.images())
	}
}

// TestVoteImages: the job deletes the images no vote has by the IDs it stored, one already gone being no error.
// One whose upload had no answer goes by its name, if the bot itself uploaded it, also when it comes late; and
// other emoji of the application stay, whatever they are called.
func TestVoteImages(t *testing.T) {
	t.Parallel()
	e := newVoteEnv(t, envOpts{})
	ctx, store := t.Context(), e.m.suggestions
	byBot, byOther := &discord.User{ID: discordtest.SelfID}, &discord.User{ID: otherBot}
	all := []discord.Emoji{
		{ID: 1, Name: "logo", Creator: byBot},
		{ID: 2, Name: "vote_7_8", Creator: byBot},      // no vote's
		{ID: 3, Name: "vote_1_1", Creator: byOther},    // the name of an upload without an answer
		{ID: 4, Name: "vote_1_2"},                      // nobody's
		{ID: 5, Name: "vote_1_3", Creator: byBot},      // came after all
		{ID: 6, Name: "renamed since", Creator: byBot}, // its ID was stored
	}
	e.rest.SetEmojis(discordtest.SelfID, all)
	for name, id := range map[string]snowflake.ID{"vote_1_1": 0, "vote_1_2": 0, "vote_1_3": 0, "vote_1_4": 0, "vote_1_6": 6, "vote_1_7": 7} {
		if err := store.uploading(ctx, 1, &candidate{id: 999}, name, e.clk.Now()); err != nil {
			t.Fatal(err)
		}
		if id != 0 {
			if err := store.uploaded(ctx, name, id); err != nil {
				t.Fatal(err)
			}
		}
	}
	tidy := func(images, rows int) {
		t.Helper()
		if err := e.m.tidy(ctx); err != nil {
			t.Fatal(err)
		}
		left, err := store.unused(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if got := e.images(); len(got) != images || len(left) != rows {
			t.Errorf("left %v, %+v", got, left)
		}
	}
	tidy(4, 3)
	e.rest.SetEmojis(discordtest.SelfID, append(all[:4:4], discord.Emoji{ID: 8, Name: "vote_1_4", Creator: byBot}))
	tidy(4, 2)
	e.clk.Advance(lateImage)
	tidy(4, 0)
}

// TestVoteTidyWaits: the job leaves a start under way alone.
func TestVoteTidyWaits(t *testing.T) {
	t.Parallel()
	e := newVoteEnv(t, envOpts{})
	var tidied error
	e.api.set(func(n int, _ string) error {
		if n == startCalls {
			ctx, cancel := context.WithTimeout(t.Context(), waits)
			defer cancel()
			tidied = e.m.tidy(ctx)
		}
		return nil
	}, nil)
	e.started()
	if !errors.Is(tidied, context.DeadlineExceeded) {
		t.Errorf("tidied during a start: %v", tidied)
	}
	e.checkRuns("started")
}

// waits is how long a test lets a call wait that has to.
const waits = 300 * time.Millisecond

// TestVoteLock: a start, and suggestions sent back, wait for a suggestion being stored: an image must not get
// there twice.
func TestVoteLock(t *testing.T) {
	t.Parallel()
	e := newVoteEnv(t, envOpts{})
	store := e.m.suggestions
	now := e.clk.Now()
	begin := func(ctx context.Context) (vote, error) {
		return store.begin(ctx, chanA, e.ids, now, now.Add(time.Hour), voteEnd{})
	}
	locked := func(name string, f func(context.Context) error) {
		t.Helper()
		err := db.InTx(t.Context(), e.pool, func(tx pgx.Tx) error {
			if err := queries.New().LockSuggestions(t.Context(), tx, db.ID64(discordtest.GuildID)); err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(t.Context(), waits)
			defer cancel()
			if err := f(ctx); !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("%s didn't wait: %v", name, err)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	locked("begin", func(ctx context.Context) error { _, err := begin(ctx); return err })
	v, err := begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	locked("release", func(ctx context.Context) error { _, err := store.release(ctx, v.id, now); return err })
}

// TestVoteSameName: two suggestions of one name aren't put in one vote, as nobody could tell the poll's answers
// apart.
func TestVoteSameName(t *testing.T) {
	t.Parallel()
	e := newVoteEnv(t, envOpts{})
	e.mustStore(member(3), "Cat", 102)
	ids := e.waitingIDs()
	refusal(t, e.start(ids...), msgVoteSameName("Cat"))
	if n := len(e.waiting()); n != 3 || len(e.polls()) != 0 || len(e.rest.Emojis(discordtest.SelfID)) != 0 {
		t.Errorf("waiting %d, %d polls", n, len(e.polls()))
	}
	decode[Vote](t, e.start(ids[1:]...), http.StatusOK)
}

// TestVoteBeforeReady: a start before the bot knows its own ID, by which it tells its poll, is refused.
func TestVoteBeforeReady(t *testing.T) {
	t.Parallel()
	e := newVoteEnv(t, envOpts{}).restart()
	errorOf(t, e.start(e.ids...), http.StatusServiceUnavailable, webapi.CodeDiscordUnavailable)
	e.self.ready.Store(true)
	e.started()
}

// TestDeclineMany: several declined at once, more than a vote takes, also while one runs, whose own stay; one
// that is gone is no error.
func TestDeclineMany(t *testing.T) {
	t.Parallel()
	e := newVoteEnv(t, envOpts{})
	for _, ids := range [][]int64{nil, {1, 1}, make([]int64, MaxDecline+1)} {
		errorOf(t, e.post(PathDecline, 0, DeclineSuggestions{IDs: ids}), http.StatusBadRequest, webapi.CodeBadRequest)
	}
	e.started()
	for i := range 2 * MaxCandidates {
		e.mustStore(member(10+i), "raid", 200+i)
	}
	e.mustStore(member(3), "kept", 199)
	ids := e.waitingIDs()
	raid := ids[:2*MaxCandidates]
	got := decode[DeclinedMany](t, e.post(PathDecline, 0, DeclineSuggestions{IDs: slices.Concat(raid, e.ids, []int64{9999})}), http.StatusOK)
	slices.Sort(got.IDs)
	if want := []string{member(3).String() + " kept"}; !slices.Equal(got.IDs, raid) || !slices.Equal(e.waiting(), want) {
		t.Errorf("declined %v, want %v; waiting %v", got.IDs, raid, e.waiting())
	}
	if v := e.page().Vote; v == nil || len(v.Candidates) != 2 {
		t.Errorf("vote %+v", v)
	}
	if got := decode[DeclinedMany](t, e.post(PathDecline, 0, DeclineSuggestions{IDs: raid}), http.StatusOK); got.IDs == nil || len(got.IDs) != 0 {
		t.Errorf("again %v", got.IDs)
	}
}

// TestVoteAudit: a start, a stop, an add and a decline of several are in the audit trail.
func TestVoteAudit(t *testing.T) {
	t.Parallel()
	e := newVoteEnv(t, envOpts{})
	e.mustStore(member(3), "fox", 102)
	e.mustStore(member(4), "fox", 103)
	audit := func(want core.Msg, rec *httptest.ResponseRecorder) {
		t.Helper()
		if got := rec.Header().Get(auditHeader); rec.Code != http.StatusOK || got != want.English() {
			t.Errorf("status %d, audit %q, want %q", rec.Code, got, want.English())
		}
	}
	audit(msgAuditDeclineMany(2, "fox, fox"), e.post(PathDecline, 0, DeclineSuggestions{IDs: e.waitingIDs()[2:]}))
	audit(msgAuditVoteStart("cat, dog"), e.start(e.ids...))
	audit(msgAuditVoteStop(), e.post(PathVoteStop, e.page().Vote.ID, struct{}{}))
	e.rest.SetPollVotes(e.polls()[0].ID, true, 1)
	e.page()
	audit(msgAuditAdd("cat", msgSourceVote()), e.post(PathSuggestionAdd, e.ids[0], AddWinner{}))
}
