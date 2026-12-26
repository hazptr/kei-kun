package mod

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/logpost"
)

// callerName is the username memberJSON gives the caller; the audit log reason names it.
const callerName = "someone"

// actionArgs is a member action command as Discord sends it.
type actionArgs struct {
	cmd      string
	target   target
	timedOut *time.Time // the target member's timeout end, as resolved
	reason   *string
	duration string // /timeout's or /tempban's
	span     *string
	dm       *bool
}

// targetOpt is the name of cmd's target option.
func targetOpt(cmd string) string {
	if cmd == "ban" || cmd == "tempban" || cmd == "unban" {
		return "user"
	}
	return "member"
}

func actionCmd(c *bot.Client, a actionArgs, user snowflake.ID, roles ...snowflake.ID,
) (*events.InteractionCreate, *discordtest.Responses) {
	opts := []string{fmt.Sprintf(`{"type":6,"name":%q,"value":"%d"}`, targetOpt(a.cmd), a.target.id)}
	if a.cmd == "timeout" || a.cmd == "tempban" {
		opts = append(opts, fmt.Sprintf(`{"type":3,"name":"duration","value":%s}`, jsonString(a.duration)))
	}
	if a.reason != nil {
		opts = append(opts, fmt.Sprintf(`{"type":3,"name":"reason","value":%s}`, jsonString(*a.reason)))
	}
	if a.span != nil {
		opts = append(opts, fmt.Sprintf(`{"type":3,"name":"delete_messages","value":%s}`, jsonString(*a.span)))
	}
	if a.dm != nil {
		opts = append(opts, fmt.Sprintf(`{"type":5,"name":"dm","value":%v}`, *a.dm))
	}
	members := ""
	if a.target.member {
		ids := make([]string, len(a.target.roles))
		for i, r := range a.target.roles {
			ids[i] = fmt.Sprintf("%q", r.String())
		}
		until := "null"
		if a.timedOut != nil {
			until = fmt.Sprintf("%q", a.timedOut.Format(time.RFC3339))
		}
		members = fmt.Sprintf(`,"members":{"%d":{"roles":[%s],"joined_at":"2026-01-01T00:00:00Z","communication_disabled_until":%s}}`,
			a.target.id, strings.Join(ids, ","), until)
	}
	return discordtest.Slash(c, fmt.Sprintf(`{"type":2,"id":"1","application_id":"2","token":"t","guild_id":"%d","member":%s,
		"data":{"type":1,"id":"4","name":%q,"options":[%s],
		"resolved":{"users":{"%d":{"id":"%d","username":"target","bot":%v,"system":%v}}%s}}}`,
		discordtest.GuildID, memberJSON(user, roles...), a.cmd, strings.Join(opts, ","), a.target.id, a.target.id,
		a.target.bot, a.target.system, members))
}

// timedOut is a timeout end after testNow, for /untimeout's target.
func timedOut() *time.Time { return ptr(testNow().Add(time.Hour)) }

// validArgs is cmd on a plain member with a reason: each command's happy path.
func validArgs(cmd string) actionArgs {
	a := actionArgs{cmd: cmd, target: target{id: memberID, member: true}, reason: ptr("spam"), duration: "1h"}
	if cmd == "untimeout" {
		a.timedOut = timedOut()
	}
	if cmd == "unban" {
		a.target.member = false
	}
	return a
}

// answerOf returns the edit of the deferred answer, failing unless the command deferred and
// edited once.
func answerOf(t *testing.T, e testEnv, got *discordtest.Responses) string {
	t.Helper()
	if r := one(t, got); r.Type != discord.InteractionResponseTypeDeferredCreateMessage {
		t.Fatalf("response %+v, want the deferral", r)
	}
	edits := e.rest.Edits()
	if len(edits) != 1 || edits[0].Content == nil {
		t.Fatalf("answer = %+v, want one edit", edits)
	}
	if !reflect.DeepEqual(edits[0].AllowedMentions, &discord.AllowedMentions{}) {
		t.Errorf("answer mentions = %+v, want none", edits[0].AllowedMentions)
	}
	return *edits[0].Content
}

// actionCalls returns the recorded calls other than the mod-log posts and the answer.
func actionCalls(e testEnv) []discordtest.Call {
	var out []discordtest.Call
	for _, c := range e.rest.Calls() {
		if c.ChannelID == modLog || c.Method == discordtest.MethodUpdateInteractionResponse {
			continue
		}
		out = append(out, c)
	}
	return out
}

func methods(calls []discordtest.Call) []string {
	out := make([]string, len(calls))
	for i := range calls {
		out[i] = calls[i].Method
	}
	return out
}

