package mod

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/logpost"
)

// botID is a bot account in the guild.
const botID = snowflake.ID(1215000000000000040)

// jsonString is s as a JSON string.
func jsonString(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		panic(err) //nolint:forbidigo // a broken test fixture
	}
	return string(b)
}

func reasonCmd(c *bot.Client, number int, reason string, user snowflake.ID, roles ...snowflake.ID,
) (*events.InteractionCreate, *discordtest.Responses) {
	return discordtest.Slash(c, fmt.Sprintf(`{"type":2,"id":"1","application_id":"2","token":"t","guild_id":"%d","member":%s,
		"data":{"type":1,"id":"4","name":"reason","options":[{"type":4,"name":"case","value":%d},
		{"type":3,"name":"reason","value":%s}]}}`,
		discordtest.GuildID, memberJSON(user, roles...), number, jsonString(reason)))
}

func noteCmd(c *bot.Client, about snowflake.ID, text string, user snowflake.ID, roles ...snowflake.ID,
) (*events.InteractionCreate, *discordtest.Responses) {
	return discordtest.Slash(c, fmt.Sprintf(`{"type":2,"id":"1","application_id":"2","token":"t","guild_id":"%d","member":%s,
		"data":{"type":1,"id":"4","name":"note","options":[{"type":6,"name":"member","value":"%d"},
		{"type":3,"name":"text","value":%s}],
		"resolved":{"users":{"%d":{"id":"%d","username":"target"}}}}}`,
		discordtest.GuildID, memberJSON(user, roles...), about, jsonString(text), about, about))
}

// target is the member option of /warn as Discord resolves it.
type target struct {
	id     snowflake.ID
	bot    bool
	system bool
	member bool // in the guild: resolved as a member too
	roles  []snowflake.ID
}

type warnArgs struct {
	target target
	reason string
	dm     *bool // nil leaves the option out
}

func warnCmd(c *bot.Client, w warnArgs, user snowflake.ID, roles ...snowflake.ID) (*events.InteractionCreate, *discordtest.Responses) {
	opts := fmt.Sprintf(`{"type":6,"name":"member","value":"%d"},{"type":3,"name":"reason","value":%s}`,
		w.target.id, jsonString(w.reason))
	if w.dm != nil {
		opts += fmt.Sprintf(`,{"type":5,"name":"dm","value":%v}`, *w.dm)
	}
	members := ""
	if w.target.member {
		ids := make([]string, len(w.target.roles))
		for i, r := range w.target.roles {
			ids[i] = fmt.Sprintf("%q", r.String())
		}
		members = fmt.Sprintf(`,"members":{"%d":{"roles":[%s],"joined_at":"2026-01-01T00:00:00Z"}}`, w.target.id,
			strings.Join(ids, ","))
	}
	return discordtest.Slash(c, fmt.Sprintf(`{"type":2,"id":"1","application_id":"2","token":"t","guild_id":"%d","member":%s,
		"data":{"type":1,"id":"4","name":"warn","options":[%s],
		"resolved":{"users":{"%d":{"id":"%d","username":"target","bot":%v,"system":%v}}%s}}}`,
		discordtest.GuildID, memberJSON(user, roles...), opts, w.target.id, w.target.id, w.target.bot, w.target.system, members))
}

func ptr[T any](v T) *T { return &v }

// content returns the content of the only response, an ephemeral message.
func content(t *testing.T, got *discordtest.Responses) string {
	t.Helper()
	return ephemeralMessage(t, one(t, got)).Content
}

// getCase reads case number, failing if there is none.
func (e testEnv) getCase(t *testing.T, number int) cases.Case {
	t.Helper()
	c, ok, err := e.svc.Get(t.Context(), e.pool, discordtest.GuildID, number)
	if err != nil || !ok {
		t.Fatalf("case %d: ok=%v err=%v", number, ok, err)
	}
	return c
}

