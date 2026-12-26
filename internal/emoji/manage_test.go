package emoji

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"golang.org/x/text/language"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/pickers"
	"github.com/hazptr/kei-kun/internal/restlimit"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// Roles of the manage tests.
const (
	rolePlain    = snowflake.ID(1215000000000000201)
	roleBooster  = snowflake.ID(1215000000000000202)
	roleSub      = snowflake.ID(1215000000000000203) // a subscription role the emoji holds
	roleSubOther = snowflake.ID(1215000000000000204) // one it doesn't
	roleIntegr   = snowflake.ID(1215000000000000205)
	roleBot      = snowflake.ID(1215000000000000206)
	roleLost     = snowflake.ID(1215000000000000207) // held, not cached
)

// change runs one change as the tests' actor.
func (e *env) change(ctx context.Context, c Change) (Managed, Refusal) {
	e.t.Helper()
	return e.m.changeOne(ctx, actor(), c)
}

// count is how many calls of method the module made.
func (e *env) count(method string) int {
	n := 0
	for _, m := range e.methods() {
		if m == method {
			n++
		}
	}
	return n
}

// server is two emoji on the server: emojiA "blob" and emojiB "Party".
func (e *env) server() {
	e.rest.SetEmojis(discordtest.GuildID, []discord.Emoji{
		{ID: emojiA, Name: "blob", Available: true, Creator: &discord.User{ID: otherBot}},
		{ID: emojiB, Name: "Party", Available: true, Animated: true},
	})
}

// cachedRoles caches the server's roles of the roles tests.
func (e *env) cachedRoles() {
	id := func(v snowflake.ID) *snowflake.ID { return &v }
	roles := []discord.Role{
		{ID: discordtest.GuildID, Name: "@everyone"},
		{ID: rolePlain, Name: "plain", Position: 1},
		{ID: roleBooster, Name: "Server Booster", Position: 2, Tags: &discord.RoleTag{PremiumSubscriber: true}},
		{ID: roleSub, Name: "sub", Position: 3, Tags: &discord.RoleTag{SubscriptionListingID: id(1), IntegrationID: id(2)}},
		{ID: roleSubOther, Name: "sub2", Position: 4, Tags: &discord.RoleTag{SubscriptionListingID: id(3)}},
		{ID: roleIntegr, Name: "twitch", Position: 5, Tags: &discord.RoleTag{IntegrationID: id(4)}},
		{ID: roleBot, Name: "a bot", Position: 6, Tags: &discord.RoleTag{BotID: id(otherBot)}},
	}
	for i := range roles {
		roles[i].GuildID = discordtest.GuildID
		e.caches.AddRole(roles[i])
	}
}

// TestManageRename: a name another emoji holds in any case is refused; a case-only rename is
// sent; the same name is Unchanged with no call; a rename logs and updates the cache.
func TestManageRename(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.server()
	if _, ref := e.change(t.Context(), Change{Kind: ChangeRename, ID: emojiA, Name: "party"}); ref.Msg.English() != fmt.Sprintf("Name in use: <a:Party:%d>.", emojiB) {
		t.Errorf("taken: %+v", ref)
	}
	if _, ref := e.change(t.Context(), Change{Kind: ChangeRename, ID: emojiA, Name: "b!"}); ref.Msg.ID != msgNameInvalid().ID {
		t.Errorf("invalid: %+v", ref)
	}
	out, ref := e.change(t.Context(), Change{Kind: ChangeRename, ID: emojiA, Name: "Blob"})
	if ref.Kind != 0 || out.Unchanged || out.Emoji.Name != "Blob" || out.Before.Name != "blob" || e.count(discordtest.MethodUpdateEmoji) != 1 {
		t.Fatalf("case-only: %+v %+v %v", out, ref, e.methods())
	}
	out, ref = e.change(t.Context(), Change{Kind: ChangeRename, ID: emojiA, Name: " Blob "})
	if ref.Kind != 0 || !out.Unchanged || e.count(discordtest.MethodUpdateEmoji) != 1 {
		t.Errorf("unchanged: %+v %+v %v", out, ref, e.methods())
	}
	if _, ref := e.change(t.Context(), Change{Kind: ChangeRename, ID: emojiA, Name: "dance"}); ref.Kind != 0 {
		t.Fatal(ref)
	}
	calls := e.rest.Calls()
	last := calls[len(calls)-1]
	writes := e.rest.EmojiWrites()
	if w := writes[len(writes)-1]; last.Method != discordtest.MethodUpdateEmoji || last.Reason != "someone (1215000000000000020) via command: rename Blob → dance" ||
		w.ID != emojiA || w.Update.Roles != nil || w.Update.Name == nil || !last.HasDeadline {
		t.Errorf("call %+v %+v", last, w)
	}
	posts := e.posts.all()
	want := fmt.Sprintf("Emoji renamed: <:dance:%d> Blob → dance · by <@%d>", emojiA, actorID)
	if len(posts) != 2 || posts[1].channel != modLog || posts[1].post.Content != want {
		t.Errorf("posts %+v, want %q", posts, want)
	}
	if list, _, _ := e.m.cachedList(); !slices.ContainsFunc(list, func(x discord.Emoji) bool { return x.Name == "dance" }) {
		t.Errorf("cache %+v", list)
	}
}

