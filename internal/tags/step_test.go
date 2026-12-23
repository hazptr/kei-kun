package tags

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordfmt"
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

// unknownReference is Discord's answer to a reply whose message is gone.
func unknownReference() *rest.Error {
	return restErr(http.StatusBadRequest, rest.JSONErrorCodeInvalidFormBody,
		`{"message_reference":{"_errors":[{"code":"MESSAGE_REFERENCE_UNKNOWN_MESSAGE","message":"Unknown message"}]}}`)
}

// msgOpts shape a test message.
type msgOpts struct {
	typ       discord.MessageType
	bot       bool
	webhook   bool
	reference snowflake.ID
	claimed   string
	nick      string
	// refAuthor, when set, is the author of the message replied to, carried as the event's
	// referenced message; refWebhook makes that message a webhook's.
	refAuthor  *discord.User
	refWebhook bool
	// id is the message's ID (0: one from the calls so far); author its author (0: memberID),
	// roles the author's roles as the event's member carries them.
	id     snowflake.ID
	author snowflake.ID
	roles  []snowflake.ID
}

// step runs the chain step on content by memberID in ch.
func (e *env) step(ch snowflake.ID, content string, opts ...msgOpts) core.Verdict {
	e.t.Helper()
	var o msgOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	if o.id == 0 {
		o.id = snowflake.ID(1215000000000001000 + len(e.rest.Calls()))
	}
	if o.author == 0 {
		o.author = memberID
	}
	msg := discord.Message{
		ID: o.id, ChannelID: ch, Content: content, Type: o.typ,
		Author: discord.User{ID: o.author, Username: "someone", Bot: o.bot}, Member: &discord.Member{RoleIDs: o.roles},
	}
	if o.nick != "" {
		msg.Member.Nick = &o.nick
	}
	if o.webhook {
		w := snowflake.ID(77)
		msg.WebhookID = &w
	}
	if o.reference != 0 {
		ref := o.reference
		msg.MessageReference = &discord.MessageReference{MessageID: &ref}
		if o.refAuthor != nil {
			msg.ReferencedMessage = &discord.Message{ID: ref, ChannelID: ch, Author: *o.refAuthor, Content: "help?"}
			if o.refWebhook {
				w := snowflake.ID(78)
				msg.ReferencedMessage.WebhookID = &w
			}
		}
	}
	v, err := e.m.OnMessage(e.t.Context(), &core.Message{Event: discordtest.GuildMessage(e.client, msg), Claimed: o.claimed})
	if err != nil {
		e.t.Fatalf("OnMessage(%q) error %v", content, err)
	}
	return v
}

// sent is every message created, in order.
func (e *env) sent() []*discord.MessageCreate {
	created := e.rest.Created()
	out := make([]*discord.MessageCreate, 0, len(created))
	for _, c := range created {
		out = append(out, c.Message)
	}
	return out
}

func TestStepPasses(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.create("cf", "Cloudflare")
	e.start()
	for _, c := range []struct {
		name, content string
		o             msgOpts
	}{
		{"no prefix", "cf", msgOpts{}},
		{"unknown tag", "!nope", msgOpts{}},
		{"bare prefix", "!", msgOpts{}},
		{"claimed", "!cf", msgOpts{claimed: "antispam"}},
		{"bot", "!cf", msgOpts{bot: true}},
		{"webhook", "!cf", msgOpts{webhook: true}},
		{"system message", "!cf", msgOpts{typ: discord.MessageTypeUserJoin}},
		{"thread starter", "!cf", msgOpts{typ: discord.MessageTypeThreadStarterMessage}},
	} {
		if v := e.step(chanA, c.content, c.o); v != core.Pass {
			t.Errorf("%s: verdict %v, want pass", c.name, v)
		}
	}
	e.set.change(func(s *Settings) { s.Prefix = "" })
	if v := e.step(chanA, "!cf"); v != core.Pass {
		t.Errorf("prefix off: verdict %v", v)
	}
	e.set.change(func(s *Settings) { s.Prefix = "?" })
	if v := e.step(chanA, "!cf"); v != core.Pass {
		t.Errorf("other prefix: verdict %v", v)
	}
	e.settle()
	if n := len(e.sent()); n != 0 {
		t.Errorf("%d messages sent", n)
	}
	if v := e.step(chanA, "?cf"); v != core.Claim {
		t.Errorf("new prefix: verdict %v", v)
	}
}

