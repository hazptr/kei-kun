package levels

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/shadowlog"
)

// The roles of the role tests: the bot's at position 10; rewards below it, one above, one managed
// and one deleted (never cached).
const (
	botRole  = snowflake.ID(1215000000000000300)
	rLow     = snowflake.ID(1215000000000000301) // level 5, position 1
	rLow2    = snowflake.ID(1215000000000000302) // level 5, position 2
	rMid     = snowflake.ID(1215000000000000303) // level 10, position 3
	rTop     = snowflake.ID(1215000000000000304) // level 20, position 4
	rHigh    = snowflake.ID(1215000000000000305) // above the bot, position 20
	rManaged = snowflake.ID(1215000000000000306) // managed, position 5
	rGone    = snowflake.ID(1215000000000000307) // deleted: not cached
	owner    = snowflake.ID(1215000000000000400)
)

func discordErr(status int, code rest.JSONErrorCode) *rest.Error {
	return &rest.Error{Response: &http.Response{StatusCode: status, Status: http.StatusText(status)}, Code: code}
}

// TestPlan: what a sync changes, in both modes: a level-up from each level, two roles on one
// level, a role removed by hand not re-added by a level-up and re-added by a full sync, a level
// gone down; a reward the bot can't give neither added, removed nor counted, so replace keeps the
// highest tier it can give.
func TestPlan(t *testing.T) {
	t.Parallel()
	rewards := []reward{{rLow, 5}, {rLow2, 5}, {rMid, 10}, {rTop, 20}}
	up := func(from int) *syncRow { return &syncRow{from: from} }
	full := &syncRow{full: true}
	ids := func(ids ...snowflake.ID) []snowflake.ID { return ids }
	tests := []struct {
		name        string
		mode        RewardMode
		r           *syncRow
		level       int
		held        []snowflake.ID
		add, remove []snowflake.ID
		cant        []snowflake.ID // rewards the bot can't give
	}{
		{"stack: up 0 to 4", RewardStack, up(0), 4, nil, nil, nil, nil},
		{"stack: up 0 to 5, two roles", RewardStack, up(0), 5, nil, ids(rLow, rLow2), nil, nil},
		{"stack: up 4 to 12", RewardStack, up(4), 12, nil, ids(rLow, rLow2, rMid), nil, nil},
		{"stack: up 5 to 12, level 5's taken by hand", RewardStack, up(5), 12, nil, ids(rMid), nil, nil},
		{"stack: up 9 to 10, held", RewardStack, up(9), 10, ids(rLow, rLow2), ids(rMid), nil, nil},
		{"stack: up 10 to 12", RewardStack, up(10), 12, ids(rLow), nil, nil, nil},
		{"stack: up 19 to 25", RewardStack, up(19), 25, ids(rLow, rLow2, rMid), ids(rTop), nil, nil},
		{"stack: up never removes", RewardStack, up(9), 10, ids(rTop), ids(rMid), nil, nil},
		{"stack: full re-adds what was taken", RewardStack, full, 12, ids(rLow2), ids(rLow, rMid), nil, nil},
		{"stack: full, level down", RewardStack, full, 12, ids(rLow, rLow2, rMid, rTop), nil, ids(rTop), nil},
		{"stack: full below every reward", RewardStack, full, 3, ids(rLow, rMid), nil, ids(rLow, rMid), nil},
		{"stack: full, right already", RewardStack, full, 7, ids(rLow, rLow2, plain), nil, nil, nil},
		{"replace: up 0 to 5, two roles", RewardReplace, up(0), 5, nil, ids(rLow, rLow2), nil, nil},
		{"replace: up 4 to 12", RewardReplace, up(4), 12, nil, ids(rMid), nil, nil},
		{"replace: up 5 to 12", RewardReplace, up(5), 12, ids(rLow, rLow2), ids(rMid), ids(rLow, rLow2), nil},
		{"replace: up 9 to 12, one taken by hand", RewardReplace, up(9), 12, ids(rLow), ids(rMid), ids(rLow), nil},
		{"replace: up 19 to 25", RewardReplace, up(19), 25, ids(rMid), ids(rTop), ids(rMid), nil},
		{"replace: up 10 to 12, top taken by hand", RewardReplace, up(10), 12, nil, nil, nil, nil},
		{"replace: full re-adds the top", RewardReplace, full, 12, nil, ids(rMid), nil, nil},
		{"replace: full", RewardReplace, full, 12, ids(rLow, rTop), ids(rMid), ids(rLow, rTop), nil},
		{"replace: full at level 7", RewardReplace, full, 7, nil, ids(rLow, rLow2), nil, nil},
		{"replace: full, level down", RewardReplace, full, 2, ids(rLow), nil, ids(rLow), nil},
		{"replace: up 15 to 25, level 20's can't be given", RewardReplace, up(15), 25, ids(rMid), nil, nil, ids(rTop)},
		{"replace: up 9 to 25, level 20's can't be given", RewardReplace, up(9), 25, ids(rLow, rLow2), ids(rMid), ids(rLow, rLow2), ids(rTop)},
		{"replace: full at 25, level 20's can't be given", RewardReplace, full, 25, ids(rMid), nil, nil, ids(rTop)},
		{"replace: full at 25, level 20's held, can't be taken", RewardReplace, full, 25, ids(rLow, rTop), ids(rMid), ids(rLow), ids(rTop)},
		{"replace: full at 12, level 10's can't be given", RewardReplace, full, 12, ids(rLow), ids(rLow2), nil, ids(rMid)},
		{"replace: up 9 to 12, none above 5 can be given", RewardReplace, up(9), 12, ids(rLow, rLow2), nil, nil, ids(rMid, rTop)},
		{"stack: full, a held role that can't be taken stays", RewardStack, full, 3, ids(rMid), nil, nil, ids(rMid)},
		{"stack: up 4 to 12, level 5's one can't be given", RewardStack, up(4), 12, nil, ids(rLow2, rMid), nil, ids(rLow)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			held := map[snowflake.ID]bool{}
			for _, id := range tt.held {
				held[id] = true
			}
			givable := func(id snowflake.ID) bool { return !slices.Contains(tt.cant, id) }
			add, remove := plan(rewards, givable, tt.mode, tt.r, tt.level, held)
			if !slices.Equal(add, tt.add) || !slices.Equal(remove, tt.remove) {
				t.Errorf("plan = add %v, remove %v; want add %v, remove %v", add, remove, tt.add, tt.remove)
			}
		})
	}
}

