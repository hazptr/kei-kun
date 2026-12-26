package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/shadowlog/shadowlogtest"
)

// Channels and members of the references tests: four reference channels, a cached thread
// under the first, a thread the cache doesn't hold, and a channel not listed.
const (
	refsA          snowflake.ID = 8001
	refsB          snowflake.ID = 8002
	refsC          snowflake.ID = 8003
	refsD          snowflake.ID = 8004
	refsThread     snowflake.ID = 8011
	uncachedThread snowflake.ID = 8012
	unlisted       snowflake.ID = 8020

	member      snowflake.ID = 1215000000000000201
	otherMember snowflake.ID = 1215000000000000202
	owner       snowflake.ID = 1215000000000000203 // the guild's owner: staff
)

// logBuf is a log a module's workers write to concurrently.
type logBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// refsHarness is the module with references on, over the sync harness's index of
// example-org/app (alias app, items 1 to 7) and the fake GitHub, with Discord faked.
type refsHarness struct {
	*syncHarness
	rest   *discordtest.Rest
	client *bot.Client
	logs   *logBuf
	would  shadowlogtest.Log
}

func newRefsHarness(t *testing.T) *refsHarness {
	t.Helper()
	sh := newSyncHarness(t)
	s := sh.set.Current()
	s.Repositories = []Repository{{Repo: appRepo, Alias: "app", Match: MatchOn, FormFields: "Extension name"}}
	s.References, s.ReferenceChannels = true, []snowflake.ID{refsA, refsB, refsC, refsD}
	sh.set.set(s)
	sh.synced()
	h := &refsHarness{syncHarness: sh, rest: &discordtest.Rest{}, logs: &logBuf{}}
	h.client = discordtest.Client(h.rest)
	h.client.Caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: discordtest.GuildID, OwnerID: owner}})
	var th discord.GuildThread
	if err := json.Unmarshal(fmt.Appendf(nil, `{"id":"%d","type":%d,"guild_id":"%d","parent_id":"%d","name":"t"}`,
		refsThread, discord.ChannelTypeGuildPublicThread, discordtest.GuildID, refsA), &th); err != nil {
		t.Fatal(err)
	}
	h.client.Caches.AddChannel(th)
	dc := Discord{Access: testAccess(t), REST: h.rest, Caches: h.client.Caches}
	h.m = New(Deps{
		Settings: sh.set, Pool: sh.pool, GuildID: testGuild, Client: sh.c, Token: "tok", Issues: extissues.New(), Discord: dc,
		Would: &h.would, Now: sh.clk.Now, Log: slog.New(slog.NewTextHandler(h.logs, nil)),
	})
	return h
}

// replyHeld reports whether ch is within its reply limit.
func (h *refsHarness) replyHeld(ch snowflake.ID) bool {
	h.m.limits.mu.Lock()
	defer h.m.limits.mu.Unlock()
	at, ok := h.m.limits.replied[ch]
	return ok && h.clk.Now().Sub(at) < showEvery
}

// start runs the reply queue's workers until the test ends.
func (h *refsHarness) start() {
	ctx, cancel := context.WithCancel(h.ctx)
	go func() { _ = h.m.queue.Job().Run(ctx) }()
	h.t.Cleanup(func() {
		cancel()
		if err := h.m.Drain(context.WithoutCancel(h.ctx)); err != nil {
			h.t.Error(err)
		}
	})
}

// post runs the chain step on a message by author in ch, checks it passed, and waits for the
// reply it queued, if any, to finish.
func (h *refsHarness) post(id, ch, author snowflake.ID, content string) {
	h.t.Helper()
	h.step(id, ch, author, content)
	h.settle()
}

// step runs the chain step on a message by author in ch and checks it passed.
func (h *refsHarness) step(id, ch, author snowflake.ID, content string) {
	h.t.Helper()
	msg := discord.Message{
		ID: id, ChannelID: ch, Content: content, Author: discord.User{ID: author, Username: "someone"},
		Member: &discord.Member{},
	}
	v, err := h.m.OnMessage(h.ctx, &core.Message{Event: discordtest.GuildMessage(h.client, msg)})
	if v != core.Pass || err != nil {
		h.t.Fatalf("OnMessage = %v, %v", v, err)
	}
}

// settle waits until the reply queue is empty and nothing runs.
func (h *refsHarness) settle() {
	h.t.Helper()
	select {
	case <-h.m.queue.Settled():
	case <-time.After(30 * time.Second):
		h.t.Fatal("reply queue never settled")
	}
}