func TestStepNotLoaded(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOpts{noLoad: true})
	if v := e.step(chanA, "!cf"); v != core.Pass {
		t.Errorf("verdict %v before the index loaded", v)
	}
	// Health loads the tags when the job hasn't; while it can't, it is Degraded.
	read := e.m.index.read
	e.m.index.read = func(context.Context, func(db.DBTX) error) error { return errors.New("database down") }
	h := e.m.Health(t.Context())
	if h.Worst() != core.StateDegraded || healthtest.Problems(&h) != "Tags not loaded: none answered yet" {
		t.Errorf("health %+v", h)
	}
	e.m.index.read = read
	if h := e.m.Health(t.Context()); h.Worst() != core.StateOK || e.m.index.get() == nil {
		t.Errorf("health %+v after the database is back", h)
	}
}

func TestStepShadow(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.create("cf", "Cloudflare")
	e.set.change(func(s *Settings) { s.Shadow, s.Cooldown = true, 0 })
	e.start()
	if v := e.step(chanA, "!CF"); v != core.Pass {
		t.Errorf("shadow verdict %v", v)
	}
	e.settle()
	if len(e.sent()) != 0 {
		t.Error("shadow mode sent a message")
	}
	if !strings.Contains(e.logs.String(), `level=INFO msg="would answer tag" module=tags tag=cf`) {
		t.Errorf("log lacks the shadow line:\n%s", e.logs)
	}
	call := shadowlog.Entry{
		Kind: shadowlog.KindTag, Channel: chanA, Message: shadowlogtest.AnyMessage, Content: "!CF", Users: []snowflake.ID{memberID},
		Detail: shadowlog.Detail{Name: "cf", Text: "Cloudflare"},
	}
	e.would.Want(t, call)
	// Within the minute: counted, at Debug only. After it: one Info line with the count.
	for range 3 {
		e.step(chanA, "!cf")
	}
	call.Content = "!cf"
	e.would.Want(t, call, call, call) // every one, whatever the log line's throttle
	if n := strings.Count(e.logs.String(), `level=INFO msg="would answer tag"`); n != 1 {
		t.Errorf("%d Info lines within the minute:\n%s", n, e.logs)
	}
	if n := strings.Count(e.logs.String(), `level=DEBUG msg="would answer tag"`); n != 3 {
		t.Errorf("%d Debug lines:\n%s", n, e.logs)
	}
	e.clk.advance(reply.LogEvery)
	e.step(chanA, "!cf")
	if !strings.Contains(e.logs.String(), `unlogged=3`) {
		t.Errorf("no summary of the unlogged calls:\n%s", e.logs)
	}
	if h := e.m.Health(t.Context()); !slices.Equal(h.Silent, []string{"tags.shadow"}) {
		t.Errorf("health %+v", h)
	}
}

// TestStepShadowAsOn: a silent call is recorded only where On would answer: not in its own cooldown or
// that of an answer in the channel, in a paused channel, or with nothing to send. It holds no answer up.
func TestStepShadowAsOn(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.create("cf", "Cloudflare")
	e.create("args", "{args}")
	e.set.change(func(s *Settings) { s.Shadow = true })
	e.start()
	step := func(name string, ch snowflake.ID, content string, want int) {
		t.Helper()
		if v := e.step(ch, content); v != core.Pass {
			t.Errorf("%s: verdict %v", name, v)
		}
		if n := len(e.would.Take()); n != want {
			t.Errorf("%s: %d entries, want %d", name, n, want)
		}
	}
	step("empty", chanA, "!args", 0)
	step("first", chanA, "!cf", 1)
	step("in its cooldown", chanA, "!cf", 0)
	step("another channel", chanB, "!cf", 1)
	e.clk.advance(5 * time.Second)
	step("after it", chanA, "!cf", 1)
	if !e.m.cool.Allow(chanA, chanA, e.clk.now(), 10*time.Second) {
		t.Error("a silent call holds an answer up")
	}
	e.clk.advance(5 * time.Second)
	step("in an answer's cooldown", chanA, "!cf", 0)
	e.m.cool.Pause(chanB, e.clk.now())
	step("paused", chanB, "!cf", 0)
	e.settle()
	if len(e.sent()) != 0 {
		t.Error("sent a message")
	}
}