// TestBackOffDelay: a minute, doubling, at most an hour.
func TestBackOffDelay(t *testing.T) {
	t.Parallel()
	for attempts, want := range []time.Duration{
		time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 16 * time.Minute, 32 * time.Minute, time.Hour, time.Hour,
	} {
		if got := backOffDelay(attempts); got != want {
			t.Errorf("backOffDelay(%d) = %v, want %v", attempts, got, want)
		}
	}
	if got := backOffDelay(1000); got != time.Hour {
		t.Errorf("backOffDelay(1000) = %v, want an hour", got)
	}
}

// roleSettings are enabled() giving reward roles, rewards stacking.
func roleSettings() Settings {
	s := enabled()
	s.RewardRoles = true
	return s
}

// newRoleHarness is a harness with cacheRoles, inside a synctest bubble; the role queue's workers
// run until the test ends.
func newRoleHarness(t *testing.T, s Settings) *harness {
	t.Helper()
	return newRoleHarnessIn(t, s, i18ntest.Catalog(t).Printer())
}

// newRoleHarnessIn is newRoleHarness with the server's printer p.
func newRoleHarnessIn(t *testing.T, s Settings, p *i18n.Printer) *harness {
	t.Helper()
	h := newHarnessIn(t, s, time.Now, maxHeld, p)
	cacheRoles(h)
	ctx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))
	go func() { _ = h.m.roleQueue.Job().Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		dctx, dcancel := context.WithTimeout(context.WithoutCancel(t.Context()), time.Minute)
		defer dcancel()
		_ = h.m.roleQueue.Drain(dctx)
	})
	return h
}

// cacheRoles caches the guild, @everyone, the bot (botRole, position 10) and the reward roles but
// rGone, and stores the rewards rLow and rLow2 at level 5, rMid at 10, rTop at 20 in the fake.
func cacheRoles(h *harness) {
	c := h.client.Caches
	c.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: discordtest.GuildID, OwnerID: owner}, MemberCount: 10})
	roles := []discord.Role{
		{ID: discordtest.GuildID},
		{ID: botRole, Position: 10},
		{ID: rLow, Position: 1},
		{ID: rLow2, Position: 2},
		{ID: rMid, Position: 3},
		{ID: rTop, Position: 4},
		{ID: rHigh, Position: 20},
		{ID: rManaged, Position: 5, Managed: true},
	}
	for i := range roles {
		roles[i].GuildID = discordtest.GuildID
		c.AddRole(roles[i])
	}
	c.AddMember(discord.Member{GuildID: discordtest.GuildID, User: discord.User{ID: discordtest.SelfID}, RoleIDs: []snowflake.ID{botRole}})
	h.db.setRewards(reward{rLow, 5}, reward{rLow2, 5}, reward{rMid, 10}, reward{rTop, 20})
}

// cacheMember caches user holding roles.
func (h *harness) cacheMember(user snowflake.ID, roles ...snowflake.ID) {
	h.client.Caches.AddMember(discord.Member{GuildID: discordtest.GuildID, User: discord.User{ID: user}, RoleIDs: roles})
}