// TestMemberActions: each command's happy path. It defers, makes its Discord calls with the
// audit log reason (the DM first for kick and the bans, after the case for a timeout), opens
// a case with source bot and the DM's fate, posts it and answers with the case.
func TestMemberActions(t *testing.T) {
	t.Parallel()
	dmCalls := []string{discordtest.MethodCreateDMChannel, discordtest.MethodCreateMessage}
	for _, tt := range []struct {
		cmd     string
		calls   []string // in order
		answer  string
		action  string
		dm      cases.DM
		expires bool
		check   func(t *testing.T, calls []discordtest.Call)
	}{
		{
			cmd: "timeout", calls: append([]string{discordtest.MethodUpdateMember}, dmCalls...),
			answer: "Case 1: timeout, DM sent.", action: "timeout", dm: cases.DMSent, expires: true,
			check: func(t *testing.T, calls []discordtest.Call) {
				t.Helper()
				until, ok := calls[0].Member.CommunicationDisabledUntil.Value, calls[0].Member.CommunicationDisabledUntil.OK
				if !ok || until == nil || !until.Equal(testNow().Add(time.Hour)) {
					t.Errorf("timeout until %v, want an hour from now", until)
				}
			},
		},
		{
			cmd: "untimeout", calls: []string{discordtest.MethodUpdateMember}, answer: "Case 1: timeout removed.",
			action: "untimeout", dm: cases.DMNone,
			check: func(t *testing.T, calls []discordtest.Call) {
				t.Helper()
				if until, ok := calls[0].Member.CommunicationDisabledUntil.Value, calls[0].Member.CommunicationDisabledUntil.OK; !ok || until != nil {
					t.Errorf("timeout until %v (set %v), want cleared", until, ok)
				}
			},
		},
		{
			cmd: "kick", calls: append(dmCalls, discordtest.MethodRemoveMember), answer: "Case 1: kick, DM sent.",
			action: "kick", dm: cases.DMSent,
		},
		{
			cmd: "ban", calls: append([]string{discordtest.MethodGetBan}, append(dmCalls, discordtest.MethodAddBan)...),
			answer: "Case 1: ban, DM sent.", action: "ban", dm: cases.DMSent,
			check: func(t *testing.T, calls []discordtest.Call) {
				t.Helper()
				if calls[3].DeleteSpan != 0 {
					t.Errorf("delete span %v, want none", calls[3].DeleteSpan)
				}
			},
		},
		{
			cmd: "tempban", calls: append(append([]string{discordtest.MethodGetBan}, dmCalls...), discordtest.MethodAddBan, discordtest.MethodGetBan),
			answer: "Case 1: temporary ban, DM sent.", action: "tempban", dm: cases.DMSent, expires: true,
		},
		{
			cmd: "softban", calls: append(append([]string{discordtest.MethodGetBan}, dmCalls...), discordtest.MethodAddBan, discordtest.MethodDeleteBan),
			answer: "Case 1: softban, DM sent.", action: "softban", dm: cases.DMSent,
			check: func(t *testing.T, calls []discordtest.Call) {
				t.Helper()
				if calls[3].DeleteSpan != 24*time.Hour {
					t.Errorf("delete span %v, want a day", calls[3].DeleteSpan)
				}
			},
		},
		{
			cmd: "unban", calls: []string{discordtest.MethodGetBan, discordtest.MethodDeleteBan}, answer: "Case 1: unban.", action: "unban",
			dm: cases.DMNone,
		},
	} {
		t.Run(tt.cmd, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			if tt.cmd == "unban" {
				e.rest.SetBanned(memberID)
			}
			ev, got := actionCmd(e.client, validArgs(tt.cmd), staffID, staffRole)
			e.host.OnEvent(ev)
			if a := answerOf(t, e, got); a != tt.answer {
				t.Errorf("answer = %q, want %q", a, tt.answer)
			}
			calls := actionCalls(e)
			if m := methods(calls); !reflect.DeepEqual(m, tt.calls) {
				t.Fatalf("calls = %v, want %v", m, tt.calls)
			}
			audit := "By " + callerName + ": spam"
			if tt.cmd == "tempban" {
				audit = "Tempban 1 · " + audit
			}
			for _, c := range calls {
				isRead := c.Method == discordtest.MethodCreateDMChannel || c.Method == discordtest.MethodCreateMessage ||
					c.Method == discordtest.MethodGetBan
				if !isRead && (c.Reason != audit || c.GuildID != discordtest.GuildID || c.UserID != memberID) {
					t.Errorf("%s: reason %q guild %d user %d, want %q on the member", c.Method, c.Reason, c.GuildID,
						c.UserID, audit)
				}
			}
			if tt.check != nil {
				tt.check(t, calls)
			}
			c := e.getCase(t, 1)
			if c.Action != tt.action || c.TargetID != memberID || c.ModeratorID != staffID || c.Reason != "spam" ||
				c.Source != "bot" || c.DM != tt.dm || (c.ExpiresAt != nil) != tt.expires {
				t.Errorf("case = %+v", c)
			}
			if tt.expires && !c.ExpiresAt.Equal(testNow().Add(time.Hour)) {
				t.Errorf("expires %v, want an hour from now", c.ExpiresAt)
			}
			posts := e.modLogPosts(t)
			if len(posts) != 1 || !reflect.DeepEqual(posts[0], []discord.Embed{cases.Embed(c)}) {
				t.Errorf("mod log = %+v, want the case", posts)
			}
		})
	}
}

// TestMemberActionDM: the DM's layout. A timeout's goes after the case, so it carries the number
// and the end; a kick's, ban's or softban's goes before the action, so it carries none. The
// case of a timeout is pending while its DM is sent.
func TestMemberActionDM(t *testing.T) {
	t.Parallel()
	until := testNow().Add(time.Hour)
	for _, tt := range []struct {
		cmd  string
		want discord.Embed
	}{
		{"timeout", cases.DMEmbed(cases.DMContent{
			Action: "timeout", Server: guildName, Body: discordfmt.Escape("spam **now**"), Case: 1,
			Fields: []discord.EmbedField{{Name: "Ends", Value: fmt.Sprintf("<t:%d:f> (<t:%d:R>)", until.Unix(), until.Unix())}},
		})},
		{"kick", cases.DMEmbed(cases.DMContent{Action: "kick", Server: guildName, Body: discordfmt.Escape("spam **now**")})},
		{"ban", cases.DMEmbed(cases.DMContent{Action: "ban", Server: guildName, Body: discordfmt.Escape("spam **now**")})},
		{"softban", cases.DMEmbed(cases.DMContent{Action: "softban", Server: guildName, Body: discordfmt.Escape("spam **now**")})},
	} {
		t.Run(tt.cmd, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			var atSend []cases.Case
			e.rest.FailWhere(discordtest.MethodCreateDMChannel, nil, func(discordtest.Call) bool {
				if c, ok, err := e.svc.Get(t.Context(), e.pool, discordtest.GuildID, 1); ok && err == nil {
					atSend = append(atSend, c)
				}
				return false
			})
			a := validArgs(tt.cmd)
			a.reason = ptr("  spam **now** ")
			ev, _ := actionCmd(e.client, a, staffID, staffRole)
			e.host.OnEvent(ev)
			dms := e.dms(memberID)
			if len(dms) != 1 || len(dms[0].Embeds) != 1 || !reflect.DeepEqual(dms[0].Embeds[0], tt.want) {
				t.Fatalf("DMs = %+v, want %+v", dms, tt.want)
			}
			if !reflect.DeepEqual(dms[0].AllowedMentions, &discord.AllowedMentions{}) {
				t.Errorf("DM mentions = %+v, want none", dms[0].AllowedMentions)
			}
			if tt.cmd == "timeout" {
				if len(atSend) != 1 || atSend[0].DM != cases.DMPending {
					t.Errorf("case while the DM was sent = %+v, want it pending", atSend)
				}
			} else if len(atSend) != 0 {
				t.Errorf("case opened before the DM: %+v", atSend)
			}
		})
	}
}

