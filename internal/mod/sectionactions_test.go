package mod

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// discordError is Discord's answer with an HTTP status and a JSON code.
func discordError(status int, code rest.JSONErrorCode) error {
	return &rest.Error{Response: &http.Response{StatusCode: status}, Code: code, Message: "refused"}
}

// staffViewer is staffID on the dashboard: Staff and Moderators, as in the commands' tests.
func staffViewer() webapi.Viewer {
	return webapi.Viewer{
		UserID: staffID, Name: "Nick", Username: "someone",
		Member: core.Member{UserID: staffID, RoleIDs: []snowflake.ID{staffRole}, Permissions: botPermissions},
		Caps:   []core.CapID{CapBan, CapCasesEdit, CapCasesView, CapChannels, CapKick, CapLockdown, CapPurge, CapTimeout, CapWarn},
	}
}

// change is one change sent to the section.
type change struct {
	path, value string // the route's pattern and its path value ({n} or {user})
	body        string
	ctx         context.Context //nolint:containedctx // the request's own, nil for the test's
	viewer      *webapi.Viewer  // nil for staffViewer
	query       string          // a read's parameters
}

// done is what a change answered and left in the audit trail.
type done struct {
	status  int
	body    string
	summary string
	err     error // what isn't the viewer's to see
}

// problem is the envelope's code and message.
func (d done) problem(t *testing.T) string {
	t.Helper()
	var env webapi.Envelope
	if err := json.Unmarshal([]byte(d.body), &env); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%d %s: %s", d.status, env.Error.Code, env.Error.Message)
}

// send sends c as staffViewer through the section's endpoint.
func (e testEnv) send(t *testing.T, c change) done {
	t.Helper()
	s, err := webapi.Collect(e.mod)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(s.Endpoints, func(ep webapi.Endpoint) bool {
		return ep.Path == c.path && (ep.Method == http.MethodGet) == (c.body == "")
	})
	if i < 0 {
		t.Fatalf("no endpoint %s", c.path)
	}
	if c.ctx == nil {
		c.ctx = t.Context()
	}
	if c.viewer == nil {
		v := staffViewer()
		c.viewer = &v
	}
	ctx, summary := webapi.WithAuditSlot(webapi.WithViewer(c.ctx, *c.viewer))
	r := httptest.NewRequestWithContext(ctx, s.Endpoints[i].Method, "/x?"+c.query, strings.NewReader(c.body))
	r.Header.Set("Content-Type", "application/json")
	for _, name := range []string{"n", "user", "channel", "id"} {
		r.SetPathValue(name, c.value)
	}
	rec := httptest.NewRecorder()
	err = s.Endpoints[i].Serve(rec, r)
	var ae *webapi.Error
	if errors.As(err, &ae) {
		writeEnvelope(rec, ae)
		err = nil
	}
	return done{status: rec.Code, body: strings.TrimSpace(rec.Body.String()), summary: summary(), err: err}
}

// discordMember makes Discord answer for id as a member with roles.
func (e testEnv) discordMember(id snowflake.ID, roles ...snowflake.ID) {
	e.rest.SetMember(discord.Member{User: discord.User{ID: id, Username: "target"}, GuildID: discordtest.GuildID, RoleIDs: roles})
}

// traces is what an action left: its case, the DMs and the mod log's posts and their edits, with
// what differs between the surfaces (the source and the footer naming it) taken out after a check.
func (e testEnv) traces(t *testing.T, source string) string {
	t.Helper()
	e.posts.Flush(t.Context())
	c := e.getCase(t, 1)
	if c.Source != source {
		t.Errorf("source %q, want %q", c.Source, source)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s target=%d moderator=%d dm=%s reason=%q edited=%d %v expires=%v\n", c.Action, c.TargetID, c.ModeratorID, c.DM,
		c.Reason, c.ReasonEditedBy, c.ReasonEditedAt, c.ExpiresAt)
	for _, call := range e.rest.Calls() {
		switch call.Method {
		case discordtest.MethodAddBan, discordtest.MethodDeleteBan, discordtest.MethodRemoveMember:
			fmt.Fprintf(&b, "%s %d span=%s reason=%q\n", call.Method, call.UserID, call.DeleteSpan, call.Reason)
		case discordtest.MethodUpdateMember:
			fmt.Fprintf(&b, "%s %d until=%v reason=%q\n", call.Method, call.UserID, call.Member.CommunicationDisabledUntil.Value, call.Reason)
		}
	}
	const footer = `,"footer":{"text":"via dashboard"}`
	out := func(what string, v any) {
		line := jsonLine(t, v)
		if post := strings.Contains(line, `"Moderator"`); post && strings.Contains(line, footer) != (source == cases.SourceDashboard) {
			t.Errorf("%s from %s: %s", what, source, line)
		}
		fmt.Fprintf(&b, "%s %s\n", what, strings.Replace(line, footer, "", 1))
	}
	created := e.rest.Created()
	for i := range created {
		call := &created[i]
		out(fmt.Sprintf("message in %d", call.ChannelID), call.Message)
	}
	updated := e.rest.Updated()
	for i := range updated {
		u := &updated[i]
		out("post edit", u.Update)
	}
	return b.String()
}