// syncNow runs rolesync and waits for the items it queued.
func (h *harness) syncNow(t *testing.T) {
	t.Helper()
	h.m.rolesync(t.Context())
	synctest.Wait()
}

// roleCalls are the role calls made: "+role" added, "-role" removed, by member.
func roleCalls(r *discordtest.Rest) map[snowflake.ID][]string { return roleCallsFrom(r, 0) }

// roleCallsFrom is roleCalls after the first n.
func roleCallsFrom(r *discordtest.Rest, n int) map[snowflake.ID][]string {
	out := map[snowflake.ID][]string{}
	for _, c := range r.RoleChanges()[n:] {
		if c.Add {
			out[c.UserID] = append(out[c.UserID], plus(c.RoleID))
		} else {
			out[c.UserID] = append(out[c.UserID], minus(c.RoleID))
		}
	}
	return out
}

func plus(id snowflake.ID) string  { return "+" + id.String() }
func minus(id snowflake.ID) string { return "-" + id.String() }

// TestSyncRuns: a level-up sync adds the roles from its level up with the audit-log reason and
// deletes its row; a full sync adds and removes; unsaved XP counts toward the level.
func TestSyncRuns(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newRoleHarness(t, roleSettings())
		h.db.setXP(member1, Cum(12))
		h.cacheMember(member1, rLow) // level 5's other role taken by hand
		h.db.merge(member1, false, 5)
		h.db.setXP(member2, Cum(10)-1)
		h.cacheMember(member2, rTop, plain)
		h.db.merge(member2, true, 0)
		h.say(t, member2, chanA) // an award in memory: level 10
		h.syncNow(t)
		calls := roleCalls(h.rest)
		if got := calls[member1]; !slices.Equal(got, []string{plus(rMid)}) {
			t.Errorf("member 1 calls = %v, want level 10's role only", got)
		}
		if got := calls[member2]; !slices.Equal(got, []string{plus(rLow), plus(rLow2), plus(rMid), minus(rTop)}) {
			t.Errorf("member 2 calls = %v, want levels 5 and 10 added, 20 removed", got)
		}
		for _, c := range h.rest.Calls() {
			if !c.HasDeadline || (c.UserID == member1 && c.Reason != "Level 12 reward") {
				t.Errorf("call %+v: want a deadline and the reason Level 12 reward", c)
			}
		}
		for _, u := range []snowflake.ID{member1, member2} {
			if _, ok := h.db.sync(u); ok {
				t.Errorf("sync of %d left, want deleted", u)
			}
		}
		if n := h.m.rolesChanged.Load(); n != 5 {
			t.Errorf("roles changed = %d, want 5", n)
		}
	})
}

// TestSyncReasonPseudo: the audit-log reason comes from the catalog in the server's language
// (en-XA).
func TestSyncReasonPseudo(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newRoleHarnessIn(t, roleSettings(), i18ntest.Pseudo(t))
		h.db.setXP(member1, Cum(5))
		h.cacheMember(member1)
		h.db.merge(member1, true, 0)
		h.syncNow(t)
		calls := h.rest.Calls()
		if len(calls) != 2 {
			t.Fatalf("calls = %+v, want 2", calls)
		}
		for _, c := range calls {
			i18ntest.NoEnglish(t, c.Reason)
		}
	})
}

// TestSyncReplace: in replace mode a level-up adds the new top level's roles and removes lower
// ones.
func TestSyncReplace(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := roleSettings()
		s.RewardMode = RewardReplace
		h := newRoleHarness(t, s)
		h.db.setXP(member1, Cum(10))
		h.cacheMember(member1, rLow, rLow2)
		h.db.merge(member1, false, 9)
		h.syncNow(t)
		if got := roleCalls(h.rest)[member1]; !slices.Equal(got, []string{plus(rMid), minus(rLow), minus(rLow2)}) {
			t.Errorf("calls = %v, want level 10 added, level 5 removed", got)
		}
	})
}