// TestMemberActionDMStates: each command that DMs records sent, failed (any send error), off or
// skipped (the DM cool-off a 40003 started, so nothing is sent) on its case, and says so in the answer and the post; the action stands whatever the DM did.
func TestMemberActionDMStates(t *testing.T) {
	t.Parallel()
	closed := &rest.Error{Code: rest.JSONErrorCodeCannotSendMessagesToThisUser, Message: "Cannot send messages to this user"}
	labels := map[string]string{"timeout": "timeout", "kick": "kick", "ban": "ban", "softban": "softban"}
	for _, cmd := range []string{"timeout", "kick", "ban", "softban"} {
		for _, st := range []struct {
			name  string
			dm    *bool
			fail  bool
			cool  bool
			state cases.DM
			word  string
			label string
		}{
			{"sent", ptr(true), false, false, cases.DMSent, "sent", "Sent"},
			{"failed", nil, true, false, cases.DMFailed, "failed", "Failed"},
			{"off", ptr(false), false, false, cases.DMOff, "off", "Off"},
			{"skipped", nil, false, true, cases.DMSkipped, "skipped", "Skipped"},
		} {
			t.Run(cmd+"/"+st.name, func(t *testing.T) {
				t.Parallel()
				e := newEnv(t)
				if st.fail {
					e.rest.FailWhere(discordtest.MethodCreateMessage, closed, func(c discordtest.Call) bool { return c.ChannelID != modLog })
				}
				if st.cool {
					e.startDMCoolOff(t)
				}
				a := validArgs(cmd)
				a.dm = st.dm
				ev, got := actionCmd(e.client, a, staffID, staffRole)
				e.host.OnEvent(ev)
				want := fmt.Sprintf("Case 1: %s, DM %s.", labels[cmd], st.word)
				if msg := answerOf(t, e, got); msg != want {
					t.Errorf("answer = %q, want %q", msg, want)
				}
				if c := e.getCase(t, 1); c.DM != st.state || c.Action != cmd {
					t.Errorf("case = %+v, want DM %q", c, st.state)
				}
				if (st.state == cases.DMOff || st.state == cases.DMSkipped) && len(e.dms(memberID)) != 0 {
					t.Errorf("DMs = %+v, want none", e.dms(memberID))
				}
				posts := e.modLogPosts(t)
				if len(posts) != 1 {
					t.Fatalf("mod log = %+v, want the case", posts)
				}
				if dm, _ := field(posts[0][0], "DM"); dm != st.label {
					t.Errorf("post DM field = %q, want %q", dm, st.label)
				}
			})
		}
	}
}

// TestMemberActionRefusals: the caller themselves, bots, members in mod.protected, the owner,
// non-members (except for /ban) and members whose highest role is at or above the bot's or the
// caller's are refused with a terse answer before anything is deferred, written or sent; the
// owner may act on any role below the bot's. A caller without the capability is refused too.
func TestMemberActionRefusals(t *testing.T) {
	t.Parallel()
	type refusal struct {
		name   string
		target target
		caller snowflake.ID
		roles  []snowflake.ID
		want   string // "" means it is carried out
	}
	plain := func(name string, tg target, want string) refusal {
		return refusal{name: name, target: tg, caller: staffID, roles: []snowflake.ID{staffRole}, want: want}
	}
	common := []refusal{
		plain("self", target{id: staffID, member: true, roles: []snowflake.ID{staffRole}}, "Not for yourself."),
		plain("bot", target{id: botID, bot: true, member: true}, "Not for bots."),
		plain("system user", target{id: botID, system: true}, "Not for bots."),
		plain("owner", target{id: ownerID, member: true}, "Not for the server owner."),
		plain("staff role", target{id: memberID, member: true, roles: []snowflake.ID{staffRole}}, "No mod actions on this member."),
		plain("administrator", target{id: memberID, member: true, roles: []snowflake.ID{adminRole}}, "No mod actions on this member."),
		plain("role above the bot's", target{id: memberID, member: true, roles: []snowflake.ID{highRole}}, "Role not below the bot's."),
		plain("role at the bot's", target{id: memberID, member: true, roles: []snowflake.ID{botRole}}, "Role not below the bot's."),
		plain("role above the caller's", target{id: memberID, member: true, roles: []snowflake.ID{midRole}}, "Role not below yours."),
		{
			name: "role at the caller's", target: target{id: memberID, member: true, roles: []snowflake.ID{midRole}},
			caller: staffID, roles: []snowflake.ID{staffRole, midRole}, want: "Role not below yours.",
		},
		{
			name: "owner over a role above the staff role", target: target{id: memberID, member: true, roles: []snowflake.ID{midRole}},
			caller: ownerID,
		},
		{
			name: "owner over a role above the bot's", target: target{id: memberID, member: true, roles: []snowflake.ID{highRole}},
			caller: ownerID, want: "Role not below the bot's.",
		},
		// The highest role counts, wherever it is in the list, for the target and the caller.
		plain("target's highest in the middle", target{id: memberID, member: true, roles: []snowflake.ID{modRole, highRole, midRole}},
			"Role not below the bot's."),
		plain("target's highest first", target{id: memberID, member: true, roles: []snowflake.ID{highRole, modRole}},
			"Role not below the bot's."),
		plain("target's highest last", target{id: memberID, member: true, roles: []snowflake.ID{modRole, highRole}},
			"Role not below the bot's."),
		{
			name: "caller's highest in the middle", target: target{id: memberID, member: true, roles: []snowflake.ID{midRole}},
			caller: staffID, roles: []snowflake.ID{modRole, adminRole, staffRole},
		},
		{
			name: "caller's highest first", target: target{id: memberID, member: true, roles: []snowflake.ID{midRole}},
			caller: staffID, roles: []snowflake.ID{adminRole, modRole},
		},
		{
			name: "caller's highest last", target: target{id: memberID, member: true, roles: []snowflake.ID{midRole}},
			caller: staffID, roles: []snowflake.ID{modRole, adminRole},
		},
		{
			name: "caller's lowest above the target's", target: target{id: memberID, member: true, roles: []snowflake.ID{midRole, modRole}},
			caller: staffID, roles: []snowflake.ID{modRole, staffRole},
			want: "Role not below yours.",
		},
		// At the same position the older (lower) ID is higher, as Discord orders roles.
		{
			name: "tie with the bot's, older ID", target: target{id: memberID, member: true, roles: []snowflake.ID{tieAbove}},
			caller: ownerID, want: "Role not below the bot's.",
		},
		{
			name: "tie with the bot's, newer ID", target: target{id: memberID, member: true, roles: []snowflake.ID{tieBelow}},
			caller: ownerID,
		},
	}
	for _, cmd := range []string{"timeout", "untimeout", "kick", "ban", "tempban", "softban"} {
		rows := append([]refusal(nil), common...)
		if cmd == "ban" || cmd == "tempban" {
			rows = append(rows, plain("not a member", target{id: memberID}, ""))
		} else {
			rows = append(rows, plain("not a member", target{id: memberID}, "Not a member."))
		}
		// Without the capability: no grant (modRole lacks Kick Members), or a Moderator without
		// the Discord permission.
		noGrant := refusal{
			name: "caller without a grant", target: target{id: memberID, member: true}, caller: staffID,
			want: "Not allowed.",
		}
		if cmd == "kick" {
			noGrant.roles = []snowflake.ID{modRole}
		}
		missing := map[string]string{"timeout": "Moderate Members", "untimeout": "Moderate Members", "kick": "Kick Members"}[cmd]
		if missing == "" {
			missing = "Ban Members"
		}
		rows = append(rows, noGrant, refusal{
			name: "moderator without the permission", target: target{id: memberID, member: true}, caller: staffID,
			roles: []snowflake.ID{bareMod}, want: "Missing: " + missing + ".",
		})
		for _, tt := range rows {
			t.Run(cmd+"/"+tt.name, func(t *testing.T) {
				t.Parallel()
				e := newEnv(t)
				a := validArgs(cmd)
				a.target = tt.target
				ev, got := actionCmd(e.client, a, tt.caller, tt.roles...)
				e.host.OnEvent(ev)
				if tt.want == "" {
					if msg := answerOf(t, e, got); !strings.HasPrefix(msg, "Case 1: ") {
						t.Errorf("answer = %q, want the case", msg)
					}
					return
				}
				if msg := content(t, got); msg != tt.want {
					t.Errorf("answer = %q, want %q", msg, tt.want)
				}
				checkNothingDone(t, e)
			})
		}
	}
}