// replies are the numbers each reply sent in ch showed, one entry per CreateMessage call that
// went through.
func (h *refsHarness) replies(ch snowflake.ID) [][]string {
	var out [][]string
	for _, c := range h.rest.Created() {
		if c.ChannelID != ch {
			continue
		}
		var titles []string
		for i := range c.Message.Embeds {
			titles = append(titles, strings.Fields(c.Message.Embeds[i].Title)[0])
		}
		out = append(out, titles)
	}
	return out
}

func restErr(status int, code rest.JSONErrorCode, errs string) *rest.Error {
	return &rest.Error{
		Response: &http.Response{StatusCode: status, Status: http.StatusText(status)}, Code: code, Errors: []byte(errs),
	}
}

// claimer is a chain step before references that claims every message saying "claim".
type claimer struct{}

func (claimer) Name() string { return "claimer" }
func (claimer) OnMessage(_ context.Context, m *core.Message) (core.Verdict, error) {
	if strings.Contains(m.Event.Message.Content, "claim") {
		return core.Claim, nil
	}
	return core.Pass, nil
}

// refsStep is the module as the chain sees it, without its jobs: no reply runs until Drain.
type refsStep struct{ m *Module }

func (s refsStep) Name() string { return "github" }
func (s refsStep) OnMessage(ctx context.Context, m *core.Message) (core.Verdict, error) {
	return s.m.OnMessage(ctx, m)
}