// TestSameOnBothSurfaces: a command and its route open the same case, send the same DM and post
// the same, but for the source.
func TestSameOnBothSurfaces(t *testing.T) {
	t.Parallel()
	member := target{id: memberID, member: true}
	user := memberID.String()
	for _, tt := range []struct {
		name    string
		command sent
		route   change
		answer  string
		audit   string
	}{
		{
			name: "warn", command: warned(warnArgs{target: member, reason: " rude **again** "}),
			route: change{path: PathWarn, value: user, body: `{"reason":" rude **again** "}`}, answer: `{"case":1,"dm":"sent","problem":"","change":""}`,
			audit: "warning: " + user + ", case 1",
		},
		{
			name: "warn without DM", command: warned(warnArgs{target: member, reason: "rude", dm: ptr(false)}),
			route: change{path: PathWarn, value: user, body: `{"reason":"rude","dm":false}`}, answer: `{"case":1,"dm":"off","problem":"","change":""}`,
			audit: "warning: " + user + ", case 1",
		},
		{
			name: "note", command: noted(" watch\nthis "),
			route: change{path: PathNote, value: user, body: `{"text":" watch\nthis "}`}, answer: `{"case":1,"dm":"","problem":"","change":""}`,
			audit: "note: " + user + ", case 1",
		},
		{
			name: "tempban", command: act("tempban", func(a *actionArgs) { a.span = ptr("1d") }),
			route:  change{path: PathTempban, value: user, body: `{"duration":"1h","reason":"spam","deleteMessages":"1d"}`},
			answer: `{"case":1,"dm":"sent","problem":"","change":""}`, audit: "temporary ban: " + user + ", case 1",
		},
		{
			name: "tempban without DM", command: act("tempban", func(a *actionArgs) { a.reason, a.dm = nil, ptr(false) }),
			route:  change{path: PathTempban, value: user, body: `{"duration":"1h","dm":false}`},
			answer: `{"case":1,"dm":"off","problem":"","change":""}`, audit: "temporary ban: " + user + ", case 1",
		},
		{
			name: "timeout", command: act("timeout", func(*actionArgs) {}),
			route:  change{path: PathTimeout, value: user, body: `{"duration":"1h","reason":"spam"}`},
			answer: `{"case":1,"dm":"sent","problem":"","change":""}`, audit: "timeout: " + user + ", case 1",
		},
		{
			name: "timeout without DM", command: act("timeout", func(a *actionArgs) { a.reason, a.dm = nil, ptr(false) }),
			route:  change{path: PathTimeout, value: user, body: `{"duration":"1h","dm":false}`},
			answer: `{"case":1,"dm":"off","problem":"","change":""}`, audit: "timeout: " + user + ", case 1",
		},
		{
			name: "untimeout", command: act("untimeout", func(*actionArgs) {}),
			route:  change{path: PathUntimeout, value: user, body: `{"reason":"spam"}`},
			answer: `{"case":1,"dm":"","problem":"","change":""}`, audit: "timeout removed: " + user + ", case 1",
		},
		{
			name: "kick", command: act("kick", func(*actionArgs) {}),
			route:  change{path: PathKick, value: user, body: `{"reason":"spam"}`},
			answer: `{"case":1,"dm":"sent","problem":"","change":""}`, audit: "kick: " + user + ", case 1",
		},
		{
			name: "ban", command: act("ban", func(a *actionArgs) { a.span = ptr("1h") }),
			route:  change{path: PathBan, value: user, body: `{"reason":"spam","deleteMessages":"1h"}`},
			answer: `{"case":1,"dm":"sent","problem":"","change":""}`, audit: "ban: " + user + ", case 1",
		},
		{
			name: "softban", command: act("softban", func(*actionArgs) {}),
			route:  change{path: PathSoftban, value: user, body: `{"reason":"spam"}`},
			answer: `{"case":1,"dm":"sent","problem":"","change":""}`, audit: "softban: " + user + ", case 1",
		},
		{
			name: "unban", command: act("unban", func(*actionArgs) {}),
			route:  change{path: PathUnban, value: user, body: `{"reason":"spam"}`},
			answer: `{"case":1,"dm":"","problem":"","change":""}`, audit: "unban: " + user + ", case 1",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			byCommand, byRoute := newEnv(t), newEnv(t)
			byCommand.ready(tt.name)
			ev, _ := tt.command(byCommand)
			byCommand.host.OnEvent(ev)
			byRoute.ready(tt.name)
			got := byRoute.send(t, tt.route)
			if got.status != http.StatusOK || got.body != tt.answer || got.summary != tt.audit || got.err != nil {
				t.Errorf("route: %+v, want %s, audit %q", got, tt.answer, tt.audit)
			}
			a, b := byCommand.traces(t, cases.SourceBot), byRoute.traces(t, cases.SourceDashboard)
			if a != b {
				t.Errorf("command left\n%s\nroute left\n%s", a, b)
			}
		})
	}
	t.Run("reason", func(t *testing.T) {
		t.Parallel()
		byCommand, byRoute := newEnv(t), newEnv(t)
		for _, e := range []testEnv{byCommand, byRoute} {
			ev, _ := noted("old")(e)
			e.host.OnEvent(ev)
			e.posts.Flush(t.Context())
		}
		ev, _ := reasoned(1, " new ")(byCommand)
		byCommand.host.OnEvent(ev)
		got := byRoute.send(t, change{path: PathCaseReason, value: "1", body: `{"reason":" new ","baseReason":"old"}`})
		var c Case
		if err := json.Unmarshal([]byte(got.body), &c); err != nil {
			t.Fatal(err)
		}
		if got.status != http.StatusOK || c.Reason != "new" || c.ReasonEditedBy == nil || *c.ReasonEditedBy != staffID ||
			c.People[staffID].Name == "" || got.summary != "case 1: reason" {
			t.Errorf("route: %+v", got)
		}
		if a, b := byCommand.traces(t, cases.SourceBot), byRoute.traces(t, cases.SourceBot); a != b || !strings.Contains(b, "post edit") {
			t.Errorf("command left\n%s\nroute left\n%s", a, b)
		}
	})
}

