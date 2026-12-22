package tags

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// restricted is the options of a tag only mgrRole's members (and tags.manage) may use.
func restricted() Options { return Options{AllowedRoles: []snowflake.ID{mgrRole}} }

func TestCleanOptions(t *testing.T) {
	t.Parallel()
	g := discordtest.GuildID
	got, r := cleanOptions(Options{AllowedRoles: []snowflake.ID{modRole, mgrRole, modRole}, DeleteCall: true}, g)
	if refused(r) || !slices.Equal(got.AllowedRoles, []snowflake.ID{mgrRole, modRole}) || !got.DeleteCall {
		t.Errorf("cleaned %+v %q", got, r.English())
	}
	if got, r := cleanOptions(Options{AllowedRoles: []snowflake.ID{}}, g); refused(r) || got.AllowedRoles != nil {
		t.Errorf("empty roles %+v %q", got, r.English())
	}
	many := make([]snowflake.ID, MaxAllowedRoles+1)
	for i := range many {
		many[i] = snowflake.ID(1215000000000000100 + i)
	}
	for _, c := range []struct {
		name  string
		roles []snowflake.ID
		want  core.Msg
	}{
		{"too many", many, msgRolesFull(MaxAllowedRoles)},
		{"zero", []snowflake.ID{0}, msgRolesInvalid()},
		{"everyone", []snowflake.ID{mgrRole, g}, msgRolesEveryone()},
	} {
		_, r := cleanOptions(Options{AllowedRoles: c.roles}, g)
		wantRefusal(t, c.name, r, nil, c.want)
	}
	if _, r := cleanOptions(Options{AllowedRoles: many[:MaxAllowedRoles]}, g); refused(r) {
		t.Errorf("%d roles refused: %q", MaxAllowedRoles, r.English())
	}
}

// TestOptionsStored: create and edit store the options, the index carries them, and a row
// written without them (the migration's defaults) reads as everyone, calls kept.
func TestOptionsStored(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := t.Context()
	id := e.createWith("cf", "x", Options{AllowedRoles: []snowflake.ID{modRole, mgrRole}, DeleteCall: true})
	tag, _ := e.tag(id)
	if !slices.Equal(tag.AllowedRoles, []snowflake.ID{mgrRole, modRole}) || !tag.DeleteCall {
		t.Errorf("stored %+v", tag.Options)
	}
	if hit, _ := e.m.index.get().lookup("cf"); !slices.Equal(hit.roles, tag.AllowedRoles) || !hit.deleteCall {
		t.Errorf("indexed %+v", hit)
	}
	_, refusal, err := e.m.PrepareEdit(ctx, e.actor(staffID), id, Body{Content: "x"}, Options{AllowedRoles: []snowflake.ID{discordtest.GuildID}}, tag.UpdatedAt)
	wantRefusal(t, "edit with @everyone", refusal, err, msgRolesEveryone())
	p, refusal, err := e.m.PrepareEdit(ctx, e.actor(staffID), id, Body{Content: "x"}, Options{}, tag.UpdatedAt)
	if err != nil || refused(refusal) {
		t.Fatalf("PrepareEdit %v %q", err, refusal.English())
	}
	if _, refusal, err := p.Run(ctx); err != nil || refused(refusal) {
		t.Fatalf("edit %v %q", err, refusal.English())
	}
	e.m.Reload(ctx)
	if tag, _ := e.tag(id); tag.AllowedRoles != nil || tag.DeleteCall {
		t.Errorf("after the edit %+v", tag.Options)
	}
	if hit, _ := e.m.index.get().lookup("cf"); len(hit.roles) != 0 || hit.deleteCall {
		t.Errorf("indexed after the edit %+v", hit)
	}
	var raw int64
	if err := e.pool.QueryRow(ctx, `INSERT INTO tags (guild_id, content, owner_id) VALUES ($1, 'y', $2) RETURNING id`,
		db.ID64(discordtest.GuildID), db.ID64(staffID)).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if tag, ok := e.tag(raw); !ok || tag.AllowedRoles != nil || tag.DeleteCall {
		t.Errorf("defaults %+v", tag.Options)
	}
}

