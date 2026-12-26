package mod

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/goldentest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// sent is a command as it is sent to the host: one of the test commands, bound to its arguments.
type sent func(e testEnv) (*events.InteractionCreate, *discordtest.Responses)

// scenario is one command and what is wrong around it.
type scenario struct {
	name  string
	opts  envOpts
	setup func(t *testing.T, e testEnv)
	cmd   sent
}

// act is cmd's happy path, changed by edit, by staff.
func act(cmd string, edit func(a *actionArgs)) sent {
	return func(e testEnv) (*events.InteractionCreate, *discordtest.Responses) {
		a := validArgs(cmd)
		if edit != nil {
			edit(&a)
		}
		return actionCmd(e.client, a, staffID, staffRole)
	}
}

func warned(w warnArgs) sent {
	return func(e testEnv) (*events.InteractionCreate, *discordtest.Responses) {
		return warnCmd(e.client, w, staffID, staffRole)
	}
}

func noted(text string) sent {
	return func(e testEnv) (*events.InteractionCreate, *discordtest.Responses) {
		return noteCmd(e.client, memberID, text, staffID, staffRole)
	}
}

func reasoned(number int, reason string) sent {
	return func(e testEnv) (*events.InteractionCreate, *discordtest.Responses) {
		return reasonCmd(e.client, number, reason, staffID, staffRole)
	}
}

// refusal is Discord refusing a call with code, under the status it gives that code.
func refusal(code rest.JSONErrorCode) error {
	switch code {
	case rest.JSONErrorCodeUnknownUser, rest.JSONErrorCodeUnknownMember, rest.JSONErrorCodeUnknownBan:
		return discordtest.RESTError(http.StatusNotFound, code)
	default:
		return discordtest.RESTError(http.StatusForbidden, code)
	}
}

// fails makes method fail with Discord's code on every call but the mod log's.
func fails(method string, code rest.JSONErrorCode) func(*testing.T, testEnv) {
	return func(_ *testing.T, e testEnv) {
		e.rest.FailWhere(method, refusal(code),
			func(c discordtest.Call) bool { return c.ChannelID != modLog })
	}
}

// noCreate and noSetDM are stores that lose the connection at that step.
func noCreate(s caseStore) caseStore {
	return hookStore{caseStore: s, create: func(context.Context, db.DBTX, cases.New) (cases.Case, error) {
		return cases.Case{}, errors.New("connection lost")
	}}
}

func noSetDM(s caseStore) caseStore {
	return hookStore{caseStore: s, setDM: func(context.Context, db.DBTX, int64, cases.DM) error {
		return errors.New("connection lost")
	}}
}