// countCases returns how many cases the guild has.
func (e testEnv) countCases(t *testing.T) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(t.Context(), `SELECT count(*) FROM cases`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// modLogPosts returns the embeds of each message posted to the mod log, after flushing it.
func (e testEnv) modLogPosts(t *testing.T) [][]discord.Embed {
	t.Helper()
	e.posts.Flush(t.Context())
	var out [][]discord.Embed
	for _, c := range e.rest.Created() {
		if c.ChannelID == modLog {
			out = append(out, c.Message.Embeds)
		}
	}
	return out
}

// calls is how often method was called.
func (e testEnv) calls(method string) int {
	n := 0
	for _, m := range e.rest.Methods() {
		if m == method {
			n++
		}
	}
	return n
}

// dms returns the messages sent to user's DM channel.
func (e testEnv) dms(user snowflake.ID) []discord.MessageCreate {
	var out []discord.MessageCreate
	for _, c := range e.rest.Created() {
		if c.ChannelID == user {
			out = append(out, *c.Message)
		}
	}
	return out
}

// field returns the value of the embed's field name; false if it has none.
func field(e discord.Embed, name string) (string, bool) {
	for _, f := range e.Fields {
		if f.Name == name {
			return f.Value, true
		}
	}
	return "", false
}

// TestWarn: /warn defers before the DM, opens a warning by the moderator, DMs the member the
// server, reason and case number, records the DM on the case and posts it with the DM's fate.
func TestWarn(t *testing.T) {
	t.Parallel()
	var got *discordtest.Responses
	var atCreate []discordtest.Response
	e := newEnvWith(t, envOpts{wrap: func(s caseStore) caseStore {
		return hookStore{caseStore: s, create: func(ctx context.Context, q db.DBTX, n cases.New) (cases.Case, error) {
			atCreate = got.All()
			return s.Create(ctx, q, n)
		}}
	}})
	var ev *events.InteractionCreate
	ev, got = warnCmd(e.client, warnArgs{
		target: target{id: memberID, member: true, roles: []snowflake.ID{modRole}},
		reason: "  rude **again**  ",
	}, staffID, staffRole)
	var atDM []discordtest.Response
	var dmAtSend cases.DM
	e.rest.FailWhere(discordtest.MethodCreateDMChannel, nil, func(discordtest.Call) bool {
		atDM = got.All()
		if c, ok, err := e.svc.Get(t.Context(), e.pool, discordtest.GuildID, 1); ok && err == nil {
			dmAtSend = c.DM
		}
		return false
	})
	e.host.OnEvent(ev)

	resp := got.All()
	if len(resp) != 1 || resp[0].Type != discord.InteractionResponseTypeDeferredCreateMessage {
		t.Fatalf("responses = %+v, want one deferral", resp)
	}
	if mc, ok := resp[0].Data.(discord.MessageCreate); !ok || mc.Flags&discord.MessageFlagEphemeral == 0 {
		t.Errorf("deferral %+v, want an ephemeral one", resp[0])
	}
	if len(atCreate) != 1 || len(atDM) != 1 {
		t.Errorf("responses when the case was opened %+v, when the DM started %+v; want the deferral at both", atCreate, atDM)
	}
	if dmAtSend != cases.DMPending {
		t.Errorf("case DM while sending = %q, want pending", dmAtSend)
	}
	edits := e.rest.Edits()
	if len(edits) != 1 || edits[0].Content == nil || *edits[0].Content != "Case 1: warning, DM sent." {
		t.Fatalf("answer = %+v, want the case and the DM's fate", edits)
	}
	if !reflect.DeepEqual(edits[0].AllowedMentions, &discord.AllowedMentions{}) {
		t.Errorf("answer mentions = %+v, want none", edits[0].AllowedMentions)
	}

	c := e.getCase(t, 1)
	if c.Action != "warn" || c.TargetID != memberID || c.ModeratorID != staffID || c.Reason != "rude **again**" ||
		c.Source != "bot" || c.DM != cases.DMSent || c.ExpiresAt != nil {
		t.Errorf("case = %+v", c)
	}

	dms := e.dms(memberID)
	if len(dms) != 1 || len(dms[0].Embeds) != 1 {
		t.Fatalf("DMs = %+v, want one embed", dms)
	}
	want := cases.DMEmbed(cases.DMContent{Action: "warn", Server: guildName, Body: discordfmt.Escape("rude **again**"), Case: 1})
	if !reflect.DeepEqual(dms[0].Embeds[0], want) {
		t.Errorf("DM = %+v, want %+v", dms[0].Embeds[0], want)
	}
	if !reflect.DeepEqual(dms[0].AllowedMentions, &discord.AllowedMentions{}) {
		t.Errorf("DM mentions = %+v, want none", dms[0].AllowedMentions)
	}

	posts := e.modLogPosts(t)
	if len(posts) != 1 || len(posts[0]) != 1 || !reflect.DeepEqual(posts[0][0], cases.Embed(c)) {
		t.Fatalf("mod log = %+v, want the case alone", posts)
	}
	if dm, ok := field(posts[0][0], "DM"); !ok || dm != "Sent" {
		t.Errorf("post DM field = %q, want Sent", dm)
	}
}

// TestWarnDM: a refused DM (closed DMs, or no DM channel) or one turned off is recorded on the
// case and shown in the answer and the post; the warning stands.
func TestWarnDM(t *testing.T) {
	t.Parallel()
	closed := &rest.Error{Code: rest.JSONErrorCodeCannotSendMessagesToThisUser, Message: "Cannot send messages to this user"}
	for _, tt := range []struct {
		name   string
		dm     *bool
		fail   string
		answer string
		state  cases.DM
		label  string
		calls  int
	}{
		{
			name: "closed DMs", fail: discordtest.MethodCreateMessage, answer: "Case 1: warning, DM failed.",
			state: cases.DMFailed, label: "Failed", calls: 2,
		},
		{
			name: "no DM channel", fail: discordtest.MethodCreateDMChannel, answer: "Case 1: warning, DM failed.",
			state: cases.DMFailed, label: "Failed", calls: 1,
		},
		{name: "off", dm: ptr(false), answer: "Case 1: warning, DM off.", state: cases.DMOff, label: "Off"},
		{name: "on", dm: ptr(true), answer: "Case 1: warning, DM sent.", state: cases.DMSent, label: "Sent", calls: 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			if tt.fail != "" {
				e.rest.FailWhere(tt.fail, closed, func(c discordtest.Call) bool { return c.ChannelID != modLog })
			}
			ev, got := warnCmd(e.client, warnArgs{target: target{id: memberID, member: true}, reason: "rude", dm: tt.dm},
				staffID, staffRole)
			e.host.OnEvent(ev)
			if r := one(t, got); r.Type != discord.InteractionResponseTypeDeferredCreateMessage {
				t.Errorf("response %+v, want the deferral", r)
			}
			if edits := e.rest.Edits(); len(edits) != 1 || *edits[0].Content != tt.answer {
				t.Errorf("answer = %+v, want %q", edits, tt.answer)
			}
			dmCalls := 0
			for _, m := range e.rest.Methods() {
				if m == discordtest.MethodCreateDMChannel || m == discordtest.MethodCreateMessage {
					dmCalls++
				}
			}
			if dmCalls != tt.calls {
				t.Errorf("DM calls = %d (%v), want %d", dmCalls, e.rest.Methods(), tt.calls)
			}
			if c := e.getCase(t, 1); c.DM != tt.state || c.Action != "warn" {
				t.Errorf("case = %+v, want DM %q", c, tt.state)
			}
			posts := e.modLogPosts(t)
			if len(posts) != 1 {
				t.Fatalf("mod log = %+v, want the case", posts)
			}
			if dm, _ := field(posts[0][0], "DM"); dm != tt.label {
				t.Errorf("post DM field = %q, want %q", dm, tt.label)
			}
		})
	}
}