// TestStepAllowedRoles: a restricted tag answers members holding one of its roles, under any of
// its names, and holders of tags.manage; anyone else's call passes unclaimed and starts no
// cooldown, as an unknown name would. A member the cache can't resolve isn't a manager.
func TestStepAllowedRoles(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.createWith("mods", "For mods", restricted(), "m")
	e.create("cf", "Cloudflare")
	e.start()
	if v := e.step(chanA, "!mods"); v != core.Pass {
		t.Errorf("member without the role: verdict %v, want pass", v)
	}
	if v := e.step(chanA, "!M"); v != core.Pass {
		t.Errorf("alias: verdict %v, want pass", v)
	}
	// No cooldown started: an open tag answers in the same channel at once.
	if v := e.step(chanA, "!cf"); v != core.Claim {
		t.Errorf("open tag after refused calls: verdict %v", v)
	}
	e.settle()
	if got := e.sent(); len(got) != 1 || got[0].Content != "Cloudflare" {
		t.Fatalf("sent %+v, want only the open tag", got)
	}
	for _, l := range strings.Split(e.logs.String(), "\n") {
		if strings.Contains(l, "level=INFO") && strings.Contains(l, "not allowed") {
			t.Errorf("refused call logged at Info: %s", l)
		}
	}
	for _, c := range []struct {
		name   string
		ch     snowflake.ID
		author snowflake.ID
		roles  []snowflake.ID
		text   string
	}{
		{"allowed role", chanB, managerID, []snowflake.ID{mgrRole}, "!mods"},
		{"allowed role, alias", threadA, managerID, []snowflake.ID{mgrRole}, "!m"},
		{"manager by hand", chanA, modID, []snowflake.ID{modRole}, "!mods"},
	} {
		e.clk.advance(maxCooldown)
		if v := e.step(c.ch, c.text, msgOpts{author: c.author, roles: c.roles}); v != core.Claim {
			t.Errorf("%s: verdict %v, want claim", c.name, v)
		}
		e.settle()
	}
	e.clk.advance(maxCooldown)
	if v := e.step(chanB, "!mods", msgOpts{author: ownerID}); v != core.Claim {
		t.Errorf("owner: verdict %v", v)
	}
	e.settle()
	if n := len(e.sent()); n != 5 {
		t.Errorf("sent %d, want 5", n)
	}
	// With the hand grant off, Manage Messages no longer opens it; staff still does.
	e.doc.Set(managers())
	e.clk.advance(maxCooldown)
	if v := e.step(chanA, "!mods", msgOpts{author: modID, roles: []snowflake.ID{modRole}}); v != core.Pass {
		t.Errorf("Manage Messages without the hand grant: verdict %v", v)
	}
	if v := e.step(chanA, "!mods", msgOpts{author: staffID, roles: []snowflake.ID{staffRole}}); v != core.Claim {
		t.Errorf("staff: verdict %v", v)
	}
	e.settle()
	// A role the cache lacks: no manager check can be made, so the call passes, counted.
	e.clk.advance(maxCooldown)
	if v := e.step(chanB, "!mods", msgOpts{author: uncached, roles: []snowflake.ID{1215000000000000099}}); v != core.Pass {
		t.Errorf("unresolvable member: verdict %v", v)
	}
	if h := e.m.Health(t.Context()); healthtest.Figure(&h, "Access cache misses") != "1" {
		t.Errorf("health %+v", h)
	}
}

// deleteEnv is env with a tag cf set to delete its calls, the queue running and no cooldown.
func deleteEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.createWith("cf", "Cloudflare", Options{DeleteCall: true})
	e.create("keep", "Kept")
	e.set.change(func(s *Settings) { s.Cooldown = 0 })
	return e
}

// methods is the REST calls' methods with their channel and message IDs, in order.
func methods(e *env) []string {
	calls := e.rest.Calls()
	out := make([]string, 0, len(calls))
	for _, c := range calls {
		out = append(out, fmt.Sprintf("%s %d %d", c.Method, c.ChannelID, c.MessageID))
	}
	return out
}

// TestStepDeleteCall: the call is deleted after its reply went out, never before; a reply to
// another message references that message, not the call, so the deletion leaves it standing; a
// tag without the option leaves its call.
func TestStepDeleteCall(t *testing.T) {
	t.Parallel()
	e := deleteEnv(t)
	e.set.change(func(s *Settings) { s.ReplyPing = true })
	e.start()
	const call, asked = snowflake.ID(1215000000000002001), snowflake.ID(1215000000000002000)
	helper := discord.User{ID: staffID, Username: "helper"}
	if v := e.step(chanA, "!cf", msgOpts{id: call, typ: discord.MessageTypeReply, reference: asked, refAuthor: &helper}); v != core.Claim {
		t.Fatalf("verdict %v", v)
	}
	e.settle()
	want := []string{
		fmt.Sprintf("%s %d 0", discordtest.MethodCreateMessage, chanA),
		fmt.Sprintf("%s %d %d", discordtest.MethodDeleteMessage, chanA, call),
	}
	if got := methods(e); !slices.Equal(got, want) {
		t.Fatalf("calls %q, want %q", got, want)
	}
	created := e.rest.Created()[0].Message
	if ref := created.MessageReference; ref == nil || *ref.MessageID != asked || !created.AllowedMentions.RepliedUser {
		t.Errorf("reply references %+v, want the message the call answered, pinged", created.MessageReference)
	}
	if c := e.rest.Calls()[1]; !c.HasDeadline {
		t.Error("delete without a deadline")
	}
	e.step(chanA, "!keep", msgOpts{id: call + 1})
	e.settle()
	if got := e.rest.Calls(); len(got) != 3 || got[2].Method != discordtest.MethodCreateMessage {
		t.Errorf("tag without the option: calls %q", methods(e))
	}
	if h := e.m.Health(t.Context()); healthtest.Figure(&h, "Calls not deleted") == "1" {
		t.Errorf("health %+v", h)
	}
}