// scenarios are every reply, refusal and failure of the commands that change something.
func scenarios() []scenario {
	member := target{id: memberID, member: true}
	out := []scenario{
		{name: "note", cmd: noted(" watch\nthis ")},
		{name: "note empty", cmd: noted("  ")},
		{name: "note too long", cmd: noted(strings.Repeat("é", 513))},
		{name: "reason not found", cmd: reasoned(7, "x")},
		{name: "reason empty", cmd: reasoned(1, "  ")},
		{name: "reason", cmd: reasoned(1, " new "), setup: func(t *testing.T, e testEnv) {
			t.Helper()
			ev, _ := noted("old")(e)
			e.host.OnEvent(ev)
			e.posts.Flush(t.Context())
		}},
		{name: "warn", cmd: warned(warnArgs{target: member, reason: " rude **again** "})},
		{name: "warn dm off", cmd: warned(warnArgs{target: member, reason: "rude", dm: ptr(false)})},
		{name: "warn empty", cmd: warned(warnArgs{target: member, reason: " "})},
		{name: "warn too long", cmd: warned(warnArgs{target: member, reason: strings.Repeat("é", 513)})},
		{name: "warn self", cmd: warned(warnArgs{target: target{id: staffID, member: true}, reason: "rude"})},
		{name: "warn a higher role", cmd: warned(warnArgs{target: target{id: memberID, member: true, roles: []snowflake.ID{highRole}}, reason: "rude"})},
		{
			name: "warn dm failed", cmd: warned(warnArgs{target: member, reason: "rude"}),
			setup: fails(discordtest.MethodCreateMessage, rest.JSONErrorCodeCannotSendMessagesToThisUser),
		},
		{name: "warn dm not recorded", cmd: warned(warnArgs{target: member, reason: "rude"}), opts: envOpts{wrap: noSetDM}},
		{name: "warn no case", cmd: warned(warnArgs{target: member, reason: "rude"}), opts: envOpts{wrap: noCreate}},
	}
	call := map[string]string{
		"timeout": discordtest.MethodUpdateMember, "untimeout": discordtest.MethodUpdateMember, "kick": discordtest.MethodRemoveMember,
		"ban": discordtest.MethodAddBan, "tempban": discordtest.MethodAddBan, "softban": discordtest.MethodAddBan, "unban": discordtest.MethodDeleteBan,
	}
	for _, cmd := range []string{"timeout", "untimeout", "kick", "ban", "tempban", "softban", "unban"} {
		rows := []scenario{
			{name: cmd, cmd: act(cmd, nil)},
			{name: cmd + " no reason", cmd: act(cmd, func(a *actionArgs) { a.reason = nil })},
			{name: cmd + " reason too long", cmd: act(cmd, func(a *actionArgs) { a.reason = ptr(strings.Repeat("é", 513)) })},
			{name: cmd + " refused", cmd: act(cmd, nil), setup: fails(call[cmd], rest.JSONErrorCodeLackPermissionsToPerformAction)},
			{name: cmd + " unknown user", cmd: act(cmd, nil), setup: fails(call[cmd], rest.JSONErrorCodeUnknownUser)},
			{name: cmd + " no answer", cmd: act(cmd, nil), setup: func(_ *testing.T, e testEnv) {
				e.rest.SetMember(discord.Member{User: discord.User{ID: memberID}, GuildID: discordtest.GuildID}) // still there
				e.rest.Fail(call[cmd], errors.New("connection reset"))
			}},
			{name: cmd + " no case", cmd: act(cmd, nil), opts: envOpts{wrap: noCreate}},
			{name: cmd + " self", cmd: act(cmd, func(a *actionArgs) { a.target.id = staffID })},
			{name: cmd + " bot", cmd: act(cmd, func(a *actionArgs) { a.target.bot = true })},
			{name: cmd + " owner", cmd: act(cmd, func(a *actionArgs) { a.target.id = ownerID })},
			{name: cmd + " not a member", cmd: act(cmd, func(a *actionArgs) { a.target.member = false })},
			{name: cmd + " a higher role", cmd: act(cmd, func(a *actionArgs) { a.target.roles = []snowflake.ID{midRole} })},
			{name: cmd + " above the bot", cmd: act(cmd, func(a *actionArgs) { a.target.roles = []snowflake.ID{highRole} })},
			{name: cmd + " bot permission", cmd: act(cmd, nil), setup: func(_ *testing.T, e testEnv) {
				e.client.Caches.AddRole(discord.Role{ID: botRole, GuildID: discordtest.GuildID, Position: 10})
			}},
		}
		if cmd == "unban" {
			for i := range rows {
				rows[i].setup = banned(rows[i].setup)
			}
		}
		out = append(out, rows...)
		if cmd == "untimeout" || cmd == "unban" {
			continue
		}
		out = append(
			out,
			scenario{name: cmd + " dm off", cmd: act(cmd, func(a *actionArgs) { a.dm = ptr(false) })},
			scenario{
				name: cmd + " dm failed", cmd: act(cmd, nil),
				setup: fails(discordtest.MethodCreateMessage, rest.JSONErrorCodeCannotSendMessagesToThisUser),
			},
			scenario{name: cmd + " dm skipped", cmd: act(cmd, nil), setup: func(t *testing.T, e testEnv) {
				t.Helper()
				e.startDMCoolOff(t)
			}},
		)
	}
	return append(
		out,
		scenario{name: "timeout dm not recorded", cmd: act("timeout", nil), opts: envOpts{wrap: noSetDM}},
		scenario{name: "timeout bad duration", cmd: act("timeout", func(a *actionArgs) { a.duration = "soon" })},
		scenario{name: "timeout too long", cmd: act("timeout", func(a *actionArgs) { a.duration = "28d" })},
		scenario{name: "untimeout not timed out", cmd: act("untimeout", func(a *actionArgs) { a.timedOut = nil })},
		scenario{name: "ban banned", cmd: act("ban", nil), setup: func(_ *testing.T, e testEnv) { e.rest.SetBanned(memberID) }},
		scenario{name: "ban lookup failed", cmd: act("ban", nil), setup: func(_ *testing.T, e testEnv) {
			e.rest.Fail(discordtest.MethodGetBan, discordtest.RESTError(http.StatusBadGateway, 0))
		}},
		scenario{name: "ban span", cmd: act("ban", func(a *actionArgs) { a.span = ptr("7d") })},
		scenario{name: "ban bad span", cmd: act("ban", func(a *actionArgs) { a.span = ptr("x") })},
		scenario{name: "ban long span", cmd: act("ban", func(a *actionArgs) { a.span = ptr("8d") })},
		scenario{name: "ban part of a second", cmd: act("ban", func(a *actionArgs) { a.span = ptr("1.5s") })},
		scenario{name: "softban no span", cmd: act("softban", func(a *actionArgs) { a.span = ptr("0") })},
		scenario{
			name: "softban not lifted", cmd: act("softban", nil),
			setup: fails(discordtest.MethodDeleteBan, rest.JSONErrorCodeLackPermissionsToPerformAction),
		},
		scenario{name: "softban lift no answer", cmd: act("softban", nil), setup: func(_ *testing.T, e testEnv) {
			e.rest.Fail(discordtest.MethodDeleteBan, errors.New("connection reset"))
		}},
		scenario{name: "unban not banned", cmd: act("unban", nil)},
		scenario{
			name: "unban gone meanwhile", cmd: act("unban", nil),
			setup: banned(fails(discordtest.MethodDeleteBan, rest.JSONErrorCodeUnknownBan)),
		},
		scenario{name: "unban temporary", cmd: act("unban", nil), setup: tempbanned},
		scenario{name: "ban temporary", cmd: act("ban", nil), setup: tempbanned},
		scenario{name: "softban temporary", cmd: act("softban", nil), setup: tempbanned},
		scenario{name: "softban banned", cmd: act("softban", nil), setup: banned(nil)},
		scenario{name: "tempban temporary", cmd: act("tempban", func(a *actionArgs) { a.duration = "2h" }), setup: tempbanned},
		scenario{name: "tempban banned", cmd: act("tempban", nil), setup: banned(nil)},
		scenario{name: "tempban bad duration", cmd: act("tempban", func(a *actionArgs) { a.duration = "soon" })},
		scenario{name: "tempban too short", cmd: act("tempban", func(a *actionArgs) { a.duration = "59s" })},
		scenario{name: "tempban too long", cmd: act("tempban", func(a *actionArgs) { a.duration = "366d" })},
		scenario{name: "tempban bad span", cmd: act("tempban", func(a *actionArgs) { a.span = ptr("8d") })},
		scenario{name: "tempban not read back", cmd: act("tempban", nil), opts: envOpts{rest: onCall(discordtest.MethodAddBan, after,
			func(e *discordtest.Rest) { e.Fail(discordtest.MethodGetBan, errors.New("connection reset")) })}},
		scenario{name: "tempban another first", cmd: act("tempban", nil), opts: envOpts{rest: onCall(discordtest.MethodAddBan, before,
			func(e *discordtest.Rest) { e.SetBan(memberID, "by hand") })}},
		scenario{
			name: "tempban another first dm off", cmd: act("tempban", func(a *actionArgs) { a.dm = ptr(false) }),
			opts: envOpts{rest: onCall(discordtest.MethodAddBan, before, func(e *discordtest.Rest) { e.SetBan(memberID, "by hand") })},
		},
		scenario{name: "tempban gone at once", cmd: act("tempban", nil), opts: envOpts{rest: onCall(discordtest.MethodAddBan, after,
			func(e *discordtest.Rest) { e.Unban(memberID) })}},
	)
}