// TestManageRoles: held roles round-trip whatever they are, cached or not; an added @everyone,
// subscription, integration or bot role is refused; the Booster role is accepted; [] clears;
// the same set is Unchanged with no call.
func TestManageRoles(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.cachedRoles()
	e.rest.SetEmojis(discordtest.GuildID, []discord.Emoji{{ID: emojiA, Name: "premium", Roles: []snowflake.ID{roleSub, roleLost}}})
	set := func(roles ...snowflake.ID) (Managed, Refusal) {
		return e.change(t.Context(), Change{Kind: ChangeRoles, ID: emojiA, Roles: roles})
	}
	out, ref := set(roleSub, roleLost, rolePlain, roleBooster)
	if ref.Kind != 0 || !sameRoles(out.Emoji.Roles, []snowflake.ID{roleSub, roleLost, rolePlain, roleBooster}) {
		t.Fatalf("held kept, plain and Booster added: %+v %+v", out, ref)
	}
	for name, r := range map[string]snowflake.ID{
		"@everyone": discordtest.GuildID, "subscription": roleSubOther, "integration": roleIntegr, "bot": roleBot,
		"uncached": roleLost + 1,
	} {
		if _, refusal := set(roleSub, r); refusal.Msg.ID != msgRolesRefused().ID {
			t.Errorf("%s added: %+v", name, refusal)
		}
	}
	if _, refusal := set(rolePlain, rolePlain); refusal.Msg.ID != msgRolesRefused().ID {
		t.Errorf("repeat: %+v", refusal)
	}
	updates := e.count(discordtest.MethodUpdateEmoji)
	if same, refusal := set(roleBooster, rolePlain, roleLost, roleSub); refusal.Kind != 0 || !same.Unchanged || e.count(discordtest.MethodUpdateEmoji) != updates {
		t.Errorf("same set: %+v %+v", same, refusal)
	}
	out, ref = set()
	if ref.Kind != 0 || len(out.Emoji.Roles) != 0 {
		t.Fatalf("cleared: %+v %+v", out, ref)
	}
	writes := e.rest.EmojiWrites()
	if u := writes[len(writes)-1].Update; u == nil || u.Roles == nil || len(*u.Roles) != 0 || u.Name != nil {
		t.Errorf("clear sent %+v", u)
	}
	posts := e.posts.all()
	if len(posts) != 2 || !strings.Contains(posts[0].post.Content, fmt.Sprintf("<@&%d>, <@&%d>", roleSub, roleLost)) ||
		posts[1].post.Content != fmt.Sprintf("Emoji roles: <:premium:%d> · everyone · by <@%d>", emojiA, actorID) {
		t.Errorf("posts %+v", posts)
	}
}

// TestManageDelete: a delete removes the emoji, logs and drops it from the cache; a 10014 is
// done with no log line; a rename's 10014 is Emoji not found and drops it from the cache.
func TestManageDelete(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.server()
	out, ref := e.change(t.Context(), Change{Kind: ChangeDelete, ID: emojiA})
	if ref.Kind != 0 || out.Emoji.Name != "blob" || len(e.rest.Emojis(discordtest.GuildID)) != 1 {
		t.Fatalf("delete %+v %+v", out, ref)
	}
	if list, _, _ := e.m.cachedList(); slices.ContainsFunc(list, func(x discord.Emoji) bool { return x.ID == emojiA }) {
		t.Errorf("cache %+v", list)
	}
	if p := e.posts.all(); len(p) != 1 || p[0].post.Content != fmt.Sprintf("Emoji deleted: blob (%d) · by <@%d>", emojiA, actorID) {
		t.Errorf("posts %+v", p)
	}
	if _, refusal := e.change(t.Context(), Change{Kind: ChangeDelete, ID: emojiA}); refusal.Kind != NotFound {
		t.Errorf("gone from the list: %+v", refusal)
	}
	// Gone between the list (a fresh cache) and the delete.
	e.rest.FailWhere(discordtest.MethodDeleteEmoji, discordtest.RESTError(http.StatusNotFound, rest.JSONErrorCodeUnknownEmoji), nil)
	e.rest.FailWhere(discordtest.MethodUpdateEmoji, discordtest.RESTError(http.StatusNotFound, rest.JSONErrorCodeUnknownEmoji), nil)
	if _, refusal := e.change(t.Context(), Change{Kind: ChangeRename, ID: emojiB, Name: "gone"}); refusal.Kind != NotFound || refusal.Msg.ID != msgEmojiNotFound().ID {
		t.Errorf("rename 10014: %+v", refusal)
	}
	if list, _, _ := e.m.cachedList(); len(list) != 0 {
		t.Errorf("cache after the rename's 10014 %+v", list)
	}
	e.m.setList(e.rest.Emojis(discordtest.GuildID), e.m.writeGen())
	out, ref = e.change(t.Context(), Change{Kind: ChangeDelete, ID: emojiB})
	if ref.Kind != 0 || !out.Gone || len(e.posts.all()) != 1 {
		t.Errorf("delete 10014: %+v %+v, posts %+v", out, ref, e.posts.all())
	}
	if list, _, _ := e.m.cachedList(); len(list) != 0 {
		t.Errorf("cache %+v", list)
	}
}

