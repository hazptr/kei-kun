package mod

import (
	"context"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/cases/casestest"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/discordtest"
)

// The tests of saved warnings and kicks (ADR 0035); saved_test.go has what all commands share.

// TestSavedWarn: a helper warns a member by name: the case, the DM and the answer, which pings them.
func TestSavedWarn(t *testing.T) {
	t.Parallel()
	e := newSavedEnv(t, envOpts{})
	got := e.call(t, savedMsg(memberOf(helperID, helperRole), "!spam "+mention(memberID)))
	want := discord.MessageCreate{
		Content:          mention(memberID) + " Warned.\nNo *spam* in <#1215000000000000071>",
		AllowedMentions:  &discord.AllowedMentions{Users: []snowflake.ID{memberID}},
		MessageReference: &discord.MessageReference{MessageID: ptr(callID())},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("answer %+v\nwant %+v", got, want)
	}
	all, dms := e.cases(t), e.dms()
	if len(all) != 1 || len(dms) != 1 {
		t.Fatalf("%d cases, %d DMs; want one each", len(all), len(dms))
	}
	if c := all[0]; c.Action != ActionWarn || c.TargetID != memberID || c.ModeratorID != helperID || c.Source != cases.SourceBot || c.DM != cases.DMSent ||
		c.ExpiresAt != nil || c.Reason != "No *spam* in <#1215000000000000071>" {
		t.Errorf("case %+v", c)
	}
	if d := dms[0].Message.Embeds[0].Description; !strings.Contains(d, `No \*spam\* in <#1215000000000000071>`) {
		t.Errorf("DM %q", d)
	}
	if len(e.timeouts())+len(e.kicks()) != 0 {
		t.Error("something was done on Discord")
	}
}

// TestSavedKick: a helper without Kick Members kicks a member by mention or ID: the DM first, one
// kick, the case, and an answer with the escaped name that pings nobody.
func TestSavedKick(t *testing.T) {
	t.Parallel()
	for what, word := range map[string]string{"mention": mention(memberID), "ID": memberID.String()} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			e := newSavedEnv(t, envOpts{})
			m := memberOf(memberID)
			m.Nick = ptr("*Some* @everyone")
			e.rest.SetMember(m)
			got := e.call(t, savedMsg(memberOf(helperID, helperRole), "!bye "+word+" again, "+mention(helper2ID)))
			want := "Kicked: " + discordfmt.Inline("*Some* @everyone") + ".\nCompromised account"
			if got.Content != want || strings.Contains(got.Content, "*Some*") || !reflect.DeepEqual(got.AllowedMentions, &discord.AllowedMentions{}) {
				t.Errorf("answer %q pinging %+v, want %q and nobody", got.Content, got.AllowedMentions, want)
			}
			kicks, all := e.kicks(), e.cases(t)
			if len(kicks) != 1 || kicks[0].UserID != memberID || kicks[0].Reason != "By u60: Compromised account" {
				t.Fatalf("kicks %+v", kicks)
			}
			if len(all) != 1 || all[0].Action != ActionKick || all[0].ModeratorID != helperID || all[0].DM != cases.DMSent || all[0].Reason != "Compromised account" {
				t.Errorf("cases %+v", all)
			}
			methods := e.rest.Methods()
			if dm, kick := slices.Index(methods, discordtest.MethodCreateMessage), slices.Index(methods, discordtest.MethodRemoveMember); len(e.dms()) != 1 || dm > kick {
				t.Errorf("no DM before the kick: %v", methods)
			}
		})
	}
}

