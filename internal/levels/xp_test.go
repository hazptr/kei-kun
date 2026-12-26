package levels

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/access/accesstest"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/testdb"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// xpCall is one /xp.
type xpCall struct {
	op        XPOp
	amount    int64
	reason    string
	target    snowflake.ID
	left, bot bool
	roles     string // the invoker's, JSON
}

func (e *rankEnv) xp(c xpCall) answered {
	e.t.Helper()
	members := fmt.Sprintf(`,"members":{"%d":{"roles":[],"joined_at":"2026-01-01T00:00:00Z","permissions":"0"}}`, c.target)
	if c.left {
		members = ""
	}
	return e.slash(fmt.Sprintf(`{"type":2,"id":"%d","application_id":"2","token":"t","guild_id":"%d","channel_id":"%d",
		"channel":{"id":"%d","type":0,"guild_id":"%d","name":"general"},
		"member":{"user":%s,"roles":[%s],"joined_at":"2026-01-01T00:00:00Z","permissions":"0"},"locale":"en-US",
		"data":{"type":1,"id":"4","name":"xp","options":[{"type":1,"name":%q,"options":[
			{"type":6,"name":"member","value":"%d"},{"type":4,"name":"amount","value":%d},{"type":3,"name":"reason","value":%q}]}],
			"resolved":{"users":{"%d":%s}%s}}}`,
		rand.Uint64N(1<<62)+1, discordtest.GuildID, chanA, chanA, discordtest.GuildID, userJSON(staffUser, false), c.roles,
		c.op, c.target, c.amount, c.reason, c.target, userJSON(c.target, c.bot), members), false)
}

// TestXPCommand: /xp answers what it did, ephemerally, records it via the command and posts it; its
// refusals change nothing; someone without levels.xp is refused by the host.
func TestXPCommand(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	h := changeHarness(t, pool)
	h.client.Caches.AddRole(discord.Role{ID: rStaff, GuildID: discordtest.GuildID})
	e := newRankEnv(t, h)
	staff := fmt.Sprintf(`"%d"`, rStaff)
	for _, c := range []struct {
		name string
		call xpCall
		want string
	}{
		{"add", xpCall{op: XPAdd, amount: 1500, reason: " event ", target: member1}, "XP: 0 → 1,500 (level 0 → 5)"},
		{"remove", xpCall{op: XPRemove, amount: 100, reason: "oops", target: member1}, "XP: 1,500 → 1,400 (level 5)"},
		{"set", xpCall{op: XPSet, amount: 0, reason: "reset", target: member1}, "XP: 1,400 → 0 (level 5 → 0)"},
		{"left", xpCall{op: XPSet, amount: 9, reason: "r", target: member2, left: true}, "XP: 0 → 9 (level 0)"},
		{"same", xpCall{op: XPSet, amount: 0, reason: "r", target: member1}, "XP: no change."},
		{"bot", xpCall{op: XPAdd, amount: 5, reason: "r", target: botUser, bot: true}, "Bots earn no XP."},
		{"blank reason", xpCall{op: XPAdd, amount: 5, reason: "  ", target: member1}, "Reason: empty."},
	} {
		c.call.roles = staff
		if got := e.xp(c.call); got.content != c.want || !got.ephemeral {
			t.Errorf("%s: %+v, want %q", c.name, got, c.want)
		}
	}
	changes := importChanges(t, pool, discordtest.GuildID)
	if len(changes) != 4 || changes[0].via != string(XPViaCommand) || *changes[0].reason != "event" || *changes[0].actor != int64(staffUser) {
		t.Errorf("records %+v", changes)
	}
	if inServerRow(t, pool, member2) {
		t.Error("someone who left reads as in the server")
	}
	if posts := h.posts.all(); len(posts) != 4 || posts[0].channel != modLog {
		t.Errorf("posts %+v", posts)
	}
	got := e.xp(xpCall{op: XPAdd, amount: 5, reason: "r", target: member1})
	if got.content == "" || strings.HasPrefix(got.content, "XP") || !got.ephemeral || xpOf(t, pool, member1) != 0 {
		t.Errorf("without levels.xp: %+v, %d XP", got, xpOf(t, pool, member1))
	}

	// The database's failures: before the change, and while it is saved.
	h.say(t, member3, chanA)
	h.m.db = &flakyFlush{flushDB: h.m.db, before: failOnce()}
	if got := e.xp(xpCall{op: XPAdd, amount: 5, reason: "r", target: member1, roles: staff}); got.content != "XP can't be saved right now. Nothing changed." {
		t.Errorf("save failed: %+v", got)
	}
	h.m.changes = &flakyChanges{changeDB: h.m.changes, n: 2}
	if got := e.xp(xpCall{op: XPAdd, amount: 5, reason: "r", target: member1, roles: staff}); !strings.HasPrefix(got.content, "The database gave no answer.") {
		t.Errorf("change failed: %+v", got)
	}
}

