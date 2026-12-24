package autoresp

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/reply"
	"github.com/hazptr/kei-kun/internal/shadowlog"
	"github.com/hazptr/kei-kun/internal/shadowlog/shadowlogtest"
)

func restErr(status int, code rest.JSONErrorCode, errs string) *rest.Error {
	return &rest.Error{
		Response: &http.Response{StatusCode: status, Status: http.StatusText(status)}, Code: code, Errors: []byte(errs),
	}
}

func forbidden() *rest.Error {
	return restErr(http.StatusForbidden, rest.JSONErrorCodeLackPermissionsToPerformAction, "")
}

// trigger is the ID of the messages step posts.
const trigger = snowflake.ID(1215000000000001000)

// step runs the chain step on content by memberID in ch, changed by modify.
func (e *env) step(ch snowflake.ID, content string, modify ...func(m *core.Message, dm *discord.Message)) core.Verdict {
	e.t.Helper()
	dm := discord.Message{
		ID: trigger, ChannelID: ch, Content: content, Author: discord.User{ID: memberID, Username: "some_one"},
		Member: &discord.Member{},
	}
	msg := &core.Message{}
	for _, fn := range modify {
		fn(msg, &dm)
	}
	msg.Event = discordtest.GuildMessage(e.client, dm)
	v, err := e.m.OnMessage(e.t.Context(), msg)
	if err != nil {
		e.t.Fatalf("OnMessage(%q) error %v", content, err)
	}
	if v == core.Claim {
		msg.Claimed = Name
	}
	if len(dm.Attachments) > 0 {
		e.images.step(e.t.Context(), e.m, msg)
	}
	return v
}

// wantStep runs step and settle, and fails the test unless the verdict is want.
func (e *env) wantStep(want core.Verdict, ch snowflake.ID, content string) {
	e.t.Helper()
	if v := e.step(ch, content); v != want {
		e.t.Errorf("%q in %d: verdict %v, want %v", content, ch, v, want)
	}
	e.settle()
}

// wantSent fails the test unless n messages were sent (or tried) so far.
func (e *env) wantSent(when string, n int) {
	e.t.Helper()
	if got := len(e.rest.Created()); got != n {
		e.t.Errorf("%s: %d messages sent, want %d", when, got, n)
	}
}

func TestStepPasses(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.add(input("help", "help", "Hi"))
	off := input("off", "disabled", "Hi")
	off.Enabled = false
	e.add(off)
	e.start()
	for name, modify := range map[string]func(m *core.Message, dm *discord.Message){
		"claimed":  func(m *core.Message, _ *discord.Message) { m.Claimed = "tags" },
		"bot":      func(_ *core.Message, dm *discord.Message) { dm.Author.Bot = true },
		"webhook":  func(_ *core.Message, dm *discord.Message) { id := snowflake.ID(77); dm.WebhookID = &id },
		"system":   func(_ *core.Message, dm *discord.Message) { dm.Type = discord.MessageTypeUserJoin },
		"no text":  func(_ *core.Message, dm *discord.Message) { dm.Content = "" },
		"no match": func(_ *core.Message, dm *discord.Message) { dm.Content = "hello" },
		"disabled": func(_ *core.Message, dm *discord.Message) { dm.Content = "disabled" },
		"exempt":   func(_ *core.Message, dm *discord.Message) { dm.Member.RoleIDs = []snowflake.ID{exemptRole} },
		"staff":    func(_ *core.Message, dm *discord.Message) { dm.Member.RoleIDs = []snowflake.ID{staffRole} },
	} {
		if v := e.step(chanA, "help", modify); v != core.Pass {
			t.Errorf("%s: verdict %v, want pass", name, v)
		}
	}
	e.settle()
	e.wantSent("passed messages", 0)
	e.wantStep(core.Claim, chanA, "help")
	e.wantSent("a matching message", 1)
}

// TestStepNotLoaded: before the first load the step passes; health loads the rules, and is
// Degraded while it can't.
func TestStepNotLoaded(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.add(input("help", "help", "Hi"))
	e.m.rules.Store(nil)
	if v := e.step(chanA, "help"); v != core.Pass {
		t.Errorf("verdict %v", v)
	}
	read := e.m.reader
	e.m.reader = func(context.Context, func(db.DBTX) error) error { return errors.New("database down") }
	if h := e.m.Health(t.Context()); h.Worst() != core.StateDegraded || healthtest.Problems(&h) != "Rules not loaded: none answered yet" {
		t.Errorf("health %+v", h)
	}
	e.m.reader = read
	if h := e.m.Health(t.Context()); h.Worst() != core.StateOK || healthtest.Figure(&h, "Active rules") != "1/1" {
		t.Errorf("health %+v after the database is back", h)
	}
}