// TestManageCodes: Discord's refusals as the core answers them.
func TestManageCodes(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		kind ChangeKind
		code rest.JSONErrorCode
		want core.MsgID
	}{
		{ChangeRename, rest.JSONErrorCodeLackPermissionsToPerformAction, msgMissingManage().ID},
		{ChangeDelete, rest.JSONErrorCodeMissingAccess, msgMissingManage().ID},
		{ChangeRename, rest.JSONErrorCodeInvalidFormBody, msgNameInvalid().ID},
		{ChangeRoles, rest.JSONErrorCodeInvalidFormBody, msgRolesRefused().ID},
		{ChangeDelete, 50006, msgNotChanged().ID},
	} {
		e := newEnv(t)
		e.server()
		e.cachedRoles()
		e.rest.Fail(discordtest.MethodUpdateEmoji, discordtest.RESTError(http.StatusBadRequest, tt.code))
		e.rest.Fail(discordtest.MethodDeleteEmoji, discordtest.RESTError(http.StatusBadRequest, tt.code))
		if _, ref := e.change(t.Context(), Change{Kind: tt.kind, ID: emojiA, Name: "other", Roles: []snowflake.ID{rolePlain}}); ref.Msg.ID != tt.want {
			t.Errorf("%s %d: %+v, want %s", tt.kind, tt.code, ref, tt.want)
		}
	}
}

// TestManageMissingPermission: a bot without Manage Expressions by the cache is refused before
// any call, its own creations too, Create Expressions or not.
func TestManageMissingPermission(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.rest.SetEmojis(discordtest.GuildID, []discord.Emoji{{ID: emojiA, Name: "mine", Creator: &discord.User{ID: discordtest.SelfID}}})
	e.caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: discordtest.GuildID, OwnerID: otherBot}})
	e.caches.AddRole(discord.Role{
		ID: discordtest.GuildID, GuildID: discordtest.GuildID,
		Permissions: discord.PermissionSendMessages | discord.PermissionCreateGuildExpressions,
	})
	e.caches.AddMember(discord.Member{User: discord.User{ID: discordtest.SelfID}, GuildID: discordtest.GuildID})
	for _, c := range []Change{{Kind: ChangeRename, ID: emojiA, Name: "other"}, {Kind: ChangeDelete, ID: emojiA}, {Kind: ChangeRoles, ID: emojiA}} {
		if _, ref := e.change(t.Context(), c); ref.Msg.ID != msgMissingManage().ID {
			t.Errorf("%s: %+v", c.Kind, ref)
		}
	}
	if got := e.methods(); len(got) != 0 {
		t.Errorf("calls %v", got)
	}
}

// TestManageManaged: an integration's emoji is refused before any write.
func TestManageManaged(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.rest.SetEmojis(discordtest.GuildID, []discord.Emoji{{ID: emojiA, Name: "sub", Managed: true}})
	if _, ref := e.change(t.Context(), Change{Kind: ChangeDelete, ID: emojiA}); ref.Msg.ID != msgManaged().ID {
		t.Errorf("%+v", ref)
	}
	if got := e.methods(); !slices.Equal(got, []string{discordtest.MethodGetEmojis}) {
		t.Errorf("calls %v", got)
	}
}

// TestManageBackoff: a 429 on the list or on the write sets the one writes' backoff at once,
// with no second request, and refuses the next add and edit before any call.
func TestManageBackoff(t *testing.T) {
	t.Parallel()
	for _, method := range []string{discordtest.MethodGetEmojis, discordtest.MethodUpdateEmoji} {
		t.Run(method, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t)
				e.server()
				e.rest.Fail(method, tooMany("9", ""))
				start := time.Now()
				_, ref := e.change(t.Context(), Change{Kind: ChangeRename, ID: emojiA, Name: "slow"})
				if ref.Kind != Paused || !ref.Until.Equal(start.Add(9*time.Second)) || time.Since(start) != 0 {
					t.Fatalf("refusal %+v", ref)
				}
				if e.count(method) != 1 {
					t.Errorf("calls %v", e.methods())
				}
				calls := len(e.methods())
				if _, ref := e.change(t.Context(), Change{Kind: ChangeDelete, ID: emojiB}); ref.Kind != Paused {
					t.Errorf("next edit %+v", ref)
				}
				e.http.serve(rendition(emojiB, false, 128), served{body: pngImage(100)})
				if _, ref := e.add(t.Context(), discordInput(emojiB, false, "copy"), ""); ref.Kind != Paused {
					t.Errorf("next add %+v", ref)
				}
				if len(e.methods()) != calls || len(e.http.urls()) != 0 {
					t.Errorf("calls after the pause %v, downloads %v", e.methods(), e.http.urls())
				}
			})
		})
	}
}