// TestStepModuleShadow: in module Shadow (ADR 0020 §1) the prefix logs and passes whatever
// tags.shadow says (here off), and health names no silent switch: the host shows the mode.
func TestStepModuleShadow(t *testing.T) {
	t.Parallel()
	for _, inner := range []bool{false, true} {
		e := newEnv(t)
		e.create("cf", "Cloudflare")
		e.set.change(func(s *Settings) { s.Shadow = inner })
		e.m.EnterShadow()
		e.start()
		if v := e.step(chanA, "!cf"); v != core.Pass {
			t.Errorf("tags.shadow %v: verdict %v, want pass", inner, v)
		}
		e.settle()
		if len(e.sent()) != 0 {
			t.Errorf("tags.shadow %v: Shadow sent a message", inner)
		}
		if !strings.Contains(e.logs.String(), `msg="would answer tag"`) {
			t.Errorf("tags.shadow %v: log lacks the shadow line:\n%s", inner, e.logs)
		}
		if n := len(e.would.Take()); n != 1 {
			t.Errorf("tags.shadow %v: %d shadow log entries", inner, n)
		}
		if h := e.m.Health(t.Context()); len(h.Silent) != 0 {
			t.Errorf("tags.shadow %v: silent %q in Shadow", inner, h.Silent)
		}
	}
}

func TestStepReplies(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.create("cf", "Hi {user} ({mention}) in {channel}: {args} @everyone <@&1>", "cloudflare")
	e.start()
	if v := e.step(chanA, "!Cloudflare  why <@&2> ", msgOpts{nick: "*Nick*"}); v != core.Claim {
		t.Fatalf("verdict %v", v)
	}
	e.settle()
	got := e.rest.Created()
	if len(got) != 1 || got[0].ChannelID != chanA {
		t.Fatalf("created %+v", got)
	}
	want := "Hi \\*Nick\\* (<@" + memberID.String() + ">) in <#" + chanA.String() + ">: why <@&2> @everyone <@&1>"
	mc := got[0].Message
	if mc.Content != want || mc.MessageReference != nil {
		t.Errorf("content %q ref %v, want %q", mc.Content, mc.MessageReference, want)
	}
	if !reflect.DeepEqual(mc.AllowedMentions, &discord.AllowedMentions{Users: []snowflake.ID{memberID}}) {
		t.Errorf("allowed mentions %+v", mc.AllowedMentions)
	}
	if !got[0].HasDeadline {
		t.Error("send without a deadline")
	}
	if tag, _ := e.tag(id); tag.Uses != 1 {
		t.Errorf("uses %d", tag.Uses)
	}
}

func TestStepReplyReference(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.create("cf", "Cloudflare")
	e.set.change(func(s *Settings) { s.Cooldown = 0 })
	e.start()
	const ref = snowflake.ID(1215000000000000900)
	e.step(chanA, "!cf", msgOpts{typ: discord.MessageTypeReply, reference: ref})
	e.settle()
	sent := e.sent()
	if len(sent) != 1 || sent[0].MessageReference == nil || *sent[0].MessageReference.MessageID != ref {
		t.Fatalf("sent %+v", sent)
	}
	if sent[0].AllowedMentions.RepliedUser {
		t.Error("the reply pings its author")
	}
	// The message it replies to is gone: sent again without the reference.
	e.rest.FailWhere(discordtest.MethodCreateMessage, unknownReference(), func(c discordtest.Call) bool {
		return c.Message.MessageReference != nil
	})
	e.step(chanA, "!cf", msgOpts{typ: discord.MessageTypeReply, reference: ref})
	e.settle()
	sent = e.sent()
	if len(sent) != 3 || sent[1].MessageReference == nil || sent[2].MessageReference != nil || sent[2].Content != "Cloudflare" {
		t.Errorf("after an unknown reference: %+v", sent)
	}
	// A default message's reference (a forward, a pin notice) is no reply.
	e.step(chanA, "!cf", msgOpts{reference: ref})
	e.settle()
	if sent = e.sent(); sent[len(sent)-1].MessageReference != nil {
		t.Error("a default message got a reply")
	}
}