func TestStepShadow(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.add(input("help", "help", "Hi"))
	e.m.EnterShadow()
	e.start()
	for range 3 {
		e.wantStep(core.Pass, chanA, "help")
	}
	e.wantSent("Shadow", 0)
	hi := shadowlog.Entry{
		Kind: shadowlog.KindAutoResponse, Channel: chanA, Message: shadowlogtest.AnyMessage, Content: "help", Users: []snowflake.ID{memberID},
		Detail: shadowlog.Detail{Name: "help", Text: "Hi"},
	}
	e.would.Want(t, hi, hi, hi) // every one, whatever the log line's throttle
	line := `msg="would answer" module=autoresp rule=help channel=` + chanA.String() + " user=" + memberID.String()
	if logs := e.logs.String(); strings.Count(logs, "level=INFO "+line) != 1 || strings.Count(logs, "level=DEBUG "+line) != 2 {
		t.Errorf("want one Info line and two at Debug:\n%s", logs)
	}
	e.clk.advance(reply.LogEvery)
	e.step(chanA, "help")
	if !strings.Contains(e.logs.String(), "unlogged=2") {
		t.Errorf("no count of the unlogged ones:\n%s", e.logs)
	}
}

// TestStepShadowAsOn: Shadow records only what On would send: nothing in the rule's cooldown, in a
// paused channel or for an empty answer.
func TestStepShadowAsOn(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	in, empty := input("help", "help", "Hi"), input("empty", `^say(?P<what>.*)`, "{what}")
	in.Cooldown, empty.MatchType = "10s", MatchRegex
	e.add(in)
	e.add(empty)
	e.m.EnterShadow()
	e.start()
	step := func(name string, ch snowflake.ID, content string, want int) {
		t.Helper()
		e.wantStep(core.Pass, ch, content)
		if n := len(e.would.Take()); n != want {
			t.Errorf("%s: %d entries, want %d", name, n, want)
		}
	}
	step("empty", chanA, "say", 0)
	step("not empty", chanA, "say x", 1)
	step("first", chanA, "help", 1)
	step("in its cooldown", chanA, "help", 0)
	step("another channel", chanB, "help", 1)
	e.clk.advance(10 * time.Second)
	step("after it", chanA, "help", 1)
	e.m.cool.Pause(chanB, e.clk.now())
	step("paused", chanB, "say x", 0)
	e.wantSent("Shadow", 0)
}

func TestStepAnswers(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	in := input("version", `v(?P<major>\d+)`, "{user} ({mention}) in {channel}: {major} {1} {2}")
	in.MatchType, in.Reply = MatchRegex, true
	id := e.add(in)
	e.start()
	e.wantStep(core.Claim, threadA, "on v12")
	created := e.rest.Created()
	if len(created) != 1 || created[0].ChannelID != threadA || !created[0].HasDeadline {
		t.Fatalf("created %+v", created)
	}
	mc := created[0].Message
	want := `some\_one (<@` + memberID.String() + ">) in <#" + threadA.String() + ">: 12 12 {2}"
	if mc.Content != want {
		t.Errorf("content %q, want %q", mc.Content, want)
	}
	if mc.MessageReference == nil || *mc.MessageReference.MessageID != trigger || mc.AllowedMentions.RepliedUser ||
		!slices.Equal(mc.AllowedMentions.Users, []snowflake.ID{memberID}) {
		t.Errorf("reference %+v, allowed mentions %+v", mc.MessageReference, mc.AllowedMentions)
	}
	if r, _ := e.rule(id); r.Uses != 1 {
		t.Errorf("uses %d", r.Uses)
	}
	if e.rest.Methods()[len(e.rest.Methods())-1] != discordtest.MethodCreateMessage {
		t.Errorf("calls %q", e.rest.Methods())
	}
}