// TestReferencesStepNeverCallsDiscord is the seam test of ADR 0014 §2: with no jobs started,
// the chain step makes no REST call and no GitHub request on any path (a reference channel, a
// cached thread, an uncached thread, a claimed message, a bot, a webhook, an unlisted channel, a
// number only the live lookup finds), and always passes. After the window Drain runs the queued
// replies, whose calls the test checks: the live lookup goes to GitHub only then.
func TestReferencesStepNeverCallsDiscord(t *testing.T) {
	t.Parallel()
	h := newRefsHarness(t)
	h.gh.put(appID, ghItem{number: 9, title: "Live", updated: at(9)})
	hst := host.New(host.Config{Locales: i18ntest.Fixed{Printer: i18ntest.Catalog(t).Printer()}, GuildID: discordtest.GuildID, Intents: gateway.IntentGuildMessages, Inline: true},
		slog.New(slog.DiscardHandler))
	step := refsStep{h.m}
	if err := hst.Register(claimer{}, step); err != nil {
		t.Fatal(err)
	}
	if err := hst.Chain(claimer{}, step); err != nil {
		t.Fatal(err)
	}
	if err := hst.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	webhook := snowflake.ID(77)
	msg := func(id, ch snowflake.ID, content string) discord.Message {
		return discord.Message{ID: id, ChannelID: ch, Content: content, Author: discord.User{ID: member}, Member: &discord.Member{}}
	}
	fromBot := msg(5, refsC, "#2")
	fromBot.Author.Bot = true
	hook := msg(6, refsC, "#2")
	hook.WebhookID = &webhook
	threadNotice := msg(10, refsC, "#2") // a thread's creation notice carries its name
	threadNotice.Type = discord.MessageTypeThreadCreated
	reply := msg(11, refsC, "#2")
	reply.Type = discord.MessageTypeReply
	sentBefore := len(h.gh.requests())

	done := h.rest.Forbid(t)
	for _, m := range []discord.Message{
		msg(1, refsA, "see #3"),
		msg(2, refsThread, "#4 and app#5"), // a cached thread: its own channel
		msg(3, uncachedThread, "#6"),       // an uncached thread counts as unlisted
		msg(4, refsB, "claim #7"),          // claimed by the earlier step
		fromBot, hook,                      // not members
		msg(7, unlisted, "#1"),                    // not a reference channel
		msg(8, refsD, "example-org/app#9"),        // past the index: the live lookup, later
		msg(9, refsC, "nothing to see, # 3, a#3"), // no reference
		threadNotice, // not a member's text
		reply,        // a reply is read
	} {
		hst.OnEvent(discordtest.GuildMessage(h.client, m))
	}
	done()

	if calls := h.rest.Calls(); len(calls) != 0 {
		t.Fatalf("REST calls in the chain = %+v", calls)
	}
	if got := h.requestsSince(sentBefore); len(got) != 0 {
		t.Fatalf("GitHub requests in the chain = %v", got)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if err := hst.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if err := h.m.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	want := map[snowflake.ID][]string{refsA: {"#3"}, refsThread: {"#4", "#5"}, refsC: {"#2"}, refsD: {"#9"}}
	replyTo := map[snowflake.ID]snowflake.ID{refsA: 1, refsThread: 2, refsC: 11, refsD: 8}
	created := h.rest.Created()
	if len(created) != len(want) {
		t.Fatalf("replies = %+v", created)
	}
	for _, c := range created {
		if got := h.replies(c.ChannelID); len(got) != 1 || !slices.Equal(got[0], want[c.ChannelID]) {
			t.Errorf("reply in %d = %v, want %v", c.ChannelID, got, want[c.ChannelID])
		}
		ref := c.Message.MessageReference
		if ref == nil || ref.MessageID == nil || *ref.MessageID != replyTo[c.ChannelID] {
			t.Errorf("reply in %d refers to %+v, want message %d", c.ChannelID, ref, replyTo[c.ChannelID])
		}
		if am := c.Message.AllowedMentions; am == nil || len(am.Parse) != 0 || am.RepliedUser {
			t.Errorf("reply in %d mentions %+v", c.ChannelID, am)
		}
	}
	if got := h.requestsSince(sentBefore); !slices.Equal(got, []string{"/repositories/5/issues/9"}) {
		t.Errorf("GitHub requests = %v, want the live lookup of #9", got)
	}
}

// TestReferencesChannelLimit: one reply per channel per 10 s, a thread being its own channel;
// a message whose references resolve to nothing takes no slot.
func TestReferencesChannelLimit(t *testing.T) {
	t.Parallel()
	h := newRefsHarness(t)
	h.start()
	h.post(1, refsA, member, "#1")
	h.clk.Advance(5 * time.Second)
	h.post(2, refsA, member, "#2")      // within 10 s: no reply
	h.post(3, refsThread, member, "#2") // the thread is its own channel
	h.clk.Advance(5 * time.Second)
	h.post(4, refsA, member, "#2") // 10 s on: replied
	h.clk.Advance(10 * time.Second)
	h.post(5, refsA, member, "#100000") // nothing resolves: no reply, no slot taken
	h.post(6, refsA, member, "#3")      // so this one goes out at once
	if got := h.replies(refsA); !slices.EqualFunc(got, [][]string{{"#1"}, {"#2"}, {"#3"}}, slices.Equal) {
		t.Errorf("replies in A = %v", got)
	}
	if got := h.replies(refsThread); len(got) != 1 {
		t.Errorf("replies in the thread = %v", got)
	}
}

// TestReferencesPerReferenceLimit: the same reference in the same channel at most once per 10
// minutes; the other references of the message still go out; another channel isn't affected.
func TestReferencesPerReferenceLimit(t *testing.T) {
	t.Parallel()
	h := newRefsHarness(t)
	h.start()
	h.post(1, refsA, member, "#1")
	h.clk.Advance(time.Minute)
	h.post(2, refsA, otherMember, "app#1") // same reference, another member: no reply
	h.post(3, refsB, member, "#1")         // another channel
	h.clk.Advance(time.Minute)
	h.post(4, refsA, member, "#1 #2") // only #2
	h.clk.Advance(8 * time.Minute)
	h.post(5, refsA, member, "#1") // 10 minutes after the first
	if got := h.replies(refsA); !slices.EqualFunc(got, [][]string{{"#1"}, {"#2"}, {"#1"}}, slices.Equal) {
		t.Errorf("replies in A = %v", got)
	}
	if got := h.replies(refsB); len(got) != 1 {
		t.Errorf("replies in B = %v", got)
	}
}

// TestReferencesMemberLimit: 10 references per member per 10 minutes across channels; a
// message that would pass it is answered with the references left; at the cap, none, and it
// counts nothing; staff are exempt.
func TestReferencesMemberLimit(t *testing.T) {
	t.Parallel()
	h := newRefsHarness(t)
	h.start()
	for i, ch := range []snowflake.ID{refsA, refsB, refsC} {
		h.post(snowflake.ID(i+1), ch, member, "#1 #2 #3") // 9 references
	}
	h.post(4, refsD, member, "#4 #5") // room for one: #4 alone
	h.clk.Advance(10 * time.Second)
	h.post(5, refsD, member, "#6")      // at the cap: nothing, the channel slot untouched
	h.post(6, refsD, otherMember, "#6") // so another member is answered at once
	if got := h.replies(refsD); !slices.EqualFunc(got, [][]string{{"#4"}, {"#6"}}, slices.Equal) {
		t.Errorf("replies in D = %v", got)
	}
	h.clk.Advance(10 * time.Minute)
	h.post(7, refsA, member, "#4") // the window has passed
	if got := h.replies(refsA); len(got) != 2 {
		t.Errorf("replies in A = %v", got)
	}

	// The owner is staff: no member limit.
	s := newRefsHarness(t)
	s.start()
	for i := range 4 {
		ch := []snowflake.ID{refsA, refsB, refsC, refsD}[i]
		s.post(snowflake.ID(i+1), ch, owner, "#1 #2 #3")
	}
	if got := len(s.rest.Created()); got != 4 {
		t.Errorf("staff: %d replies, want 4", got)
	}
}

// TestRefLimits applies the limits on a pinned clock without the queue.
func TestRefLimits(t *testing.T) {
	t.Parallel()
	l := newRefLimits()
	t0 := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	r := func(n int) refKey { return refKey{repo: appRepo, number: n} }
	steps := []struct {
		name    string
		after   time.Duration
		ch      snowflake.ID
		author  snowflake.ID
		staff   bool
		refs    []refKey
		want    []refKey
		allowed bool
	}{
		{"first", 0, refsA, member, false, []refKey{r(1), r(2)}, []refKey{r(1), r(2)}, true},
		{"channel within 10 s", 9 * time.Second, refsA, member, false, []refKey{r(3)}, nil, false},
		{"channel at 10 s", time.Second, refsA, member, false, []refKey{r(3)}, []refKey{r(3)}, true},
		{"same references only", 10 * time.Second, refsA, member, false, []refKey{r(1), r(3)}, nil, false},
		{"another channel", 0, refsB, member, false, []refKey{r(1)}, []refKey{r(1)}, true},
		{"cut to the member's room", 0, refsC, member, false, []refKey{r(4), r(5), r(6), r(7), r(8), r(9), r(10)}, []refKey{r(4), r(5), r(6), r(7), r(8), r(9)}, true},
		{"member at the cap counts nothing", 10 * time.Second, refsD, member, false, []refKey{r(10)}, nil, false},
		{"staff exempt", 0, refsD, owner, true, []refKey{r(10)}, []refKey{r(10)}, true},
		{"member window passed", 10 * time.Minute, refsD, member, false, []refKey{r(11)}, []refKey{r(11)}, true},
		{"reference again after 10 minutes", 10 * time.Second, refsA, member, false, []refKey{r(1)}, []refKey{r(1)}, true},
	}
	now := t0
	for _, s := range steps {
		now = now.Add(s.after)
		got, ok := l.admit(s.ch, s.author, s.refs, s.staff, now)
		if ok != s.allowed || !slices.Equal(got, s.want) {
			t.Errorf("%s: admit = %v, %v; want %v, %v", s.name, got, ok, s.want, s.allowed)
		}
	}
	l.pause(refsA, now)
	if _, ok := l.admit(refsA, otherMember, []refKey{r(20)}, false, now.Add(time.Minute)); ok {
		t.Error("admitted in a paused channel")
	}
	if got := l.pausedChannels(now.Add(pauseFor - time.Second)); !slices.Equal(got, []snowflake.ID{refsA}) {
		t.Errorf("paused = %v", got)
	}
	if got := l.pausedChannels(now.Add(pauseFor)); len(got) != 0 {
		t.Errorf("paused after an hour = %v", got)
	}
}

// TestRefLimitsBounds: the maps stay within their bounds, expired entries dropped first; past
// them a message gets no reply, and a pause replaces the one ending soonest.
func TestRefLimitsBounds(t *testing.T) {
	t.Parallel()
	l := newRefLimits()
	t0 := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	for i := range maxMembers {
		l.members[snowflake.ID(i+1)] = []time.Time{t0}
	}
	if _, ok := l.admit(refsA, 0, []refKey{{appRepo, 1}}, false, t0); ok {
		t.Error("a new member admitted with the member map full")
	}
	if _, ok := l.admit(refsA, 0, []refKey{{appRepo, 1}}, false, t0.Add(memberWindow)); !ok || len(l.members) != 1 {
		t.Errorf("after the window: %v, %d members", ok, len(l.members))
	}
	for i := range maxRefEntries {
		l.refs[chanRef{snowflake.ID(i), refKey{appRepo, 1}}] = t0
	}
	if _, ok := l.admit(refsB, 0, []refKey{{appRepo, 2}}, true, t0); ok {
		t.Error("admitted with the reference map full")
	}
	for i := range maxPaused {
		l.pause(snowflake.ID(i+1), t0.Add(time.Duration(i)*time.Second))
	}
	l.pause(refsA, t0.Add(time.Hour/2))
	if len(l.paused) != maxPaused || l.isPaused(1, t0.Add(time.Hour/2)) || !l.isPaused(refsA, t0.Add(time.Hour/2)) {
		t.Errorf("%d paused; first %v", len(l.paused), l.isPaused(1, t0.Add(time.Hour/2)))
	}
}

// TestReferencesMissingPermissions: a reply refused with 50013 or 50001 pauses replies in that
// channel for an hour, with a warning and the health line; other channels go on.
func TestReferencesMissingPermissions(t *testing.T) {
	t.Parallel()
	for _, code := range []rest.JSONErrorCode{rest.JSONErrorCodeLackPermissionsToPerformAction, rest.JSONErrorCodeMissingAccess} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			t.Parallel()
			h := newRefsHarness(t)
			h.start()
			h.rest.FailWhere(discordtest.MethodCreateMessage, restErr(http.StatusForbidden, code, ""), func(c discordtest.Call) bool {
				return c.ChannelID == refsA
			})
			h.post(1, refsA, member, "#1")
			if !strings.Contains(h.logs.String(), `msg="replies paused: missing permissions" module=github channel=8001 code=`+fmt.Sprint(int(code))) {
				t.Errorf("logs = %s", h.logs.String())
			}
			health := h.m.Health(h.ctx)
			if health.Worst() != core.StateDegraded || !strings.Contains(healthtest.Problems(&health), "channel 8001: Missing permissions") {
				t.Errorf("health = %+v", health)
			}
			h.clk.Advance(time.Minute)
			h.post(2, refsA, member, "#2") // paused: nothing sent
			h.post(3, refsB, member, "#2") // another channel
			if got := h.rest.Created(); len(got) != 2 || got[1].ChannelID != refsB {
				t.Fatalf("calls = %+v", got)
			}
			h.clk.Advance(pauseFor)
			h.post(4, refsA, member, "#3") // the hour is over: tried again
			if got := len(h.rest.Created()); got != 3 {
				t.Errorf("%d calls after the pause", got)
			}
			if strings.Contains(h.logs.String(), "action failed") {
				t.Errorf("a pause logged as a failure: %s", h.logs.String())
			}
			// Warned once per refusal, at warn: the first and the one after the hour.
			if n := strings.Count(h.logs.String(), `level=WARN msg="replies paused: missing permissions"`); n != 2 {
				t.Errorf("%d warnings, want 2: %s", n, h.logs.String())
			}
			// The health line goes with references or the channel's listing.
			base := h.set.Current()
			for name, change := range map[string]func(s *Settings){
				"references off": func(s *Settings) { s.References = false },
				"unlisted":       func(s *Settings) { s.ReferenceChannels = []snowflake.ID{refsB} },
			} {
				s := base
				change(&s)
				h.set.set(s)
				if got := h.m.Health(h.ctx); strings.Contains(healthtest.Problems(&got), "Missing permissions") {
					t.Errorf("%s: health = %+v", name, got)
				}
			}
			h.set.set(base)
			if got := h.m.Health(h.ctx); !strings.Contains(healthtest.Problems(&got), "channel 8001: Missing permissions") {
				t.Errorf("health = %+v", got)
			}
		})
	}
}