// TestRoutesRefuse: each route refuses what its command does, in its words, and leaves nothing.
func TestRoutesRefuse(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("é", cases.MaxReason+1)
	setBot := func(e testEnv) {
		e.rest.SetMember(discord.Member{User: discord.User{ID: memberID, Bot: true}, GuildID: discordtest.GuildID})
	}
	user := memberID.String()
	for _, tt := range []struct {
		name  string
		setup func(e testEnv)
		send  change
		want  string
	}{
		{"warn self", nil, change{path: PathWarn, value: staffID.String(), body: `{"reason":"x"}`}, "409 refused: Not for yourself."},
		{"warn bot", setBot, change{path: PathWarn, value: user, body: `{"reason":"x"}`}, "409 refused: Not for bots."},
		{"warn owner", func(e testEnv) { e.discordMember(ownerID) }, change{path: PathWarn, value: ownerID.String(), body: `{"reason":"x"}`}, "409 refused: Not for the server owner."},
		{"warn protected", func(e testEnv) { e.discordMember(memberID, staffRole) }, change{path: PathWarn, value: user, body: `{"reason":"x"}`}, "409 refused: No mod actions on this member."},
		{"warn empty", nil, change{path: PathWarn, value: user, body: `{"reason":" "}`}, "409 refused: Reason: empty."},
		{"warn too long", nil, change{path: PathWarn, value: user, body: `{"reason":"` + long + `"}`}, "409 refused: Reason: over 512 characters."},
		{"warn NUL", nil, change{path: PathWarn, value: user, body: `{"reason":"a\u0000b"}`}, "409 refused: Invalid character."},
		{"note NUL", nil, change{path: PathNote, value: user, body: `{"text":"a\u0000b"}`}, "409 refused: Invalid character."},
		{"reason NUL", nil, change{path: PathCaseReason, value: "1", body: `{"reason":"a\u0000b","baseReason":"reason 1"}`}, "409 refused: Invalid character."},
		{"once too long", nil, change{path: PathNote, value: user, body: `{"text":"x","once":"` + strings.Repeat("x", MaxOnce+1) + `"}`}, "400 bad_request: Bad request."},
		{"note empty", nil, change{path: PathNote, value: user, body: `{"text":" "}`}, "409 refused: Note: empty."},
		{"note too long", nil, change{path: PathNote, value: user, body: `{"text":"` + long + `"}`}, "409 refused: Note: over 512 characters."},
		{"tempban self", nil, change{path: PathTempban, value: staffID.String(), body: `{"duration":"1h"}`}, "409 refused: Not for yourself."},
		{"tempban protected", func(e testEnv) { e.discordMember(memberID, staffRole) }, change{path: PathTempban, value: user, body: `{"duration":"1h"}`}, "409 refused: No mod actions on this member."},
		{"tempban a higher role", func(e testEnv) { e.discordMember(memberID, midRole) }, change{path: PathTempban, value: user, body: `{"duration":"1h"}`}, "409 refused: Role not below yours."},
		{"tempban without a duration", nil, change{path: PathTempban, value: user, body: `{}`}, "409 refused: Duration: invalid."},
		{"tempban too short", nil, change{path: PathTempban, value: user, body: `{"duration":"30s"}`}, "409 refused: Duration: 1m to 365d."},
		{"tempban bad span", nil, change{path: PathTempban, value: user, body: `{"duration":"1h","deleteMessages":"8d"}`}, "409 refused: Delete messages: 0 to 1w."},
		{"tempban of a banned user", func(e testEnv) { e.rest.SetBanned(memberID) }, change{path: PathTempban, value: user, body: `{"duration":"1h"}`}, "409 refused: Already banned."},
		{"reason empty", nil, change{path: PathCaseReason, value: "1", body: `{"reason":" ","baseReason":"reason 1"}`}, "409 refused: Reason: empty."},
		{"reason too long", nil, change{path: PathCaseReason, value: "1", body: `{"reason":"` + long + `","baseReason":"reason 1"}`}, "409 refused: Reason: over 512 characters."},
		{"reason changed since", nil, change{path: PathCaseReason, value: "1", body: `{"reason":"x","baseReason":"other"}`}, "409 conflict: Conflict."},
		{"reason without its base", nil, change{path: PathCaseReason, value: "1", body: `{"reason":"x"}`}, "400 bad_request: Bad request."},
		{"no such case", nil, change{path: PathCaseReason, value: "7", body: `{"reason":"x","baseReason":"reason 1"}`}, "404 not_found: Not found."},
		{"not a case number", nil, change{path: PathCaseReason, value: "x", body: `{"reason":"x","baseReason":"reason 1"}`}, "404 not_found: Not found."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.openCases(t, 1)
			e.discordMember(memberID)
			if tt.setup != nil {
				tt.setup(e)
			}
			got := e.send(t, tt.send)
			if msg := got.problem(t); msg != tt.want || got.summary != "" {
				t.Errorf("%s, audit %q; want %s", msg, got.summary, tt.want)
			}
			if n := e.countCases(t); n != 1 || len(e.rest.Created()) != 0 || e.getCase(t, 1).Reason != "reason 1" {
				t.Errorf("%d cases, sent %+v, case %+v; want nothing done", n, e.rest.Created(), e.getCase(t, 1))
			}
		})
	}
}

