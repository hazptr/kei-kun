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
		Caps:   []core.CapID{CapBan, CapCasesEdit, CapCasesView, CapChannels, CapPurge, CapWarn},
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
	i := slices.IndexFunc(s.Endpoints, func(ep webapi.Endpoint) bool { return ep.Path == c.path })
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
		if call.Method == discordtest.MethodAddBan {
			fmt.Fprintf(&b, "ban %d span=%s reason=%q\n", call.UserID, call.DeleteSpan, call.Reason)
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
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			byCommand, byRoute := newEnv(t), newEnv(t)
			ev, _ := tt.command(byCommand)
			byCommand.host.OnEvent(ev)
			byRoute.discordMember(memberID)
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
		{"warn self", func(e testEnv) { e.discordMember(staffID) }, change{path: PathWarn, value: staffID.String(), body: `{"reason":"x"}`}, "409 refused: Not for yourself."},
		{"warn bot", setBot, change{path: PathWarn, value: user, body: `{"reason":"x"}`}, "409 refused: Not for bots."},
		{"warn owner", func(e testEnv) { e.discordMember(ownerID) }, change{path: PathWarn, value: ownerID.String(), body: `{"reason":"x"}`}, "409 refused: Not for the server owner."},
		{"warn protected", func(e testEnv) { e.discordMember(memberID, staffRole) }, change{path: PathWarn, value: user, body: `{"reason":"x"}`}, "409 refused: Protected member."},
		{"warn empty", nil, change{path: PathWarn, value: user, body: `{"reason":" "}`}, "409 refused: Reason: empty."},
		{"warn too long", nil, change{path: PathWarn, value: user, body: `{"reason":"` + long + `"}`}, "409 refused: Reason: over 512 characters."},
		{"warn NUL", nil, change{path: PathWarn, value: user, body: `{"reason":"a\u0000b"}`}, "409 refused: Invalid character."},
		{"note NUL", nil, change{path: PathNote, value: user, body: `{"text":"a\u0000b"}`}, "409 refused: Invalid character."},
		{"reason NUL", nil, change{path: PathCaseReason, value: "1", body: `{"reason":"a\u0000b","baseReason":"reason 1"}`}, "409 refused: Invalid character."},
		{"once too long", nil, change{path: PathNote, value: user, body: `{"text":"x","once":"` + strings.Repeat("x", MaxOnce+1) + `"}`}, "400 bad_request: Bad request."},
		{"note empty", nil, change{path: PathNote, value: user, body: `{"text":" "}`}, "409 refused: Note: empty."},
		{"note too long", nil, change{path: PathNote, value: user, body: `{"text":"` + long + `"}`}, "409 refused: Note: over 512 characters."},
		{"tempban self", func(e testEnv) { e.discordMember(staffID) }, change{path: PathTempban, value: staffID.String(), body: `{"duration":"1h"}`}, "409 refused: Not for yourself."},
		{"tempban protected", func(e testEnv) { e.discordMember(memberID, staffRole) }, change{path: PathTempban, value: user, body: `{"duration":"1h"}`}, "409 refused: Protected member."},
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
				e.rest.Fail(discordtest.MethodGetMember, tt.err)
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

// actOn sends memberID an action no route takes yet, from staffViewer.
func actOn(t *testing.T, e testEnv, prepare prepareFunc, o Options) (res ActionResult, audit string, err error) {
	t.Helper()
	ctx, summary := webapi.WithAuditSlot(webapi.WithViewer(t.Context(), staffViewer()))
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/x", nil)
	r.SetPathValue("user", memberID.String())
	res, err = e.mod.actOn(r, prepare, o)
	return res, summary(), err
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
			e.rest.Fail(discordtest.MethodGetMember, refusal(rest.JSONErrorCodeUnknownMember))
			e.rest.SetUser(tt.user)
			if tt.err != nil {
				e.rest.Fail(discordtest.MethodGetUser, tt.err)
			}
			_, _, err := actOn(t, e, e.mod.PrepareBan, Options{})
			checkRefused(t, err, tt.want)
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

// checkRefused fails unless err is the *webapi.Error want, "" for none.
func checkRefused(t *testing.T, err error, want string) {
	t.Helper()
	if want == "" {
		if err != nil {
			t.Errorf("error %v", err)
		}
		return
	}
	var ae *webapi.Error
	if !errors.As(err, &ae) || fmt.Sprintf("%d %v", ae.Status, ae) != want {
		t.Errorf("%v, want %s", err, want)
	}
}

// TestBanUnreadable: a ban that can't be looked up isn't tried: 503, no DM and nothing in the
// audit trail.
func TestBanUnreadable(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.discordMember(memberID)
	e.rest.Fail(discordtest.MethodGetBan, discordError(http.StatusBadGateway, 0))
	_, audit, err := actOn(t, e, e.mod.PrepareBan, Options{})
	checkRefused(t, err, "503 discord_unavailable: Discord unavailable.")
	if m := methods(actionCalls(e)); audit != "" || !reflect.DeepEqual(m, []string{discordtest.MethodGetMember, discordtest.MethodGetBan}) {
		t.Errorf("audit %q, calls %v; want the two reads", audit, m)
	}
}

// TestCarryOutDiscord: what a route answers when the action itself is a Discord call: a refusal by
// Discord, no clear answer, and done without a case. No route takes such an action yet.
func TestCarryOutDiscord(t *testing.T) {
	t.Parallel()
	kick := func(t *testing.T, e testEnv, dm bool) (ActionResult, string, error) {
		t.Helper()
		e.discordMember(memberID)
		return actOn(t, e, e.mod.PrepareKick, Options{Reason: "rude", NoDM: !dm})
	}
	const failed, unknown = "kick: %d, failed", "kick: %d, no answer from Discord"
	for _, tt := range []struct {
		name  string
		err   error
		dm    bool
		want  string
		audit string
	}{
		{"refused", discordError(http.StatusForbidden, rest.JSONErrorCodeLackPermissionsToPerformAction), false, "502 discord_failed: Kick failed: missing permissions.", failed},
		{"rate limited", discordError(http.StatusTooManyRequests, 0), true, "502 discord_failed: Kick failed. DM already sent.", failed},
		{"server error", discordError(http.StatusBadGateway, 0), false, "502 discord_no_answer: No answer from Discord. Check before trying again.", unknown},
		{"no connection", errors.New("connection reset"), true, "502 discord_no_answer: No answer from Discord. Check before trying again. DM already sent.", unknown},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.rest.Fail(discordtest.MethodRemoveMember, tt.err)
			_, audit, err := kick(t, e, tt.dm)
			if want := fmt.Sprintf(tt.audit, memberID); audit != want {
				t.Errorf("audit %q, want %q", audit, want)
			}
			checkRefused(t, err, tt.want)
			if n := e.countCases(t); n != 0 {
				t.Errorf("%d cases", n)
			}
		})
	}
	t.Run("done", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		res, audit, err := kick(t, e, false)
		if err != nil || res.Case == nil || *res.Case != 1 || res.Problem != "" || audit != "kick: "+memberID.String()+", case 1" {
			t.Errorf("%+v %q %v", res, audit, err)
		}
		for _, c := range e.rest.Calls() {
			if c.Method == discordtest.MethodRemoveMember && c.Reason != "By someone: rude" {
				t.Errorf("audit log reason %q", c.Reason)
			}
		}
	})
	t.Run("no case", func(t *testing.T) {
		t.Parallel()
		e := newEnvWith(t, envOpts{wrap: noCreate})
		res, audit, err := kick(t, e, false)
		if want := (ActionResult{DM: "off", Problem: ProblemCaseNotRecorded}); err != nil || !reflect.DeepEqual(res, want) ||
			audit != "kick: "+memberID.String()+", case not recorded" {
			t.Errorf("%+v %q %v", res, audit, err)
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
		{[]core.CapID{CapBan, CapCasesView}, []string{ActionTempban}},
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