// TestMemberActionRefusesOptions: a bad duration, deletion span or reason is refused before
// anything is done; /untimeout refuses a member who isn't timed out.
func TestMemberActionRefusesOptions(t *testing.T) {
	t.Parallel()
	over := strings.Repeat("é", cases.MaxReason+1)
	for _, tt := range []struct {
		name string
		edit func(a *actionArgs)
		want string
	}{
		{"timeout: invalid duration", func(a *actionArgs) { a.duration = "soon" }, "Duration: invalid."},
		{"timeout: under a second", func(a *actionArgs) { a.duration = "500ms" }, "Duration: 1s to 27d23h59m."},
		{"timeout: 28 days", func(a *actionArgs) { a.duration = "28d" }, "Duration: 1s to 27d23h59m."},
		{"timeout: reason too long", func(a *actionArgs) { a.reason = &over }, "Reason: over 512 characters."},
		{"ban: invalid span", func(a *actionArgs) { a.cmd, a.span = "ban", ptr("x") }, "Delete messages: invalid."},
		{"ban: over 7 days", func(a *actionArgs) { a.cmd, a.span = "ban", ptr("8d") }, "Delete messages: 0 to 1w."},
		{"ban: part of a second", func(a *actionArgs) { a.cmd, a.span = "ban", ptr("1.5s") }, "Delete messages: whole seconds."},
		{"softban: under a second", func(a *actionArgs) { a.cmd, a.span = "softban", ptr("1s500ms") }, "Delete messages: whole seconds."},
		{"softban: zero span", func(a *actionArgs) { a.cmd, a.span = "softban", ptr("0") }, "Delete messages: 1s to 1w."},
		{"unban: reason too long", func(a *actionArgs) { a.cmd, a.reason = "unban", &over }, "Reason: over 512 characters."},
		{"untimeout: not timed out", func(a *actionArgs) { a.cmd = "untimeout" }, "Not timed out."},
		{
			"untimeout: timeout over", func(a *actionArgs) { a.cmd, a.timedOut = "untimeout", ptr(testNow().Add(-time.Minute)) },
			"Not timed out.",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			a := validArgs("timeout")
			tt.edit(&a)
			ev, got := actionCmd(e.client, a, staffID, staffRole)
			e.host.OnEvent(ev)
			if msg := content(t, got); msg != tt.want {
				t.Errorf("answer = %q, want %q", msg, tt.want)
			}
			checkNothingDone(t, e)
		})
	}
}

// TestMemberActionOptions: the deletion span, a timeout of the longest length, and a blank or
// missing reason (none recorded; the audit log names the caller only).
func TestMemberActionOptions(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		edit   func(a *actionArgs)
		check  func(t *testing.T, c discordtest.Call)
		method string
	}{
		{
			name: "ban span", edit: func(a *actionArgs) { a.cmd, a.span = "ban", ptr("7d") }, method: discordtest.MethodAddBan,
			check: func(t *testing.T, c discordtest.Call) {
				t.Helper()
				if c.DeleteSpan != 7*24*time.Hour {
					t.Errorf("span %v", c.DeleteSpan)
				}
			},
		},
		{
			name: "softban span", edit: func(a *actionArgs) { a.cmd, a.span = "softban", ptr(" 1h ") }, method: discordtest.MethodAddBan,
			check: func(t *testing.T, c discordtest.Call) {
				t.Helper()
				if c.DeleteSpan != time.Hour {
					t.Errorf("span %v", c.DeleteSpan)
				}
			},
		},
		{
			name: "longest timeout", edit: func(a *actionArgs) { a.duration = "27d23h59m" }, method: discordtest.MethodUpdateMember,
			check: func(t *testing.T, c discordtest.Call) {
				t.Helper()
				if until := c.Member.CommunicationDisabledUntil.Value; until == nil || !until.Equal(testNow().Add(duration.MaxTimeout)) {
					t.Errorf("until %v", until)
				}
			},
		},
		{
			name: "no reason", edit: func(a *actionArgs) { a.cmd, a.reason = "kick", nil }, method: discordtest.MethodRemoveMember,
			check: func(t *testing.T, c discordtest.Call) {
				t.Helper()
				if c.Reason != "By "+callerName {
					t.Errorf("audit reason %q", c.Reason)
				}
			},
		},
		{
			name: "blank reason", edit: func(a *actionArgs) { a.cmd, a.reason = "kick", ptr("   ") }, method: discordtest.MethodRemoveMember,
			check: func(t *testing.T, c discordtest.Call) {
				t.Helper()
				if c.Reason != "By "+callerName {
					t.Errorf("audit reason %q", c.Reason)
				}
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			a := validArgs("timeout")
			tt.edit(&a)
			ev, got := actionCmd(e.client, a, staffID, staffRole)
			e.host.OnEvent(ev)
			if msg := answerOf(t, e, got); !strings.HasPrefix(msg, "Case 1: ") {
				t.Errorf("answer = %q", msg)
			}
			var found bool
			for _, c := range actionCalls(e) {
				if c.Method == tt.method {
					found = true
					tt.check(t, c)
				}
			}
			if !found {
				t.Fatalf("calls = %v, want %s", e.rest.Methods(), tt.method)
			}
			if c := e.getCase(t, 1); a.reason == nil || strings.TrimSpace(*a.reason) == "" {
				if c.Reason != "" {
					t.Errorf("case reason %q, want none", c.Reason)
				}
			}
		})
	}
}