// TestSavedKickNamed: a kick takes a member named in the message only, from a moderator too; without
// one nothing is asked of Discord but the answer.
func TestSavedKickNamed(t *testing.T) {
	t.Parallel()
	const noMember, oneOnly = "No member given.", "One member only."
	replied := discord.Message{ID: 5, Author: discord.User{ID: memberID}}
	for _, tt := range []struct {
		name, content string
		role          snowflake.ID
		want          string
	}{
		{"reply", "!bye", helperRole, noMember},
		{"reply by who may use /kick", "!bye", kickRole, noMember},
		{"reply with text", "!bye now", helperRole, noMember},
		{"two members", "!bye " + mention(memberID) + " " + mention(helper2ID), helperRole, oneOnly},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newSavedEnv(t, envOpts{})
			got := e.call(t, savedMsg(memberOf(helperID, tt.role), tt.content, replied))
			if got.Content != tt.want || !reflect.DeepEqual(got.AllowedMentions, &discord.AllowedMentions{}) {
				t.Errorf("answer %q pinging %+v, want %q", got.Content, got.AllowedMentions, tt.want)
			}
			if methods := e.rest.Methods(); !slices.Equal(methods, []string{discordtest.MethodCreateMessage}) {
				t.Errorf("Discord calls %v", methods)
			}
		})
	}
	e := newSavedEnv(t, envOpts{})
	e.call(t, savedMsg(memberOf(helperID, helperRole), "!spam", replied))
	if len(e.cases(t)) != 1 {
		t.Error("a reply doesn't warn")
	}
}

// TestSavedCapabilities: each command is opened by its roles and its own capability, not by that of
// another.
func TestSavedCapabilities(t *testing.T) {
	t.Parallel()
	e := newSavedEnv(t, envOpts{})
	e.mod = New(e.deps) // no workers: only who may call is looked at
	for _, tt := range []struct {
		name  string
		roles []snowflake.ID
		want  string // the commands claimed
	}{
		{"a picked role", []snowflake.ID{helperRole}, "warn timeout kick"},
		{"the other picked role", []snowflake.ID{otherRole}, "warn timeout kick"},
		{"mod.warn alone", []snowflake.ID{bareMod}, "warn"},
		{"mod.timeout alone", []snowflake.ID{modRole}, "timeout"},
		{"mod.kick alone", []snowflake.ID{kickRole}, "kick"},
		{"all three", []snowflake.ID{staffRole}, "warn timeout kick"},
		{"none", []snowflake.ID{midRole}, ""},
	} {
		var got []string
		for name, command := range map[string]string{"spam": ActionWarn, "calm": ActionTimeout, "bye": ActionKick} {
			if e.step(t, savedMsg(memberOf(helperID, tt.roles...), "!"+name+" "+mention(memberID))) == core.Claim {
				got = append(got, command)
			}
		}
		slices.Sort(got)
		want := strings.Fields(tt.want)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", tt.name, got, want)
		}
	}
}

