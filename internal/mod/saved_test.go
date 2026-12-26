package mod

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/logtest"
)

const (
	helperRole = snowflake.ID(1215000000000000040) // picked for the saved commands, no Discord permission
	otherRole  = snowflake.ID(1215000000000000041) // picked beside it
	helperID   = snowflake.ID(1215000000000000060) // holds helperRole
	helper2ID  = snowflake.ID(1215000000000000061)
	kickRole   = snowflake.ID(1215000000000000042) // may use /kick alone
	chatID     = snowflake.ID(1215000000000000070) // where the calls are
)

// callID is the calls' message ID, sent at testNow.
func callID() snowflake.ID { return snowflake.New(testNow()) }

// savedREST is Discord with the members' timeouts and kicks kept: what UpdateMember sets, GetMember
// returns, and whom RemoveMember kicked is gone until they are back.
type savedREST struct {
	discordREST

	mu    sync.Mutex
	until map[snowflake.ID]*time.Time
	gone  map[snowflake.ID]bool
}

func (r *savedREST) RemoveMember(guild, user snowflake.ID, opts ...rest.RequestOpt) error {
	err := r.discordREST.RemoveMember(guild, user, opts...)
	if err == nil {
		r.setGone(user, true)
	}
	return err
}

func (r *savedREST) setGone(user snowflake.ID, gone bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.gone[user] = gone
}

func (r *savedREST) UpdateMember(guild, user snowflake.ID, mu discord.MemberUpdate, opts ...rest.RequestOpt) (*discord.Member, error) {
	m, err := r.discordREST.UpdateMember(guild, user, mu, opts...)
	if err == nil {
		r.setUntil(user, mu.CommunicationDisabledUntil.Value)
	}
	return m, err
}

func (r *savedREST) GetMember(guild, user snowflake.ID, opts ...rest.RequestOpt) (*discord.Member, error) {
	m, err := r.discordREST.GetMember(guild, user, opts...)
	if err == nil {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.gone[user] {
			return nil, discordtest.ErrUnknownMember
		}
		m.CommunicationDisabledUntil = r.until[user]
	}
	return m, err
}

func (r *savedREST) setUntil(user snowflake.ID, until *time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.until[user] = until
}

// liveSettings is the module's settings, changed by a test.
type liveSettings struct{ p atomic.Pointer[Settings] }

func (s *liveSettings) Current() Settings { return *s.p.Load() }

// savedEnv is the module with savedDefaults, and two helpers and a plain member Discord knows.
type savedEnv struct {
	testEnv
	discord *savedREST
	set     *liveSettings
}

// savedDefaults are timeouts "calm" (1h) and "Quiet" (10m, for nobody but who may use /timeout), warnings
// "spam" and "noise" and kicks "bye" and "leave"; all but Quiet for helperRole and otherRole.
func savedDefaults() []SavedCommand {
	picked := []snowflake.ID{helperRole, otherRole}
	return []SavedCommand{
		{Name: "calm", Command: ActionTimeout, Duration: time.Hour, Reason: "See <#1215000000000000071>, @everyone", Roles: picked},
		{Name: "Quiet", Command: ActionTimeout, Duration: 10 * time.Minute},
		{Name: "spam", Command: ActionWarn, Reason: "No *spam* in <#1215000000000000071>", Roles: picked},
		{Name: "noise", Command: ActionWarn, Duration: 5 * time.Second, Reason: "Too loud", Roles: picked},
		{Name: "bye", Command: ActionKick, Reason: "Compromised account", Roles: picked},
		{Name: "leave", Command: ActionKick, Roles: picked},
	}
}

func newSavedEnv(t *testing.T, o envOpts) savedEnv {
	t.Helper()
	e := savedEnv{set: &liveSettings{}, discord: &savedREST{until: map[snowflake.ID]*time.Time{}, gone: map[snowflake.ID]bool{}}}
	e.set.p.Store(&Settings{SavedCommands: savedDefaults()})
	o.own = e.set
	o.rest = func(r discordREST) discordREST {
		e.discord.discordREST = r
		return e.discord
	}
	e.testEnv = newEnvWith(t, o)
	for id, pos := range map[snowflake.ID]int{helperRole: 2, otherRole: 1} {
		e.client.Caches.AddRole(discord.Role{ID: id, GuildID: discordtest.GuildID, Position: pos})
	}
	e.client.Caches.AddRole(discord.Role{ID: kickRole, GuildID: discordtest.GuildID, Position: 3, Permissions: discord.PermissionKickMembers})
	e.rest.SetMember(memberOf(helperID, helperRole))
	e.rest.SetMember(memberOf(helper2ID, otherRole))
	e.rest.SetMember(memberOf(memberID))
	return e
}

func memberOf(id snowflake.ID, roles ...snowflake.ID) discord.Member {
	return discord.Member{User: discord.User{ID: id, Username: "u" + id.String()[17:]}, GuildID: discordtest.GuildID, RoleIDs: roles}
}