// TestWarnDMSkipped: a /warn during the DM cool-off a 40003 started sends nothing; the answer,
// the case and its post show the DM skipped, and the warning stands.
func TestWarnDMSkipped(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.startDMCoolOff(t)
	before := len(e.rest.Calls())
	ev, got := warnCmd(e.client, warnArgs{target: target{id: memberID, member: true}, reason: "rude"}, staffID, staffRole)
	e.host.OnEvent(ev)
	one(t, got)
	if edits := e.rest.Edits(); len(edits) != 1 || *edits[0].Content != "Case 1: warning, DM skipped." {
		t.Errorf("answer = %+v, want DM skipped", edits)
	}
	for _, m := range e.rest.Methods()[before:] {
		if m == discordtest.MethodCreateDMChannel {
			t.Errorf("calls %v, want no DM", e.rest.Methods()[before:])
		}
	}
	if c := e.getCase(t, 1); c.DM != cases.DMSkipped || c.Action != "warn" {
		t.Errorf("case = %+v, want DM skipped", c)
	}
	posts := e.modLogPosts(t)
	if len(posts) != 1 {
		t.Fatalf("mod log = %+v, want the case", posts)
	}
	if dm, _ := field(posts[0][0], "DM"); dm != "Skipped" {
		t.Errorf("post DM field = %q, want Skipped", dm)
	}
}