// TestLookupTarget: the target is what Discord says at that moment, whatever the member cache
// holds: a member, someone not in the server (whom a note takes and a warning doesn't), no
// account, or no answer, which refuses both.
func TestLookupTarget(t *testing.T) {
	t.Parallel()
	const down = "503 discord_unavailable: Discord unavailable."
	for _, tt := range []struct {
		name       string
		err        error // Discord's answer; nil: a member
		warn, note string
	}{
		{"member", nil, "", ""},
		{"not in the server", discordError(http.StatusNotFound, rest.JSONErrorCodeUnknownMember), "409 refused: Not a member.", ""},
		{"no account", discordError(http.StatusNotFound, rest.JSONErrorCodeUnknownUser), "404 not_found: Not found.", "404 not_found: Not found."},
		{"unknown guild", discordError(http.StatusNotFound, rest.JSONErrorCodeUnknownGuild), down, down},
		{"forbidden", discordError(http.StatusForbidden, rest.JSONErrorCodeMissingAccess), down, down},
		{"rate limited", discordError(http.StatusTooManyRequests, 0), down, down},
		{"server error", discordError(http.StatusBadGateway, 0), down, down},
		{"no connection", errors.New("connection reset"), down, down},
		{"too slow", context.DeadlineExceeded, down, down},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			// The cache still lists them: nothing may read that.
			e.client.Caches.AddMember(discord.Member{User: discord.User{ID: memberID}, GuildID: discordtest.GuildID})
			e.discordMember(memberID)
			e.rest.SetUser(discord.User{ID: memberID})
			if tt.err != nil {
				e.rest.FailWhere(discordtest.MethodGetMember, tt.err, about(memberID))
			}
			opened := 0
			for _, c := range []struct {
				send change
				want string
			}{
				{change{path: PathWarn, value: memberID.String(), body: `{"reason":"x"}`}, tt.warn},
				{change{path: PathNote, value: memberID.String(), body: `{"text":"x"}`}, tt.note},
			} {
				got := e.send(t, c.send)
				if c.want == "" {
					opened++
					if got.status != http.StatusOK {
						t.Errorf("%s: %+v, want it done", c.send.path, got)
					}
				} else if msg := got.problem(t); msg != c.want {
					t.Errorf("%s: %s, want %s", c.send.path, msg, c.want)
				}
			}
			if n := e.countCases(t); n != opened {
				t.Errorf("%d cases, want %d", n, opened)
			}
			for _, c := range e.rest.Calls() {
				if c.Method == discordtest.MethodGetMember && (!c.HasDeadline || c.GuildID != discordtest.GuildID) {
					t.Errorf("lookup %+v: want the bound server, with a deadline", c)
				}
			}
		})
	}
	e := newEnv(t)
	for _, id := range []string{"", "0", "abc", "-1", "9223372036854775808"} {
		if got := e.send(t, change{path: PathWarn, value: id, body: `{"reason":"x"}`}).problem(t); got != "404 not_found: Not found." {
			t.Errorf("user %q: %s", id, got)
		}
	}
	if n := len(e.rest.Calls()); n != 0 {
		t.Errorf("%d calls for IDs that can't be users", n)
	}
}