// TestAuditReasonCap: the audit log reason names the caller and is cut to Discord's 512
// characters; the case keeps the whole reason.
func TestAuditReasonCap(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	reason := strings.Repeat("é", cases.MaxReason)
	a := validArgs("kick")
	a.reason = &reason
	ev, _ := actionCmd(e.client, a, staffID, staffRole)
	e.host.OnEvent(ev)
	calls := actionCalls(e)
	kick := calls[len(calls)-1]
	if kick.Method != discordtest.MethodRemoveMember {
		t.Fatalf("calls = %v", methods(calls))
	}
	if n := len([]rune(kick.Reason)); n != 512 || !strings.HasPrefix(kick.Reason, "By "+callerName+": éé") ||
		!strings.HasSuffix(kick.Reason, "…") {
		t.Errorf("audit reason has %d runes: %q…", n, kick.Reason[:20])
	}
	if c := e.getCase(t, 1); c.Reason != reason {
		t.Errorf("case reason has %d runes, want all %d", len([]rune(c.Reason)), cases.MaxReason)
	}
}

// TestMemberActionFails: an action Discord refuses, or gives no clear answer to, opens no case and
// posts nothing; the answer names the failure, or says that the outcome is unknown, and for a kick,
// ban or softban that the DM already went out.
func TestMemberActionFails(t *testing.T) {
	t.Parallel()
	perms, reset := refusal(rest.JSONErrorCodeLackPermissionsToPerformAction), errors.New("connection reset")
	unknownBan, unknownMember := refusal(rest.JSONErrorCodeUnknownBan), refusal(rest.JSONErrorCodeUnknownMember)
	for _, tt := range []struct {
		cmd    string
		method string
		err    error
		dm     *bool
		want   string
	}{
		{"timeout", discordtest.MethodUpdateMember, perms, nil, "Timeout failed: missing permissions."},
		{"untimeout", discordtest.MethodUpdateMember, unknownMember, nil, "Timeout removal failed: not a member."},
		{"kick", discordtest.MethodRemoveMember, perms, nil, "Kick failed: missing permissions. DM already sent."},
		{"kick", discordtest.MethodRemoveMember, reset, ptr(false), "No answer from Discord. Check before trying again."},
		{"kick", discordtest.MethodRemoveMember, reset, nil, "No answer from Discord. Check before trying again. DM already sent."},
		{"kick", discordtest.MethodRemoveMember, discordtest.RESTError(http.StatusTooManyRequests, 0), ptr(false), "Kick failed."},
		{"timeout", discordtest.MethodUpdateMember, context.DeadlineExceeded, nil, "No answer from Discord. Check before trying again."},
		{"ban", discordtest.MethodAddBan, discordtest.RESTError(http.StatusBadGateway, 0), nil, "No answer from Discord. Check before trying again. DM already sent."},
		{"softban", discordtest.MethodAddBan, reset, nil, "No answer from Discord. Check for a ban before trying again. DM already sent."},
		{"unban", discordtest.MethodDeleteBan, reset, nil, "No answer from Discord. Check before trying again."},
		{"ban", discordtest.MethodAddBan, perms, nil, "Ban failed: missing permissions. DM already sent."},
		{"softban", discordtest.MethodAddBan, perms, ptr(false), "Softban failed: missing permissions."},
		{"unban", discordtest.MethodDeleteBan, unknownBan, nil, "Unban failed: not banned."},
		{"tempban", discordtest.MethodAddBan, perms, nil, "Temporary ban failed: missing permissions. DM already sent."},
		{"tempban", discordtest.MethodAddBan, reset, nil, "No answer from Discord. Checking. DM already sent."},
		{"tempban", discordtest.MethodAddBan, reset, ptr(false), "No answer from Discord. Checking."},
	} {
		t.Run(tt.cmd+"/"+tt.want, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.rest.Fail(tt.method, tt.err)
			e.rest.SetMember(discord.Member{User: discord.User{ID: memberID}, GuildID: discordtest.GuildID}) // still there
			if tt.cmd == "unban" {
				e.rest.SetBanned(memberID)
			}
			a := validArgs(tt.cmd)
			a.dm = tt.dm
			ev, got := actionCmd(e.client, a, staffID, staffRole)
			e.host.OnEvent(ev)
			if msg := answerOf(t, e, got); msg != tt.want {
				t.Errorf("answer = %q, want %q", msg, tt.want)
			}
			if n := e.countCases(t); n != 0 {
				t.Errorf("%d cases, want none", n)
			}
			if posts := e.modLogPosts(t); len(posts) != 0 {
				t.Errorf("mod log = %+v, want nothing", posts)
			}
			if tt.cmd == "timeout" && len(e.dms(memberID)) != 0 {
				t.Errorf("timeout DM sent after a failed timeout: %+v", e.dms(memberID))
			}
		})
	}
}