// landOnWrite is the REST fake with an ambiguous edit and delete: applied first when land, then
// the caller's context cancelled, then err.
type landOnWrite struct {
	*discordtest.Rest
	land   bool
	cancel context.CancelFunc
	err    error
}

func (l *landOnWrite) UpdateEmoji(guildID, id snowflake.ID, eu discord.EmojiUpdate, opts ...rest.RequestOpt) (*discord.Emoji, error) {
	if l.land {
		if _, err := l.Rest.UpdateEmoji(guildID, id, eu, opts...); err != nil {
			return nil, err
		}
	}
	l.cancel()
	return nil, l.err
}

func (l *landOnWrite) DeleteEmoji(guildID, id snowflake.ID, opts ...rest.RequestOpt) error {
	if l.land {
		if err := l.Rest.DeleteEmoji(guildID, id, opts...); err != nil {
			return err
		}
	}
	l.cancel()
	return l.err
}

// TestManageAmbiguous: a write that may have landed is settled by the detached re-list, also
// after the caller's context is gone: done when the emoji shows the change, else Not changed.
func TestManageAmbiguous(t *testing.T) {
	t.Parallel()
	for _, kind := range []ChangeKind{ChangeRename, ChangeRoles, ChangeDelete} {
		for _, land := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s landed %v", kind, land), func(t *testing.T) {
				t.Parallel()
				var lw *landOnWrite
				e := newEnv(t, envOpts{rest: func(r *discordtest.Rest) emojiREST {
					lw = &landOnWrite{Rest: r, land: land, err: discordtest.RESTError(http.StatusBadGateway, 0)}
					return lw
				}})
				e.server()
				e.cachedRoles()
				ctx, cancel := context.WithCancel(t.Context())
				lw.cancel = cancel
				_, ref := e.change(ctx, Change{Kind: kind, ID: emojiA, Name: "maybe", Roles: []snowflake.ID{rolePlain}})
				if land != (ref.Kind == 0) || !land && ref.Msg.ID != msgNotChanged().ID {
					t.Fatalf("refusal %+v, want done %v", ref, land)
				}
				calls := e.rest.Calls()
				last := calls[len(calls)-1]
				if last.Method != discordtest.MethodGetEmojis || last.CtxDone || !last.HasDeadline || e.count(discordtest.MethodGetEmojis) != 2 {
					t.Errorf("calls %+v, want a re-list on a live context", calls)
				}
				if got := len(e.posts.all()); got != map[bool]int{true: 1, false: 0}[land] {
					t.Errorf("%d posts", got)
				}
			})
		}
	}
}

// TestManageSlot: one management operation at a time (Busy. for a second), and it takes no add
// slot.
func TestManageSlot(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.server()
	s, ref := e.m.BeginManage()
	if ref.Kind != 0 {
		t.Fatal(ref)
	}
	if _, ref := e.change(t.Context(), Change{Kind: ChangeDelete, ID: emojiA}); ref.Kind != Busy || ref.Msg.ID != msgBusy().ID {
		t.Errorf("second %+v", ref)
	}
	e.http.serve(rendition(emojiB+5, false, 128), served{body: pngImage(100)})
	if _, ref := e.add(t.Context(), discordInput(emojiB+5, false, "added"), ""); ref.Kind != 0 {
		t.Errorf("add while managing %+v", ref)
	}
	s.End()
	if _, ref := e.change(t.Context(), Change{Kind: ChangeDelete, ID: emojiA}); ref.Kind != 0 {
		t.Errorf("after %+v", ref)
	}
}

// TestDeleteBatch: 25 deletes from a fresh cache are 25 DELETEs and no list; a 429 stops the
// batch, the rest Not deleted.
func TestDeleteBatch(t *testing.T) {
	t.Parallel()
	list := emojis("e", MaxDelete, false, emojiA)
	ids := make([]snowflake.ID, len(list))
	for i, em := range list {
		ids[i] = em.ID
	}
	t.Run("fresh cache", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		e.rest.SetEmojis(discordtest.GuildID, list)
		if _, ref := e.m.list(t.Context()); ref.Kind != 0 {
			t.Fatal(ref)
		}
		s, _ := e.m.BeginManage()
		outs := s.deleteAll(t.Context(), actor(), ids)
		s.End()
		for _, o := range outs {
			if !o.done {
				t.Errorf("%+v", o)
			}
		}
		if e.count(discordtest.MethodDeleteEmoji) != MaxDelete || e.count(discordtest.MethodGetEmojis) != 1 || len(e.posts.all()) != MaxDelete {
			t.Errorf("calls %v, posts %d", e.methods(), len(e.posts.all()))
		}
	})
	t.Run("429", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		e.rest.SetEmojis(discordtest.GuildID, list)
		deletes := 0 // the fake matches under its lock, one call at a time
		e.rest.FailWhere(discordtest.MethodDeleteEmoji, tooMany("30", ""), func(discordtest.Call) bool {
			deletes++
			return deletes == 5
		})
		s, _ := e.m.BeginManage()
		outs := s.deleteAll(t.Context(), actor(), ids)
		s.End()
		for i, o := range outs {
			switch {
			case i < 4 && !o.done, i == 4 && o.msg.ID != msgRateLimited().ID, i > 4 && o.msg.ID != msgNotDeleted().ID:
				t.Errorf("%d: %+v", i, o)
			}
		}
		if e.count(discordtest.MethodDeleteEmoji) != 5 {
			t.Errorf("calls %v", e.methods())
		}
	})
}