// TestSavedTargets: who each command does nothing to. The caller's rank counts for a kick alone, the
// bot's for whatever is done on Discord.
func TestSavedTargets(t *testing.T) {
	t.Parallel()
	const (
		protected = "No mod actions on this member."
		notBelow  = "Role not below yours."
		botRank   = "Role not below the bot's."
		robot     = snowflake.ID(1215000000000000091)
	)
	for _, tt := range []struct {
		name                string
		caller              discord.Member
		target              snowflake.ID
		member              *discord.Member
		warn, timeout, kick string // the refusal, "" for done
	}{
		{"a plain member", memberOf(helperID, helperRole), memberID, ptr(memberOf(memberID)), "", "", ""},
		{"a cosmetic role above the caller's", memberOf(helperID, helperRole), memberID, ptr(memberOf(memberID, midRole)), "", "", notBelow},
		{"a cosmetic role above, the owner calls", memberOf(ownerID, helperRole), memberID, ptr(memberOf(memberID, midRole)), "", "", ""},
		{"above the bot", memberOf(helperID, helperRole), memberID, ptr(memberOf(memberID, highRole)), "", botRank, botRank},
		{"above the bot, the owner calls", memberOf(ownerID, helperRole), memberID, ptr(memberOf(memberID, highRole)), "", botRank, botRank},
		{"the same picked role", memberOf(helperID, helperRole), memberID, ptr(memberOf(memberID, helperRole)), protected, protected, protected},
		{"another picked role", memberOf(helperID, helperRole), memberID, ptr(memberOf(memberID, otherRole)), protected, protected, protected},
		{"mod.warn", memberOf(helperID, helperRole), memberID, ptr(memberOf(memberID, bareMod)), protected, protected, protected}, // in Staff too
		{"mod.timeout", memberOf(helperID, helperRole, staffRole), memberID, ptr(memberOf(memberID, modRole)), "", protected, ""},
		{"mod.kick", memberOf(helperID, helperRole, staffRole), memberID, ptr(memberOf(memberID, kickRole)), "", "", protected},
		{"protected", memberOf(helperID, helperRole), memberID, ptr(memberOf(memberID, staffRole)), protected, protected, protected},
		{"themselves", memberOf(helperID, helperRole), helperID, nil, "Not for yourself.", "Not for yourself.", "Not for yourself."},
		{"a bot", memberOf(helperID, helperRole), robot, &discord.Member{User: discord.User{ID: robot, Bot: true}}, "Not for bots.", "Not for bots.", "Not for bots."},
		{"the owner", memberOf(helperID, helperRole), ownerID, ptr(memberOf(ownerID)), "Not for the server owner.", "Not for the server owner.", "Not for the server owner."},
		{"not a member", memberOf(helperID, helperRole), snowflake.ID(1215000000000000092), nil, "Not a member.", "Not a member.", "Not a member."},
	} {
		for name, want := range map[string]string{"spam": tt.warn, "calm": tt.timeout, "bye": tt.kick} {
			t.Run(tt.name+", "+name, func(t *testing.T) {
				t.Parallel()
				e := newSavedEnv(t, envOpts{})
				if tt.member != nil {
					e.rest.SetMember(*tt.member)
				}
				e.rest.SetUser(discord.User{ID: tt.target})
				got := e.call(t, savedMsg(tt.caller, "!"+name+" "+mention(tt.target)))
				opened := len(e.cases(t))
				if want == "" {
					if opened != 1 {
						t.Errorf("not done: %q", got.Content)
					}
					return
				}
				if got.Content != want || !reflect.DeepEqual(got.AllowedMentions, &discord.AllowedMentions{}) {
					t.Errorf("answer %q pinging %+v, want %q and nobody", got.Content, got.AllowedMentions, want)
				}
				if opened+len(e.dms())+len(e.timeouts())+len(e.kicks()) != 0 {
					t.Error("something was done")
				}
			})
		}
	}
}

// TestSavedKindsAtOnce: ten calls at once by two callers and under two names give one warning, or one
// kick, and one DM.
func TestSavedKindsAtOnce(t *testing.T) {
	t.Parallel()
	for command, names := range map[string][2]string{ActionWarn: {"spam", "noise"}, ActionKick: {"bye", "leave"}} {
		t.Run(command, func(t *testing.T) {
			t.Parallel()
			e := newSavedEnv(t, envOpts{})
			callers := []discord.Member{memberOf(helperID, helperRole), memberOf(helper2ID, otherRole)}
			var wg sync.WaitGroup
			for i := range 10 {
				wg.Go(func() {
					msg := savedMsg(callers[i%2], "!"+names[i/5]+" "+mention(memberID))
					v, err := e.mod.OnMessage(t.Context(), &core.Message{Event: discordtest.GuildMessage(e.client, msg)})
					if v != core.Claim || err != nil {
						t.Errorf("verdict %v, %v", v, err)
					}
				})
			}
			wg.Wait()
			e.settle(t)
			kicks := 0
			if command == ActionKick {
				kicks = 1
			}
			if n := len(e.cases(t)); n != 1 || len(e.dms()) != 1 || len(e.kicks()) != kicks {
				t.Errorf("%d cases, %d DMs, %d kicks; want 1, 1 and %d", n, len(e.dms()), len(e.kicks()), kicks)
			}
			if n := len(e.answers()); n != 10 {
				t.Errorf("%d answers, want 10", n)
			}
		})
	}
}