// TestMemberActionAnswerLost: an action Discord carried out without a clear answer is read back and gets its
// case and post like any other, a softban its lift too. One of someone else's isn't taken for it.
func TestMemberActionAnswerLost(t *testing.T) {
	t.Parallel()
	lost := errors.New("connection reset")
	timedOut := func(until time.Time) func(r *discordtest.Rest) {
		return func(r *discordtest.Rest) {
			r.SetMember(discord.Member{User: discord.User{ID: memberID}, GuildID: discordtest.GuildID, CommunicationDisabledUntil: &until})
		}
	}
	const unknown = "No answer from Discord. Check before trying again."
	for _, tt := range []struct {
		name, cmd, method string
		made              func(r *discordtest.Rest) // what Discord did
		want              string
		banned            bool
	}{
		{"ban", "ban", discordtest.MethodAddBan, func(r *discordtest.Rest) { r.SetBan(memberID, "By someone: spam") }, "Case 1: ban, DM sent.", true},
		{"softban", "softban", discordtest.MethodAddBan, func(r *discordtest.Rest) { r.SetBan(memberID, "By someone: spam") }, "Case 1: softban, DM sent.", false},
		{"another's ban", "ban", discordtest.MethodAddBan, func(r *discordtest.Rest) { r.SetBan(memberID, "by hand") }, unknown + " DM already sent.", true},
		{"kick", "kick", discordtest.MethodRemoveMember, func(*discordtest.Rest) {}, "Case 1: kick, DM sent.", false},
		{"timeout", "timeout", discordtest.MethodUpdateMember, timedOut(testNow().Add(time.Hour)), "Case 1: timeout, DM sent.", false},
		{"unban", "unban", discordtest.MethodDeleteBan, func(r *discordtest.Rest) { r.Unban(memberID) }, "Case 1: unban.", false},
		{"softban's lift", "softban", discordtest.MethodDeleteBan, func(r *discordtest.Rest) { r.Unban(memberID) }, "Case 1: softban, DM sent.", false},
		{"another timeout", "timeout", discordtest.MethodUpdateMember, timedOut(testNow().Add(2 * time.Hour)), unknown, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var e testEnv
			land := func(r *discordtest.Rest) {
				tt.made(r)
				r.Fail(tt.method, lost)
			}
			if tt.method == discordtest.MethodAddBan || tt.method == discordtest.MethodDeleteBan { // the ban is read before it
				e = newEnvWith(t, envOpts{rest: onCall(tt.method, before, land)})
			} else {
				e = newEnv(t)
				land(e.rest)
			}
			if tt.cmd == "unban" {
				e.rest.SetBanned(memberID)
			}
			a := validArgs(tt.cmd)
			ev, got := actionCmd(e.client, a, staffID, staffRole)
			e.host.OnEvent(ev)
			if msg := answerOf(t, e, got); msg != tt.want {
				t.Errorf("answer = %q, want %q", msg, tt.want)
			}
			want, posts := 0, len(e.modLogPosts(t))
			if strings.HasPrefix(tt.want, "Case 1") {
				want = 1
			}
			if n := e.countCases(t); n != want || posts != want {
				t.Errorf("%d cases, %d posts, want %d of each", n, posts, want)
			}
			if _, banned := e.rest.Banned(memberID); banned != tt.banned {
				t.Errorf("banned = %v", banned)
			}
		})
	}
}

// TestSoftbanLiftFails: a softban whose ban can't be lifted leaves the member banned: the case is
// a ban, and the answer says so. A lift without a clear answer isn't called failed.
func TestSoftbanLiftFails(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		err  error
		want string
	}{
		{"refused", refusal(rest.JSONErrorCodeLackPermissionsToPerformAction), "Case 1: ban, unban failed, DM sent."},
		{"no answer", errors.New("connection reset"), "Case 1: ban, unban not confirmed, DM sent."},
		{"server error", discordtest.RESTError(http.StatusBadGateway, 0), "Case 1: ban, unban not confirmed, DM sent."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.rest.Fail(discordtest.MethodDeleteBan, tt.err)
			ev, got := actionCmd(e.client, validArgs("softban"), staffID, staffRole)
			e.host.OnEvent(ev)
			if msg := answerOf(t, e, got); msg != tt.want {
				t.Errorf("answer = %q, want %q", msg, tt.want)
			}
			if c := e.getCase(t, 1); c.Action != "ban" {
				t.Errorf("case = %+v, want a ban", c)
			}
		})
	}
}

// TestSlowDM: a DM that spends the time it has costs the case neither its fate nor its post: each
// step after it has its whole deadline still, and a timeout's DM isn't cut short by its case.
func TestSlowDM(t *testing.T) {
	t.Parallel()
	for _, cmd := range []string{"warn", "timeout"} {
		t.Run(cmd, func(t *testing.T) {
			t.Parallel()
			var after time.Time // when the step before ended
			steps := []string{}
			full := func(ctx context.Context, what string) {
				steps = append(steps, what)
				if end, ok := ctx.Deadline(); !ok || end.Before(after.Add(bookkeepingTimeout)) {
					t.Errorf("%s has until %v, want %v from %v", what, end, bookkeepingTimeout, after)
				}
			}
			e := newEnvWith(t, envOpts{wrap: func(s caseStore) caseStore {
				return hookStore{
					caseStore: s,
					create: func(ctx context.Context, q db.DBTX, n cases.New) (cases.Case, error) {
						defer func() { after = time.Now() }()
						return s.Create(ctx, q, n)
					},
					sendDM: func(ctx context.Context, _ snowflake.ID, _ cases.DMClass, _ discord.Embed) cases.DM {
						if cmd == "timeout" { // a warning's runs on the interaction's
							full(ctx, "DM")
						}
						after = time.Now()
						return cases.DMSent
					},
					setDM: func(ctx context.Context, q db.DBTX, id int64, dm cases.DM) error {
						full(ctx, "fate")
						return s.SetDM(ctx, q, id, dm)
					},
					post: func(ctx context.Context, id int64, p logpost.Post) {
						full(ctx, "post")
						s.Post(ctx, id, p)
					},
				}
			}})
			want := []string{"DM", "fate", "post"}
			ev, _ := actionCmd(e.client, validArgs("timeout"), staffID, staffRole)
			if cmd == "warn" {
				want = want[1:]
				ev, _ = warnCmd(e.client, warnArgs{target: target{id: memberID, member: true}, reason: "rude"}, staffID, staffRole)
			}
			e.host.OnEvent(ev)
			if !reflect.DeepEqual(steps, want) {
				t.Errorf("steps %v, want %v", steps, want)
			}
			if c := e.getCase(t, 1); c.DM != cases.DMSent || len(e.modLogPosts(t)) != 1 {
				t.Errorf("case %+v, want its DM sent and its post", c)
			}
		})
	}
}