// TestDeleteBatchDeadline: with the lock held by others, a batch on a 90 s deadline answers
// before it: an item waits at most what is left minus the hold and the margin, and once no room
// is left the rest answer Out of time. without waiting.
func TestDeleteBatchDeadline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.rest.SetEmojis(discordtest.GuildID, emojis("e", 5, false, emojiA))
		if !e.m.lock.TryAcquire(1) {
			t.Fatal("lock")
		}
		defer e.m.lock.Release(1)
		start := time.Now()
		ctx, cancel := context.WithTimeout(t.Context(), addRouteTimeout)
		defer cancel()
		s, _ := e.m.BeginManage()
		outs := s.deleteAll(ctx, actor(), []snowflake.ID{emojiA, emojiA + 1, emojiA + 2, emojiA + 3})
		s.End()
		took := time.Since(start)
		// 90 s: the first waits the full 40 s (Busy.), the second the 25 s left past the hold and
		// the margin (Out of time.), the rest none.
		if took != lockWait+addRouteTimeout-lockWait-holdWorst-waitMargin {
			t.Errorf("took %v", took)
		}
		want := []core.MsgID{msgBusy().ID, msgOutOfTime().ID, msgOutOfTime().ID, msgOutOfTime().ID}
		for i, o := range outs {
			if o.done || o.msg.ID != want[i] {
				t.Errorf("%d: %+v, want %s", i, o, want[i])
			}
		}
		if len(e.methods()) != 0 {
			t.Errorf("calls %v", e.methods())
		}
	})
}

// TestManageRoutes: the edit's one-of rule, the delete's ID rules, the answers and the audit
// summaries.
func TestManageRoutes(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.server()
	patch := func(id snowflake.ID, body string) (int, string, string) {
		r := e.request(http.MethodPatch, "/emoji/"+id.String(), body)
		r.SetPathValue("id", id.String())
		return e.serveAudited(http.MethodPatch, PathEmojiID, r)
	}
	for _, body := range []string{
		`{}`, `{"name":"a1","baseName":"blob","roles":[],"baseRoles":[]}`, `{"name":"a1","baseName":"blob","x":1}`,
		`{"roles":null,"baseRoles":[]}`, `{"name":"a1"}`, `{"roles":[]}`, `{"name":"a1","baseRoles":[]}`,
	} {
		if code, _, _ := patch(emojiA, body); code != http.StatusBadRequest {
			t.Errorf("%s: %d", body, code)
		}
	}
	if code, body, summary := patch(emojiA, `{"name":"renamed","baseName":"blob"}`); code != http.StatusOK || !strings.Contains(body, `"name":"renamed"`) ||
		summary != "emoji renamed: rename (blob)" {
		t.Errorf("rename %d %s %q", code, body, summary)
	}
	if code, body, summary := patch(emojiA, `{"name":"renamed","baseName":"blob"}`); code != http.StatusOK || !strings.Contains(body, `"roles":[]`) || summary != "" {
		t.Errorf("unchanged %d %s %q", code, body, summary)
	}
	if code, _, _ := patch(emojiA, `{"name":"party","baseName":"renamed"}`); code != http.StatusConflict {
		t.Errorf("taken %d", code)
	}
	if code, _, _ := patch(emojiA+77, `{"name":"nobody","baseName":"blob"}`); code != http.StatusNotFound {
		t.Errorf("unknown %d", code)
	}
	for id, want := range map[snowflake.ID]int{math.MaxInt64: http.StatusNotFound, math.MaxInt64 + 1: http.StatusBadRequest} {
		if code, _, _ := patch(id, `{"name":"nobody","baseName":"blob"}`); code != want {
			t.Errorf("ID %d: %d, want %d", id, code, want)
		}
	}
	del := func(body string) (int, string, string) {
		return e.serveAudited(http.MethodPost, PathDelete, e.request(http.MethodPost, PathDelete, body))
	}
	many := make([]string, MaxDelete+1)
	for i := range many {
		many[i] = fmt.Sprintf("%q", (emojiA + snowflake.ID(100+i)).String())
	}
	for _, body := range []string{`{"ids":[]}`, fmt.Sprintf(`{"ids":["%d","%d"]}`, emojiA, emojiA), `{"ids":[` + strings.Join(many, ",") + `]}`} {
		if code, _, _ := del(body); code != http.StatusBadRequest {
			t.Errorf("%.40s: %d", body, code)
		}
	}
	code, body, summary := del(fmt.Sprintf(`{"ids":["%d","%d","%d"]}`, emojiA, emojiA+77, emojiB))
	want := fmt.Sprintf(`{"results":[{"id":"%d","done":true,"msg":"Deleted renamed."},{"id":"%d","done":false,"msg":"Emoji not found."},{"id":"%d","done":true,"msg":"Deleted Party."}]}`,
		emojiA, emojiA+77, emojiB)
	if code != http.StatusOK || strings.TrimSpace(body) != want || summary != "emoji delete: renamed, Party (2 of 3)" {
		t.Errorf("delete %d %s %q", code, body, summary)
	}
	if _, _, summary := del(fmt.Sprintf(`{"ids":["%d"]}`, emojiA)); summary != "" {
		t.Errorf("nothing deleted: summary %q", summary)
	}
	s, _ := e.m.BeginManage()
	if code, body, _ := del(fmt.Sprintf(`{"ids":["%d"]}`, emojiA)); code != http.StatusServiceUnavailable || !strings.Contains(body, `"busy"`) {
		t.Errorf("busy %d %s", code, body)
	}
	if code, body, _ := patch(emojiA, `{"roles":[],"baseRoles":[]}`); code != http.StatusServiceUnavailable || !strings.Contains(body, `"busy"`) {
		t.Errorf("busy edit %d %s", code, body)
	}
	s.End()
	e.m.backoffFrom(t.Context(), tooMany("60", ""))
	if code, body, _ := patch(emojiB, `{"name":"later","baseName":"Party"}`); code != http.StatusServiceUnavailable || !strings.Contains(body, `"paused"`) ||
		!strings.Contains(body, `"pausedUntil"`) {
		t.Errorf("paused %d %s", code, body)
	}
}