// TestWarnRefusesTarget: staff (a staff role, Administrator, the owner), bots, the moderator
// themselves and users who aren't members aren't warned: a terse refusal, no deferral, no case,
// no DM. A target the cache can't resolve for mod.protected gets the error reply.
func TestWarnRefusesTarget(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		target target
		want   string
	}{
		{"self", target{id: staffID, member: true, roles: []snowflake.ID{staffRole}}, "Not for yourself."},
		{"staff role", target{id: memberID, member: true, roles: []snowflake.ID{staffRole}}, "No mod actions on this member."},
		{"administrator", target{id: memberID, member: true, roles: []snowflake.ID{adminRole}}, "No mod actions on this member."},
		{"owner", target{id: ownerID, member: true}, "Not for the server owner."},
		{"bot", target{id: botID, bot: true, member: true}, "Not for bots."},
		{"system user", target{id: botID, system: true, member: true}, "Not for bots."},
		{"not a member", target{id: memberID}, "Not a member."},
		{"role not cached", target{id: memberID, member: true, roles: []snowflake.ID{unknown}}, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			ev, got := warnCmd(e.client, warnArgs{target: tt.target, reason: "rude"}, staffID, staffRole)
			e.host.OnEvent(ev)
			msg := content(t, got)
			if tt.want != "" && msg != tt.want {
				t.Errorf("answer = %q, want %q", msg, tt.want)
			}
			if tt.want == "" && (msg == "" || strings.HasPrefix(msg, "Not") || strings.HasPrefix(msg, "Case")) {
				t.Errorf("answer = %q, want the error reply", msg)
			}
			checkNothingDone(t, e)
		})
	}
}

// checkNothingDone checks that no case was opened and no Discord call made.
func checkNothingDone(t *testing.T, e testEnv) {
	t.Helper()
	if n := e.countCases(t); n != 0 {
		t.Errorf("%d cases opened, want none", n)
	}
	if calls := e.rest.Calls(); len(calls) != 0 {
		t.Errorf("calls = %v, want none", e.rest.Methods())
	}
}

// TestNote: /note opens a note by the moderator, posts it, and sends the member nothing.
func TestNote(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ev, got := noteCmd(e.client, memberID, "watch\nthis one ", staffID, staffRole)
	e.host.OnEvent(ev)
	if msg := content(t, got); msg != "Case 1: note." {
		t.Errorf("answer = %q", msg)
	}
	c := e.getCase(t, 1)
	if c.Action != "note" || c.TargetID != memberID || c.ModeratorID != staffID || c.Reason != "watch\nthis one" ||
		c.DM != cases.DMNone {
		t.Errorf("case = %+v", c)
	}
	posts := e.modLogPosts(t)
	if len(posts) != 1 || !reflect.DeepEqual(posts[0], []discord.Embed{cases.Embed(c)}) {
		t.Fatalf("mod log = %+v, want the note's case", posts)
	}
	if _, ok := field(posts[0][0], "DM"); ok {
		t.Errorf("note post has a DM field: %+v", posts[0][0])
	}
	if got := e.rest.Methods(); !reflect.DeepEqual(got, []string{discordtest.MethodCreateMessage}) {
		t.Errorf("calls = %v, want the post only", got)
	}
	// Staff, bots and the moderator can have notes.
	for _, about := range []snowflake.ID{staffID, ownerID, botID} {
		ev, got := noteCmd(e.client, about, "x", staffID, staffRole)
		e.host.OnEvent(ev)
		if msg := content(t, got); !strings.HasSuffix(msg, ": note.") {
			t.Errorf("note about %d: %q", about, msg)
		}
	}
}