// savedMsg is content by m; replyTo makes it a reply to that message, a zero one to a message gone.
func savedMsg(m discord.Member, content string, replyTo ...discord.Message) discord.Message {
	msg := discord.Message{ID: callID(), ChannelID: chatID, Content: content, Author: m.User, Member: &m}
	if len(replyTo) > 0 {
		msg.Type = discord.MessageTypeReply
		msg.MessageReference = &discord.MessageReference{MessageID: ptr(snowflake.ID(5))}
		if replyTo[0].ID != 0 {
			msg.ReferencedMessage = &replyTo[0]
		}
	}
	return msg
}

// step runs the chain step on msg.
func (e savedEnv) step(t *testing.T, msg discord.Message) core.Verdict {
	t.Helper()
	v, err := e.mod.OnMessage(t.Context(), &core.Message{Event: discordtest.GuildMessage(e.client, msg)})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// settle waits until the queue has nothing left to run.
func (e savedEnv) settle(t *testing.T) {
	t.Helper()
	select {
	case <-e.mod.savedQueue.Settled():
	case <-time.After(30 * time.Second):
		t.Fatal("the queue never settled")
	}
}

// call is step with a message by m that must be claimed, and the answer to it.
func (e savedEnv) call(t *testing.T, msg discord.Message) discord.MessageCreate {
	t.Helper()
	before := len(e.answers())
	if v := e.step(t, msg); v != core.Claim {
		t.Fatalf("%q: verdict %v, want claim", msg.Content, v)
	}
	e.settle(t)
	all := e.answers()
	if len(all) != before+1 {
		t.Fatalf("%q: %d answers, want one", msg.Content, len(all)-before)
	}
	return *all[before].Message
}

// answers are the messages sent where the calls are.
func (e savedEnv) answers() []discordtest.Call {
	return slices.DeleteFunc(e.rest.Created(), func(c discordtest.Call) bool { return c.ChannelID != chatID })
}

// timeouts are the timeouts Discord was asked for, kicks the kicks.
func (e savedEnv) timeouts() []discordtest.Call { return e.asked(discordtest.MethodUpdateMember) }
func (e savedEnv) kicks() []discordtest.Call    { return e.asked(discordtest.MethodRemoveMember) }

// asked are the calls of method.
func (e savedEnv) asked(method string) []discordtest.Call {
	return slices.DeleteFunc(e.rest.Calls(), func(c discordtest.Call) bool { return c.Method != method })
}

// dms are the direct messages sent.
func (e savedEnv) dms() []discordtest.Call {
	return slices.DeleteFunc(e.rest.Created(), func(c discordtest.Call) bool { return c.ChannelID == chatID || c.ChannelID == modLog })
}

func (e savedEnv) cases(t *testing.T) []cases.Case {
	t.Helper()
	all, err := e.svc.Search(t.Context(), e.pool, discordtest.GuildID, cases.Filter{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	return all
}

// queue is the queue in the module's health.
func (e savedEnv) queue(t *testing.T) core.QueueHealth {
	t.Helper()
	h := e.mod.Health(t.Context())
	i := slices.IndexFunc(h.Queues, func(q core.QueueHealth) bool { return q.Label.ID == msgHealthSaved().ID })
	if i < 0 {
		t.Fatalf("not in health: %+v", h.Queues)
	}
	return h.Queues[i]
}

func mention(id snowflake.ID) string { return "<@" + id.String() + ">" }

// TestSavedTimeout: a helper without Moderate Members times a member out for the saved length and
// reason: the case, the DM and the answer as /timeout's, the reason's channel mention whole.
func TestSavedTimeout(t *testing.T) {
	t.Parallel()
	e := newSavedEnv(t, envOpts{})
	got := e.call(t, savedMsg(memberOf(helperID, helperRole), "!calm "+mention(memberID)+" please, "+mention(helper2ID)))
	until := testNow().Add(time.Hour)
	want := discord.MessageCreate{
		Content:          mention(memberID) + " Timed out until " + discordfmt.Full(until) + ".\nSee <#1215000000000000071>, @everyone",
		AllowedMentions:  &discord.AllowedMentions{Users: []snowflake.ID{memberID}},
		MessageReference: &discord.MessageReference{MessageID: ptr(callID())},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("answer %+v\nwant %+v", got, want)
	}
	calls := e.timeouts()
	if len(calls) != 1 || calls[0].UserID != memberID || !calls[0].Member.CommunicationDisabledUntil.Value.Equal(until) ||
		calls[0].Reason != "By u60: See <#1215000000000000071>, @everyone" {
		t.Fatalf("timeouts %+v", calls)
	}
	all := e.cases(t)
	if len(all) != 1 {
		t.Fatalf("%d cases, want 1", len(all))
	}
	c := all[0]
	if c.Action != cmdTimeout || c.TargetID != memberID || c.ModeratorID != helperID || c.Source != cases.SourceBot || c.DM != cases.DMSent ||
		c.ExpiresAt == nil || !c.ExpiresAt.Equal(until) || c.Reason != "See <#1215000000000000071>, @everyone" {
		t.Errorf("case %+v", c)
	}
	if got := cases.PostEmbeds(c); !strings.Contains(fmt.Sprintf("%+v", got), "See <#1215000000000000071>, @everyone") {
		t.Errorf("the case's embed breaks the channel mention: %+v", got)
	}
	dm := slices.IndexFunc(e.rest.Created(), func(c discordtest.Call) bool { return c.ChannelID != chatID && c.ChannelID != modLog })
	if dm < 0 || !strings.Contains(e.rest.Created()[dm].Message.Embeds[0].Description, "See <#1215000000000000071>, @everyone") {
		t.Errorf("the DM (call %d) breaks the channel mention", dm)
	}
	if slices.Contains(e.rest.Methods(), discordtest.MethodDeleteMessage) {
		t.Error("the call was deleted")
	}
}

// TestSavedAccess: each of the picked roles and mod.timeout open a saved command that times out; anyone else's
// call passes without an answer, as a member whose roles aren't cached.
func TestSavedAccess(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		roles []snowflake.ID
		word  string
		want  core.Verdict
	}{
		{"a picked role", []snowflake.ID{helperRole}, "calm", core.Claim},
		{"the other picked role", []snowflake.ID{midRole, otherRole}, "calm", core.Claim},
		{"mod.timeout", []snowflake.ID{modRole}, "calm", core.Claim},
		{"mod.timeout, no roles picked", []snowflake.ID{modRole}, "quiet", core.Claim},
		{"a role of another", []snowflake.ID{helperRole}, "quiet", core.Pass},
		{"in Moderators without Moderate Members", []snowflake.ID{bareMod}, "calm", core.Pass},
		{"neither", []snowflake.ID{midRole}, "calm", core.Pass},
		{"no roles", nil, "calm", core.Pass},
		{"a role not cached", []snowflake.ID{helperRole, unknown}, "calm", core.Pass},
		{"no such name", []snowflake.ID{modRole}, "calmer", core.Pass},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newSavedEnv(t, envOpts{})
			if v := e.step(t, savedMsg(memberOf(helperID, tt.roles...), "!"+tt.word+" "+mention(memberID))); v != tt.want {
				t.Fatalf("verdict %v, want %v", v, tt.want)
			}
			e.settle(t)
			want := 0
			if tt.want == core.Claim {
				want = 1
			}
			if got, answers := len(e.timeouts()), len(e.answers()); got != want || answers != want {
				t.Errorf("%d timeouts, %d answers; want %d", got, answers, want)
			}
		})
	}
}