// banned is setup, nil for none, on a member banned by hand.
func banned(setup func(*testing.T, testEnv)) func(*testing.T, testEnv) {
	return func(t *testing.T, e testEnv) {
		t.Helper()
		e.rest.SetBan(memberID, "by hand")
		if setup != nil {
			setup(t, e)
		}
	}
}

// tempbanned is a member the bot has banned for an hour, as case 1.
func tempbanned(t *testing.T, e testEnv) {
	t.Helper()
	e.tempban(t, time.Hour)
	e.posts.Flush(t.Context())
}

// embedTime is an embed's timestamp: a case's opening time, the database's clock.
var embedTime = regexp.MustCompile(`"timestamp":"[^"]*"`)

func jsonLine(t *testing.T, v any) string {
	t.Helper()
	if mc, ok := v.(*discord.MessageCreate); ok && mc != nil { // a log post's nonce is random
		c := *mc
		c.Nonce, c.EnforceNonce = "", false
		v = c
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return embedTime.ReplaceAllString(string(b), `"timestamp":"T"`)
}

// transcript runs s and writes down everything it did: the responses, the calls in order with
// what they carried, the answer's edits, the cases and the edits of their posts.
func transcript(t *testing.T, s scenario) string {
	t.Helper()
	e := newEnvWith(t, s.opts)
	if s.setup != nil {
		s.setup(t, e)
	}
	ev, got := s.cmd(e)
	e.host.OnEvent(ev)
	e.posts.Flush(t.Context())
	var b strings.Builder
	fmt.Fprintf(&b, "== %s\n", s.name)
	for _, r := range got.All() {
		fmt.Fprintf(&b, "response %d %s\n", r.Type, jsonLine(t, r.Data))
	}
	calls := e.rest.Calls()
	for i := range calls {
		c := &calls[i]
		fmt.Fprintf(&b, "%s", c.Method)
		if c.GuildID != 0 {
			fmt.Fprintf(&b, " guild=%d user=%d reason=%q", c.GuildID, c.UserID, c.Reason)
		}
		if c.ChannelID != 0 {
			fmt.Fprintf(&b, " channel=%d", c.ChannelID)
		}
		if c.DeleteSpan != 0 {
			fmt.Fprintf(&b, " span=%s", c.DeleteSpan)
		}
		if c.Member != nil {
			fmt.Fprintf(&b, " update=%s", jsonLine(t, c.Member))
		}
		if c.Message != nil {
			fmt.Fprintf(&b, " message=%s", jsonLine(t, c.Message))
		}
		b.WriteString("\n")
	}
	updated := e.rest.Updated()
	for i := range updated {
		u := &updated[i]
		fmt.Fprintf(&b, "post edit %s\n", jsonLine(t, u.Update))
	}
	for _, u := range e.rest.Edits() {
		fmt.Fprintf(&b, "answer %s\n", jsonLine(t, u))
	}
	for n := range e.countCases(t) {
		c := e.getCase(t, n+1)
		expires := "never"
		if c.ExpiresAt != nil {
			expires = c.ExpiresAt.UTC().Format(time.RFC3339)
		}
		fmt.Fprintf(&b, "case %d %s target=%d moderator=%d source=%s expires=%s dm=%q reason=%q", c.Number, c.Action, c.TargetID,
			c.ModeratorID, c.Source, expires, c.DM, c.Reason)
		if c.End.How != "" {
			fmt.Fprintf(&b, " ended=%s/%d", c.End.How, c.End.Case)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// TestCommandsGolden: what every command answers, calls, records and posts, in English, against
// testdata/commands.golden (GOLDEN_UPDATE=1 rewrites it).
//
//nolint:tparallel // the group "run" ends when its parallel subtests have, before their output is read
func TestCommandsGolden(t *testing.T) {
	t.Parallel()
	testdb.Need(t)
	all := scenarios()
	out := make([]string, len(all))
	t.Run("run", func(t *testing.T) {
		for i, s := range all {
			t.Run(s.name, func(t *testing.T) {
				t.Parallel()
				out[i] = transcript(t, s)
			})
		}
	})
	goldentest.Check(t, "commands.golden", strings.Join(out, ""))
}

// TestRegisteredGolden: the commands as they are registered with Discord, against
// testdata/registered.golden.
func TestRegisteredGolden(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	cmds := e.mod.Commands()
	var b strings.Builder
	for i := range cmds {
		out, err := json.MarshalIndent(cmds[i].Create, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&b, "%s\n", out)
	}
	for _, c := range e.mod.MessageCommands() {
		out, err := json.MarshalIndent(c.Create, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&b, "%s\n", out)
	}
	goldentest.Check(t, "registered.golden", b.String())
}