// TestRouteAfterwards: a DM that fails or can't be recorded is the action's result, not an error;
// a case that can't be opened is one, since a warning is its case.
func TestRouteAfterwards(t *testing.T) {
	t.Parallel()
	warn := change{path: PathWarn, value: memberID.String(), body: `{"reason":"x"}`}
	t.Run("DM failed", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		e.discordMember(memberID)
		fails(discordtest.MethodCreateMessage, rest.JSONErrorCodeCannotSendMessagesToThisUser)(t, e)
		if got := e.send(t, warn); got.body != `{"case":1,"dm":"failed","problem":"","change":""}` {
			t.Errorf("%+v", got)
		}
	})
	t.Run("DM not recorded", func(t *testing.T) {
		t.Parallel()
		e := newEnvWith(t, envOpts{wrap: noSetDM})
		e.discordMember(memberID)
		if got := e.send(t, warn); got.body != `{"case":1,"dm":"sent","problem":"dm_not_recorded","change":""}` {
			t.Errorf("%+v", got)
		}
	})
	t.Run("no case", func(t *testing.T) {
		t.Parallel()
		e := newEnvWith(t, envOpts{wrap: noCreate})
		e.discordMember(memberID)
		if got := e.send(t, warn); got.err == nil || got.summary != "" || len(e.rest.Created()) != 0 {
			t.Errorf("%+v, sent %+v; want an error and nothing sent", got, e.rest.Created())
		}
	})
	t.Run("page closed", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		e.discordMember(memberID)
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		e.rest.FailWhere(discordtest.MethodCreateDMChannel, nil, func(discordtest.Call) bool { cancel(); return false })
		warn := warn
		warn.ctx = ctx
		e.send(t, warn)
		e.posts.Flush(t.Context())
		if c := e.getCase(t, 1); c.DM != cases.DMSent || len(e.modLogPosts(t)) != 1 {
			t.Errorf("case %+v, posts %+v; want the DM sent and the case posted", c, e.modLogPosts(t))
		}
		for _, c := range e.rest.Calls() {
			if c.Method == discordtest.MethodCreateMessage && c.ChannelID != modLog && (c.CtxDone || !c.HasDeadline) {
				t.Errorf("DM %+v on an ended context or without a deadline", c)
			}
		}
	})
}

// about matches the calls about user.
func about(user snowflake.ID) func(discordtest.Call) bool {
	return func(c discordtest.Call) bool { return c.UserID == user }
}

// TestTargetNotInServer: someone not in the server is known by their account: a bot is refused as
// the command does, and without the account's answer nothing is done.
func TestTargetNotInServer(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		user discord.User
		err  error
		want string // "" banned
	}{
		{"person", discord.User{ID: memberID}, nil, ""},
		{"bot", discord.User{ID: memberID, Bot: true}, nil, "409 refused: Not for bots."},
		{"system user", discord.User{ID: memberID, System: true}, nil, "409 refused: Not for bots."},
		{"no account", discord.User{}, refusal(rest.JSONErrorCodeUnknownUser), "404 not_found: Not found."},
		{"no answer", discord.User{}, errors.New("connection reset"), "503 discord_unavailable: Discord unavailable."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.rest.SetUser(tt.user)
			if tt.err != nil {
				e.rest.Fail(discordtest.MethodGetUser, tt.err)
			}
			got := e.send(t, change{path: PathBan, value: memberID.String(), body: `{}`})
			if tt.want == "" {
				if got.status != http.StatusOK {
					t.Errorf("%+v, want them banned", got)
				}
			} else if msg := got.problem(t); msg != tt.want {
				t.Errorf("%s, want %s", msg, tt.want)
			}
			if n, want := e.countCases(t), map[bool]int{true: 1}[tt.want == ""]; n != want {
				t.Errorf("%d cases, want %d", n, want)
			}
			for _, c := range e.rest.Calls() {
				if c.Method == discordtest.MethodGetUser && !c.HasDeadline {
					t.Error("account read without a deadline")
				}
			}
		})
	}
}

// TestBanUnreadable: a ban that can't be looked up isn't tried: 503, no DM and nothing in the
// audit trail.
func TestBanUnreadable(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.discordMember(memberID)
	e.rest.Fail(discordtest.MethodGetBan, discordError(http.StatusBadGateway, 0))
	got := e.send(t, change{path: PathBan, value: memberID.String(), body: `{}`})
	if msg := got.problem(t); msg != "503 discord_unavailable: Discord unavailable." {
		t.Error(msg)
	}
	want := []string{discordtest.MethodGetMember, discordtest.MethodGetMember, discordtest.MethodGetBan}
	if m := methods(actionCalls(e)); got.summary != "" || !reflect.DeepEqual(m, want) {
		t.Errorf("audit %q, calls %v; want the three reads", got.summary, m)
	}
}