// TestSavedRefusals: the core's refusals by a caller without Moderate Members, whose own rank isn't
// compared: a cosmetic role above theirs doesn't protect a member. Nothing is done, nobody pinged.
func TestSavedRefusals(t *testing.T) {
	t.Parallel()
	const bot, gone, nobody = snowflake.ID(1215000000000000091), snowflake.ID(1215000000000000092), snowflake.ID(1215000000000000093)
	for _, tt := range []struct {
		name   string
		target snowflake.ID
		member *discord.Member
		want   string // "" for done
	}{
		{"a cosmetic role above the caller's", memberID, ptr(memberOf(memberID, midRole)), ""},
		{"themselves", helperID, nil, "Not for yourself."},
		{"a bot", bot, &discord.Member{User: discord.User{ID: bot, Bot: true}}, "Not for bots."},
		{"the owner", ownerID, ptr(memberOf(ownerID)), "Not for the server owner."},
		{"not a member", gone, nil, "Not a member."},
		{"no such account", nobody, nil, "Not a member."},
		{"protected", memberID, ptr(memberOf(memberID, staffRole)), "No mod actions on this member."},
		{"the same picked role", memberID, ptr(memberOf(memberID, helperRole)), "No mod actions on this member."},
		{"another picked role", memberID, ptr(memberOf(memberID, otherRole)), "No mod actions on this member."},
		{"mod.timeout", memberID, ptr(memberOf(memberID, modRole)), "No mod actions on this member."},
		{"above the bot", memberID, ptr(memberOf(memberID, highRole)), "Role not below the bot's."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newSavedEnv(t, envOpts{})
			e.rest.SetUser(discord.User{ID: gone})
			e.rest.FailWhere(discordtest.MethodGetUser, &rest.Error{Code: rest.JSONErrorCodeUnknownUser},
				func(c discordtest.Call) bool { return c.UserID == nobody })
			if tt.member != nil {
				e.rest.SetMember(*tt.member)
			}
			got := e.call(t, savedMsg(memberOf(helperID, helperRole), "!calm "+mention(tt.target)))
			if tt.want == "" {
				if len(e.timeouts()) != 1 {
					t.Errorf("not timed out: %q", got.Content)
				}
				return
			}
			if got.Content != tt.want || !reflect.DeepEqual(got.AllowedMentions, &discord.AllowedMentions{}) {
				t.Errorf("answer %q pinging %+v, want %q and nobody", got.Content, got.AllowedMentions, tt.want)
			}
			if len(e.timeouts()) != 0 || len(e.cases(t)) != 0 {
				t.Error("something was done")
			}
		})
	}
}