// TestReason: /reason sets the reason, records who and when, and edits the case's post.
func TestReason(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ev, _ := noteCmd(e.client, memberID, "old", staffID, staffRole)
	e.host.OnEvent(ev)
	if posts := e.modLogPosts(t); len(posts) != 1 {
		t.Fatalf("mod log = %+v", posts)
	}

	ev, got := reasonCmd(e.client, 1, " new ", ownerID)
	e.host.OnEvent(ev)
	if msg := content(t, got); msg != "Case 1: reason updated." {
		t.Errorf("answer = %q", msg)
	}
	c := e.getCase(t, 1)
	if c.Reason != "new" || c.ReasonEditedBy != ownerID || c.ReasonEditedAt == nil || !c.ReasonEditedAt.Equal(testNow()) {
		t.Errorf("case = %+v", c)
	}
	e.posts.Flush(t.Context())
	u := e.rest.Updated()
	if len(u) != 1 || u[0].ChannelID != modLog || u[0].MessageID != c.LogMessageID ||
		!reflect.DeepEqual(*u[0].Update.Embeds, []discord.Embed{cases.Embed(c)}) {
		t.Errorf("edits = %+v, want the post showing the new reason", u)
	}

	ev, got = reasonCmd(e.client, 7, "x", staffID, staffRole)
	e.host.OnEvent(ev)
	if msg := content(t, got); msg != "Case 7: not found." {
		t.Errorf("missing case: %q", msg)
	}
}

// TestReasonPostDeleted: a case whose post was deleted by hand still takes the new reason; the
// edit finds the post gone and the case forgets it.
func TestReasonPostDeleted(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ev, _ := noteCmd(e.client, memberID, "old", staffID, staffRole)
	e.host.OnEvent(ev)
	e.posts.Flush(t.Context())
	e.rest.Fail(discordtest.MethodUpdateMessage, &rest.Error{Code: rest.JSONErrorCodeUnknownMessage, Message: "Unknown Message"})

	ev, got := reasonCmd(e.client, 1, "new", staffID, staffRole)
	e.host.OnEvent(ev)
	if msg := content(t, got); msg != "Case 1: reason updated." {
		t.Errorf("answer = %q", msg)
	}
	e.posts.Flush(t.Context())
	if c := e.getCase(t, 1); c.Reason != "new" || c.LogMessageID != 0 || c.LogChannelID != 0 {
		t.Errorf("case = %+v, want the new reason and no post", c)
	}
}

// TestReasonCap: a reason (or note) of cases.MaxReason characters is taken; one more, or one
// empty after trimming, is refused before anything is written, sent or deferred. /reason never
// clears a reason.
func TestReasonCap(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	fits, over := strings.Repeat("é", cases.MaxReason), strings.Repeat("é", cases.MaxReason+1)
	const refused, noteRefused = "Reason: over 512 characters.", "Note: over 512 characters."

	ev, got := noteCmd(e.client, memberID, over, staffID, staffRole)
	e.host.OnEvent(ev)
	if msg := content(t, got); msg != noteRefused {
		t.Errorf("/note over: %q", msg)
	}
	ev, got = warnCmd(e.client, warnArgs{target: target{id: memberID, member: true}, reason: over}, staffID, staffRole)
	e.host.OnEvent(ev)
	if msg := content(t, got); msg != refused {
		t.Errorf("/warn over: %q", msg)
	}
	ev, got = noteCmd(e.client, memberID, " \n\t ", staffID, staffRole)
	e.host.OnEvent(ev)
	if msg := content(t, got); msg != "Note: empty." {
		t.Errorf("/note empty: %q", msg)
	}
	ev, got = warnCmd(e.client, warnArgs{target: target{id: memberID, member: true}, reason: "  "}, staffID, staffRole)
	e.host.OnEvent(ev)
	if msg := content(t, got); msg != "Reason: empty." {
		t.Errorf("/warn empty: %q", msg)
	}
	if n := e.countCases(t); n != 0 || len(e.rest.Calls()) != 0 {
		t.Fatalf("%d cases, calls %v, want none", n, e.rest.Methods())
	}

	ev, got = noteCmd(e.client, memberID, fits, staffID, staffRole)
	e.host.OnEvent(ev)
	if msg := content(t, got); msg != "Case 1: note." {
		t.Errorf("/note at the cap: %q", msg)
	}
	ev, got = reasonCmd(e.client, 1, over, staffID, staffRole)
	e.host.OnEvent(ev)
	if msg := content(t, got); msg != refused {
		t.Errorf("/reason over: %q", msg)
	}
	ev, got = reasonCmd(e.client, 1, "   ", staffID, staffRole)
	e.host.OnEvent(ev)
	if msg := content(t, got); msg != "Reason: empty." {
		t.Errorf("/reason empty: %q", msg)
	}
	if c := e.getCase(t, 1); c.Reason != fits || c.ReasonEditedAt != nil {
		t.Errorf("case reason has %d runes, edited %v; want the note's, unedited", len([]rune(c.Reason)), c.ReasonEditedAt)
	}
	ev, got = warnCmd(e.client, warnArgs{target: target{id: memberID, member: true}, reason: fits}, staffID, staffRole)
	e.host.OnEvent(ev)
	if r := one(t, got); r.Type != discord.InteractionResponseTypeDeferredCreateMessage {
		t.Errorf("/warn at the cap: %+v", r)
	}
	if c := e.getCase(t, 2); c.Reason != fits {
		t.Errorf("warning reason has %d runes", len([]rune(c.Reason)))
	}
}