// TestSyncSkipsRoles: a reward role above the bot, managed or deleted is skipped without a call,
// the rest of the sync goes on, and health is Degraded naming each. In replace mode a top tier the
// bot can't give leaves the member the highest tier it can: a level-up keeps it, a resync gives
// it, neither removes a role without adding its replacement.
func TestSyncSkipsRoles(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newRoleHarness(t, roleSettings())
		h.db.setRewards(reward{rHigh, 1}, reward{rManaged, 1}, reward{rGone, 2}, reward{rLow, 3}, reward{discordtest.GuildID, 3})
		h.db.setXP(member1, Cum(3))
		h.cacheMember(member1)
		h.db.merge(member1, true, 0)
		h.syncNow(t)
		if got := roleCalls(h.rest)[member1]; !slices.Equal(got, []string{plus(rLow)}) {
			t.Errorf("calls = %v, want only the role the bot can give", got)
		}
		if _, ok := h.db.sync(member1); ok {
			t.Error("sync left, want deleted")
		}
		hl := h.m.Health(t.Context())
		for _, want := range []string{
			"role " + rHigh.String() + ": Above the bot's role. ", "role " + rManaged.String() + ": Managed by an integration. ",
			"role " + rGone.String() + ": Role deleted. ", "role " + discordtest.GuildID.String() + ": Above the bot's role. ",
		} {
			if hl.Worst() != core.StateDegraded || !strings.Contains(healthtest.Problems(&hl), want) {
				t.Errorf("health = %v %q, want Degraded with %q", hl.Worst(), healthtest.Problems(&hl), want)
			}
		}
	})
	synctest.Test(t, func(t *testing.T) {
		s := roleSettings()
		s.RewardMode = RewardReplace
		h := newRoleHarness(t, s)
		h.db.setRewards(reward{rLow, 5}, reward{rMid, 10}, reward{rHigh, 20})
		h.db.setXP(member1, Cum(25)) // a level-up from 15, holding level 10's
		h.cacheMember(member1, rMid)
		h.db.merge(member1, false, 15)
		h.db.setXP(member2, Cum(25)) // a level-up from 9, holding level 5's
		h.cacheMember(member2, rLow)
		h.db.merge(member2, false, 9)
		h.syncNow(t)
		calls := roleCalls(h.rest)
		if got := calls[member1]; len(got) != 0 {
			t.Errorf("member 1 calls = %v, want none: level 10's kept", got)
		}
		if got := calls[member2]; !slices.Equal(got, []string{plus(rMid), minus(rLow)}) {
			t.Errorf("member 2 calls = %v, want level 10's for level 5's", got)
		}
		before := len(h.rest.RoleChanges())
		h.cacheMember(member2, rMid)
		h.db.setXP(member3, Cum(25)) // a resync, holding level 5's
		h.cacheMember(member3, rLow, plain)
		for _, u := range []snowflake.ID{member1, member2, member3} {
			h.db.merge(u, true, 0)
		}
		h.syncNow(t)
		calls = roleCallsFrom(h.rest, before)
		if len(calls[member1]) != 0 || len(calls[member2]) != 0 {
			t.Errorf("resync calls = %v, want none for members 1 and 2", calls)
		}
		if got := calls[member3]; !slices.Equal(got, []string{plus(rMid), minus(rLow)}) {
			t.Errorf("member 3 calls = %v, want level 10's for level 5's", got)
		}
		for _, u := range []snowflake.ID{member1, member2, member3} {
			if _, ok := h.db.sync(u); ok {
				t.Errorf("sync of %d left, want deleted", u)
			}
		}
	})
}

// TestSyncPanics: a run that panics leaves its member no longer queued and its row kept, so the
// next rolesync runs it again.
func TestSyncPanics(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newRoleHarness(t, roleSettings())
		h.db.setXP(member1, Cum(5))
		h.cacheMember(member1)
		h.db.merge(member1, true, 0)
		h.roles.setBeforeState(func(snowflake.ID) { panic("boom") }) //nolint:forbidigo // the panic under test
		h.syncNow(t)
		if got := h.m.queuedSyncs(); len(got) != 0 {
			t.Errorf("queued after the panic = %v, want none", got)
		}
		if _, ok := h.db.sync(member1); !ok || len(h.logs.At(slog.LevelError, "action panicked")) != 1 {
			t.Fatalf("row kept %v, panics logged %d; want kept, 1", ok, len(h.logs.At(slog.LevelError, "action panicked")))
		}
		h.roles.setBeforeState(nil)
		h.syncNow(t)
		if got := roleCalls(h.rest)[member1]; !slices.Equal(got, []string{plus(rLow), plus(rLow2)}) {
			t.Errorf("calls on the next run = %v, want level 5's roles", got)
		}
	})
}