// TestSavedModeratorTimedOut: a member who may use the command is no target while timed out either,
// when Discord takes their permissions. On the real clock, by which the cache tells who is timed out.
func TestSavedModeratorTimedOut(t *testing.T) {
	t.Parallel()
	for name, role := range map[string]snowflake.ID{"spam": bareMod, "calm": modRole, "bye": kickRole} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newSavedEnv(t, envOpts{now: time.Now})
			e.rest.SetMember(memberOf(memberID, role))
			e.discord.setUntil(memberID, ptr(time.Now().Add(5*time.Minute)))
			msg := savedMsg(memberOf(helperID, helperRole), "!"+name+" "+mention(memberID))
			msg.ID = snowflake.New(time.Now())
			got := e.call(t, msg)
			if want := "No mod actions on this member."; got.Content != want {
				t.Errorf("answer %q, want %q", got.Content, want)
			}
			if len(e.cases(t))+len(e.dms())+len(e.timeouts())+len(e.kicks()) != 0 {
				t.Error("something was done")
			}
		})
	}
}

// TestSavedRankKeptBySlash: /timeout still compares the caller's rank, which a saved timeout leaves
// out.
func TestSavedRankKeptBySlash(t *testing.T) {
	t.Parallel()
	e := newSavedEnv(t, envOpts{})
	mem, err := core.MemberFromCache(e.client.Caches, discordtest.GuildID, helperID, ptr(memberOf(helperID, helperRole)))
	if err != nil {
		t.Fatal(err)
	}
	_, refusal, err := e.mod.PrepareTimeout(t.Context(), Actor{Member: mem}, Target{ID: memberID, Member: ptr(memberOf(memberID, midRole))},
		Options{Duration: "1h"})
	if err != nil || refusal.English() != "Role not below yours." {
		t.Errorf("PrepareTimeout = %q, %v", refusal.English(), err)
	}
}

// TestSavedParsing: whom a call is about.
func TestSavedParsing(t *testing.T) {
	t.Parallel()
	const noMember, oneOnly = "No member given.", "One member only."
	by := func(id snowflake.ID) discord.Message { return discord.Message{ID: 5, Author: discord.User{ID: id}} }
	webhook := by(memberID)
	webhook.WebhookID = ptr(snowflake.ID(6))
	robot := by(memberID)
	robot.Author.Bot = true
	id, second := memberID.String(), helper2ID.String()
	for _, tt := range []struct {
		name, content string
		reply         []discord.Message
		want          string // the refusal, "" for memberID timed out
	}{
		{"mention", "!calm <@" + id + ">", nil, ""},
		{"nickname mention", "!calm <@!" + id + ">", nil, ""},
		{"ID", "!calm " + id, nil, ""},
		{"capitals", "!CALM " + id, nil, ""},
		{"another prefix", "?calm " + id, nil, ""},
		{"longer prefix", "!!calm " + id, nil, ""},
		{"new line", "!calm\n" + id + "\nplease", nil, ""},
		{"mention later in the text", "!calm " + id + " insulted <@" + second + ">", nil, ""},
		{"wins over the reply", "!calm " + id, []discord.Message{by(helper2ID)}, ""},
		{"reply", "!calm", []discord.Message{by(memberID)}, ""},
		{"reply with space", "!calm  ", []discord.Message{by(memberID)}, ""},
		{"reply with text", "!calm is broken", []discord.Message{by(memberID)}, noMember},
		{"alone", "!calm", nil, noMember},
		{"text", "!calm someone", nil, noMember},
		{"short number", "!calm 10", nil, noMember},
		{"number too large", "!calm 99999999999999999999", nil, noMember},
		{"role mention", "!calm <@&" + id + ">", nil, noMember},
		{"reply to a message gone", "!calm", []discord.Message{{}}, noMember},
		{"reply to a webhook", "!calm", []discord.Message{webhook}, "Not for bots."},
		{"reply to a bot", "!calm", []discord.Message{robot}, "Not for bots."},
		{"two mentions", "!calm <@" + id + "> <@" + second + ">", nil, oneOnly},
		{"two mentions in one word", "!calm <@" + id + "><@" + second + ">", nil, oneOnly},
		{"mention, two mentions", "!calm <@" + id + "> <@" + second + "><@" + second + ">", nil, oneOnly},
		{"mention and ID", "!calm <@" + id + "> " + second, nil, oneOnly},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newSavedEnv(t, envOpts{prefix: func() (string, bool) { return "! ? !!", true }})
			got := e.call(t, savedMsg(memberOf(helperID, helperRole), tt.content, tt.reply...))
			if tt.want != "" {
				if got.Content != tt.want || len(e.timeouts()) != 0 || !reflect.DeepEqual(got.AllowedMentions, &discord.AllowedMentions{}) {
					t.Errorf("answer %q pinging %+v, %d timeouts; want %q", got.Content, got.AllowedMentions, len(e.timeouts()), tt.want)
				}
				return
			}
			if calls := e.timeouts(); len(calls) != 1 || calls[0].UserID != memberID {
				t.Errorf("answer %q, timeouts %+v", got.Content, calls)
			}
		})
	}
}