func TestMsgActed(t *testing.T) {
	t.Parallel()
	for dm, want := range map[cases.DM]string{
		cases.DMSent: "Case 3: warning, DM sent.", cases.DMFailed: "Case 3: warning, DM failed.", cases.DMOff: "Case 3: warning, DM off.",
		cases.DMSkipped: "Case 3: warning, DM skipped.",
	} {
		if got := msgActed("3", "warn", string(dm)).English(); got != want {
			t.Errorf("msgActed(%q) = %q, want %q", dm, got, want)
		}
	}
	if got := msgActed("4", "untimeout", string(cases.DMNone)).English(); got != "Case 4: timeout removed." {
		t.Errorf("no DM: %q", got)
	}
}

// hookStore is the cases service with Create or SetDM replaced.
type hookStore struct {
	caseStore
	create func(ctx context.Context, q db.DBTX, n cases.New) (cases.Case, error)
	setDM  func(ctx context.Context, q db.DBTX, caseID int64, dm cases.DM) error
	sendDM func(ctx context.Context, userID snowflake.ID, class cases.DMClass, embed discord.Embed) cases.DM
	post   func(ctx context.Context, caseID int64, with logpost.Post)
}

func (h hookStore) SendDM(ctx context.Context, userID snowflake.ID, class cases.DMClass, embed discord.Embed) cases.DM {
	if h.sendDM != nil {
		return h.sendDM(ctx, userID, class, embed)
	}
	return h.caseStore.SendDM(ctx, userID, class, embed)
}

func (h hookStore) Post(ctx context.Context, caseID int64, with logpost.Post) {
	if h.post != nil {
		h.post(ctx, caseID, with)
		return
	}
	h.caseStore.Post(ctx, caseID, with)
}

func (h hookStore) Create(ctx context.Context, q db.DBTX, n cases.New) (cases.Case, error) {
	if h.create != nil {
		return h.create(ctx, q, n)
	}
	return h.caseStore.Create(ctx, q, n)
}

func (h hookStore) SetDM(ctx context.Context, q db.DBTX, caseID int64, dm cases.DM) error {
	if h.setDM != nil {
		return h.setDM(ctx, q, caseID, dm)
	}
	return h.caseStore.SetDM(ctx, q, caseID, dm)
}

// deadlineStore notes how long the statements of the commands that answer without deferring may take.
type deadlineStore struct {
	caseStore
	left *[]time.Duration // 0 without a deadline
}

func (d deadlineStore) note(ctx context.Context) {
	left := time.Duration(0)
	if dl, ok := ctx.Deadline(); ok {
		left = time.Until(dl)
	}
	*d.left = append(*d.left, left)
}

func (d deadlineStore) Get(ctx context.Context, q db.DBTX, guildID snowflake.ID, number int) (cases.Case, bool, error) {
	d.note(ctx)
	return d.caseStore.Get(ctx, q, guildID, number)
}

func (d deadlineStore) History(ctx context.Context, q db.DBTX, guildID, targetID snowflake.ID, page, size int) (cases.Page, error) {
	d.note(ctx)
	return d.caseStore.History(ctx, q, guildID, targetID, page, size)
}

func (d deadlineStore) Create(ctx context.Context, q db.DBTX, c cases.New) (cases.Case, error) {
	d.note(ctx)
	return d.caseStore.Create(ctx, q, c)
}

func (d deadlineStore) UpdateReason(ctx context.Context, q db.DBTX, guildID snowflake.ID, number int, r cases.ReasonEdit) (cases.Case, bool, error) {
	d.note(ctx)
	return d.caseStore.UpdateReason(ctx, q, guildID, number, r)
}