// TestSavedAgain: a case of the same action within the minute, from any source, stops the next call,
// for a member who came back too; another action, or a minute later, doesn't.
func TestSavedAgain(t *testing.T) {
	t.Parallel()
	const minute = time.Minute
	for _, tt := range []struct {
		name, call string
		action     string // of the case there already
		source     string
		age        time.Duration
		other      bool   // it is another member's
		want       string // the answer before the time, "" for done
	}{
		{"warned", "noise", ActionWarn, cases.SourceBot, 0, false, "Already warned "},
		{"warned on the dashboard", "spam", ActionWarn, cases.SourceDashboard, 50 * time.Second, false, "Already warned "},
		{"warned by anti-spam", "spam", ActionWarn, cases.SourceAntispam, 0, false, "Already warned "},
		{"warned a minute ago", "spam", ActionWarn, cases.SourceBot, minute, false, ""},
		{"another warned", "spam", ActionWarn, cases.SourceBot, 0, true, ""},
		{"kicked before", "spam", ActionKick, cases.SourceBot, 0, false, ""},
		{"kicked, back at once", "bye", ActionKick, cases.SourceBot, 5 * time.Second, false, "Already kicked "},
		{"kicked a minute ago", "bye", ActionKick, cases.SourceBot, minute, false, ""},
		{"warned before", "bye", ActionWarn, cases.SourceBot, 0, false, ""},
		{"warned before a timeout", "calm", ActionWarn, cases.SourceBot, 0, false, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newSavedEnv(t, envOpts{})
			about := memberID
			if tt.other {
				about = helper2ID
			}
			c, err := e.svc.Create(t.Context(), e.pool, cases.New{GuildID: discordtest.GuildID, Action: tt.action, TargetID: about, ModeratorID: staffID, Source: tt.source})
			if err != nil {
				t.Fatal(err)
			}
			casestest.Age(t, e.pool, c.ID, tt.age, nil)
			c, _, err = e.svc.ByID(t.Context(), e.pool, c.ID)
			if err != nil {
				t.Fatal(err)
			}
			got := e.call(t, savedMsg(memberOf(helperID, helperRole), "!"+tt.call+" "+mention(memberID)))
			if tt.want == "" {
				if n := len(e.cases(t)); n != 2 {
					t.Errorf("%d cases, want 2; answer %q", n, got.Content)
				}
				return
			}
			if want := tt.want + discordfmt.Relative(c.CreatedAt) + "."; got.Content != want || !reflect.DeepEqual(got.AllowedMentions, &discord.AllowedMentions{}) {
				t.Errorf("answer %q pinging %+v, want %q and nobody", got.Content, got.AllowedMentions, want)
			}
			if len(e.cases(t)) != 1 || len(e.dms())+len(e.kicks()) != 0 {
				t.Error("done again")
			}
		})
	}
}

// TestSavedKickedTwice: a second kick finds them gone, and within the minute one who came back is
// left alone.
func TestSavedKickedTwice(t *testing.T) {
	t.Parallel()
	e := newSavedEnv(t, envOpts{})
	e.rest.SetUser(discord.User{ID: memberID})
	helper := memberOf(helperID, helperRole)
	e.call(t, savedMsg(helper, "!bye "+mention(memberID)))
	if got := e.call(t, savedMsg(helper, "!bye "+mention(memberID))); got.Content != "Not a member." {
		t.Errorf("answer %q, want Not a member.", got.Content)
	}
	e.discord.setGone(memberID, false)
	if got := e.call(t, savedMsg(helper, "!leave "+mention(memberID))); !strings.HasPrefix(got.Content, "Already kicked <t:") {
		t.Errorf("answer %q, want Already kicked", got.Content)
	}
	if n := len(e.kicks()); n != 1 {
		t.Errorf("%d kicks, want 1", n)
	}
}