// asker is the member a call replies to in the reply ping tests.
const asker = snowflake.ID(1215000000000000024)

// TestStepReplyPing: a call sent as a reply pings the replied member with reply_ping on; never
// with it off, nor a bot, a webhook or the caller themself.
func TestStepReplyPing(t *testing.T) {
	t.Parallel()
	const ref = snowflake.ID(1215000000000000900)
	member := &discord.User{ID: asker, Username: "asker"}
	for _, tt := range []struct {
		name    string
		off     bool
		author  *discord.User
		webhook bool
		ping    bool
	}{
		{"member", false, member, false, true},
		{"reply_ping off", true, member, false, false},
		{"bot", false, &discord.User{ID: asker, Username: "bot", Bot: true}, false, false},
		{"webhook", false, member, true, false},
		{"system", false, &discord.User{ID: asker, Username: "system", System: true}, false, false},
		{"caller", false, &discord.User{ID: memberID, Username: "someone"}, false, false},
		{"author unknown", false, nil, false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.create("cf", "Cloudflare")
			e.set.change(func(s *Settings) { s.ReplyPing = !tt.off })
			e.start()
			e.step(chanA, "!cf", msgOpts{typ: discord.MessageTypeReply, reference: ref, refAuthor: tt.author, refWebhook: tt.webhook})
			e.settle()
			sent := e.sent()
			if len(sent) != 1 || sent[0].MessageReference == nil || *sent[0].MessageReference.MessageID != ref {
				t.Fatalf("sent %+v", sent)
			}
			want := discord.AllowedMentions{RepliedUser: tt.ping}
			if got := sent[0].AllowedMentions; !reflect.DeepEqual(*got, want) || sent[0].Content != "Cloudflare" {
				t.Errorf("content %q allowed mentions %+v, want %+v", sent[0].Content, *got, want)
			}
		})
	}
}

// TestStepReplyPingUnknownReference: when the replied message is gone, the reply goes out
// without its reference and the member it would have pinged is mentioned first, the only user
// pinged besides the caller's {mention}; the whole stays within 2000 units.
func TestStepReplyPingUnknownReference(t *testing.T) {
	t.Parallel()
	const ref = snowflake.ID(1215000000000000900)
	long := strings.Repeat("a", maxMessage)
	for _, tt := range []struct {
		name, body, want string
		users            []snowflake.ID
	}{
		{"plain", "Cloudflare", "<@" + asker.String() + "> Cloudflare", []snowflake.ID{asker}},
		{"with mention", "Hi {mention}", "<@" + asker.String() + "> Hi <@" + memberID.String() + ">", []snowflake.ID{memberID, asker}},
		{"heading", "# Cloudflare", "<@" + asker.String() + ">\n# Cloudflare", []snowflake.ID{asker}},
		{"quote", "> Cloudflare", "<@" + asker.String() + ">\n> Cloudflare", []snowflake.ID{asker}},
		{"numbered", "1. Cloudflare", "<@" + asker.String() + ">\n1. Cloudflare", []snowflake.ID{asker}},
		{"hashtag-like", "#general", "<@" + asker.String() + "> #general", []snowflake.ID{asker}},
		{"long", long, "<@" + asker.String() + "> " + strings.Repeat("a", maxMessage-len("<@"+asker.String()+"> ")-1) + "…", []snowflake.ID{asker}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.create("cf", tt.body)
			e.set.change(func(s *Settings) { s.ReplyPing = true })
			e.start()
			e.rest.FailWhere(discordtest.MethodCreateMessage, unknownReference(), func(c discordtest.Call) bool {
				return c.Message.MessageReference != nil
			})
			e.step(chanA, "!cf", msgOpts{typ: discord.MessageTypeReply, reference: ref, refAuthor: &discord.User{ID: asker, Username: "asker"}})
			e.settle()
			sent := e.sent()
			if len(sent) != 2 || sent[0].MessageReference == nil || !sent[0].AllowedMentions.RepliedUser {
				t.Fatalf("sent %+v", sent)
			}
			mc := sent[1]
			if mc.MessageReference != nil || mc.Content != tt.want {
				t.Errorf("retry ref %v content %q, want %q", mc.MessageReference, mc.Content, tt.want)
			}
			if n := discordfmt.Units(mc.Content); n > maxMessage {
				t.Errorf("retry is %d units", n)
			}
			if want := (discord.AllowedMentions{Users: tt.users}); !reflect.DeepEqual(*mc.AllowedMentions, want) {
				t.Errorf("retry allowed mentions %+v, want %+v", *mc.AllowedMentions, want)
			}
			if first := sent[0].AllowedMentions.Users; tt.name == "with mention" && !slices.Equal(first, []snowflake.ID{memberID}) {
				t.Errorf("first send's users %v", first)
			}
		})
	}
}