// TestUndeferredBounded: the commands that answer without deferring, and /history's page button, give
// the database db.HandlerTimeout, so the answer comes within Discord's 3 s.
func TestUndeferredBounded(t *testing.T) {
	t.Parallel()
	var left []time.Duration
	e := newEnvWith(t, envOpts{wrap: func(s caseStore) caseStore { return deadlineStore{caseStore: s, left: &left} }})
	e.openCases(t, 1)
	for _, u := range []struct {
		name string
		send func() (*events.InteractionCreate, *discordtest.Responses)
	}{
		{"/case", func() (*events.InteractionCreate, *discordtest.Responses) {
			return caseCmd(e.client, 1, staffID, staffRole)
		}},
		{"/history", func() (*events.InteractionCreate, *discordtest.Responses) {
			return historyCmd(e.client, memberID, staffID, staffRole)
		}},
		{"page button", func() (*events.InteractionCreate, *discordtest.Responses) {
			return pageButton(e.client, fmt.Sprintf("/mod/history/%d/1", memberID), staffID, staffRole)
		}},
		{"/note", func() (*events.InteractionCreate, *discordtest.Responses) {
			return noteCmd(e.client, memberID, "x", staffID, staffRole)
		}},
		{"/reason", func() (*events.InteractionCreate, *discordtest.Responses) {
			return reasonCmd(e.client, 1, "y", staffID, staffRole)
		}},
	} {
		left = nil
		ev, got := u.send()
		e.host.OnEvent(ev)
		one(t, got)
		if len(left) != 1 || left[0] <= 0 || left[0] > db.HandlerTimeout {
			t.Errorf("%s: statements with %v left, want one within %v", u.name, left, db.HandlerTimeout)
		}
	}
}

// TestNoteSlowDatabase: a /note the database holds up is answered with the host's error, and no note is
// saved once the database goes on: a second try makes the only one.
func TestNoteSlowDatabase(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	tx, err := e.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(t.Context())) }()
	if _, err = tx.Exec(t.Context(), "LOCK TABLE cases IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	ev, got := noteCmd(e.client, memberID, "x", staffID, staffRole)
	e.host.OnEvent(ev)
	if msg := content(t, got); msg != "Error. Logged." {
		t.Errorf("answer = %q, want the host's error", msg)
	}
	// Well over the bound, so a busy machine doesn't fail the test, and under the host's 30 s.
	if took := time.Since(start); took > 20*time.Second {
		t.Errorf("answered after %v, want about %v", took, db.HandlerTimeout)
	}
	if err = tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	ev, got = noteCmd(e.client, memberID, "x", staffID, staffRole)
	e.host.OnEvent(ev)
	if msg := content(t, got); msg != "Case 1: note." {
		t.Errorf("second answer = %q", msg)
	}
	var n int
	if err = e.pool.QueryRow(t.Context(), "SELECT count(*) FROM cases").Scan(&n); err != nil || n != 1 {
		t.Errorf("%d cases, %v, want one", n, err)
	}
}

// TestNoteAnsweredBeforePost: /note's answer doesn't wait for its post in the mod log, which reads the
// database again on time of its own.
func TestNoteAnsweredBeforePost(t *testing.T) {
	t.Parallel()
	var got *discordtest.Responses
	posted := 0
	e := newEnvWith(t, envOpts{wrap: func(s caseStore) caseStore {
		return hookStore{caseStore: s, post: func(ctx context.Context, id int64, with logpost.Post) {
			posted++
			if n := len(got.All()); n != 1 {
				t.Errorf("%d answers before the post, want one", n)
			}
			s.Post(ctx, id, with)
		}}
	}})
	var ev *events.InteractionCreate
	ev, got = noteCmd(e.client, memberID, "x", staffID, staffRole)
	e.host.OnEvent(ev)
	if msg := content(t, got); msg != "Case 1: note." || posted != 1 {
		t.Errorf("answer = %q, %d posts", msg, posted)
	}
	if posts := e.modLogPosts(t); len(posts) != 1 {
		t.Errorf("mod log = %+v, want the note", posts)
	}
}

// logRecorder is a slog.Handler keeping every record.
type logRecorder struct {
	mu   *sync.Mutex
	recs *[]slog.Record
}

func newLogRecorder() logRecorder { return logRecorder{mu: &sync.Mutex{}, recs: &[]slog.Record{}} }

func (l logRecorder) Enabled(context.Context, slog.Level) bool { return true }