// TestSavedPasses: messages that are no call, claimed ones and those not from a member pass.
func TestSavedPasses(t *testing.T) {
	t.Parallel()
	e := newSavedEnv(t, envOpts{})
	helper := memberOf(helperID, helperRole)
	call := "!calm " + mention(memberID)
	robot := savedMsg(helper, call)
	robot.Author.Bot = true
	webhook := savedMsg(helper, call)
	webhook.WebhookID = ptr(snowflake.ID(6))
	for name, msg := range map[string]discord.Message{
		"talk": savedMsg(helper, "calm down"), "no prefix": savedMsg(helper, "calm "+mention(memberID)), "other prefix": savedMsg(helper, "?calm "+mention(memberID)),
		"space": savedMsg(helper, "! calm"), "not first": savedMsg(helper, "so "+call), "bot": robot, "webhook": webhook,
	} {
		if v := e.step(t, msg); v != core.Pass {
			t.Errorf("%s: verdict %v, want pass", name, v)
		}
	}
	claimed := &core.Message{Event: discordtest.GuildMessage(e.client, savedMsg(helper, call)), Claimed: "antispam"}
	if v, err := e.mod.OnMessage(t.Context(), claimed); v != core.Pass || err != nil {
		t.Errorf("claimed: %v, %v", v, err)
	}
	e.set.p.Store(&Settings{})
	if v := e.step(t, savedMsg(helper, call)); v != core.Pass {
		t.Errorf("none saved: verdict %v, want pass", v)
	}
	e.settle(t)
	if n := len(e.rest.Calls()); n != 0 {
		t.Errorf("%d Discord calls", n)
	}
}

// TestSavedStepNoDiscord: the step itself asks Discord nothing, whatever the call.
func TestSavedStepNoDiscord(t *testing.T) {
	t.Parallel()
	e := newSavedEnv(t, envOpts{})
	e.mod = New(e.deps) // no workers
	done := e.rest.Forbid(t)
	helper := memberOf(helperID, helperRole)
	for _, content := range []string{"!calm " + mention(memberID), "!calm", "!calm " + mention(memberID) + " " + mention(helper2ID)} {
		if v := e.step(t, savedMsg(helper, content)); v != core.Claim {
			t.Errorf("%q: verdict %v, want claim", content, v)
		}
	}
	e.step(t, savedMsg(memberOf(memberID), "!calm "+mention(helperID)))
	done()
	if n := e.queue(t).Waiting; n != 3 {
		t.Errorf("%d queued, want 3", n)
	}
	if err := e.mod.Drain(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := len(e.answers()); n != 3 {
		t.Errorf("Drain answered %d, want 3", n)
	}
}

// TestSavedRunning: a timeout running as long, to a minute, stands; a shorter one is replaced, with
// a case of its own.
func TestSavedRunning(t *testing.T) {
	t.Parallel()
	end := testNow().Add(time.Hour)
	for _, tt := range []struct {
		name  string
		until time.Time
		done  bool
	}{
		{"longer", end.Add(24 * time.Hour), false},
		{"equal", end, false},
		{"under a minute shorter", end.Add(-59 * time.Second), false},
		{"a minute shorter", end.Add(-time.Minute), true},
		{"shorter", testNow().Add(time.Minute), true},
		{"over", testNow().Add(-time.Hour), true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newSavedEnv(t, envOpts{})
			e.discord.setUntil(memberID, &tt.until)
			got := e.call(t, savedMsg(memberOf(helperID, helperRole), "!calm "+mention(memberID)))
			if n := len(e.cases(t)); len(e.timeouts()) != n || (n == 1) != tt.done {
				t.Errorf("%d timeouts, %d cases, want done %v", len(e.timeouts()), n, tt.done)
			}
			if want := "Already timed out until " + discordfmt.Full(tt.until) + "."; !tt.done &&
				(got.Content != want || !reflect.DeepEqual(got.AllowedMentions, &discord.AllowedMentions{})) {
				t.Errorf("answer %q pinging %+v, want %q", got.Content, got.AllowedMentions, want)
			}
		})
	}
}