// TestReferencesUnknownReferencedMessage: a reply refused because the member's message is gone
// is sent once more without the reference; no other refusal is retried.
func TestReferencesUnknownReferencedMessage(t *testing.T) {
	t.Parallel()
	h := newRefsHarness(t)
	h.start()
	gone := restErr(http.StatusBadRequest, rest.JSONErrorCodeInvalidFormBody,
		`{"message_reference":{"_errors":[{"code":"MESSAGE_REFERENCE_UNKNOWN_MESSAGE","message":"Unknown message"}]}}`)
	h.rest.FailWhere(discordtest.MethodCreateMessage, gone, func(c discordtest.Call) bool {
		return c.ChannelID == refsA && c.Message.MessageReference != nil
	})
	h.post(1, refsA, member, "#1")
	calls := h.rest.Created()
	if len(calls) != 2 || calls[0].Message.MessageReference == nil || calls[1].Message.MessageReference != nil {
		t.Fatalf("calls = %+v", calls)
	}
	if !reflect.DeepEqual(calls[0].Message.Embeds, calls[1].Message.Embeds) || calls[1].Message.AllowedMentions == nil {
		t.Errorf("the retry differs: %+v", calls[1].Message)
	}

	others := []error{
		restErr(http.StatusBadRequest, rest.JSONErrorCodeInvalidFormBody, `{"embeds":{"_errors":[{"code":"BASE_TYPE_MAX_LENGTH"}]}}`),
		restErr(http.StatusInternalServerError, 0, ""),
		restErr(http.StatusNotFound, rest.JSONErrorCodeUnknownChannel, ""),
	}
	for i, err := range others {
		ch := []snowflake.ID{refsB, refsC, refsD}[i]
		h.rest.FailWhere(discordtest.MethodCreateMessage, err, func(c discordtest.Call) bool { return c.ChannelID == ch })
		before := len(h.rest.Created())
		h.post(snowflake.ID(10+i), ch, member, "#2")
		if got := len(h.rest.Created()) - before; got != 1 {
			t.Errorf("%v: %d calls, want 1", err, got)
		}
	}
	if n := strings.Count(h.logs.String(), `msg="action failed" module=github action=references`); n != len(others) {
		t.Errorf("%d failures logged, want %d: %s", n, len(others), h.logs.String())
	}
	if h.m.limits.isPaused(refsB, h.clk.Now()) || h.m.limits.isPaused(refsC, h.clk.Now()) {
		t.Error("a channel paused for a failure that isn't a permission")
	}
}