// TestSavedKindFailures: an unclear or refused kick is one request, without a case; a warning whose case
// can't be opened sends no DM; cases that can't be read mean nothing is done.
func TestSavedKindFailures(t *testing.T) {
	t.Parallel()
	down := &rest.Error{Response: &http.Response{StatusCode: http.StatusBadGateway}}
	refused := &rest.Error{Response: &http.Response{StatusCode: http.StatusForbidden}, Code: rest.JSONErrorCodeLackPermissionsToPerformAction}
	const unreadable, unwritable = `ALTER TABLE cases RENAME COLUMN created_at TO gone`, `ALTER TABLE cases ADD CHECK (moderator_id = 0) NOT VALID`
	for _, tt := range []struct {
		name, call  string
		err         error  // of the kick
		sql         string // breaks the cases
		want        string
		kicks, dms  int
		stillFailed bool // counted as failed
	}{
		{"a kick without a clear answer", "bye", down, "", "No answer from Discord. Check before trying again. DM already sent.", 1, 1, true},
		{"a kick refused", "bye", refused, "", "Kick failed: missing permissions. DM already sent.", 1, 1, true},
		{"a kick's case not opened", "bye", nil, unwritable, "Kicked: u50. Case not opened.\nCompromised account", 1, 1, false},
		{"a kick, cases not read", "bye", nil, unreadable, "Database unavailable. Nothing done.", 0, 0, true},
		{"a warning's case not opened", "spam", nil, unwritable, "Case not opened.", 0, 0, true},
		{"a warning, cases not read", "spam", nil, unreadable, "Database unavailable. Nothing done.", 0, 0, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newSavedEnv(t, envOpts{})
			if tt.err != nil {
				e.rest.Fail(discordtest.MethodRemoveMember, tt.err)
			}
			if tt.sql != "" {
				if _, err := e.pool.Exec(t.Context(), tt.sql); err != nil {
					t.Fatal(err)
				}
			}
			m := memberOf(memberID)
			m.User.Username = "u50"
			e.rest.SetMember(m)
			got := e.call(t, savedMsg(memberOf(helperID, helperRole), "!"+tt.call+" "+mention(memberID)))
			if got.Content != tt.want || !reflect.DeepEqual(got.AllowedMentions, &discord.AllowedMentions{}) {
				t.Errorf("answer %q pinging %+v, want %q and nobody", got.Content, got.AllowedMentions, tt.want)
			}
			if len(e.kicks()) != tt.kicks || len(e.dms()) != tt.dms {
				t.Errorf("%d kicks, %d DMs; want %d and %d", len(e.kicks()), len(e.dms()), tt.kicks, tt.dms)
			}
			if failed := e.queue(t).Failed; (failed == 1) != tt.stillFailed {
				t.Errorf("health counts %d failed, want %v", failed, tt.stillFailed)
			}
		})
	}
}

// TestSavedKickPaused: kicks Discord doesn't answer pause kicks alone: a warning and a timeout go
// through.
func TestSavedKickPaused(t *testing.T) {
	t.Parallel()
	e := newSavedEnv(t, envOpts{})
	e.mod = New(e.deps) // whose queue the test ends, with a kick held
	running, stop := context.WithCancel(t.Context())
	defer stop()
	stopped := make(chan error, 1)
	go func() { stopped <- e.mod.savedQueue.Job().Run(running) }()
	e.rest.Fail(discordtest.MethodRemoveMember, &rest.Error{Response: &http.Response{StatusCode: http.StatusBadGateway}})
	helper := memberOf(helperID, helperRole)
	const pauses = 5
	for i := range pauses + 1 {
		target := snowflake.ID(1215000000000000100 + i)
		e.rest.SetMember(memberOf(target))
		if v := e.step(t, savedMsg(helper, "!bye "+mention(target))); v != core.Claim {
			t.Fatal(v)
		}
		if i < pauses {
			e.settle(t)
		}
	}
	for _, name := range []string{"spam", "calm"} {
		if v := e.step(t, savedMsg(helper, "!"+name+" "+mention(memberID))); v != core.Claim {
			t.Fatal(v)
		}
	}
	// Drain runs what isn't held and drops what is.
	if err := e.mod.Drain(t.Context()); err == nil || !strings.Contains(err.Error(), "routes paused (kick); 1 actions dropped") {
		t.Errorf("Drain: %v, want the sixth kick dropped", err)
	}
	if len(e.kicks()) != pauses || len(e.cases(t)) != 2 || len(e.timeouts()) != 1 {
		t.Errorf("%d kicks, %d cases, %d timeouts; want %d, 2 and 1", len(e.kicks()), len(e.cases(t)), len(e.timeouts()), pauses)
	}
	stop()
	select {
	case err := <-stopped:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(30 * time.Second):
		t.Error("the queue never stopped")
	}
}