// TestSavedAtOnce: ten calls at once by two callers give one timeout with one case.
func TestSavedAtOnce(t *testing.T) {
	t.Parallel()
	e := newSavedEnv(t, envOpts{})
	callers := []discord.Member{memberOf(helperID, helperRole), memberOf(helper2ID, otherRole)}
	var wg sync.WaitGroup
	for i := range 10 {
		wg.Go(func() {
			msg := savedMsg(callers[i%2], "!calm "+mention(memberID))
			v, err := e.mod.OnMessage(t.Context(), &core.Message{Event: discordtest.GuildMessage(e.client, msg)})
			if v != core.Claim || err != nil {
				t.Errorf("verdict %v, %v", v, err)
			}
		})
	}
	wg.Wait()
	e.settle(t)
	if n, opened := len(e.timeouts()), len(e.cases(t)); n != 1 || opened != 1 {
		t.Errorf("%d timeouts, %d cases; want one", n, opened)
	}
	done := 0
	for _, c := range e.answers() {
		if strings.Contains(c.Message.Content, "> Timed out") {
			done++
		}
	}
	if n := len(e.answers()); n != 10 || done != 1 {
		t.Errorf("%d answers, %d of them done; want 10 and 1", n, done)
	}
}

// TestSavedFailures: what Discord refuses or doesn't answer; nothing is tried twice.
func TestSavedFailures(t *testing.T) {
	t.Parallel()
	refused := &rest.Error{Response: &http.Response{StatusCode: http.StatusForbidden}, Code: rest.JSONErrorCodeLackPermissionsToPerformAction}
	down := &rest.Error{Response: &http.Response{StatusCode: http.StatusBadGateway}}
	for _, tt := range []struct {
		name, method string
		err          error
		want         string
		tries        int
	}{
		{"member not read", discordtest.MethodGetMember, down, "Discord unavailable. Nothing done.", 0},
		{"refused", discordtest.MethodUpdateMember, refused, "Timeout failed: missing permissions.", 1},
		{"no clear answer", discordtest.MethodUpdateMember, down, "No answer from Discord. Check before trying again.", 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newSavedEnv(t, envOpts{})
			e.rest.Fail(tt.method, tt.err)
			got := e.call(t, savedMsg(memberOf(helperID, helperRole), "!calm "+mention(memberID)))
			if got.Content != tt.want || !reflect.DeepEqual(got.AllowedMentions, &discord.AllowedMentions{}) {
				t.Errorf("answer %q pinging %+v, want %q", got.Content, got.AllowedMentions, tt.want)
			}
			if n := len(e.timeouts()); n != tt.tries || len(e.cases(t)) != 0 {
				t.Errorf("%d tries, %d cases", n, len(e.cases(t)))
			}
			if n := e.queue(t).Failed; n != 1 {
				t.Errorf("health counts %d failed, want 1", n)
			}
		})
	}
}

// TestSavedNoCase: the timeout stands when its case can't be recorded, and the answer says so.
func TestSavedNoCase(t *testing.T) {
	t.Parallel()
	e := newSavedEnv(t, envOpts{})
	if _, err := e.pool.Exec(t.Context(), `ALTER TABLE cases RENAME TO gone`); err != nil {
		t.Fatal(err)
	}
	got := e.call(t, savedMsg(memberOf(helperID, helperRole), "!calm "+mention(memberID)))
	want := mention(memberID) + " Timed out until " + discordfmt.Full(testNow().Add(time.Hour)) + ". Case not opened.\nSee <#1215000000000000071>, @everyone"
	if got.Content != want || !slices.Equal(got.AllowedMentions.Users, []snowflake.ID{memberID}) {
		t.Errorf("answer %q pinging %+v, want %q", got.Content, got.AllowedMentions, want)
	}
}

// TestSavedCallDeleted: the answer goes out without the reference when the call is gone, still
// pinging the member.
func TestSavedCallDeleted(t *testing.T) {
	t.Parallel()
	e := newSavedEnv(t, envOpts{})
	unknownRef := &rest.Error{
		Response: &http.Response{StatusCode: http.StatusBadRequest}, Code: rest.JSONErrorCodeInvalidFormBody,
		Errors: []byte(`{"message_reference":{"_errors":[{"code":"MESSAGE_REFERENCE_UNKNOWN_MESSAGE","message":"Unknown message"}]}}`),
	}
	e.rest.FailWhere(discordtest.MethodCreateMessage, unknownRef, func(c discordtest.Call) bool { return c.Message.MessageReference != nil })
	if v := e.step(t, savedMsg(memberOf(helperID, helperRole), "!calm "+mention(memberID))); v != core.Claim {
		t.Fatal(v)
	}
	e.settle(t)
	got := e.answers()
	if len(got) != 2 || got[1].Message.MessageReference != nil || !slices.Equal(got[1].Message.AllowedMentions.Users, []snowflake.ID{memberID}) ||
		!strings.Contains(got[1].Message.Content, "Timed out until") {
		t.Errorf("answers %+v", got)
	}
}