// TestStepDeleteCallSkipped: no reply, no deletion: a call in cooldown, a silent prefix, the
// module in Shadow, a member the tag isn't open to, a refused or failed send.
func TestStepDeleteCallSkipped(t *testing.T) {
	t.Parallel()
	t.Run("cooldown", func(t *testing.T) {
		t.Parallel()
		e := deleteEnv(t)
		e.set.change(func(s *Settings) { s.Cooldown = maxCooldown })
		e.start()
		e.step(chanA, "!cf", msgOpts{id: 1})
		e.settle()
		if v := e.step(chanA, "!cf", msgOpts{id: 2}); v != core.Claim {
			t.Errorf("cooling verdict %v", v)
		}
		e.settle()
		if got := methods(e); len(got) != 2 || got[1] != fmt.Sprintf("%s %d 1", discordtest.MethodDeleteMessage, chanA) {
			t.Errorf("calls %q, want only the first call answered and deleted", got)
		}
	})
	t.Run("silent prefix", func(t *testing.T) {
		t.Parallel()
		e := deleteEnv(t)
		e.set.change(func(s *Settings) { s.Shadow = true })
		e.start()
		e.step(chanA, "!cf")
		e.settle()
		if n := len(e.rest.Calls()); n != 0 {
			t.Errorf("calls %q", methods(e))
		}
	})
	t.Run("module shadow", func(t *testing.T) {
		t.Parallel()
		e := deleteEnv(t)
		e.m.EnterShadow()
		e.start()
		e.step(chanA, "!cf")
		e.settle()
		if n := len(e.rest.Calls()); n != 0 {
			t.Errorf("calls %q", methods(e))
		}
	})
	t.Run("not allowed", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		e.createWith("cf", "x", Options{AllowedRoles: []snowflake.ID{mgrRole}, DeleteCall: true})
		e.start()
		e.step(chanA, "!cf")
		e.settle()
		if n := len(e.rest.Calls()); n != 0 {
			t.Errorf("calls %q", methods(e))
		}
	})
	for name, err := range map[string]error{
		"missing permissions": restErr(http.StatusForbidden, rest.JSONErrorCodeLackPermissionsToPerformAction, ""),
		"refused":             restErr(http.StatusBadRequest, rest.JSONErrorCodeInvalidFormBody, `{}`),
	} {
		t.Run("send "+name, func(t *testing.T) {
			t.Parallel()
			e := deleteEnv(t)
			e.rest.Fail(discordtest.MethodCreateMessage, err)
			e.start()
			e.step(chanA, "!cf")
			e.settle()
			if got := methods(e); len(got) != 1 || !strings.HasPrefix(got[0], discordtest.MethodCreateMessage) {
				t.Errorf("calls %q, want the failed send only", got)
			}
		})
	}
}