// TestReferencesTypedNil: a reply send failing with a wrapped typed-nil *rest.Error is neither an
// unknown reference nor missing permissions (G15): one call, no pause, the error returned.
func TestReferencesTypedNil(t *testing.T) {
	t.Parallel()
	h := newRefsHarness(t)
	h.start()
	var typedNil *rest.Error
	h.rest.Fail(discordtest.MethodCreateMessage, fmt.Errorf("create message: %w", typedNil))
	h.post(1, refsA, member, "#1")
	if got := len(h.rest.Created()); got != 1 {
		t.Errorf("%d calls, want 1", got)
	}
	if h.m.limits.isPaused(refsA, h.clk.Now()) || strings.Contains(h.logs.String(), "replies paused") {
		t.Errorf("paused for a typed nil: %s", h.logs.String())
	}
	if n := strings.Count(h.logs.String(), `level=ERROR msg="action failed" module=github action=references`); n != 1 ||
		!strings.Contains(h.logs.String(), "send reply in 8001: create message: <nil>") {
		t.Errorf("%d failures logged, want the send's error once: %s", n, h.logs.String())
	}
}

// TestReferencesOff: references off, no token, or no channel listed queue nothing.
func TestReferencesOff(t *testing.T) {
	t.Parallel()
	h := newRefsHarness(t)
	base := h.set.Current()
	for name, change := range map[string]func(s *Settings){
		"off":         func(s *Settings) { s.References = false },
		"no channels": func(s *Settings) { s.ReferenceChannels = nil },
	} {
		s := base
		change(&s)
		h.set.set(s)
		h.post(1, refsA, member, "#1")
		if got := h.m.queue.Stats(); got.Bytes != 0 {
			t.Errorf("%s: queued %+v", name, got)
		}
	}
	noToken := New(Deps{
		Settings: h.set, Pool: h.pool, GuildID: testGuild, Client: h.c, Issues: extissues.New(),
		Discord: Discord{Caches: h.client.Caches}, Would: &shadowlogtest.Log{}, Now: h.clk.Now,
		Log: slog.New(slog.DiscardHandler),
	})
	msg := discord.Message{ID: 1, ChannelID: refsA, Content: "#1", Author: discord.User{ID: member}}
	if v, err := noToken.OnMessage(h.ctx, &core.Message{Event: discordtest.GuildMessage(h.client, msg)}); v != core.Pass || err != nil {
		t.Errorf("no token: %v, %v", v, err)
	}
	if len(h.rest.Calls()) != 0 {
		t.Errorf("calls = %+v", h.rest.Calls())
	}
}