// TestCarryOutDiscord: what a route answers when the action itself is a Discord call: a refusal by
// Discord, no clear answer, which never reads as failed, and done without a case.
func TestCarryOutDiscord(t *testing.T) {
	t.Parallel()
	const failed, unknown = "kick: %d, failed", "kick: %d, no answer from Discord"
	quiet, loud := `{"reason":"rude","dm":false}`, `{"reason":"rude"}`
	kick := change{path: PathKick, value: memberID.String(), body: quiet}
	for _, tt := range []struct {
		name  string
		err   error
		body  string
		want  string
		audit string
	}{
		{"refused", discordError(http.StatusForbidden, rest.JSONErrorCodeLackPermissionsToPerformAction), quiet, "502 discord_failed: Kick failed: missing permissions.", failed},
		{"rate limited", discordError(http.StatusTooManyRequests, 0), loud, "502 discord_failed: Kick failed. DM already sent.", failed},
		{"server error", discordError(http.StatusBadGateway, 0), quiet, "502 discord_no_answer: No answer from Discord. Check before trying again.", unknown},
		{"no connection", errors.New("connection reset"), loud, "502 discord_no_answer: No answer from Discord. Check before trying again. DM already sent.", unknown},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.discordMember(memberID)
			e.rest.Fail(discordtest.MethodRemoveMember, tt.err)
			kick := kick
			kick.body = tt.body
			got := e.send(t, kick)
			if want := fmt.Sprintf(tt.audit, memberID); got.summary != want {
				t.Errorf("audit %q, want %q", got.summary, want)
			}
			if msg := got.problem(t); msg != tt.want {
				t.Errorf("%s, want %s", msg, tt.want)
			}
			if n := e.countCases(t); n != 0 {
				t.Errorf("%d cases", n)
			}
		})
	}
	t.Run("no case", func(t *testing.T) {
		t.Parallel()
		e := newEnvWith(t, envOpts{wrap: noCreate})
		e.discordMember(memberID)
		got := e.send(t, kick)
		if got.body != `{"case":null,"dm":"off","problem":"case_not_recorded","change":""}` ||
			got.summary != "kick: "+memberID.String()+", case not recorded" {
			t.Errorf("%+v", got)
		}
	})
}