// TestDMFirstSlow: the DM before an action has a limit of its own, so that one that hangs leaves the
// action its time, by command and on the dashboard.
func TestDMFirstSlow(t *testing.T) {
	t.Parallel()
	for _, cmd := range []string{ActionKick, ActionBan, ActionTempban, ActionSoftban} {
		for _, surface := range []string{"command", "dashboard"} {
			t.Run(cmd+"/"+surface, func(t *testing.T) {
				t.Parallel()
				sent := 0
				e := newEnvWith(t, envOpts{wrap: func(s caseStore) caseStore {
					return hookStore{caseStore: s, sendDM: func(ctx context.Context, _ snowflake.ID, _ cases.DMClass, _ discord.Embed) cases.DM {
						sent++
						if end, ok := ctx.Deadline(); !ok || time.Until(end) > dmFirstTimeout {
							t.Errorf("the DM has until %v (%v), want at most %v", end, ok, dmFirstTimeout)
						}
						return cases.DMFailed
					}}
				}})
				if surface == "command" {
					ev, _ := actionCmd(e.client, validArgs(cmd), staffID, staffRole)
					e.host.OnEvent(ev)
				} else {
					e.ready(cmd)
					e.send(t, memberRoutes()[cmd])
				}
				if c := e.getCase(t, 1); sent != 1 || c.Action != cmd || c.DM != cases.DMFailed {
					t.Errorf("%d DMs, case %+v; want the action done after the one that failed", sent, c)
				}
			})
		}
	}
}

// TestOutcomeMsg: an action's own answer goes before the general ones.
func TestOutcomeMsg(t *testing.T) {
	t.Parallel()
	for _, o := range []Outcome{{Done: true, Case: 1}, {Err: errors.New("x")}} {
		o.Msg = msgNotTimedOut()
		if got := o.Answer().English(); got != "Not timed out." {
			t.Errorf("%+v: %q", o, got)
		}
	}
}

// TestMemberActionCaseFails: an action carried out whose case can't be opened says so; nothing
// is posted, and a timeout's DM (which needs the case) isn't sent.
func TestMemberActionCaseFails(t *testing.T) {
	t.Parallel()
	for _, cmd := range []string{"timeout", "kick"} {
		t.Run(cmd, func(t *testing.T) {
			t.Parallel()
			e := newEnvWith(t, envOpts{wrap: func(s caseStore) caseStore {
				return hookStore{caseStore: s, create: func(ctx context.Context, _ db.DBTX, _ cases.New) (cases.Case, error) {
					if _, ok := ctx.Deadline(); !ok || ctx.Err() != nil {
						t.Errorf("case opened on a context without its own deadline")
					}
					return cases.Case{}, errors.New("connection lost")
				}}
			}})
			ev, got := actionCmd(e.client, validArgs(cmd), staffID, staffRole)
			e.host.OnEvent(ev)
			if msg, want := answerOf(t, e, got), fmt.Sprintf("Case not opened: %s done.", cmd); msg != want {
				t.Errorf("answer = %q, want %q", msg, want)
			}
			if posts := e.modLogPosts(t); len(posts) != 0 {
				t.Errorf("mod log = %+v", posts)
			}
			if wantDMs := map[string]int{"timeout": 0, "kick": 1}[cmd]; len(e.dms(memberID)) != wantDMs {
				t.Errorf("DMs = %+v, want %d", e.dms(memberID), wantDMs)
			}
		})
	}
}

// TestTimeoutSetDMFails: a timeout DM whose fate can't be recorded leaves the case pending and
// says so; the case is still posted.
func TestTimeoutSetDMFails(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, envOpts{wrap: func(s caseStore) caseStore {
		return hookStore{caseStore: s, setDM: func(context.Context, db.DBTX, int64, cases.DM) error {
			return errors.New("connection lost")
		}}
	}})
	ev, got := actionCmd(e.client, validArgs("timeout"), staffID, staffRole)
	e.host.OnEvent(ev)
	if msg := answerOf(t, e, got); msg != "Case 1: timeout, DM sent, result not recorded." {
		t.Errorf("answer = %q", msg)
	}
	if c := e.getCase(t, 1); c.DM != cases.DMPending {
		t.Errorf("case DM = %q, want pending", c.DM)
	}
	if posts := e.modLogPosts(t); len(posts) != 1 {
		t.Errorf("mod log = %+v, want the case", posts)
	}
}

// TestHierarchyUncached: a bot member or a target role the cache doesn't hold gives the error
// reply; nothing is done.
func TestHierarchyUncached(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	a := validArgs("kick")
	a.target.roles = []snowflake.ID{unknown}
	ev, got := actionCmd(e.client, a, staffID, staffRole)
	e.host.OnEvent(ev)
	if msg := content(t, got); msg == "" || strings.HasPrefix(msg, "Not") || strings.HasPrefix(msg, "Role") {
		t.Errorf("answer = %q, want the error reply", msg)
	}
	checkNothingDone(t, e)

	e2 := newEnv(t)
	e2.client.Caches.RemoveMember(discordtest.GuildID, discordtest.SelfID)
	ev, got = actionCmd(e2.client, validArgs("kick"), staffID, staffRole)
	e2.host.OnEvent(ev)
	if msg := content(t, got); msg == "" || strings.HasPrefix(msg, "Not") || strings.HasPrefix(msg, "Role") {
		t.Errorf("no bot member: answer = %q, want the error reply", msg)
	}
	checkNothingDone(t, e2)
}

func TestMsgFailed(t *testing.T) {
	t.Parallel()
	if got := msgFailed("unban", string(causeUnknownUser), "no").English(); got != "Unban failed: unknown user." {
		t.Errorf("unknown user: %q", got)
	}
	if got := causeOf(fmt.Errorf("ban: %w", &rest.Error{Code: rest.JSONErrorCodeUnknownUser})); got != causeUnknownUser {
		t.Errorf("wrapped unknown user: %v", got)
	}
	if got := msgSoftbanStuck("2", "failed", string(cases.DMOff)).English(); got != "Case 2: ban, unban failed, DM off." {
		t.Errorf("stuck: %q", got)
	}
	if got := msgSoftbanStuck("2", "failed", string(cases.DMSkipped)).English(); got != "Case 2: ban, unban failed, DM skipped." {
		t.Errorf("stuck, skipped: %q", got)
	}
}