// TestReferencesEmbedImage: a reply's embeds carry GitHub's card image while embed_image is on,
// and none once it is off.
func TestReferencesEmbedImage(t *testing.T) {
	t.Parallel()
	h := newRefsHarness(t)
	h.start()
	h.post(1, refsA, member, "#1")
	s := h.set.Current()
	s.EmbedImage = false
	h.set.set(s)
	h.post(2, refsB, member, "#1")
	images := map[snowflake.ID]*discord.EmbedResource{}
	for _, c := range h.rest.Created() {
		if len(c.Message.Embeds) == 1 {
			images[c.ChannelID] = c.Message.Embeds[0].Image
		}
	}
	if img := images[refsA]; img == nil || !strings.HasPrefix(img.URL, "https://opengraph.githubassets.com/") ||
		!strings.HasSuffix(img.URL, "/issues/1") {
		t.Errorf("image on = %+v, want the card of #1", img)
	}
	if img, ok := images[refsB]; !ok || img != nil {
		t.Errorf("image off = %+v (replied %v), want a reply without an image", img, ok)
	}
}

// TestReferencesRowsNotInUse: a repository whose rows aren't in use is ignored by the step and
// by Lookup, its stored items included.
func TestReferencesRowsNotInUse(t *testing.T) {
	t.Parallel()
	h := newRefsHarness(t)
	h.start()
	if _, err := h.pool.Exec(h.ctx, `UPDATE github_repos SET state = 'not_found' WHERE repo = $1`, appRepo); err != nil {
		t.Fatal(err)
	}
	h.post(1, refsA, member, "#1")
	if _, ok, err := h.m.Lookup(h.ctx, appRepo, 1); ok || err != nil {
		t.Errorf("Lookup = %v, %v", ok, err)
	}
	if got := h.rest.Created(); len(got) != 0 {
		t.Errorf("replies = %+v", got)
	}
}