func TestStepCooldown(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.create("cf", "Cloudflare")
	e.create("ua", "User agent")
	e.start()
	if e.step(chanA, "!cf") != core.Claim || e.step(chanA, "!ua") != core.Claim || e.step(chanB, "!ua") != core.Claim {
		t.Fatal("a tag call passed")
	}
	e.settle()
	if n := len(e.sent()); n != 2 {
		t.Fatalf("%d sent, want one per channel", n)
	}
	e.clk.advance(5*time.Second - time.Nanosecond)
	e.step(chanA, "!cf")
	e.settle()
	if n := len(e.sent()); n != 2 {
		t.Fatalf("%d sent inside the cooldown", n)
	}
	e.clk.advance(time.Nanosecond)
	e.step(chanA, "!cf")
	e.settle()
	if n := len(e.sent()); n != 3 {
		t.Fatalf("%d sent after the cooldown", n)
	}
	// Only sent calls count as uses.
	if tag, _ := e.tag(id); tag.Uses != 2 {
		t.Errorf("uses %d, want 2", tag.Uses)
	}
	if !strings.Contains(e.logs.String(), `msg="tag call in cooldown"`) {
		t.Error("no cooldown log line")
	}
}

// TestStepEmpty: a tag that comes out empty claims its call and starts no cooldown.
func TestStepEmpty(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.create("say", " {args}")
	e.start()
	if e.step(chanA, "!say") != core.Claim {
		t.Error("the call passed")
	}
	e.step(chanA, "!say hi")
	e.settle()
	if got := e.sent(); len(got) != 1 {
		t.Errorf("%d sent", len(got))
	}
	if tag, _ := e.tag(id); tag.Uses != 1 {
		t.Errorf("uses %d", tag.Uses)
	}
}

func TestStepMissingPermissionsPauses(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.create("cf", "Cloudflare")
	e.set.change(func(s *Settings) { s.Cooldown = 0 })
	e.start()
	e.rest.FailWhere(discordtest.MethodCreateMessage, restErr(http.StatusForbidden, rest.JSONErrorCodeLackPermissionsToPerformAction, ""),
		func(c discordtest.Call) bool { return c.ChannelID == chanA })
	e.step(chanA, "!cf")
	e.settle()
	if !strings.Contains(e.logs.String(), "tag replies paused: missing permissions") {
		t.Errorf("no pause warning:\n%s", e.logs)
	}
	if h := e.m.Health(t.Context()); healthtest.Figure(&h, "Paused channels") != "1" {
		t.Errorf("health %+v", h)
	}
	calls := len(e.rest.Calls())
	if v := e.step(chanA, "!cf"); v != core.Claim {
		t.Errorf("paused channel verdict %v", v)
	}
	e.step(chanB, "!cf")
	e.settle()
	if got := e.rest.Calls()[calls:]; len(got) != 1 || got[0].ChannelID != chanB {
		t.Errorf("calls while chanA paused: %+v", got)
	}
	e.clk.advance(reply.PauseFor)
	e.step(chanA, "!cf")
	e.settle()
	if got := e.rest.Calls(); got[len(got)-1].ChannelID != chanA {
		t.Error("chanA still paused after PauseFor")
	}
}