// TestStepDeleteCallFails: a refused deletion (the bot lacks Manage Messages) is logged and
// counted for health; the reply stays and the use counts. A call already gone counts nothing.
func TestStepDeleteCallFails(t *testing.T) {
	t.Parallel()
	e := deleteEnv(t)
	id := tagIDByName(t, e, "cf")
	e.start()
	fail := func(id snowflake.ID, err error) {
		e.rest.FailWhere(discordtest.MethodDeleteMessage, err, func(c discordtest.Call) bool { return c.MessageID == id })
	}
	fail(11, restErr(http.StatusForbidden, rest.JSONErrorCodeLackPermissionsToPerformAction, ""))
	fail(12, restErr(http.StatusNotFound, rest.JSONErrorCodeUnknownMessage, ""))
	fail(13, restErr(http.StatusInternalServerError, 0, ""))
	e.step(chanA, "!cf", msgOpts{id: 11})
	e.settle()
	if got := methods(e); len(got) != 2 || !strings.HasPrefix(got[1], discordtest.MethodDeleteMessage) {
		t.Fatalf("calls %q", got)
	}
	if !strings.Contains(e.logs.String(), "tag call not deleted: missing permissions") {
		t.Errorf("no warning:\n%s", e.logs)
	}
	h := e.m.Health(t.Context())
	if healthtest.Figure(&h, "Calls not deleted") != "1" || h.Worst() != core.StateOK {
		t.Errorf("health %+v", h)
	}
	if tag, _ := e.tag(id); tag.Uses != 1 {
		t.Errorf("uses %d, want the sent reply counted", tag.Uses)
	}
	if h := e.m.Health(t.Context()); healthtest.Figure(&h, "Paused channels") == "1" {
		t.Error("a refused delete paused the channel")
	}
	e.step(chanA, "!cf", msgOpts{id: 12})
	e.settle()
	if h := e.m.Health(t.Context()); healthtest.Figure(&h, "Calls not deleted") != "1" {
		t.Errorf("a call gone counted: %+v", h)
	}
	e.step(chanB, "!cf", msgOpts{id: 13})
	e.settle()
	if h := e.m.Health(t.Context()); healthtest.Figure(&h, "Calls not deleted") != "2" {
		t.Errorf("a failed delete not counted: %+v", h)
	}
	if n := len(e.rest.Created()); n != 3 {
		t.Errorf("replies %d, want 3", n)
	}
}

// TestStepDeleteCallPaused: deletions failing transiently pause the delete route, never the
// replies: replies keep going out, the deletions are skipped and counted while it is paused, the
// warnings throttled; once the pause ends the next deletion probes the route and closes it.
func TestStepDeleteCallPaused(t *testing.T) {
	t.Parallel()
	e := deleteEnv(t)
	e.start()
	e.rest.FailWhere(discordtest.MethodDeleteMessage, restErr(http.StatusInternalServerError, 0, ""),
		func(c discordtest.Call) bool { return c.MessageID < 100 })
	deletes := func() int {
		n := 0
		for _, c := range e.rest.Calls() {
			if c.Method == discordtest.MethodDeleteMessage {
				n++
			}
		}
		return n
	}
	for i := range 8 {
		e.step(chanA, "!cf", msgOpts{id: snowflake.ID(i + 1)})
		e.settle()
	}
	if got := e.m.queue.Stats().Routes[routeDelete].State; got != "open" {
		t.Fatalf("delete route %s, want open", got)
	}
	if n := len(e.rest.Created()); n != 8 {
		t.Errorf("replies %d, want all 8 while deletes fail", n)
	}
	if n := deletes(); n != replyConfig(nil).Pause.After {
		t.Errorf("deletes tried %d, want %d (then skipped)", n, replyConfig(nil).Pause.After)
	}
	if h := e.m.Health(t.Context()); healthtest.Figure(&h, "Calls not deleted") != "8" {
		t.Errorf("health %+v", h.Groups)
	}
	if n := strings.Count(e.logs.String(), "level=WARN msg=\"tag call not deleted"); n != 1 {
		t.Errorf("%d warnings, want 1 a minute:\n%s", n, e.logs)
	}
	e.clk.advance(replyConfig(nil).Pause.First)
	e.step(chanA, "!cf", msgOpts{id: 100})
	e.settle()
	if got := e.m.queue.Stats().Routes[routeDelete].State; got != "closed" {
		t.Errorf("delete route %s after the probe, want closed", got)
	}
	if got := methods(e); got[len(got)-1] != fmt.Sprintf("%s %d 100", discordtest.MethodDeleteMessage, chanA) {
		t.Errorf("calls %q, want the probe's delete last", got)
	}
}

// TestSlashTagAllowedRoles: /tag of a restricted tag answers members holding one of its roles
// and managers; anyone else gets the unknown name's answer for the name they typed (an alias
// doesn't give the primary away), ephemerally, counting no use and starting no cooldown.
func TestSlashTagAllowedRoles(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t)
	id := e.createWith("mods", "For mods", restricted(), "m")
	want := english(msgNotFound(core.Quoted("m")))
	if got := private(t, e.tagCmd("m", memberID, permsSend, chanA)); got != want {
		t.Errorf("member answer %q, want %q", got, want)
	}
	if mc, eph := message(t, only(t, e.tagCmd("mods", managerID, permsSend, chanA))); eph || mc.Content != "For mods" {
		t.Errorf("allowed member: %q ephemeral %v", mc.Content, eph)
	}
	if mc, eph := message(t, only(t, e.tagCmd("m", modID, permsSend, chanB))); eph || mc.Content != "For mods" {
		t.Errorf("manager: %q ephemeral %v", mc.Content, eph)
	}
	if tag, _ := e.tag(id); tag.Uses != 2 {
		t.Errorf("uses %d, want 2", tag.Uses)
	}
}