// TestPermissions pins what the module declares: what its replies need (ADR 0011 §11).
func TestPermissions(t *testing.T) {
	t.Parallel()
	const want = discord.PermissionViewChannel | discord.PermissionSendMessages | discord.PermissionSendMessagesInThreads |
		discord.PermissionEmbedLinks | discord.PermissionReadMessageHistory | discord.PermissionAttachFiles // Post here (ADR 0033)
	if Permissions != want {
		t.Errorf("Permissions = %d, want %d", Permissions, want)
	}
	if got := (*Module)(nil).Permissions(); got != want {
		t.Errorf("method = %d, want %d", got, want)
	}
}

// TestReplyQueueSize: a queued reply at its largest (3 references of the longest key) is far
// under the queue's byte bound over its count bound.
func TestReplyQueueSize(t *testing.T) {
	t.Parallel()
	h := newRefsHarness(t)
	key := strings.Repeat("a", 39) + "/" + strings.Repeat("b", 100)
	j := &refJob{refs: []refKey{{key, 1}, {key, 2}, {key, 3}}}
	if got := h.m.size(j); got <= 0 || got*replyQueueSize > replyQueueBytes {
		t.Errorf("a reply is %d bytes estimated; %d of them pass %d", got, replyQueueSize, replyQueueBytes)
	}
}

// TestReferencesRetryFails: the retry without the reference failing too is logged once as the
// reply's failure, and gives back the limits, so the same reference is answered next time.
func TestReferencesRetryFails(t *testing.T) {
	t.Parallel()
	h := newRefsHarness(t)
	h.start()
	gone := restErr(http.StatusBadRequest, rest.JSONErrorCodeInvalidFormBody,
		`{"message_reference":{"_errors":[{"code":"REPLIES_UNKNOWN_MESSAGE"}]}}`)
	h.rest.FailWhere(discordtest.MethodCreateMessage, gone, func(c discordtest.Call) bool { return c.Message.MessageReference != nil })
	h.rest.Fail(discordtest.MethodCreateMessage, restErr(http.StatusInternalServerError, 0, ""))
	h.post(1, refsA, member, "#1")
	calls := h.rest.Created()
	if len(calls) != 2 || calls[1].Message.MessageReference != nil {
		t.Fatalf("calls = %+v", calls)
	}
	if n := strings.Count(h.logs.String(), `level=ERROR msg="action failed" module=github action=references`); n != 1 {
		t.Errorf("%d failures logged: %s", n, h.logs.String())
	}
	h.post(2, refsA, member, "#1") // within 10 s and the same reference: nothing was sent, so it goes
	if got := len(h.rest.Created()); got != 4 {
		t.Errorf("%d calls, want 4", got)
	}
}

// TestReferencesDropRefund: a reply the queue refuses gives back the channel's slot and the
// reference's entry.
func TestReferencesDropRefund(t *testing.T) {
	t.Parallel()
	h := newRefsHarness(t)
	full := replyConfig(nil)
	full.MaxItems = 0 // every item refused
	h.m.queue = actionq.New(full, h.clk.Now, slog.New(slog.DiscardHandler))
	h.post(1, refsA, member, "#1")
	if got := h.m.queue.Stats(); got.Dropped != 1 || got.Reason != "queue full" {
		t.Fatalf("stats = %+v", got)
	}
	h.m.queue = actionq.New(replyConfig(nil), h.clk.Now, slog.New(slog.DiscardHandler))
	h.start()
	h.post(2, refsA, member, "#1")
	if got := h.replies(refsA); len(got) != 1 {
		t.Errorf("replies = %v", got)
	}
}