// TestSyncBeforeGuildCached: until the guild is cached rolesync reads the rewards alone, health
// names no reward role, and an item already queued fetches no member and backs its row off;
// GuildReady wakes rolesync, which then runs the rows.
func TestSyncBeforeGuildCached(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newRoleHarness(t, roleSettings())
		g, _ := h.client.Caches.RemoveGuild(discordtest.GuildID)
		h.db.setRewards(reward{rLow, 5}, reward{rGone, 5})
		h.db.setXP(member1, Cum(5)) // not cached: a fetch
		h.rest.SetMember(discord.Member{User: discord.User{ID: member1}})
		h.db.merge(member1, true, 0)
		h.syncNow(t)
		if dues, _, _ := h.roles.stats(); dues != 0 || len(h.rest.Calls()) != 0 {
			t.Errorf("%d reads, calls %v; want none", dues, h.rest.Calls())
		}
		if hl := h.m.Health(t.Context()); strings.Contains(healthtest.Problems(&hl), "role ") {
			t.Errorf("health %q, want no reward role named", healthtest.Problems(&hl))
		}
		s, _ := h.db.sync(member1)
		h.m.enqueueSync(t.Context(), syncRow{user: member1, full: true, gen: s.gen})
		synctest.Wait()
		if calls := h.rest.Calls(); len(calls) != 0 {
			t.Errorf("item's calls = %+v, want no member fetch", calls)
		}
		if s, ok := h.db.sync(member1); !ok || s.attempts != 1 {
			t.Errorf("sync = %+v, %v; want backed off once", s, ok)
		}
		h.client.Caches.AddGuild(g)
		if err := h.m.onReady(t.Context(), discordtest.GuildReady(h.client, discordtest.GuildID)); err != nil {
			t.Fatal(err)
		}
		select {
		case <-h.m.syncWake:
		default:
			t.Error("rolesync not woken by GuildReady")
		}
		if hl := h.m.Health(t.Context()); !strings.Contains(healthtest.Problems(&hl), "role "+rGone.String()+": Role deleted") {
			t.Errorf("health %q, want the deleted reward named once cached", healthtest.Problems(&hl))
		}
		time.Sleep(time.Minute)
		h.syncNow(t)
		if got := roleCalls(h.rest)[member1]; !slices.Equal(got, []string{plus(rLow)}) {
			t.Errorf("calls once cached = %v, want level 5's givable role", got)
		}
	})
}

// TestSyncUnknownMember: a member the cache lacks is fetched; Unknown Member (10007) deletes the
// row with no role call; a fetched member is synced.
func TestSyncUnknownMember(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newRoleHarness(t, roleSettings())
		h.db.setXP(member1, Cum(5))
		h.db.merge(member1, true, 0)
		h.db.setXP(member2, Cum(5))
		h.db.merge(member2, true, 0)
		h.rest.SetMember(discord.Member{User: discord.User{ID: member2}})
		h.syncNow(t)
		calls := roleCalls(h.rest)
		if len(calls[member1]) != 0 || !slices.Equal(calls[member2], []string{plus(rLow), plus(rLow2)}) {
			t.Errorf("calls = %v, want none for the departed member, level 5's for the fetched one", calls)
		}
		for _, u := range []snowflake.ID{member1, member2} {
			if _, ok := h.db.sync(u); ok {
				t.Errorf("sync of %d left, want deleted", u)
			}
		}
	})
}

// TestSyncBacksOff: a transient failure stops the sync and backs its row off a minute, doubling
// at each attempt; a refusal (50013) deletes the row, logged at warn; a failed member fetch
// backs off too.
func TestSyncBacksOff(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newRoleHarness(t, roleSettings())
		h.db.setXP(member1, Cum(5))
		h.cacheMember(member1)
		h.db.merge(member1, true, 0)
		h.rest.FailWhere(discordtest.MethodAddMemberRole, discordErr(http.StatusBadGateway, 0),
			func(c discordtest.Call) bool { return c.UserID == member1 })
		h.db.setXP(member2, Cum(5))
		h.cacheMember(member2)
		h.db.merge(member2, true, 0)
		h.rest.FailWhere(discordtest.MethodAddMemberRole, discordErr(http.StatusForbidden, rest.JSONErrorCodeLackPermissionsToPerformAction),
			func(c discordtest.Call) bool { return c.UserID == member2 })
		h.db.setXP(member3, Cum(5))
		h.db.merge(member3, true, 0)
		h.rest.Fail(discordtest.MethodGetMember, discordErr(http.StatusInternalServerError, 0))
		h.syncNow(t)
		calls := roleCalls(h.rest)
		if len(calls[member1]) != 1 || len(calls[member2]) != 2 {
			t.Errorf("calls = %v, want member 1 stopped after one, member 2 both tried", calls)
		}
		for _, u := range []snowflake.ID{member1, member3} {
			if s, ok := h.db.sync(u); !ok || s.attempts != 1 || !s.due.Equal(time.Now().Add(time.Minute)) {
				t.Errorf("sync of %d = %+v, %v; want 1 attempt, due in a minute", u, s, ok)
			}
		}
		if _, ok := h.db.sync(member2); ok || len(h.logs.At(slog.LevelWarn, "role change refused")) != 2 {
			t.Errorf("refused sync left %v, %d warnings; want deleted, 2", ok, len(h.logs.At(slog.LevelWarn, "role change refused")))
		}
		time.Sleep(time.Minute)
		h.syncNow(t)
		if s, ok := h.db.sync(member1); !ok || s.attempts != 2 || !s.due.Equal(time.Now().Add(2*time.Minute)) {
			t.Errorf("second try: %+v, %v; want 2 attempts, due in 2 minutes", s, ok)
		}
	})
}