// choices is an autocomplete's names for path (tag, or a tags subcommand) as user.
func (e *cmdEnv) choices(sub string, user snowflake.ID) []string {
	e.t.Helper()
	data := fmt.Sprintf(`{"type":1,"id":"4","name":"tag","options":[%s]}`, opt(optName, "", true))
	if sub != "" {
		data = fmt.Sprintf(`{"type":1,"id":"4","name":"tags","options":[{"type":1,"name":%q,"options":[%s]}]}`, sub, opt(optName, "", true))
	}
	r := only(e.t, e.run(4, data, user, permsSend, chanA))
	res, ok := r.Data.(discord.AutocompleteResult)
	if !ok {
		e.t.Fatalf("response %+v", r)
	}
	names := make([]string, 0, len(res.Choices))
	for _, c := range res.Choices {
		names = append(names, c.ChoiceName())
	}
	return names
}

func TestAutocompleteAllowedRoles(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t)
	e.createWith("mods", "x", restricted(), "m")
	e.create("cf", "x")
	all, open := []string{"cf", "m", "mods"}, []string{"cf"}
	for _, c := range []struct {
		sub  string
		user snowflake.ID
		want []string
	}{
		{"", memberID, open},
		{"info", memberID, open},
		{"", managerID, all},
		{"info", managerID, all},
		{"", modID, all},
		{"info", modID, all},
		{"edit", modID, all},
	} {
		if got := e.choices(c.sub, c.user); !slices.Equal(got, c.want) {
			t.Errorf("/%s by %d: %q, want %q", cmdPath(c.sub), c.user, got, c.want)
		}
	}
}

func cmdPath(sub string) string {
	if sub == "" {
		return "tag"
	}
	return "tags " + sub
}

// TestInfoAndListAllowedRoles: managers see the options in /tags info and every tag in /tags
// list, the restricted ones marked; other members see neither a restricted tag's options nor the
// tags they may not use, and info of one answers as an unknown name. An open tag's options show to
// everyone, without asking the access check (no cache miss counted).
func TestInfoAndListAllowedRoles(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t)
	e.createWith("mods", "x", Options{AllowedRoles: []snowflake.ID{mgrRole, staffRole}, DeleteCall: true})
	e.create("cf", "x")
	em := embedOf(t, only(t, e.sub("info", modID, opt(optName, "mods", false))))
	if len(em.Fields) != 7 {
		t.Fatalf("manager info %+v", em.Fields)
	}
	roles := "<@&" + staffRole.String() + ">, <@&" + mgrRole.String() + ">"
	if mgrRole < staffRole {
		roles = "<@&" + mgrRole.String() + ">, <@&" + staffRole.String() + ">"
	}
	if em.Fields[5].Name != english(msgInfoRoles()) || em.Fields[5].Value != roles || em.Fields[6].Value != english(msgInfoOn()) {
		t.Errorf("options fields %+v", em.Fields[5:])
	}
	if em := embedOf(t, only(t, e.sub("info", modID, opt(optName, "cf", false)))); em.Fields[5].Value != english(msgInfoEveryone()) ||
		em.Fields[6].Value != english(msgInfoOff()) {
		t.Errorf("open tag options %+v", em.Fields[5:])
	}
	if em := embedOf(t, only(t, e.sub("info", managerID, opt(optName, "mods", false)))); len(em.Fields) != 5 {
		t.Errorf("allowed member sees %d fields", len(em.Fields))
	}
	if got := private(t, e.sub("info", memberID, opt(optName, "mods", false))); got != english(msgNotFound(core.Quoted("mods"))) {
		t.Errorf("member info %q", got)
	}
	// With modRole gone from the cache no access check resolves for modID: an open tag's info
	// doesn't ask it, a restricted one's does and counts the miss.
	mod, _ := e.client.Caches.Role(discordtest.GuildID, modRole)
	e.client.Caches.RemoveRole(discordtest.GuildID, modRole)
	misses := e.m.accessMisses.Load()
	if em := embedOf(t, only(t, e.sub("info", modID, opt(optName, "cf", false)))); len(em.Fields) != 7 ||
		em.Fields[5].Value != english(msgInfoEveryone()) {
		t.Errorf("open tag info, roles uncached %+v", em.Fields)
	}
	if n := e.m.accessMisses.Load(); n != misses {
		t.Errorf("open tag info counted %d access misses", n-misses)
	}
	if got := private(t, e.sub("info", modID, opt(optName, "mods", false))); got != english(msgNotFound(core.Quoted("mods"))) {
		t.Errorf("restricted tag info, roles uncached %q", got)
	}
	if n := e.m.accessMisses.Load(); n != misses+1 {
		t.Errorf("restricted tag info counted %d access misses, want 1", n-misses)
	}
	e.client.Caches.AddRole(mod)
	if d := embedOf(t, only(t, e.sub("list", modID))).Description; d != "`cf`, `mods` (restricted)" {
		t.Errorf("manager list %q", d)
	}
	if d := embedOf(t, only(t, e.sub("list", managerID))).Description; d != "`cf`, `mods`" {
		t.Errorf("allowed member list %q", d)
	}
	if d := embedOf(t, only(t, e.sub("list", memberID))).Description; d != "`cf`" {
		t.Errorf("member list %q", d)
	}
}