func (l logRecorder) Handle(_ context.Context, r slog.Record) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	*l.recs = append(*l.recs, r.Clone())
	return nil
}

func (l logRecorder) WithAttrs([]slog.Attr) slog.Handler { return l }
func (l logRecorder) WithGroup(string) slog.Handler      { return l }

// levels returns the level of each record with message msg.
func (l logRecorder) levels(msg string) []slog.Level {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []slog.Level
	for i := range *l.recs {
		if r := &(*l.recs)[i]; r.Message == msg {
			out = append(out, r.Level)
		}
	}
	return out
}

// TestWarnSetDMFails: a DM whose fate can't be recorded leaves the case pending, logs an error and
// says so in the answer; the case is still posted. Recording runs on its own short deadline.
func TestWarnSetDMFails(t *testing.T) {
	t.Parallel()
	logs := newLogRecorder()
	var deadline time.Duration
	e := newEnvWith(t, envOpts{log: logs, wrap: func(s caseStore) caseStore {
		return hookStore{caseStore: s, setDM: func(ctx context.Context, _ db.DBTX, _ int64, _ cases.DM) error {
			if dl, ok := ctx.Deadline(); ok {
				deadline = time.Until(dl)
			}
			return errors.New("connection lost")
		}}
	}})
	ev, got := warnCmd(e.client, warnArgs{target: target{id: memberID, member: true}, reason: "rude"}, staffID, staffRole)
	e.host.OnEvent(ev)
	if r := one(t, got); r.Type != discord.InteractionResponseTypeDeferredCreateMessage {
		t.Errorf("response %+v, want the deferral", r)
	}
	if edits := e.rest.Edits(); len(edits) != 1 || *edits[0].Content != "Case 1: warning, DM sent, result not recorded." {
		t.Errorf("answer = %+v", edits)
	}
	if deadline <= 0 || deadline > bookkeepingTimeout {
		t.Errorf("SetDM deadline in %v, want within %v", deadline, bookkeepingTimeout)
	}
	if got := logs.levels("record DM"); !reflect.DeepEqual(got, []slog.Level{slog.LevelError}) {
		t.Errorf("log levels = %v, want one error", got)
	}
	posts := e.modLogPosts(t)
	if len(posts) != 1 {
		t.Fatalf("mod log = %+v, want the case", posts)
	}
	if dm, _ := field(posts[0][0], "DM"); dm != "Pending" {
		t.Errorf("post DM field = %q, want Pending", dm)
	}
	if len(e.dms(memberID)) != 1 {
		t.Errorf("DMs = %+v, want one", e.dms(memberID))
	}
}

// TestWarnCreateFails: a case that can't be opened after the deferral gets the host's error
// reply as the answer's edit; nothing is sent or posted.
func TestWarnCreateFails(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, envOpts{wrap: func(s caseStore) caseStore {
		return hookStore{caseStore: s, create: func(context.Context, db.DBTX, cases.New) (cases.Case, error) {
			return cases.Case{}, errors.New("connection lost")
		}}
	}})
	ev, got := warnCmd(e.client, warnArgs{target: target{id: memberID, member: true}, reason: "rude"}, staffID, staffRole)
	e.host.OnEvent(ev)
	if r := one(t, got); r.Type != discord.InteractionResponseTypeDeferredCreateMessage {
		t.Errorf("response %+v, want the deferral", r)
	}
	edits := e.rest.Edits()
	if len(edits) != 1 || edits[0].Content == nil || *edits[0].Content == "" || strings.HasPrefix(*edits[0].Content, "Case") {
		t.Errorf("answer = %+v, want the error reply", edits)
	}
	if posts := e.modLogPosts(t); len(posts) != 0 || len(e.dms(memberID)) != 0 {
		t.Errorf("posts %+v, DMs %+v, want none", posts, e.dms(memberID))
	}
}

func TestMsgActedUnrecorded(t *testing.T) {
	t.Parallel()
	if got := msgActedUnrecorded("3", "warn", string(cases.DMFailed)).English(); got != "Case 3: warning, DM failed, result not recorded." {
		t.Errorf("failed: %q", got)
	}
	if got := msgActedUnrecorded("3", "warn", string(cases.DMSkipped)).English(); got != "Case 3: warning, DM skipped, result not recorded." {
		t.Errorf("skipped: %q", got)
	}
}