// TestSyncMergeWhileRunning: a merge while an item runs (a level-up flushed, a rejoin) bumps the
// row's gen, so the item's delete and its back-off match nothing; the merged row stays due and
// the next rolesync runs it.
func TestSyncMergeWhileRunning(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newRoleHarness(t, roleSettings())
		h.db.setXP(member1, Cum(5))
		h.cacheMember(member1)
		h.db.merge(member1, false, 4)
		h.roles.setBeforeWrite(func() { h.db.merge(member1, false, 3) })
		h.syncNow(t)
		s, ok := h.db.sync(member1)
		if !ok || s.gen != 1 || s.from != 3 || s.full {
			t.Fatalf("after a merge mid-run: %+v, %v; want the merged row (gen 1, from 3)", s, ok)
		}
		// The back-off too: the next run fails transiently, merged again meanwhile.
		h.rest.Fail(discordtest.MethodAddMemberRole, discordErr(http.StatusBadGateway, 0))
		h.syncNow(t)
		if s, ok := h.db.sync(member1); !ok || s.gen != 2 || s.attempts != 0 || s.due.After(time.Now()) {
			t.Errorf("after a merge during a failed run: %+v, %v; want gen 2, no attempt, due", s, ok)
		}
		if _, deletes, backoffs := h.roles.stats(); deletes != 0 || backoffs != 0 {
			t.Errorf("%d deletes, %d back-offs; want none applied", deletes, backoffs)
		}
	})
}

// TestSyncShadow: in module Shadow (ADR 0020 §1) a sync is computed, logged and counted in health
// with the member, whatever reward_roles says; nothing is called and the row goes.
func TestSyncShadow(t *testing.T) {
	t.Parallel()
	for _, on := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			s := roleSettings()
			s.RewardRoles = on
			h := newRoleHarness(t, s)
			h.m.EnterShadow()
			h.db.setXP(member1, Cum(10))
			h.cacheMember(member1, rTop)
			h.db.merge(member1, true, 0)
			done := h.rest.Forbid(t)
			h.syncNow(t)
			done()
			if len(h.rest.Calls()) != 0 {
				t.Errorf("reward_roles %v: calls = %v, want none", on, h.rest.Calls())
			}
			if _, ok := h.db.sync(member1); ok || len(h.logs.At(slog.LevelInfo, "would sync roles")) != 1 {
				t.Errorf("reward_roles %v: row left %v, would sync logs %d; want deleted, 1", on, ok, len(h.logs.At(slog.LevelInfo, "would sync roles")))
			}
			if got := h.would.Take(); len(got) != 1 || got[0].Kind != shadowlog.KindRoles || !slices.Equal(got[0].Users, []snowflake.ID{member1}) ||
				!slices.Equal(got[0].Detail.Levels, []int{10}) || len(got[0].Detail.Add) == 0 || !slices.Contains(got[0].Detail.Remove, rTop) {
				t.Errorf("reward_roles %v: shadow log %+v", on, got)
			}
			hl := h.m.Health(t.Context())
			if healthtest.Figure(&hl, "Would change roles") != "1" || healthtest.Figure(&hl, "Last members") != "member "+member1.String() {
				t.Errorf("reward_roles %v: health = %+v, want Would change roles 1 with the member", on, hl.Groups)
			}
		})
	}
}

// TestSyncOff: with reward_roles off every sync waiting goes, one backed off included, with no call
// and nothing logged as would, so turning it on gives nothing for the time before; a level-up after
// that gives its role, and a resync the rest.
func TestSyncOff(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newRoleHarness(t, roleSettings())
		for _, u := range []snowflake.ID{member1, member2} {
			h.db.setXP(u, Cum(5))
			h.cacheMember(u)
		}
		h.db.merge(member2, true, 0)
		down := true
		h.rest.FailWhere(discordtest.MethodAddMemberRole, discordErr(http.StatusBadGateway, 0), func(discordtest.Call) bool { return down })
		h.syncNow(t)
		if s, ok := h.db.sync(member2); !ok || s.attempts != 1 {
			t.Fatalf("member 2: %+v, %v; want backed off", s, ok)
		}
		down = false
		before := len(h.rest.Calls())

		h.set.Change(func(s *Settings) { s.RewardRoles = false })
		h.db.merge(member1, false, 4)
		h.syncNow(t)
		for _, u := range []snowflake.ID{member1, member2} {
			if s, ok := h.db.sync(u); ok {
				t.Errorf("sync of %d left: %+v", u, s)
			}
		}
		if n := len(h.logs.At(slog.LevelInfo, "would sync roles")); n != 0 {
			t.Errorf("%d would sync logs, want none", n)
		}
		if hl := h.m.Health(t.Context()); healthtest.Figure(&hl, "Would change roles") != "" || len(hl.Silent) != 0 {
			t.Errorf("health %s, silent %q; want no Shadow figures", healthtest.Text(&hl), hl.Silent)
		}

		h.set.Change(func(s *Settings) { s.RewardRoles = true })
		time.Sleep(2 * backOffMax)
		h.syncNow(t)
		if got := h.rest.Calls()[before:]; len(got) != 0 {
			t.Errorf("calls after turning it on = %+v, want none", got)
		}
		h.db.setXP(member1, Cum(10))
		h.db.merge(member1, false, 9)
		h.syncNow(t)
		if got := roleCallsFrom(h.rest, 0)[member1]; !slices.Equal(got, []string{plus(rMid)}) {
			t.Errorf("calls after a level-up = %v, want level 10's role alone", got)
		}
		if n, err := h.m.roles.resync(t.Context(), member2); err != nil || n != 1 {
			t.Fatalf("resync = %d, %v", n, err)
		}
		changes := len(h.rest.RoleChanges())
		h.syncNow(t)
		if got := roleCallsFrom(h.rest, changes)[member2]; !slices.Equal(got, []string{plus(rLow), plus(rLow2)}) {
			t.Errorf("calls after a resync = %v, want level 5's roles", got)
		}
	})
}