// modalWith submits the modal customID by user with the components (JSON, each in a label).
func (e *cmdEnv) modalWith(customID string, user snowflake.ID, components ...string) []discordtest.Response {
	e.t.Helper()
	labels := make([]string, len(components))
	for i, c := range components {
		labels[i] = fmt.Sprintf(`{"type":18,"id":%d,"component":%s}`, 100+i, c)
	}
	return e.run(5, fmt.Sprintf(`{"custom_id":%q,"components":[%s]}`, customID, strings.Join(labels, ",")), user, permsSend, chanA)
}

func textInput(id, value string) string {
	return fmt.Sprintf(`{"type":4,"custom_id":%q,"value":%q}`, id, value)
}

func roleSelect(roles ...snowflake.ID) string {
	ids := make([]string, len(roles))
	for i, r := range roles {
		ids[i] = fmt.Sprintf("%q", r.String())
	}
	return fmt.Sprintf(`{"type":%d,"custom_id":%q,"values":[%s]}`, discord.ComponentTypeRoleSelectMenu, inputRoles, strings.Join(ids, ","))
}

func checkbox(on bool) string {
	return fmt.Sprintf(`{"type":%d,"custom_id":%q,"value":%v}`, discord.ComponentTypeCheckbox, inputDelete, on)
}

// TestModalOptions: the create and edit modals carry the allowed roles (a role select) and the
// deletion (a checkbox), the edit modal showing the tag's; their submits store them.
func TestModalOptions(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t)
	r := only(t, e.sub("create", modID))
	mc, ok := r.Data.(discord.ModalCreate)
	if !ok || len(mc.Components) != 4 {
		t.Fatalf("create modal %+v", r.Data)
	}
	body, _ := json.Marshal(mc)
	if !strings.Contains(string(body), `"custom_id":"roles"`) || !strings.Contains(string(body), `"custom_id":"delete"`) ||
		!strings.Contains(string(body), `"min_values":0`) {
		t.Errorf("create modal lacks the options: %s", body)
	}
	got := private(t, e.modalWith("/tags/create", modID, textInput(inputName, "mods"), textInput(inputBody, "x"),
		roleSelect(modRole, mgrRole), checkbox(true)))
	if got != english(msgCreated(core.Quoted("mods"))) {
		t.Fatalf("create answer %q", got)
	}
	id := tagIDByName(t, e.env, "mods")
	tag, _ := e.tag(id)
	if !slices.Equal(tag.AllowedRoles, []snowflake.ID{mgrRole, modRole}) || !tag.DeleteCall {
		t.Errorf("stored %+v", tag.Options)
	}
	// A role deleted in Discord isn't offered as a default.
	if _, err := e.pool.Exec(t.Context(), `UPDATE tags SET allowed_roles = allowed_roles || $2::bigint WHERE id = $1`,
		id, int64(1215000000000000098)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(t.Context(), `UPDATE tag_state SET version = version + 1`); err != nil {
		t.Fatal(err)
	}
	e.m.Reload(t.Context())
	if hit, _ := e.m.index.get().lookup("mods"); len(hit.roles) != 3 {
		t.Fatalf("index roles %v", hit.roles)
	}
	r = only(t, e.sub("edit", modID, opt(optName, "mods", false)))
	mc, _ = r.Data.(discord.ModalCreate)
	if len(mc.Components) != 3 {
		t.Fatalf("edit modal %+v", mc)
	}
	label, _ := mc.Components[1].(discord.LabelComponent)
	sel, _ := label.Component.(discord.RoleSelectMenuComponent)
	label, _ = mc.Components[2].(discord.LabelComponent)
	box, _ := label.Component.(discord.CheckboxComponent)
	if len(sel.DefaultValues) != 2 || sel.DefaultValues[0].ID != mgrRole || !box.Default {
		t.Errorf("edit modal shows %+v %+v", sel.DefaultValues, box)
	}
	// Roles not loaded (no @everyone cached): no modal, so saving it can't drop the roles.
	e.client.Caches.RemoveRole(discordtest.GuildID, discordtest.GuildID)
	if answer := private(t, e.sub("edit", modID, opt(optName, "mods", false))); answer != english(msgRolesUnloaded()) {
		t.Errorf("edit without roles %q", answer)
	}
	// An open tag needs no roles shown: its modal opens.
	e.create("open", "x")
	if r := only(t, e.sub("edit", modID, opt(optName, "open", false))); r.Type != discord.InteractionResponseTypeModal {
		t.Errorf("open tag edit without roles %+v", r)
	}
	e.client.Caches.AddRole(discord.Role{ID: discordtest.GuildID, GuildID: discordtest.GuildID})
	got = private(t, e.modalWith(mc.CustomID, modID, textInput(inputBody, "y"), roleSelect(), checkbox(false)))
	if got != english(msgUpdated(core.Quoted("mods"))) {
		t.Fatalf("edit answer %q", got)
	}
	if tag, _ := e.tag(id); tag.AllowedRoles != nil || tag.DeleteCall || tag.Content != "y" {
		t.Errorf("edited %+v", tag)
	}
	if got := private(t, e.modalWith("/tags/create", modID, textInput(inputName, "every"), textInput(inputBody, "x"),
		roleSelect(discordtest.GuildID), checkbox(false))); got != english(msgRolesEveryone()) {
		t.Errorf("@everyone answer %q", got)
	}
}