// TestSavedNotWritable: channels the bot can't write in, or that don't answer, never hold a
// timeout.
func TestSavedNotWritable(t *testing.T) {
	t.Parallel()
	for name, status := range map[string]int{"missing access": http.StatusForbidden, "server error": http.StatusBadGateway} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			logs := &logtest.Log{}
			e := newSavedEnv(t, envOpts{log: logs})
			e.rest.FailWhere(discordtest.MethodCreateMessage, &rest.Error{Response: &http.Response{StatusCode: status}},
				func(c discordtest.Call) bool { return c.ChannelID == chatID })
			const n = 8 // more than pause a route
			for i := range n {
				target := memberOf(snowflake.ID(1215000000000000100 + i))
				e.rest.SetMember(target)
				if v := e.step(t, savedMsg(memberOf(helperID, helperRole), "!calm "+mention(target.User.ID))); v != core.Claim {
					t.Fatal(v)
				}
				e.settle(t)
			}
			if got := len(e.timeouts()); got != n {
				t.Errorf("%d timeouts, want %d", got, n)
			}
			if st := e.queue(t); st.Failed != 0 {
				t.Errorf("%d failed: the timeouts went through", st.Failed)
			}
			if len(logs.Find("saved command not answered")) == 0 {
				t.Error("no line about the answers")
			}
		})
	}
}

// TestSavedAnswerOwnTime: a timeout that uses up the item's time is still answered.
func TestSavedAnswerOwnTime(t *testing.T) {
	t.Parallel()
	e := newSavedEnv(t, envOpts{})
	ctx, cancel := context.WithCancel(t.Context())
	started := e.rest.Block(discordtest.MethodUpdateMember)
	done := make(chan error, 1)
	c := &savedCall{saved: savedDefaults()[0], actor: Actor{Member: core.Member{UserID: helperID}}, channel: chatID, message: callID(), target: memberID}
	go func() { done <- e.mod.runSaved(ctx, c) }()
	<-started
	cancel()
	if err := <-done; err == nil {
		t.Error("no error")
	}
	got := e.answers()
	if len(got) != 1 || got[0].CtxDone || got[0].Message.Content != "No answer from Discord. Check before trying again." {
		t.Errorf("answers %+v", got)
	}
}

// TestSavedOldMessage: a call sent a minute ago or longer, replayed after a lost connection, is
// answered but not done.
func TestSavedOldMessage(t *testing.T) {
	t.Parallel()
	e := newSavedEnv(t, envOpts{})
	msg := savedMsg(memberOf(helperID, helperRole), "!calm "+mention(memberID))
	msg.ID = snowflake.New(testNow().Add(-savedMaxAge))
	if got := e.call(t, msg); got.Content != "Message too old. Nothing done." {
		t.Errorf("answer %q", got.Content)
	}
	if got := e.timeouts(); len(got) != 0 {
		t.Errorf("timeouts %+v", got)
	}
	msg.ID = snowflake.New(testNow().Add(time.Second - savedMaxAge))
	e.call(t, msg)
	if got := e.timeouts(); len(got) != 1 {
		t.Errorf("%d timeouts for a message still new, want 1", len(got))
	}
}

// TestSavedQueueBounds: what the full queue drops and what waits too long isn't done, but counted,
// and the channel is told.
func TestSavedQueueBounds(t *testing.T) {
	t.Parallel()
	var past atomic.Int64
	now := func() time.Time { return testNow().Add(time.Duration(past.Load())) }
	e := newSavedEnv(t, envOpts{now: now})
	e.mod = New(e.deps) // no workers
	for range savedItems + 2 {
		if v := e.step(t, savedMsg(memberOf(helperID, helperRole), "!calm "+mention(memberID))); v != core.Claim {
			t.Fatal(v)
		}
	}
	if st := e.queue(t); st.Waiting != savedItems || st.Dropped != 2 {
		t.Errorf("queued %d, dropped %d", st.Waiting, st.Dropped)
	}
	past.Store(int64(savedMaxAge))
	if err := e.mod.Drain(t.Context()); err != nil {
		t.Fatal(err)
	}
	if q := e.queue(t); q.Dropped != 2 || q.Expired != savedItems {
		t.Errorf("health %+v", q)
	}
	if len(e.rest.Calls()) != 0 {
		t.Errorf("calls %+v", e.rest.Methods())
	}
	e.posts.Flush(t.Context())
	said := e.answers()
	if len(said) != savedItems+2 {
		t.Fatalf("%d calls said not done, want %d", len(said), savedItems+2)
	}
	if m := said[0].Message; m.Content != "Not done, too busy: calm for "+mention(memberID)+"." || len(m.AllowedMentions.Users) != 0 {
		t.Errorf("said %q pinging %+v", m.Content, m.AllowedMentions)
	}
}

// TestSavedHealth: saved commands nothing can call are a problem, linked to the prefixes.
func TestSavedHealth(t *testing.T) {
	t.Parallel()
	var (
		setting = "!"
		reads   = true
	)
	e := newSavedEnv(t, envOpts{prefix: func() (string, bool) { return setting, reads }})
	check := func(want string) {
		t.Helper()
		h := e.mod.Health(t.Context())
		if got := healthtest.Problems(&h); got != want {
			t.Errorf("prefix %q (reads %v): problems %q, want %q", setting, reads, got, want)
		}
		if want != "" && !reflect.DeepEqual(h.Problems[0].Fix, core.FixSetting("tags", "prefix")) {
			t.Errorf("fix %+v", h.Problems[0].Fix)
		}
	}
	check("")
	setting = ""
	check("Prefixes: not set")
	if v := e.step(t, savedMsg(memberOf(helperID, helperRole), "!calm "+mention(memberID))); v != core.Pass {
		t.Errorf("no prefix: verdict %v, want pass", v)
	}
	reads = false
	check("Prefixes: not readable")
	e.set.p.Store(&Settings{})
	check("")
}