// TestSyncOffWhileQueued: a sync handed to the role queue before reward_roles went off makes no call.
func TestSyncOffWhileQueued(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newRoleHarness(t, roleSettings())
		h.db.setXP(member1, Cum(5))
		h.cacheMember(member1)
		h.global.set(time.Now().Add(time.Minute))
		h.db.merge(member1, true, 0)
		h.syncNow(t)
		h.set.Change(func(s *Settings) { s.RewardRoles = false })
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		if len(h.rest.Calls()) != 0 {
			t.Errorf("calls = %v, want none", h.rest.Calls())
		}
		if _, ok := h.db.sync(member1); ok || len(h.m.queuedSyncs()) != 0 {
			t.Errorf("row left %v, queued %v; want neither", ok, h.m.queuedSyncs())
		}
	})
}

// TestResyncAfterOffWhileQueued: switching reward_roles off and on while a member's level-up sync
// waits in the role queue keeps its row, so a resync asked for then merges into it and isn't
// finished by the older item: the member gets the roles of the levels passed before.
func TestResyncAfterOffWhileQueued(t *testing.T) {
	t.Parallel()
	for _, member := range []snowflake.ID{0, member1} {
		t.Run(fmt.Sprintf("resync of %d", member), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				h := newRoleHarness(t, roleSettings())
				h.db.setXP(member1, Cum(6))
				h.db.setXP(member2, Cum(6))
				h.cacheMember(member1)
				h.cacheMember(member2)
				h.global.set(time.Now().Add(time.Minute))
				h.db.merge(member1, false, 5)
				h.syncNow(t)
				if got := h.m.queuedSyncs(); !slices.Equal(got, []snowflake.ID{member1}) {
					t.Fatalf("queued = %v, want the member", got)
				}
				h.db.merge(member2, false, 5) // not queued: deleted while off
				h.set.Change(func(s *Settings) { s.RewardRoles = false })
				h.syncNow(t)
				if _, ok := h.db.sync(member2); ok {
					t.Error("the sync not queued is left, want it deleted")
				}
				h.set.Change(func(s *Settings) { s.RewardRoles = true })
				if _, err := h.m.roles.resync(t.Context(), member); err != nil {
					t.Fatal(err)
				}
				time.Sleep(2 * time.Minute)
				h.syncNow(t)
				if got := roleCalls(h.rest)[member1]; !slices.Equal(got, []string{plus(rLow), plus(rLow2)}) {
					t.Errorf("calls = %v, want level 5's roles", got)
				}
				if _, ok := h.db.sync(member1); ok {
					t.Error("row left, want deleted")
				}
			})
		})
	}
}

// TestSyncAlreadyRight: a member already holding the right roles costs no call and their row goes.
func TestSyncAlreadyRight(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newRoleHarness(t, roleSettings())
		h.db.setXP(member1, Cum(12))
		h.cacheMember(member1, rLow, rLow2, rMid, plain)
		h.db.merge(member1, true, 0)
		h.syncNow(t)
		if len(h.rest.Calls()) != 0 {
			t.Errorf("calls = %v, want none", h.rest.Calls())
		}
		if _, ok := h.db.sync(member1); ok {
			t.Error("row left, want deleted")
		}
	})
}