// TestStepChannels: a thread counts as its parent, from the caches.
func TestStepChannels(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	only, not := input("only", "only", "x"), input("not", "not", "x")
	only.OnlyIn, not.NotIn = []snowflake.ID{chanA}, []snowflake.ID{chanA}
	e.add(only)
	e.add(not)
	for _, tt := range []struct {
		ch      snowflake.ID
		content string
		want    core.Verdict
	}{
		{chanA, "only", core.Claim},
		{threadA, "only", core.Claim},
		{chanB, "only", core.Pass},
		{unknown, "only", core.Pass},
		{chanA, "not", core.Pass},
		{threadA, "not", core.Pass},
		{chanB, "not", core.Claim},
		{unknown, "not", core.Pass},
	} {
		if v := e.step(tt.ch, tt.content); v != tt.want {
			t.Errorf("%q in %d: %v, want %v", tt.content, tt.ch, v, tt.want)
		}
	}
}

func TestStepCooldown(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	in := input("a", "alpha", "x")
	in.Cooldown = "10s"
	id := e.add(in)
	in.Name, in.Pattern = "b", "beta"
	e.add(in)
	e.start()
	e.wantStep(core.Claim, chanA, "alpha")
	e.wantStep(core.Claim, chanA, "alpha beta") // a's: claimed, and b doesn't answer instead
	e.wantSent("in the cooldown", 1)
	e.wantStep(core.Claim, chanB, "alpha")
	e.wantStep(core.Claim, chanA, "beta")
	e.wantSent("another channel and another rule", 3)
	e.clk.advance(10 * time.Second)
	e.wantStep(core.Claim, chanA, "alpha")
	e.wantSent("after the cooldown", 4)
	if r, _ := e.rule(id); r.Uses != 3 {
		t.Errorf("uses %d, want 3: only sent responses count", r.Uses)
	}
}

// TestStepNotForRoles: a member with a role a rule is not for is passed by that rule only; the
// next one that matches answers them.
func TestStepNotForRoles(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	first := input("first", "help", "first")
	first.NotForRoles = []snowflake.ID{modRole}
	e.add(first)
	e.add(input("second", "help me", "second"))
	e.start()
	mod := func(_ *core.Message, dm *discord.Message) { dm.Member.RoleIDs = []snowflake.ID{modRole} }
	if v := e.step(chanA, "help", mod); v != core.Pass {
		t.Errorf("only the first matches: verdict %v, want pass", v)
	}
	if v := e.step(chanA, "help me", mod); v != core.Claim {
		t.Errorf("both match: verdict %v, want claim", v)
	}
	e.settle()
	e.wantSent("to a moderator", 1)
	e.wantStep(core.Claim, chanA, "help me")
	e.wantSent("to a member too", 2)
	created := e.rest.Created()
	if created[0].Message.Content != "second" || created[1].Message.Content != "first" {
		t.Errorf("responses %q, %q", created[0].Message.Content, created[1].Message.Content)
	}
}

// resave saves in as rule id with cooldown, switched on or off.
func (e *env) resave(id int64, in RuleInput, cooldown string, on bool) {
	e.t.Helper()
	in.Cooldown, in.Enabled = cooldown, on
	if err := e.m.edit(e.t.Context(), staffID, id, &in, e.base(id)); err != nil {
		e.t.Fatal(err)
	}
}

// TestStepCooldownChanged: changing a rule's cooldown ends its running ones, once the new rule is
// in use: also when that takes the job's retry, and when the rule was off meanwhile. Another
// change, and another rule's cooldown, stay.
func TestStepCooldownChanged(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	in, other := input("a", "alpha", "x"), input("b", "beta", "x")
	in.Cooldown, other.Cooldown = "1d", "1d"
	id := e.add(in)
	e.add(other)
	e.start()
	e.wantStep(core.Claim, chanA, "alpha")
	e.wantStep(core.Claim, chanA, "beta")
	e.wantSent("both cooldowns started", 2)

	in.Response = "y"
	e.resave(id, in, "1d", true)
	e.wantStep(core.Claim, chanA, "alpha")
	e.wantSent("another field changed", 2)

	e.resave(id, in, "0s", true)
	e.wantStep(core.Claim, chanA, "alpha")
	e.wantStep(core.Claim, chanA, "beta")
	e.wantSent("a's cooldown gone, b's not", 3)

	e.resave(id, in, "1d", true)
	e.wantStep(core.Claim, chanA, "alpha")
	e.wantSent("a day again", 4)
	e.resave(id, in, "1h", false)
	e.resave(id, in, "1h", true)
	e.wantStep(core.Claim, chanA, "alpha")
	e.wantSent("changed while off", 5)

	read := e.m.reader
	e.m.reader = func(context.Context, func(db.DBTX) error) error { return errors.New("database down") }
	e.resave(id, in, "0s", true)
	e.wantStep(core.Claim, chanA, "alpha")
	e.wantSent("the old rule still in use", 5)
	e.m.reader = read
	if err := e.m.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.wantStep(core.Claim, chanA, "alpha")
	e.wantSent("the retry loaded it", 6)
}