// TestBotPermissions: a command whose permission the bot's roles lack is refused before anything
// is deferred or sent; Administrator grants every one.
func TestBotPermissions(t *testing.T) {
	t.Parallel()
	needs := map[string]discord.Permissions{
		"timeout": discord.PermissionModerateMembers, "untimeout": discord.PermissionModerateMembers,
		"kick": discord.PermissionKickMembers, "ban": discord.PermissionBanMembers, "softban": discord.PermissionBanMembers,
		"tempban": discord.PermissionBanMembers, "unban": discord.PermissionBanMembers,
	}
	names := map[string]string{
		"timeout": "Moderate Members", "untimeout": "Moderate Members", "kick": "Kick Members", "ban": "Ban Members",
		"softban": "Ban Members", "tempban": "Ban Members", "unban": "Ban Members",
	}
	for cmd, perm := range needs {
		for _, tt := range []struct {
			name  string
			perms discord.Permissions
			want  string
		}{
			{"lacking", botPermissions &^ perm, "Bot lacks " + names[cmd] + "."},
			{"administrator", discord.PermissionAdministrator, ""},
		} {
			t.Run(cmd+"/"+tt.name, func(t *testing.T) {
				t.Parallel()
				e := newEnv(t)
				e.client.Caches.AddRole(discord.Role{ID: botRole, GuildID: discordtest.GuildID, Position: 10, Permissions: tt.perms})
				if cmd == "unban" {
					e.rest.SetBanned(memberID)
				}
				ev, got := actionCmd(e.client, validArgs(cmd), staffID, staffRole)
				e.host.OnEvent(ev)
				if tt.want == "" {
					if msg := answerOf(t, e, got); !strings.HasPrefix(msg, "Case 1: ") {
						t.Errorf("answer = %q, want the case", msg)
					}
					return
				}
				if msg := content(t, got); msg != tt.want {
					t.Errorf("answer = %q, want %q", msg, tt.want)
				}
				checkNothingDone(t, e)
			})
		}
	}
}

// TestBanAlreadyBanned: /ban of a user with a ban is refused after the deferral, before any DM
// or ban; nothing is written.
func TestBanAlreadyBanned(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.rest.SetBanned(memberID)
	ev, got := actionCmd(e.client, validArgs("ban"), staffID, staffRole)
	e.host.OnEvent(ev)
	if msg := answerOf(t, e, got); msg != "Already banned." {
		t.Errorf("answer = %q", msg)
	}
	if m := methods(actionCalls(e)); !reflect.DeepEqual(m, []string{discordtest.MethodGetBan}) {
		t.Errorf("calls = %v, want the ban lookup only", m)
	}
	if n := e.countCases(t); n != 0 {
		t.Errorf("%d cases, want none", n)
	}
}

// TestBanNonMember: a user who isn't a member shares no server with the bot, so /ban sends no DM
// and records it off, whatever the dm option says.
func TestBanNonMember(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	a := validArgs("ban")
	a.target.member, a.dm = false, ptr(true)
	ev, got := actionCmd(e.client, a, staffID, staffRole)
	e.host.OnEvent(ev)
	if msg := answerOf(t, e, got); msg != "Case 1: ban, DM off." {
		t.Errorf("answer = %q", msg)
	}
	if m := methods(actionCalls(e)); !reflect.DeepEqual(m, []string{discordtest.MethodGetBan, discordtest.MethodAddBan}) {
		t.Errorf("calls = %v, want no DM", m)
	}
	if c := e.getCase(t, 1); c.DM != cases.DMOff {
		t.Errorf("case DM = %q, want off", c.DM)
	}
}

// TestMemberActionOutlivesInteraction: an interaction context that ends during the Discord action
// doesn't lose what follows: the softban's lift, the case (opened on its own 5 s context), the
// timeout's DM, the post and the answer all run on a live context with a deadline.
func TestMemberActionOutlivesInteraction(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		cmd    string
		method string // the call during which the interaction's context ends
		later  []string
	}{
		{"kick", discordtest.MethodRemoveMember, nil},
		{"softban", discordtest.MethodAddBan, []string{discordtest.MethodDeleteBan}},
		{"tempban", discordtest.MethodAddBan, nil},
		{"timeout", discordtest.MethodUpdateMember, []string{discordtest.MethodCreateDMChannel, discordtest.MethodCreateMessage}},
	} {
		t.Run(tt.cmd, func(t *testing.T) {
			t.Parallel()
			var createErr error
			var createDeadline bool
			e := newEnvWith(t, envOpts{wrap: func(s caseStore) caseStore {
				return hookStore{caseStore: s, create: func(ctx context.Context, q db.DBTX, n cases.New) (cases.Case, error) {
					createErr = ctx.Err()
					_, createDeadline = ctx.Deadline()
					return s.Create(ctx, q, n)
				}}
			}})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			e.rest.FailWhere(tt.method, nil, func(discordtest.Call) bool { cancel(); return false })
			ev, got := actionCmd(e.client, validArgs(tt.cmd), staffID, staffRole)
			ac, ok := ev.Interaction.(discord.ApplicationCommandInteraction)
			if !ok {
				t.Fatal("not a command")
			}
			ce := &handler.CommandEvent{
				ApplicationCommandInteractionCreate: &events.ApplicationCommandInteractionCreate{
					GenericEvent: ev.GenericEvent, ApplicationCommandInteraction: ac, Respond: ev.Respond,
				},
				Ctx: ctx,
			}
			handlers := map[string]handler.SlashCommandHandler{
				"kick": e.mod.slashKick, "softban": e.mod.slashSoftban, "tempban": e.mod.slashTempban, "timeout": e.mod.slashTimeout,
			}
			data, ok := ac.Data.(discord.SlashCommandInteractionData)
			if !ok {
				t.Fatal("not a slash command")
			}
			if err := handlers[tt.cmd](data, ce); err != nil {
				t.Fatal(err)
			}
			if createErr != nil || !createDeadline {
				t.Errorf("case opened on a context with error %v, deadline %v; want a live one with a deadline", createErr, createDeadline)
			}
			if msg := answerOf(t, e, got); !strings.HasPrefix(msg, "Case 1: ") {
				t.Errorf("answer = %q, want the case", msg)
			}
			later := append(slices.Clone(tt.later), discordtest.MethodUpdateInteractionResponse)
			for _, c := range e.rest.Calls() {
				for _, m := range later {
					if c.Method == m && (c.CtxDone || !c.HasDeadline) {
						t.Errorf("%s on an ended context (%v) or without a deadline (%v)", c.Method, c.CtxDone, c.HasDeadline)
					}
				}
			}
			if posts := e.modLogPosts(t); len(posts) != 1 {
				t.Errorf("mod log = %+v, want the case", posts)
			}
		})
	}
}