// serverIn is i18ntest.Fixed with another language for the server than for the viewer.
type serverIn struct {
	i18ntest.Fixed
	server *i18n.Printer
}

func (l serverIn) ForServer() *i18n.Printer { return l.server }

// TestAuditLanguage: the audit summaries of an add, a rename and a roles change are in the server's
// language, whatever the viewer's; in English they name the source and the old name.
func TestAuditLanguage(t *testing.T) {
	t.Parallel()
	german := i18ntest.Translated(t, "de", map[string]string{
		"emoji.audit_add": "Emoji {name}: neu ({source})", "emoji.audit_rename": "Emoji {name}: umbenannt ({old})",
		"emoji.audit_roles": "Emoji {name}: Rollen", "emoji.source_bttv": "BTTV-Emote",
	}).Printer(language.German)
	english := i18ntest.Catalog(t).Printer()
	for _, tt := range []struct {
		name   string
		server *i18n.Printer
		want   []string
	}{
		{"English", english, []string{"emoji feels: add (BTTV)", "emoji renamed: rename (blob)", "emoji renamed: roles"}},
		{"German", german, []string{"Emoji feels: neu (BTTV-Emote)", "Emoji renamed: umbenannt (blob)", "Emoji renamed: Rollen"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.server()
			e.cachedRoles()
			e.m.locales = serverIn{i18ntest.Fixed{Printer: english}, tt.server}
			e.http.serve(bttvFileURL("3x.webp"), served{body: webpImage(true, 500)})
			got := make([]string, 0, len(tt.want))
			for _, c := range []struct{ method, route, path, body string }{
				{http.MethodPost, PathEmoji, PathEmoji, fmt.Sprintf(`{"source":%q,"ref":%q,"name":"feels"}`, SourceBTTV, bttvA)},
				{http.MethodPatch, PathEmojiID, "/emoji/" + emojiA.String(), `{"name":"renamed","baseName":"blob"}`},
				{http.MethodPatch, PathEmojiID, "/emoji/" + emojiA.String(), fmt.Sprintf(`{"roles":["%d"],"baseRoles":[]}`, rolePlain)},
			} {
				r := e.request(c.method, c.path, c.body)
				r.SetPathValue("id", emojiA.String())
				code, body, summary := e.serveAudited(c.method, c.route, r)
				if code != http.StatusOK && code != http.StatusCreated {
					t.Errorf("%s: %d %s", c.body, code, body)
				}
				got = append(got, summary)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("summaries %q, want %q", got, tt.want)
			}
		})
	}
}