// TestStepEmptyResponse: a response whose captures are all empty claims and sends nothing.
func TestStepEmptyResponse(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	in := input("opt", "x(y)?", "{1}")
	in.MatchType, in.Cooldown = MatchRegex, "1h"
	e.add(in)
	e.start()
	e.wantStep(core.Claim, chanA, "x")
	e.wantSent("nothing captured", 0)
	e.wantStep(core.Claim, chanA, "xy")
	e.wantSent("captured, no cooldown started before", 1)
}

func TestStepDelete(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	in := input("del", "bad", "No")
	in.DeleteMessage = true
	e.add(in)
	e.start()
	e.wantStep(core.Claim, chanA, "bad")
	calls := e.rest.Calls()
	if len(calls) != 2 || calls[0].Method != discordtest.MethodCreateMessage || calls[1].Method != discordtest.MethodDeleteMessage ||
		calls[1].ChannelID != chanA || calls[1].MessageID != trigger {
		t.Fatalf("calls %+v, want the response, then the delete", calls)
	}
	// The response fails: the message stays.
	var failed atomic.Bool
	e.rest.FailWhere(discordtest.MethodCreateMessage, restErr(http.StatusBadRequest, rest.JSONErrorCodeInvalidFormBody, "{}"),
		func(discordtest.Call) bool { return !failed.Swap(true) })
	e.wantStep(core.Claim, chanA, "bad")
	if got := e.rest.Methods()[2:]; !slices.Equal(got, []string{discordtest.MethodCreateMessage}) {
		t.Errorf("after a failed response: %q", got)
	}
}

// TestStepDeleteRefused: a delete Discord refuses leaves the message and the response, counted.
func TestStepDeleteRefused(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		err    error
		failed string // Messages not deleted; "" for none
	}{
		"missing permissions": {forbidden(), "1"},
		"gone":                {discordtest.ErrUnknownMessage, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			in := input("del", "bad", "No")
			in.DeleteMessage = true
			id := e.add(in)
			e.start()
			e.rest.Fail(discordtest.MethodDeleteMessage, tt.err)
			e.wantStep(core.Claim, chanA, "bad")
			h := e.m.Health(t.Context())
			if has := healthtest.Figure(&h, "Messages not deleted") == "1"; has != (tt.failed != "") {
				t.Errorf("health %+v", h)
			}
			if strings.Contains(e.logs.String(), "level=WARN") != (tt.failed != "") {
				t.Errorf("logs:\n%s", e.logs)
			}
			if r, _ := e.rule(id); r.Uses != 1 {
				t.Errorf("uses %d", r.Uses)
			}
			e.wantStep(core.Claim, chanA, "bad") // the channel isn't paused
			e.wantSent("after a refused delete", 2)
		})
	}
}

// TestStepReferenceGone: a reply whose message is gone is sent once more as a plain message.
func TestStepReferenceGone(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	in := input("help", "help", "Hi")
	in.Reply = true
	id := e.add(in)
	e.start()
	e.rest.FailWhere(discordtest.MethodCreateMessage, restErr(http.StatusBadRequest, rest.JSONErrorCodeInvalidFormBody,
		`{"message_reference":{"_errors":[{"code":"MESSAGE_REFERENCE_UNKNOWN_MESSAGE","message":"Unknown message"}]}}`),
		func(c discordtest.Call) bool { return c.Message.MessageReference != nil })
	e.wantStep(core.Claim, chanA, "help")
	created := e.rest.Created()
	if len(created) != 2 || created[1].Message.MessageReference != nil || created[1].Message.Content != "Hi" {
		t.Fatalf("created %+v", created)
	}
	if r, _ := e.rule(id); r.Uses != 1 {
		t.Errorf("uses %d", r.Uses)
	}
}