func TestStepFailedSendReleasesCooldown(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.create("cf", "Cloudflare")
	e.start()
	var failed atomic.Bool
	e.rest.FailWhere(discordtest.MethodCreateMessage, restErr(http.StatusBadRequest, rest.JSONErrorCodeInvalidFormBody, `{}`),
		func(discordtest.Call) bool { return !failed.Swap(true) })
	e.step(chanA, "!cf")
	e.settle()
	e.step(chanA, "!cf")
	e.settle()
	created := e.rest.Created()
	if len(created) != 2 {
		t.Fatalf("created %d, want the failed one and a second at once", len(created))
	}
	if tag, _ := e.tag(id); tag.Uses != 1 {
		t.Errorf("uses %d, want only the sent one", tag.Uses)
	}
}

// TestStepExpiredReplyReleasesCooldown: a reply queued past MaxAge is dropped unsent and gives
// the channel's cooldown back.
func TestStepExpiredReplyReleasesCooldown(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.create("cf", "Cloudflare")
	e.set.change(func(s *Settings) { s.Cooldown = maxCooldown })
	e.step(chanA, "!cf")
	e.clk.advance(replyMaxAge + time.Second)
	e.start()
	e.settle()
	if n := len(e.sent()); n != 0 {
		t.Fatalf("expired reply sent (%d)", n)
	}
	if st := e.m.queue.Stats(); st.Expired != 1 {
		t.Errorf("stats %+v", st)
	}
	e.step(chanA, "!cf")
	e.settle()
	if n := len(e.sent()); n != 1 {
		t.Errorf("after the drop: %d sent, want 1", n)
	}
}

// TestStepNeverCallsDiscord is the seam test of ADR 0014 §2: with no jobs started, the chain
// step makes no REST call on any path (hit, cooldown, reply, miss, shadow); Drain sends the
// queued replies afterwards.
func TestStepNeverCallsDiscord(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.create("cf", "Cloudflare")
	done := e.rest.Forbid(t)
	e.step(chanA, "!cf")
	e.step(chanA, "!cf")
	e.step(chanB, "!cf", msgOpts{typ: discord.MessageTypeReply, reference: 5})
	e.step(chanB, "!nope")
	e.set.change(func(s *Settings) { s.Shadow = true })
	e.step(threadA, "!cf")
	done()
	if n := len(e.rest.Calls()); n != 0 {
		t.Fatalf("%d calls inside the window", n)
	}
	if err := e.m.Drain(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := len(e.sent()); n != 2 {
		t.Errorf("Drain sent %d, want 2", n)
	}
}

func TestHealth(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.create("cf", "x")
	e.set.change(func(s *Settings) { s.Prefix = "" })
	cases := []healthtest.Case{{Name: "prefix off", Health: e.m.Health(t.Context())}}
	e.set.change(func(s *Settings) { s.Prefix, s.Shadow = "!", true })
	e.m.queue.Enqueue(t.Context(), actionq.Item{Key: 1, Size: 1 << 10})
	e.m.deleteFails.Add(2)
	e.m.accessMisses.Add(1)
	cases = append(cases, healthtest.Case{Name: "prefix silent, a reply waiting", Health: e.m.Health(t.Context())})
	e.m.index = newIndex(discordtest.GuildID, func(context.Context, func(db.DBTX) error) error { return errors.New("database down") })
	healthtest.Golden(t, append(cases, healthtest.Case{Name: "not loaded", Health: e.m.Health(t.Context())}))
}

func TestStepSuppressesEmbedsOfLinksInArgs(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.create("say", "You said: {args}")
	e.start()
	e.step(chanA, "!say https://example.com")
	e.settle()
	e.clk.advance(time.Minute)
	e.step(chanA, "!say hello")
	e.settle()
	got := e.rest.Created()
	if len(got) != 2 {
		t.Fatalf("created %+v", got)
	}
	if f := got[0].Message.Flags; f != discord.MessageFlagSuppressEmbeds {
		t.Errorf("link in args: flags %v", f)
	}
	if f := got[1].Message.Flags; f != 0 {
		t.Errorf("no link: flags %v", f)
	}
}