// sectionOn is newSectionHarness over pool, member1 and member2 in the server and member3 not.
func sectionOn(t *testing.T, pool *pgxpool.Pool) *harness {
	t.Helper()
	h := newSectionHarness(t)
	pg := changeHarness(t, pool)
	h.m, h.posts = pg.m, pg.posts
	h.m.rest = h.rest
	h.rest.SetMember(discord.Member{User: discord.User{ID: member1}})
	h.rest.SetMember(discord.Member{User: discord.User{ID: member2}})
	h.rest.SetMember(discord.Member{User: discord.User{ID: botUser, Bot: true}})
	h.rest.SetUser(discord.User{ID: member3})
	h.rest.FailWhere(discordtest.MethodGetUser, discordtest.RESTError(http.StatusNotFound, rest.JSONErrorCodeUnknownUser),
		func(c discordtest.Call) bool { return c.UserID == stranger })
	return h
}

// adjust posts an XP change of user.
func (h *harness) adjust(user snowflake.ID, req XPChange) sectionCall {
	return sectionCall{
		method: http.MethodPost, pattern: PathMemberXP, vars: map[string]string{"user": user.String()}, body: req, viewer: staffViewer(),
	}
}

// TestAdjustXP: the dashboard's change does what /xp does, recorded and posted as the dashboard's and
// audited; sent again it answers the same; a set on an old view is 409; refusals name their field.
func TestAdjustXP(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	h := sectionOn(t, pool)
	add := XPChange{Op: XPAdd, Amount: 1500, Reason: " event ", Once: "a"}
	for range 2 {
		rec, summary := h.serve(t, h.adjust(member1, add))
		if got := decodeAs[XPChanged](t, rec, http.StatusOK); got != (XPChanged{NewXP: 1500, NewLevel: 5}) {
			t.Errorf("answer %+v", got)
		}
		if want := fmt.Sprintf("XP of %d: 0 → 1,500", member1); summary != want {
			t.Errorf("audit %q, want %q", summary, want)
		}
	}
	changes := importChanges(t, pool, discordtest.GuildID)
	if len(changes) != 1 || changes[0].via != string(XPViaDashboard) || *changes[0].reason != "event" || *changes[0].actor != int64(staffUser) {
		t.Errorf("records %+v", changes)
	}
	if posts := h.posts.all(); len(posts) != 1 || posts[0].post.Embeds[0].Footer == nil {
		t.Errorf("posts %+v", posts)
	}
	rec, _ := h.serve(t, h.adjust(member3, XPChange{Op: XPSet, Amount: 7, Reason: "r", Once: "b"}))
	decodeAs[XPChanged](t, rec, http.StatusOK)
	if inServerRow(t, pool, member3) {
		t.Error("someone who left reads as in the server")
	}

	rec, _ = h.serve(t, h.adjust(member1, XPChange{Op: XPSet, Amount: 7, Reason: "r", Once: "c"}))
	if env := decodeAs[webapi.Envelope](t, rec, http.StatusConflict); env.Error.Code != webapi.CodeConflict {
		t.Errorf("stale set: %s", rec.Body)
	}
	for _, c := range []struct {
		name, field string
		user        snowflake.ID
		req         XPChange
	}{
		{"amount", "amount", member1, XPChange{Op: XPAdd, Reason: "r", Once: "d"}},
		{"no change", "amount", member2, XPChange{Op: XPSet, Reason: "r", Once: "d"}},
		{"reason", "reason", member1, XPChange{Op: XPAdd, Amount: 1, Reason: " ", Once: "d"}},
		{"bot", "", botUser, XPChange{Op: XPAdd, Amount: 1, Reason: "r", Once: "d"}},
		{"used", "", member1, XPChange{Op: XPAdd, Amount: 1, Reason: "event", Once: "a"}},
	} {
		rec, _ := h.serve(t, h.adjust(c.user, c.req))
		if got := refusedField(t, rec); got.Field != c.field {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
	for _, c := range []struct {
		name string
		user string
		req  XPChange
		code int
	}{
		{"op", member1.String(), XPChange{Op: "double", Amount: 1, Reason: "r", Once: "e"}, http.StatusBadRequest},
		{"no once", member1.String(), XPChange{Op: XPAdd, Amount: 1, Reason: "r"}, http.StatusBadRequest},
		{"long once", member1.String(), XPChange{Op: XPAdd, Amount: 1, Reason: "r", Once: strings.Repeat("x", MaxXPOnce+1)}, http.StatusBadRequest},
		{"no account", stranger.String(), XPChange{Op: XPAdd, Amount: 1, Reason: "r", Once: "e"}, http.StatusNotFound},
		{"no ID", "me", XPChange{Op: XPAdd, Amount: 1, Reason: "r", Once: "e"}, http.StatusNotFound},
	} {
		call := h.adjust(member1, c.req)
		call.vars["user"] = c.user
		if rec, _ := h.serve(t, call); rec.Code != c.code {
			t.Errorf("%s: %d %s, want %d", c.name, rec.Code, rec.Body, c.code)
		}
	}
	if xp := xpOf(t, pool, member1); xp != 1500 || len(importChanges(t, pool, discordtest.GuildID)) != 2 {
		t.Errorf("%d XP after refusals", xp)
	}
}

// TestAdjustXPUnavailable: Discord not saying who it is, and XP that can't be saved, are 503 and
// change nothing; a change left unknown isn't answered as made.
func TestAdjustXPUnavailable(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	h := sectionOn(t, pool)
	add := XPChange{Op: XPAdd, Amount: 5, Reason: "r", Once: "a"}
	code := func(want string) {
		t.Helper()
		rec, _ := h.serve(t, h.adjust(member1, add))
		if env := decodeAs[webapi.Envelope](t, rec, http.StatusServiceUnavailable); env.Error.Code != want {
			t.Errorf("%s, want %s", rec.Body, want)
		}
	}
	down := true
	h.rest.FailWhere(discordtest.MethodGetMember, discordtest.RESTError(http.StatusInternalServerError, 0), func(discordtest.Call) bool { return down })
	code(webapi.CodeDiscordUnavailable)
	down = false
	h.say(t, member2, chanA)
	h.m.db = &flakyFlush{flushDB: h.m.db, before: failOnce()}
	code(CodeXPUnsaved)
	h.m.changes = &flakyChanges{changeDB: h.m.changes, n: 2}
	req, err := http.NewRequestWithContext(webapi.WithViewer(t.Context(), staffViewer()), http.MethodPost, "/x", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.SetPathValue("user", member1.String())
	_, err = h.m.adjustXP(req, add)
	var ae *webapi.Error
	if err == nil || errors.As(err, &ae) {
		t.Errorf("unknown: %v, want a plain error", err)
	}
	// The dialog sends it again.
	rec, _ := h.serve(t, h.adjust(member1, add))
	if got := decodeAs[XPChanged](t, rec, http.StatusOK); got.NewXP != 5 {
		t.Errorf("again: %+v", got)
	}
}

// TestMemberLevels: the member panel's XP counts what isn't saved yet, the rank what is; the changes
// come newest first, at most MemberChanges, with who made them, and only with levels.xp.
func TestMemberLevels(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	h := sectionOn(t, pool)
	h.m.people = h.people
	h.people.set(people.Person{ID: staffUser, Name: "Rowan"})
	putXP(t, pool, discordtest.GuildID, member2, 5000, false)
	for i := range MemberChanges + 2 {
		h.change(t, edit(member1, XPAdd, int64(100+i)))
	}
	exec(t, pool, `INSERT INTO xp_changes (guild_id, user_id, via, old_xp, new_xp) VALUES ($1, $2, 'cli', 1266, 1266)`,
		int64(discordtest.GuildID), int64(member1))
	h.say(t, member1, chanA)
	get := func(user string, caps ...core.CapID) *httptest.ResponseRecorder {
		t.Helper()
		v := staffViewer()
		v.Caps = caps
		rec, _ := h.serve(t, sectionCall{method: http.MethodGet, pattern: PathMember, vars: map[string]string{"user": user}, viewer: v})
		return rec
	}
	rec := get(member1.String(), CapXP)
	got := decodeAs[MemberLevels](t, rec, http.StatusOK)
	const xp = 12*100 + 66 + award1
	if got.XP != xp || got.Level != Level(xp) || got.Into != xp-Cum(Level(xp)) || got.Need != Need(Level(xp)) || got.Rank != 2 ||
		got.Messages == nil || *got.Messages != 1 {
		t.Errorf("member %+v", got)
	}
	if len(got.Changes) != MemberChanges || got.Changes[0].Via != XPViaCLI || got.Changes[0].Actor != nil || got.Changes[0].Reason != "" {
		t.Fatalf("changes %+v", got.Changes)
	}
	if c := got.Changes[1]; *c.Actor != staffUser || c.Via != XPViaCommand || c.NewXP != 1266 || c.OldXP != 1266-111 || c.Reason != "because" ||
		time.Since(c.At) > time.Minute || got.People[staffUser].Name != "Rowan" {
		t.Errorf("change %+v, people %v", c, got.People)
	}
	rec = get(member1.String())
	if got := decodeAs[MemberLevels](t, rec, http.StatusOK); got.XP != xp || got.Changes != nil || len(got.People) != 0 ||
		strings.Contains(rec.Body.String(), "changes") {
		t.Errorf("without levels.xp: %s", rec.Body)
	}
	exec(t, pool, `UPDATE xp_changes SET via = 'import' WHERE via = 'cli'`)
	if got := decodeAs[MemberLevels](t, get(member1.String()), http.StatusOK); got.Messages != nil {
		t.Errorf("imported: %d messages", *got.Messages)
	}
	if got := decodeAs[MemberLevels](t, get(stranger.String(), CapXP), http.StatusOK); got.XP != 0 || got.Rank != 0 || got.Need != Need(0) ||
		got.Changes == nil || len(got.Changes) != 0 {
		t.Errorf("no XP: %+v", got)
	}
	if rec := get("me"); rec.Code != http.StatusNotFound {
		t.Errorf("no ID: %d", rec.Code)
	}
}

// TestXPAuthorisation: with the default grants every staff member sees a member's levels and changes
// their XP; without levels.xp they only see them; nobody else gets either.
func TestXPAuthorisation(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	h := sectionOn(t, pool)
	outsider := webapi.Viewer{UserID: memberUser, Member: core.Member{UserID: memberUser, RoleIDs: []snowflake.ID{rViewer}, GuildOwnerID: owner}}
	helper := webapi.Viewer{UserID: memberUser, Member: core.Member{UserID: memberUser, RoleIDs: []snowflake.ID{rFree}, GuildOwnerID: owner}}
	doc := accesstest.Roles([]snowflake.ID{rStaff}, nil)
	doc.Grants = []accesstest.GrantRecord{{Capability: string(webapi.CapUse), Groups: []string{string(core.GroupStaff)}, Roles: []snowflake.ID{rFree}}}
	acc := accesstest.New(t, doc, accesstest.Declaring("levels", Capabilities(), nil))
	get := sectionCall{method: http.MethodGet, pattern: PathMember, vars: map[string]string{"user": member1.String()}}
	for i, c := range []struct {
		name   string
		viewer webapi.Viewer
		read   int
		change int
	}{
		{"staff", staffViewer(), http.StatusOK, http.StatusOK},
		{"dashboard only", helper, http.StatusOK, http.StatusForbidden},
		{"outsider", outsider, http.StatusForbidden, http.StatusForbidden},
	} {
		get.viewer = c.viewer
		change := h.adjust(member1, XPChange{Op: XPAdd, Amount: 1, Reason: "r", Once: fmt.Sprint(i)})
		change.viewer = c.viewer
		if a, b := gated(t, h, acc, get), gated(t, h, acc, change); a.Code != c.read || b.Code != c.change {
			t.Errorf("%s: read %d, change %d; want %d, %d", c.name, a.Code, b.Code, c.read, c.change)
		}
	}
}