// TestSyncPausedRoute: transient failures in a row pause route roles; the items behind them are
// held, rolesync doesn't read their members again, and Drain keeps their rows.
func TestSyncPausedRoute(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newRoleHarness(t, roleSettings())
		h.rest.Fail(discordtest.MethodAddMemberRole, discordErr(http.StatusBadGateway, 0))
		all := make([]snowflake.ID, 0, 10)
		for i := range 10 {
			u := member1 + snowflake.ID(1000+i)
			all = append(all, u)
			h.db.setXP(u, Cum(5))
			h.cacheMember(u)
			h.db.merge(u, true, 0)
		}
		h.syncNow(t)
		calls := 0
		for _, c := range roleCalls(h.rest) {
			calls += len(c)
		}
		// Two workers: the call of an item taken before the fifth failure paused the route
		// may go out too.
		if calls != 5 && calls != 6 {
			t.Fatalf("%d calls, want 5 (or 6) before the route paused", calls)
		}
		if got := len(h.m.queuedSyncs()); got != len(all)-calls {
			t.Errorf("%d syncs queued, want the %d held", got, len(all)-calls)
		}
		h.m.rolesync(t.Context()) // the held ones aren't read again; the backed-off ones aren't due
		synctest.Wait()
		if got := len(h.m.queuedSyncs()); got != len(all)-calls {
			t.Errorf("%d syncs queued after another run, want %d", got, len(all)-calls)
		}
		if err := h.m.roleQueue.Drain(t.Context()); err == nil {
			t.Error("Drain = nil, want the held items dropped")
		}
		for _, u := range all {
			if _, ok := h.db.sync(u); !ok {
				t.Errorf("sync of %d gone, want kept", u)
			}
		}
		if got := len(h.m.queuedSyncs()); got != 0 {
			t.Errorf("%d syncs still marked queued after Drain, want 0", got)
		}
	})
}

// TestSyncGlobalReset: while a global reset is pending the items wait in the queue, and run once
// it has passed.
func TestSyncGlobalReset(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newRoleHarness(t, roleSettings())
		h.global.set(time.Now().Add(time.Minute))
		h.db.setXP(member1, Cum(5))
		h.cacheMember(member1)
		h.db.merge(member1, true, 0)
		h.syncNow(t)
		if calls := h.rest.Calls(); len(calls) != 0 {
			t.Fatalf("calls during the reset = %+v, want none", calls)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if got := roleCalls(h.rest)[member1]; len(got) != 2 {
			t.Errorf("calls after the reset = %v, want level 5's roles", got)
		}
		if _, ok := h.db.sync(member1); ok {
			t.Error("row left, want deleted")
		}
	})
}

// TestRolesyncJob: the job runs every 30 s and when the flush queued a level-up sync (not for a
// level-up that crossed no reward); the queue
// emptying after a sync that settled wakes it for the next rows.
func TestRolesyncJob(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := roleSettings()
		s.XPMin, s.XPMax = 100, 100
		h := newRoleHarness(t, s)
		h.cacheMember(member1)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go func() { _ = h.m.rolesyncJob(ctx) }()
		synctest.Wait()
		if dues, _, _ := h.roles.stats(); dues != 0 {
			t.Fatalf("%d reads at start, want none before 30 s", dues)
		}
		time.Sleep(rolesyncEvery)
		synctest.Wait()
		if dues, _, _ := h.roles.stats(); dues != 1 {
			t.Fatalf("%d reads after 30 s, want 1", dues)
		}
		h.db.setXP(member2, Cum(2)-100)
		h.say(t, member2, chanA) // level 2 in memory: no reward crossed
		if err := h.m.flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if dues, _, _ := h.roles.stats(); dues != 1 {
			t.Fatalf("%d reads after a level-up that queued no sync, want 1", dues)
		}
		h.db.setXP(member1, Cum(5)-100)
		h.say(t, member1, chanA) // level 5 in memory
		if err := h.m.flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := roleCalls(h.rest)[member1]; !slices.Equal(got, []string{plus(rLow), plus(rLow2)}) {
			t.Errorf("calls after the flush = %v, want level 5's roles at once", got)
		}
		if dues, _, _ := h.roles.stats(); dues != 3 { // the flush's wake, then the queue emptying
			t.Errorf("%d reads, want 3", dues)
		}
	})
}

// TestGivableDuringRefill: while the server's GUILD_CREATE is handled again no reward role reads as
// deleted, which would end a member's sync without the role.
func TestGivableDuringRefill(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newRoleHarness(t, roleSettings())
		c := h.client.Caches
		rewards := []reward{{rLow, 5}, {rLow2, 5}, {rMid, 10}, {rTop, 20}}
		for _, rw := range rewards {
			c.AddRole(discord.Role{ID: rw.role, GuildID: discordtest.GuildID, Position: 1})
		}
		discordtest.Refill(c, discordtest.Snapshot(c), func() {
			top, err := h.m.botTop()
			if err != nil {
				t.Errorf("botTop: %v", err)
				return
			}
			if got := h.m.givable(t.Context(), rewards, top); len(got) != len(rewards) {
				t.Errorf("givable = %v", got)
			}
		})
	})
}