// TestManageStaleBase: an emoji someone else changed refuses an edit made on what it was, whatever
// the slot cache still says; the value it already has is no conflict.
func TestManageStaleBase(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.server()
	patch := func(body string) (int, string) {
		r := e.request(http.MethodPatch, "/emoji/"+emojiA.String(), body)
		r.SetPathValue("id", emojiA.String())
		code, out, _ := e.serveAudited(http.MethodPatch, PathEmojiID, r)
		return code, out
	}
	if code, body := patch(`{"name":"mine","baseName":"blob"}`); code != http.StatusOK {
		t.Fatalf("rename %d %s", code, body)
	}
	// Someone changes it on Discord, unseen by the bot's cache.
	e.rest.SetEmojis(discordtest.GuildID, []discord.Emoji{
		{ID: emojiA, Name: "theirs", Available: true, Roles: []snowflake.ID{rolePlain}},
	})
	writes := e.count("UpdateEmoji")
	for _, body := range []string{`{"name":"again","baseName":"mine"}`, fmt.Sprintf(`{"roles":["%d"],"baseRoles":[]}`, roleBooster)} {
		if code, out := patch(body); code != http.StatusConflict || !strings.Contains(out, `"code":"conflict"`) {
			t.Errorf("%s: %d %s", body, code, out)
		}
	}
	for _, body := range []string{`{"name":"theirs","baseName":"mine"}`, fmt.Sprintf(`{"roles":["%d"],"baseRoles":[]}`, rolePlain)} {
		if code, out := patch(body); code != http.StatusOK || !strings.Contains(out, `"name":"theirs"`) {
			t.Errorf("already so %s: %d %s", body, code, out)
		}
	}
	if n := e.count("UpdateEmoji"); n != writes {
		t.Errorf("%d writes after the conflicts", n-writes)
	}
	if code, out := patch(`{"name":"again","baseName":"theirs"}`); code != http.StatusOK {
		t.Errorf("from the new base %d %s", code, out)
	}
}

// TestRolesRoute: the roles an edit may add and the fixed ones, highest first, @everyone in
// neither.
func TestRolesRoute(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.cachedRoles()
	got := decode[Roles](t, e.get("/emoji/roles", CapManage), http.StatusOK)
	names := func(rs []pickers.Role) string {
		out := make([]string, len(rs))
		for i, r := range rs {
			out[i] = r.Name
		}
		return strings.Join(out, ",")
	}
	if names(got.Roles) != "Server Booster,plain" || names(got.Fixed) != "a bot,twitch,sub2,sub" {
		t.Errorf("roles %s, fixed %s", names(got.Roles), names(got.Fixed))
	}
}

// TestGetEmojiManage: the list carries each emoji's roles and whether the viewer may manage.
func TestGetEmojiManage(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.rest.SetEmojis(discordtest.GuildID, []discord.Emoji{{ID: emojiA, Name: "vip", Roles: []snowflake.ID{rolePlain}}})
	got := decode[List](t, e.get("/emoji", CapManage), http.StatusOK)
	if !got.CanManage || got.CanAdd || len(got.Emoji) != 1 || !slices.Equal(got.Emoji[0].Roles, []snowflake.ID{rolePlain}) {
		t.Errorf("list %+v", got)
	}
	if got := decode[List](t, e.get("/emoji"), http.StatusOK); got.CanManage {
		t.Errorf("list %+v", got)
	}
}

// TestEmojiChoices: prefix matches, then substring ones, each by name; managed emoji left out.
func TestEmojiChoices(t *testing.T) {
	t.Parallel()
	list := []discord.Emoji{
		{ID: 1, Name: "catJam"},
		{ID: 2, Name: "blobcat"},
		{ID: 3, Name: "Cat"},
		{ID: 4, Name: "dog"},
		{ID: 5, Name: "catsub", Managed: true},
		{ID: 6, Name: "acat"},
	}
	choices := emojiChoices(list, " CAT")
	got := make([]string, len(choices))
	for i := range choices {
		got[i] = choices[i].Name
	}
	if strings.Join(got, ",") != "Cat,catJam,acat,blobcat" {
		t.Errorf("choices %v", got)
	}
	if n := len(emojiChoices(emojis("e", 40, false, emojiA), "")); n != maxChoices {
		t.Errorf("%d choices", n)
	}
}

// request is a request to the section's path with a JSON body, as a holder of emoji.manage.
func (e *env) request(method, path, body string) *http.Request {
	r, err := http.NewRequestWithContext(e.t.Context(), method, "/api/m/emoji"+path, strings.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}
	r.Header.Set("Content-Type", "application/json")
	return r.WithContext(webapi.WithViewer(r.Context(), webapi.Viewer{UserID: actorID, Name: "someone", Caps: []core.CapID{CapManage}}))
}

// serveAudited serves r on the section's route method path with an audit slot, and returns the
// status, the body and the audit summary.
func (e *env) serveAudited(method, path string, r *http.Request) (int, string, string) {
	e.t.Helper()
	ep := e.endpoint(method, path)
	ctx, summary := webapi.WithAuditSlot(r.Context())
	rec := httptest.NewRecorder()
	if err := ep.Serve(rec, r.WithContext(ctx)); err != nil {
		we, ok := errors.AsType[*webapi.Error](err)
		if !ok {
			e.t.Fatalf("%s %s: %v", method, path, err)
		}
		webapi.WriteError(rec, i18ntest.Catalog(e.t).Printer(), we, "")
	}
	return rec.Code, rec.Body.String(), summary()
}