func TestStepMissingPermissionsPauses(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.add(input("help", "help", "Hi"))
	e.start()
	e.rest.FailWhere(discordtest.MethodCreateMessage, forbidden(), func(c discordtest.Call) bool { return c.ChannelID == chanA })
	e.wantStep(core.Claim, chanA, "help")
	if h := e.m.Health(t.Context()); healthtest.Figure(&h, "Paused channels") != "1" {
		t.Errorf("health %+v", h)
	}
	if !strings.Contains(e.logs.String(), `level=WARN msg="auto responses paused: missing permissions"`) {
		t.Errorf("logs:\n%s", e.logs)
	}
	e.wantStep(core.Claim, chanA, "help") // paused: claimed, not tried
	e.wantSent("while paused", 1)
	e.wantStep(core.Claim, chanB, "help")
	e.wantSent("another channel", 2)
	e.clk.advance(reply.PauseFor)
	e.wantStep(core.Claim, chanA, "help")
	e.wantSent("after the pause", 3)
}

// TestStepGivesCooldownBack: a response that failed or expired in the queue leaves no cooldown.
func TestStepGivesCooldownBack(t *testing.T) {
	t.Parallel()
	in := input("help", "help", "Hi")
	in.Cooldown = "1d"
	t.Run("failed", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		id := e.add(in)
		e.start()
		var failed atomic.Bool
		e.rest.FailWhere(discordtest.MethodCreateMessage, restErr(http.StatusBadRequest, rest.JSONErrorCodeInvalidFormBody, "{}"),
			func(discordtest.Call) bool { return !failed.Swap(true) })
		e.wantStep(core.Claim, chanA, "help")
		e.wantStep(core.Claim, chanA, "help")
		e.wantSent("the failed one and the next", 2)
		if r, _ := e.rule(id); r.Uses != 1 {
			t.Errorf("uses %d", r.Uses)
		}
	})
	t.Run("expired", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		e.add(in)
		e.step(chanA, "help")
		e.clk.advance(maxAge + time.Second)
		e.start()
		e.settle()
		e.wantSent("expired", 0)
		if st := e.m.queue.Stats(); st.Expired != 1 {
			t.Errorf("stats %+v", st)
		}
		e.wantStep(core.Claim, chanA, "help")
		e.wantSent("after the drop", 1)
	})
	t.Run("dropped", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		e.add(in)
		for i := range queueSize + 1 { // each its own channel; the workers haven't started
			e.step(chanA+1000+snowflake.ID(i), "help")
		}
		if st := e.m.queue.Stats(); st.Dropped != 1 {
			t.Fatalf("stats %+v", st)
		}
		e.start()
		e.settle()
		e.wantSent("a full queue", queueSize)
		for i := range queueSize + 1 {
			e.step(chanA+1000+snowflake.ID(i), "help")
		}
		e.settle()
		e.wantSent("the dropped one's channel", queueSize+1)
	})
}

// TestStepNeverCallsDiscord is the seam test of ADR 0014 §2: with no jobs started the step makes
// no REST call on any path; Drain sends the queued responses afterwards.
func TestStepNeverCallsDiscord(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	in := input("help", "help", "Hi")
	in.Cooldown, in.Reply, in.DeleteMessage = "1h", true, true
	e.add(in)
	done := e.rest.Forbid(t)
	for _, ch := range []snowflake.ID{chanA, chanA, chanB, unknown} {
		e.step(ch, "help")
	}
	e.step(chanA, "nothing")
	e.m.EnterShadow()
	e.step(threadA, "help")
	done()
	if n := len(e.rest.Calls()); n != 0 {
		t.Fatalf("%d calls inside the window", n)
	}
	if err := e.m.Drain(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.wantSent("Drain", 3)
}

// TestStepAccessMiss: an exemption the caches can't tell reads as not exempt, and is counted.
func TestStepAccessMiss(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.add(input("help", "help", "Hi"))
	e.client.Caches.RemoveGuild(discordtest.GuildID)
	if v := e.step(chanA, "help"); v != core.Claim {
		t.Errorf("verdict %v", v)
	}
	if h := e.m.Health(t.Context()); healthtest.Figure(&h, "Member roles unknown") != "1" {
		t.Errorf("health %+v", h)
	}
}