// TestSoftbanStuck: a softban whose ban couldn't be lifted, or may not be, says so, with its case a
// ban, recorded or not.
func TestSoftbanStuck(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		err  error
		wrap func(caseStore) caseStore
		want string
	}{
		{"refused", refusal(rest.JSONErrorCodeLackPermissionsToPerformAction), nil, `{"case":1,"dm":"sent","problem":"","change":"not_lifted"}`},
		{"no answer", errors.New("connection reset"), nil, `{"case":1,"dm":"sent","problem":"","change":"lift_unknown"}`},
		{"no case", refusal(rest.JSONErrorCodeLackPermissionsToPerformAction), noCreate, `{"case":null,"dm":"sent","problem":"case_not_recorded","change":"not_lifted"}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnvWith(t, envOpts{wrap: tt.wrap})
			e.discordMember(memberID)
			e.rest.Fail(discordtest.MethodDeleteBan, tt.err)
			got := e.send(t, change{path: PathSoftban, value: memberID.String(), body: `{}`})
			if got.body != tt.want || !strings.HasPrefix(got.summary, "ban: ") {
				t.Errorf("%+v, want %s", got, tt.want)
			}
			if tt.wrap == nil && e.getCase(t, 1).Action != cmdBan {
				t.Errorf("case %+v, want a ban", e.getCase(t, 1))
			}
		})
	}
}

// memberRoutes are the routes of the member actions, each with a body its command's happy path has.
func memberRoutes() map[string]change {
	user := memberID.String()
	return map[string]change{
		ActionTimeout:   {path: PathTimeout, value: user, body: `{"duration":"1h","reason":"spam"}`},
		ActionUntimeout: {path: PathUntimeout, value: user, body: `{"reason":"spam"}`},
		ActionKick:      {path: PathKick, value: user, body: `{"reason":"spam"}`},
		ActionBan:       {path: PathBan, value: user, body: `{"reason":"spam"}`},
		ActionTempban:   {path: PathTempban, value: user, body: `{"duration":"1h","reason":"spam"}`},
		ActionSoftban:   {path: PathSoftban, value: user, body: `{"reason":"spam"}`},
		ActionUnban:     {path: PathUnban, value: user, body: `{"reason":"spam"}`},
	}
}

// ready is e with memberID as action needs them: timed out, banned, or a plain member with roles.
func (e testEnv) ready(action string, roles ...snowflake.ID) {
	m := discord.Member{User: discord.User{ID: memberID, Username: "target"}, GuildID: discordtest.GuildID, RoleIDs: roles}
	switch action {
	case ActionUntimeout:
		m.CommunicationDisabledUntil = timedOut()
	case ActionUnban:
		e.rest.SetBanned(memberID)
		e.rest.SetUser(m.User)
		return
	}
	e.rest.SetMember(m)
}

// TestRoutesRefuseAsCommands: whom a command refuses its route refuses in the same words, for every
// member action, and neither does anything.
func TestRoutesRefuseAsCommands(t *testing.T) {
	t.Parallel()
	for action, route := range memberRoutes() {
		if action == ActionUnban { // its user isn't a member: nothing about them to check
			continue
		}
		for _, tt := range []struct {
			name string
			who  target
		}{
			{"self", target{id: staffID, member: true, roles: []snowflake.ID{staffRole}}},
			{"bot", target{id: botID, member: true, bot: true}},
			{"owner", target{id: ownerID, member: true}},
			{"staff", target{id: memberID, member: true, roles: []snowflake.ID{staffRole}}},
			{"administrator", target{id: memberID, member: true, roles: []snowflake.ID{adminRole}}},
			{"above the bot", target{id: memberID, member: true, roles: []snowflake.ID{highRole}}},
			{"above the moderator", target{id: memberID, member: true, roles: []snowflake.ID{midRole}}},
			{"not a member", target{id: memberID}},
		} {
			if tt.name == "not a member" && (action == ActionBan || action == ActionTempban) {
				continue
			}
			t.Run(action+"/"+tt.name, func(t *testing.T) {
				t.Parallel()
				byCommand, byRoute := newEnv(t), newEnv(t)
				args := validArgs(action)
				args.target = tt.who
				ev, answers := actionCmd(byCommand.client, args, staffID, staffRole)
				byCommand.host.OnEvent(ev)
				msg, ok := one(t, answers).Data.(discord.MessageCreate)
				if !ok || msg.Content == "" {
					t.Fatalf("the command answered %+v", answers.All())
				}
				u := discord.User{ID: tt.who.id, Bot: tt.who.bot}
				byRoute.rest.SetUser(u)
				if tt.who.member {
					m := discord.Member{User: u, RoleIDs: tt.who.roles}
					if tt.who.id != staffID { // who acts isn't timed out
						m.CommunicationDisabledUntil = args.timedOut
					}
					byRoute.rest.SetMember(m)
				}
				send := route
				send.value = tt.who.id.String()
				if got, want := byRoute.send(t, send).problem(t), "409 refused: "+msg.Content; got != want {
					t.Errorf("%s, want %s", got, want)
				}
				for _, c := range byRoute.rest.Calls() {
					if c.Method != discordtest.MethodGetMember && c.Method != discordtest.MethodGetUser {
						t.Errorf("called %+v", c)
					}
				}
				if n := byRoute.countCases(t); n != 0 {
					t.Errorf("%d cases", n)
				}
			})
		}
	}
}

// TestActingMember: an action about a person is taken by the member Discord has at that moment, not
// the session's: a role taken away since, the capability or its Discord permission with it, a timeout,
// a departure or no answer stop it before the target is touched.
func TestActingMember(t *testing.T) {
	t.Parallel()
	const down = "503 discord_unavailable: Discord unavailable."
	acting := func(change func(m *discord.Member)) func(e testEnv) {
		return func(e testEnv) {
			m := staffMember()
			change(&m)
			e.rest.SetMember(m)
		}
	}
	until := ptr(testNow().Add(time.Minute))
	for _, tt := range []struct {
		name  string
		setup func(e testEnv)
		want  string // %s: the capability's label; "" done
	}{
		{"as in the session", func(testEnv) {}, ""},
		{"role removed", acting(func(m *discord.Member) { m.RoleIDs = nil }), "403 missing_capability: Needs %s."},
		{"permission removed", acting(func(m *discord.Member) { m.RoleIDs = []snowflake.ID{bareMod} }), "403 missing_capability: Needs %s."},
		{"timed out", acting(func(m *discord.Member) { m.CommunicationDisabledUntil = until }), "403 timed_out: You're timed out."},
		{"timeout over", acting(func(m *discord.Member) { m.CommunicationDisabledUntil = ptr(testNow()) }), ""},
		{"administrator with a timeout", acting(func(m *discord.Member) {
			m.RoleIDs, m.CommunicationDisabledUntil = []snowflake.ID{adminRole}, until
		}), ""},
		{"screening", acting(func(m *discord.Member) { m.Pending = true }), "403 missing_capability: Needs %s."},
		{"left", func(e testEnv) {
			e.rest.FailWhere(discordtest.MethodGetMember, refusal(rest.JSONErrorCodeUnknownMember), about(staffID))
		}, "403 missing_capability: Needs %s."},
		{"no answer", func(e testEnv) {
			e.rest.FailWhere(discordtest.MethodGetMember, errors.New("connection reset"), about(staffID))
		}, down},
	} {
		for action, route := range memberRoutes() {
			t.Run(tt.name+"/"+action, func(t *testing.T) {
				t.Parallel()
				e := newEnv(t)
				e.ready(action)
				tt.setup(e)
				got := e.send(t, route)
				if tt.want == "" {
					if got.status != http.StatusOK || e.countCases(t) != 1 {
						t.Errorf("%+v, want it done", got)
					}
					return
				}
				want := tt.want
				if strings.Contains(want, "%s") {
					label, _ := e.mod.access.Label(memberCap(action))
					want = fmt.Sprintf(want, label.English())
				}
				if msg := got.problem(t); msg != want || got.summary != "" {
					t.Errorf("%s, audit %q; want %s", msg, got.summary, want)
				}
				if m := methods(e.rest.Calls()); !slices.Equal(m, []string{discordtest.MethodGetMember}) || e.countCases(t) != 0 {
					t.Errorf("calls %v, %d cases; want the acting member read alone", m, e.countCases(t))
				}
			})
		}
	}
	t.Run("a lower role now", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		const between = snowflake.ID(1215000000000009000) // below staffRole, above bareMod
		e.client.Caches.AddRole(discord.Role{ID: between, GuildID: discordtest.GuildID, Position: 5})
		m := staffMember()
		m.RoleIDs = []snowflake.ID{modRole, bareMod}
		e.rest.SetMember(m)
		e.discordMember(memberID, between)
		if got := e.send(t, memberRoutes()[ActionBan]).problem(t); got != "409 refused: Role not below yours." {
			t.Error(got)
		}
	})
}

// TestCaseActions: a case offers what the viewer's capabilities allow.
func TestCaseActions(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		caps []core.CapID
		want []string
	}{
		{nil, []string{}},
		{[]core.CapID{CapCasesView}, []string{}},
		{[]core.CapID{CapCasesEdit, CapCasesView}, []string{ActionReason}},
		{[]core.CapID{CapCasesView, CapWarn}, []string{ActionWarn, ActionNote}},
		{[]core.CapID{CapCasesView, CapTimeout}, []string{ActionTimeout, ActionUntimeout}},
		{[]core.CapID{CapCasesView, CapKick}, []string{ActionKick}},
		{[]core.CapID{CapBan, CapCasesView}, []string{ActionBan, ActionTempban, ActionSoftban, ActionUnban}},
	} {
		if got := caseActions(webapi.Viewer{Caps: tt.caps}); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%v: %v, want %v", tt.caps, got, tt.want)
		}
	}
}

// TestMaxReason: the page's limit is the store's.
func TestMaxReason(t *testing.T) {
	t.Parallel()
	if MaxReason != cases.MaxReason {
		t.Errorf("MaxReason %d, cases' %d", MaxReason, cases.MaxReason)
	}
}

// rangeValue is a duration in a range refusal, written as it is typed in every language.
var rangeValue = regexp.MustCompile(`\x{e002}[0-9a-z]+\x{e003}`)

// TestCommandsPseudo: every answer of every scenario in the member's language, and what the
// server reads (the audit log's reasons, the DM's fields) in the server's.
func TestCommandsPseudo(t *testing.T) {
	t.Parallel()
	pseudo, en := i18ntest.Pseudo(t), testLocales(t).server
	answers := func(t *testing.T, s scenario, l locales) (texts, reasons, fields []string) {
		t.Helper()
		s.opts.locales = l
		e := newEnvWith(t, s.opts)
		if s.setup != nil {
			s.setup(t, e)
		}
		ev, got := s.cmd(e)
		e.host.OnEvent(ev)
		e.posts.Flush(t.Context())
		for _, r := range got.All() {
			if mc, ok := r.Data.(discord.MessageCreate); ok && mc.Content != "" {
				texts = append(texts, mc.Content)
			}
		}
		for _, u := range e.rest.Edits() {
			texts = append(texts, *u.Content)
		}
		for _, c := range e.rest.Calls() {
			if c.Reason != "" {
				reasons = append(reasons, c.Reason)
			}
			if c.Message != nil && c.ChannelID != modLog {
				for _, em := range c.Message.Embeds {
					for _, f := range em.Fields {
						fields = append(fields, f.Name)
					}
				}
			}
		}
		return texts, reasons, fields
	}
	for _, s := range scenarios() {
		if s.name == "warn no case" { // the host's own error reply
			continue
		}
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()
			texts, reasons, fields := answers(t, s, twoLocales{member: pseudo, server: en})
			if len(texts) != 1 || !strings.ContainsRune(texts[0], '⟦') {
				t.Errorf("answers %q not in the member's language", texts)
			}
			if len(texts) == 1 {
				i18ntest.NoEnglish(t, rangeValue.ReplaceAllString(texts[0], ""))
			}
			for _, r := range reasons {
				if !strings.HasPrefix(r, "By someone") && !strings.HasPrefix(r, "Tempban 1 · By someone") {
					t.Errorf("audit log reason %q not in the server's language", r)
				}
			}
			for _, f := range fields {
				if f != "Ends" {
					t.Errorf("DM field %q not in the server's language", f)
				}
			}
			texts, reasons, fields = answers(t, s, twoLocales{member: en, server: pseudo})
			if len(texts) != 1 || strings.ContainsRune(texts[0], '⟦') {
				t.Errorf("answers %q in the server's language", texts)
			}
			for _, r := range slices.Concat(reasons, fields) {
				if !strings.ContainsRune(r, '⟦') {
					t.Errorf("%q not in the server's language", r)
				}
			}
		})
	}
}

// TestHistoryPseudo: /history's own texts in the member's language; the cases' titles and reasons
// are cases'.
func TestHistoryPseudo(t *testing.T) {
	t.Parallel()
	v := History(i18ntest.Pseudo(t), memberID, cases.Page{Number: 1, Pages: 2, Total: 11})
	em := v.Embeds[0]
	row, ok := v.Components[0].(discord.ActionRowComponent)
	if !ok {
		t.Fatalf("components %+v", v.Components)
	}
	texts := make([]string, 0, 3+len(row.Components))
	texts = append(texts, em.Title, em.Description, em.Footer.Text)
	for _, c := range row.Components {
		b, ok := c.(discord.ButtonComponent)
		if !ok {
			t.Fatalf("component %+v", c)
		}
		texts = append(texts, b.Label)
	}
	for _, s := range texts {
		if !strings.ContainsRune(s, '⟦') {
			t.Errorf("%q not rendered by the pseudo-locale", s)
		}
	}
	i18ntest.NoEnglish(t, texts...)
}