// TestReferencesChangedBeforeRun: a reply that waited while references went off, its channel
// was paused, or for longer than replyMaxAge sends nothing and gives back the limits. Since
// G3a the stale one is expired by the queue at its take, never run, the limits given back by
// its Drop (Expired 1); the others run and give them back themselves.
func TestReferencesChangedBeforeRun(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(h *refsHarness){
		"references off": func(h *refsHarness) {
			s := h.set.Current()
			s.References = false
			h.set.set(s)
		},
		"paused": func(h *refsHarness) { h.m.limits.pause(refsA, h.clk.Now()) },
		"stale":  func(h *refsHarness) { h.clk.Advance(replyMaxAge + time.Second) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newRefsHarness(t)
			h.step(1, refsA, member, "#1") // queued; no worker yet
			change(h)
			h.start()
			h.settle()
			if got := h.rest.Created(); len(got) != 0 {
				t.Fatalf("calls = %+v", got)
			}
			h.m.limits.mu.Lock()
			_, held := h.m.limits.refs[chanRef{refsA, refKey{appRepo, 1}}]
			h.m.limits.mu.Unlock()
			if held || h.replyHeld(refsA) {
				t.Errorf("limits kept: reference %v, channel %v", held, h.replyHeld(refsA))
			}
			if want := int64(btoi(name == "stale")); h.m.queue.Stats().Expired != want {
				t.Errorf("expired = %d, want %d", h.m.queue.Stats().Expired, want)
			}
		})
	}
}

// TestReferencesPartialDBError: a database error on one reference leaves it out; the others
// are sent and the error is logged.
func TestReferencesPartialDBError(t *testing.T) {
	t.Parallel()
	h := newRefsHarness(t)
	h.m.resolve = func(ctx context.Context, repo string, number int) (Ref, bool, error) {
		if number == 2 {
			return Ref{}, false, errors.New("database unavailable")
		}
		return h.m.Lookup(ctx, repo, number)
	}
	h.start()
	h.post(1, refsA, member, "#1 #2 #3")
	if got := h.replies(refsA); !slices.EqualFunc(got, [][]string{{"#1", "#3"}}, slices.Equal) {
		t.Errorf("replies = %v", got)
	}
	if n := strings.Count(h.logs.String(), `msg="action failed" module=github action=references`); n != 1 ||
		!strings.Contains(h.logs.String(), "resolve example-org/app#2: database unavailable") {
		t.Errorf("logs = %s", h.logs.String())
	}
}

// hungDB is a pool that never answers: every statement waits until its context ends.
type hungDB struct{}

func (hungDB) Exec(ctx context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
	<-ctx.Done()
	return pgconn.CommandTag{}, ctx.Err()
}

func (hungDB) Query(ctx context.Context, _ string, _ ...any) (pgx.Rows, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func (h hungDB) QueryRow(ctx context.Context, _ string, _ ...any) pgx.Row {
	_, err := h.Exec(ctx, "")
	return hungRow{err}
}

type hungRow struct{ err error }

func (r hungRow) Scan(...any) error { return r.err }

// TestReferencesHungDatabase: with a pool that never answers, the step's read gives up at
// db.HandlerTimeout, the step passes with the error and queues nothing.
func TestReferencesHungDatabase(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := DefaultSettings()
		s.Repositories = []Repository{{Repo: appRepo, Match: MatchOff}}
		s.References, s.ReferenceChannels = true, []snowflake.ID{refsA}
		c := discordtest.Client(&discordtest.Rest{})
		m := New(Deps{
			Settings: core.Fixed(s), GuildID: testGuild, Token: "tok", Issues: extissues.New(),
			Discord: Discord{Access: testAccess(t), Caches: c.Caches}, Would: &shadowlogtest.Log{}, Now: time.Now,
			Log: slog.New(slog.DiscardHandler),
		})
		m.stepDB = hungDB{}
		msg := discord.Message{ID: 1, ChannelID: refsA, Content: "#1", Author: discord.User{ID: member}}
		start := time.Now()
		v, err := m.OnMessage(t.Context(), &core.Message{Event: discordtest.GuildMessage(c, msg)})
		if v != core.Pass || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("OnMessage = %v, %v", v, err)
		}
		if waited := time.Since(start); waited != db.HandlerTimeout {
			t.Errorf("waited %v, want %v", waited, db.HandlerTimeout)
		}
		if got := m.queue.Stats(); got.Bytes != 0 || got.Dropped != 0 {
			t.Errorf("queued: %+v", got)
		}
	})
}