// TestSectionOptions: the dashboard creates, shows, lists and edits the options, and lists the
// roles they may name. A viewer reads only the tags they may use, as in Discord: the list, its
// search and its pages leave the others out, and reading one is 404.
func TestSectionOptions(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	created := decode[Tag](t, e.serve(http.MethodPost, PathTags, nil, "",
		CreateTag{Name: "cf", Content: "x", AllowedRoles: []snowflake.ID{modRole, mgrRole}, DeleteCall: true}, staffID), http.StatusOK)
	if !slices.Equal(created.AllowedRoles, []snowflake.ID{mgrRole, modRole}) || !created.DeleteCall {
		t.Errorf("created %+v", created)
	}
	plain := decode[Tag](t, e.serve(http.MethodPost, PathTags, nil, "", CreateTag{Name: "open", Content: "x"}, staffID), http.StatusOK)
	rec := e.serve(http.MethodGet, PathTag, idVar(plain.ID), "", nil, staffID)
	if !strings.Contains(rec.Body.String(), `"allowedRoles":[]`) {
		t.Errorf("no roles not an empty list: %s", rec.Body)
	}
	list := decode[Tags](t, e.serve(http.MethodGet, PathTags, nil, "", nil, modID), http.StatusOK)
	if len(list.Items) != 2 || len(list.Items[0].AllowedRoles) != 2 || !list.Items[0].DeleteCall || list.Items[1].AllowedRoles == nil {
		t.Errorf("list for a role holder %+v", list.Items)
	}
	names := func(viewer snowflake.ID, query string) []string {
		t.Helper()
		page := decode[Tags](t, e.serve(http.MethodGet, PathTags, nil, query, nil, viewer), http.StatusOK)
		out := make([]string, 0, len(page.Items))
		for _, it := range page.Items {
			out = append(out, it.Name)
		}
		if page.Next != "" {
			out = append(out, "next")
		}
		return out
	}
	for _, c := range []struct {
		viewer snowflake.ID
		query  string
		want   []string
	}{
		{memberID, "", []string{"open"}},
		{memberID, "q=x", []string{"open"}},
		{memberID, "q=cf", []string{}},
		{memberID, "limit=1", []string{"open"}},
		{staffID, "limit=1", []string{"cf", "next"}},
		{managerID, "q=cf", []string{"cf"}},
	} {
		if got := names(c.viewer, c.query); !slices.Equal(got, c.want) {
			t.Errorf("list as %d ?%s: %q, want %q", c.viewer, c.query, got, c.want)
		}
	}
	errorOf(t, e.serve(http.MethodGet, PathTag, idVar(created.ID), "", nil, memberID), http.StatusNotFound, webapi.CodeNotFound)
	if got := decode[Tag](t, e.serve(http.MethodGet, PathTag, idVar(created.ID), "", nil, modID), http.StatusOK); got.Name != "cf" {
		t.Errorf("tag for a role holder %+v", got)
	}
	edited := decode[Tag](t, e.serve(http.MethodPatch, PathTag, idVar(created.ID), "", EditTag{BaseUpdatedAt: created.UpdatedAt, Content: "y", AllowedRoles: []snowflake.ID{staffRole}}, modID), http.StatusOK)
	if !slices.Equal(edited.AllowedRoles, []snowflake.ID{staffRole}) || edited.DeleteCall {
		t.Errorf("edited %+v", edited)
	}
	if hit, _ := e.m.index.get().lookup("cf"); !slices.Equal(hit.roles, []snowflake.ID{staffRole}) {
		t.Errorf("index %+v", hit)
	}
	body := errorOf(t, e.serve(http.MethodPatch, PathTag, idVar(created.ID), "",
		EditTag{BaseUpdatedAt: edited.UpdatedAt, Content: "y", AllowedRoles: []snowflake.ID{discordtest.GuildID}}, modID), http.StatusConflict, CodeRefused)
	if body.Message != english(msgRolesEveryone()) {
		t.Errorf("refusal %q", body.Message)
	}
	roles := decode[Roles](t, e.serve(http.MethodGet, PathRoles, nil, "", nil, memberID), http.StatusOK)
	ids := make([]snowflake.ID, 0, len(roles.Roles))
	for _, r := range roles.Roles {
		ids = append(ids, r.ID)
	}
	if want := []snowflake.ID{staffRole, mgrRole, modRole}; !reflect.DeepEqual(ids, want) {
		t.Errorf("roles %v, want %v (highest first, no @everyone)", ids, want)
	}
}