// TestSavedRoutes: only its own action's route holds a call; a warning has none.
func TestSavedRoutes(t *testing.T) {
	t.Parallel()
	for command, want := range map[string][]actionq.Route{ActionTimeout: {routeTimeout}, ActionKick: {routeKick}, ActionWarn: nil} {
		if got := savedRoutes(command); !slices.Equal(got, want) {
			t.Errorf("%s: routes %v, want %v", command, got, want)
		}
	}
	cfg := savedConfig(nil)
	if cfg.Workers != 2 || cfg.MaxItems != 100 || cfg.Timeout != 15*time.Second || cfg.MaxAge != time.Minute {
		t.Errorf("config %+v", cfg)
	}
}

func TestSettingsSavedCommands(t *testing.T) {
	t.Parallel()
	ok := SavedCommand{Name: "calm", Command: ActionTimeout, Duration: time.Hour}
	many := make([]snowflake.ID, maxSavedRoles+1)
	for i := range many {
		many[i] = snowflake.ID(1000 + i)
	}
	with := func(fn func(*SavedCommand)) []SavedCommand {
		c := ok
		fn(&c)
		return []SavedCommand{c}
	}
	for _, tt := range []struct {
		name string
		in   []SavedCommand
		want string
	}{
		{"none", nil, ""},
		{"valid", with(func(s *SavedCommand) { s.Reason, s.Roles = "Read the rules", []snowflake.ID{1, 2} }), ""},
		{"bounds", append(with(func(s *SavedCommand) { s.Duration = time.Minute }), SavedCommand{Name: "x", Command: ActionTimeout, Duration: 28*24*time.Hour - time.Minute}), ""},
		{"space", with(func(s *SavedCommand) { s.Name = "calm down" }), `saved_commands.1.name: must not contain " "`},
		{"dots", with(func(s *SavedCommand) { s.Name = ".." }), `saved_commands.1.name: must not contain "."`},
		{"invisible", with(func(s *SavedCommand) { s.Name = "ca\u200blm" }), "saved_commands.1.name: must not contain"},
		{"same without case", append(with(func(*SavedCommand) {}), SavedCommand{Name: "CALM", Command: ActionTimeout, Duration: time.Hour}), "saved_commands.2.name: is the same as in item 1"},
		{"same composed", []SavedCommand{{Name: "é", Command: ActionTimeout, Duration: time.Hour}, {Name: "e\u0301", Command: ActionTimeout, Duration: time.Hour}}, "saved_commands.2.name: is the same as in item 1"},
		{"short", with(func(s *SavedCommand) { s.Duration = 59 * time.Second }), "saved_commands.1.duration: must be between 1m and 27d23h59m"},
		{"long", with(func(s *SavedCommand) { s.Duration = 28 * 24 * time.Hour }), "saved_commands.1.duration: must be between 1m and 27d23h59m"},
		{"a warning", with(func(s *SavedCommand) { s.Command, s.Duration, s.Reason = ActionWarn, 0, "Read the rules" }), ""},
		{"a warning without a reason", with(func(s *SavedCommand) { s.Command = ActionWarn }), "saved_commands.1.reason: must be set when saved_commands.1.command is warn"},
		{"a kick without a reason", with(func(s *SavedCommand) { s.Command = ActionKick }), ""},
		{"a length kept with a warning", with(func(s *SavedCommand) { s.Command, s.Duration, s.Reason = ActionWarn, time.Second, "x" }), ""},
		{"a length kept with a kick", with(func(s *SavedCommand) { s.Command, s.Duration = ActionKick, 90*24*time.Hour }), ""},
		{"same whatever the command", append(with(func(*SavedCommand) {}), SavedCommand{Name: "Calm", Command: ActionKick}), "saved_commands.2.name: is the same as in item 1"},
		{"two lines", with(func(s *SavedCommand) { s.Reason = "a\nb" }), `saved_commands.1.reason: must not contain "\n"`},
		{"a role twice", with(func(s *SavedCommand) { s.Roles = []snowflake.ID{1, 1} }), "saved_commands.1.roles: lists 1 twice"},
		{"many roles", with(func(s *SavedCommand) { s.Roles = many }), "saved_commands.1.roles: must have at most 25 items"},
	} {
		err := Settings{SavedCommands: tt.in}.Validate()
		if (err == nil) != (tt.want == "") || err != nil && !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %v, want %q", tt.name, err, tt.want)
		}
		var fe core.FieldError
		if err != nil && !errors.As(err, &fe) {
			t.Errorf("%s: %T isn't a FieldError", tt.name, err)
		}
	}
}