// slowList is the REST fake whose next list read is overtaken: during runs after the list is
// read, before it returns.
type slowList struct {
	*discordtest.Rest
	during func()
}

func (s *slowList) GetEmojis(guildID snowflake.ID, opts ...rest.RequestOpt) ([]discord.Emoji, error) {
	list, err := s.Rest.GetEmojis(guildID, opts...)
	if f := s.during; f != nil {
		s.during = nil
		f()
	}
	return list, err
}

// TestStaleListKept: a list read outside the lock that a write overtakes doesn't replace the
// slot cache with the list from before the write.
func TestStaleListKept(t *testing.T) {
	t.Parallel()
	var sl *slowList
	e := newEnv(t, envOpts{rest: func(r *discordtest.Rest) emojiREST {
		sl = &slowList{Rest: r}
		return sl
	}})
	e.server()
	if _, ref := e.m.list(t.Context()); ref.Kind != 0 {
		t.Fatal(ref)
	}
	sl.during = func() {
		if _, ref := e.change(t.Context(), Change{Kind: ChangeRename, ID: emojiA, Name: "renamed"}); ref.Kind != 0 {
			t.Errorf("rename %+v", ref)
		}
	}
	list, ref := e.m.list(t.Context())
	if ref.Kind != 0 || list[0].Name != "blob" {
		t.Fatalf("read %+v %+v", list, ref)
	}
	cached, _, _ := e.m.cachedList()
	if i := slices.IndexFunc(cached, func(x discord.Emoji) bool { return x.ID == emojiA }); i < 0 || cached[i].Name != "renamed" {
		t.Errorf("cache %+v", cached)
	}
	// The next read, with no write during it, is stored.
	if _, ref := e.m.list(t.Context()); ref.Kind != 0 {
		t.Fatal(ref)
	}
	if cached, at, _ := e.m.cachedList(); len(cached) != 2 || at.IsZero() {
		t.Errorf("cache %+v", cached)
	}
}

// bucketRest is the REST fake with Discord's DELETE bucket (10 per 20 s) and disgo's limiter in
// front of it: with the bucket spent, a call waits for its reset when the call's deadline
// allows, else is not sent.
type bucketRest struct {
	*discordtest.Rest
	remaining int
	reset     time.Time
}

const bucketLimit, bucketPer = 10, 20 * time.Second

func (b *bucketRest) DeleteEmoji(guildID, id snowflake.ID, opts ...rest.RequestOpt) error {
	now := time.Now()
	if b.remaining == 0 && b.reset.After(now) {
		if deadline, ok := discordtest.RequestCtx(opts).Deadline(); ok && b.reset.After(deadline) {
			return fmt.Errorf("%w: %w", restlimit.ErrNotSent, context.DeadlineExceeded)
		}
		time.Sleep(b.reset.Sub(now))
		now = time.Now()
	}
	if !b.reset.After(now) {
		b.remaining, b.reset = bucketLimit, now.Add(bucketPer)
	}
	b.remaining--
	return b.Rest.DeleteEmoji(guildID, id, opts...)
}

// TestDeleteBatchBucket: a batch of 25 deletes waits out the DELETE bucket's resets (10 per
// 20 s) and finishes inside the dashboard's 90 s; with too little time left the rest answer Out
// of time., and neither pauses the writes.
func TestDeleteBatchBucket(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name     string
		deadline time.Duration
		done     int
	}{
		{"25 in 90 s", addRouteTimeout, 25},
		{"cut at 27 s", 27 * time.Second, 10},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t, envOpts{rest: func(r *discordtest.Rest) emojiREST { return &bucketRest{Rest: r} }})
				list := emojis("e", MaxDelete, false, emojiA)
				e.rest.SetEmojis(discordtest.GuildID, list)
				ids := make([]snowflake.ID, len(list))
				for i, x := range list {
					ids[i] = x.ID
				}
				start := time.Now()
				ctx, cancel := context.WithTimeout(t.Context(), tt.deadline)
				defer cancel()
				s, _ := e.m.BeginManage()
				outs := s.deleteAll(ctx, actor(), ids)
				s.End()
				took := time.Since(start)
				for i, o := range outs {
					if o.done != (i < tt.done) || !o.done && o.msg.ID != msgOutOfTime().ID {
						t.Errorf("%d: %+v", i, o)
					}
				}
				if took >= tt.deadline || !e.m.pausedUntil().IsZero() {
					t.Errorf("took %v, paused until %v", took, e.m.pausedUntil())
				}
				if tt.done == MaxDelete && took != 2*bucketPer {
					t.Errorf("took %v, want two resets", took)
				}
			})
		})
	}
}