// TestImportOptions: the export carries the options and imports back unchanged; a file whose
// options differ is a conflict, replaced with Replace; invalid options skip the tag.
func TestImportOptions(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.createWith("cf", "Cloudflare", Options{AllowedRoles: []snowflake.ID{mgrRole}, DeleteCall: true}, "cloudflare")
	e.create("open", "Open")
	var rows []stored
	if err := e.m.read(t.Context(), func(q db.DBTX) error {
		var err error
		rows, err = allTags(t.Context(), q, discordtest.GuildID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	body, err := exportJSON(rows)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"allowed_roles": [`) || !strings.Contains(string(body), `"delete_call": true`) ||
		strings.Count(string(body), "allowed_roles") != 1 {
		t.Errorf("export %s", body)
	}
	f, _, err := ReadFile(body, FormatKei)
	if err != nil {
		t.Fatal(err)
	}
	// Into a fresh server: the options come along.
	fresh := newEnv(t)
	if rep, importErr := Import(t.Context(), fresh.pool, discordtest.GuildID, &f, ImportOptions{}); importErr != nil || rep.Count(ActCreated) != 2 {
		t.Fatalf("import %q, %v", lines(rep), importErr)
	}
	if tag, _ := fresh.tag(tagIDByName(t, fresh, "cf")); !slices.Equal(tag.AllowedRoles, []snowflake.ID{mgrRole}) || !tag.DeleteCall {
		t.Errorf("imported %+v", tag.Options)
	}
	rep, err := Import(t.Context(), e.pool, discordtest.GuildID, &f, ImportOptions{})
	if err != nil || !slices.Equal(lines(rep), []string{"unchanged cf", "unchanged open"}) {
		t.Errorf("re-import %q, %v", lines(rep), err)
	}
	f.Tags[0].DeleteCall = false
	rep, err = Import(t.Context(), e.pool, discordtest.GuildID, &f, ImportOptions{})
	if err != nil || !slices.Equal(lines(rep), []string{"conflict cf", "unchanged open"}) || rep.Lines[0].Detail != "options differ" {
		t.Errorf("options differ %+v, %v", rep.Lines, err)
	}
	rep, err = Import(t.Context(), e.pool, discordtest.GuildID, &f, ImportOptions{Replace: true})
	if err != nil || rep.Count(ActReplaced) != 1 {
		t.Errorf("replace %q, %v", lines(rep), err)
	}
	if tag, _ := e.tag(tagIDByName(t, e, "cf")); tag.DeleteCall || !slices.Equal(tag.AllowedRoles, []snowflake.ID{mgrRole}) {
		t.Errorf("replaced %+v", tag.Options)
	}
	bad := File{Tags: []FileTag{{Name: "new", Content: "x", OwnerID: staffID, AllowedRoles: []snowflake.ID{discordtest.GuildID}}}}
	rep, err = Import(t.Context(), e.pool, discordtest.GuildID, &bad, ImportOptions{})
	if err != nil || rep.Count(ActSkipped) != 1 || rep.Lines[0].Detail != english(msgRolesEveryone()) {
		t.Errorf("bad options %+v, %v", rep.Lines, err)
	}
}
