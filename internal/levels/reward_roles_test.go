package levels

import (
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"testing"
	"testing/synctest"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// TestRolesAndAnnouncements: reward_roles and announce each govern their own in a module On, in all
// four combinations, and in Shadow neither happens with both on. XP counts in every one.
func TestRolesAndAnnouncements(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ roles, announce, shadow bool }{
		{}, {roles: true}, {announce: true}, {roles: true, announce: true}, {roles: true, announce: true, shadow: true},
	} {
		t.Run(fmt.Sprintf("roles %v, announce %v, shadow %v", tt.roles, tt.announce, tt.shadow), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := annSettings(AnnounceOff)
				s.RewardRoles = tt.roles
				if tt.announce {
					s.Announce = AnnounceHere
				}
				h := newRoleHarness(t, s)
				h.db.setRewards(reward{rLow, 1})
				h.cacheMember(member1)
				if tt.shadow {
					h.m.EnterShadow()
				}
				e := &annEnv{harness: h, stop: startJobs(t, h.m)}
				defer e.stop()
				synctest.Wait()
				e.say(t, member1, chanA)
				h.db.merge(member1, false, 0) // the fake's flush counts a level-up's sync without storing it
				e.flush()
				h.syncNow(t)

				if _, xp, _ := h.db.state(); xp[member1] != 100 {
					t.Errorf("stored XP = %d, want 100 (level 1)", xp[member1])
				}
				if got, want := len(roleCalls(h.rest)[member1]) == 1, tt.roles && !tt.shadow; got != want {
					t.Errorf("role given %v, want %v", got, want)
				}
				if got, want := len(e.sent()) == 1, tt.announce && !tt.shadow; got != want {
					t.Errorf("announced %v, want %v", got, want)
				}
				if _, ok := h.db.sync(member1); ok {
					t.Error("sync left for later")
				}
				for _, line := range []string{"would sync roles", "would announce"} {
					if got := len(h.logs.At(slog.LevelInfo, line)) == 1; got != tt.shadow {
						t.Errorf("%q logged %v, want %v", line, got, tt.shadow)
					}
				}
			})
		})
	}
}

// TestResyncRolesOff: a resync asked for while reward_roles is off, for all or for one member, is
// refused, queues nothing and isn't audited; rolesync deletes the rows stored before, and turning it
// on runs none of them.
func TestResyncRolesOff(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	g := discordtest.GuildID
	addReward(t, pool, g, rLow, 5)
	putXP(t, pool, g, member1, Cum(6), false)
	h := pgModule(t, pool, g, newClock())
	cacheRoles(h)
	h.cacheMember(member1)
	h.cacheMember(member2)
	for _, req := range []ResyncRequest{{}, {Member: member1}} {
		rec, summary := h.serve(t, sectionCall{method: http.MethodPost, pattern: PathResync, body: req, viewer: staffViewer()})
		if f := refusedField(t, rec); f.Field != "" || f.Message != "Give reward roles: off." || summary != "" {
			t.Errorf("resync of %d: refused %+v, audited %q", req.Member, f, summary)
		}
	}
	if n := syncCount(t, pool, g); n != 0 {
		t.Errorf("%d syncs queued, want none", n)
	}
	exec(t, pool, `INSERT INTO level_role_syncs (guild_id, user_id, next_at, attempts)
		VALUES ($1, $3, now(), 0), ($1, $4, now() + interval '1 hour', 3), ($2, $4, now(), 0)`,
		db.ID64(g), db.ID64(otherGuild), db.ID64(member1), db.ID64(member2))
	h.m.rolesync(t.Context())
	if n := syncCount(t, pool, g); n != 0 || len(h.m.queuedSyncs()) != 0 {
		t.Errorf("%d syncs stored, %v queued; want none", n, h.m.queuedSyncs())
	}
	if n := syncCount(t, pool, otherGuild); n != 1 {
		t.Errorf("%d syncs in the other guild, want 1", n)
	}
	h.set.Change(func(s *Settings) { s.RewardRoles = true })
	h.m.rolesync(t.Context())
	if got := h.m.queuedSyncs(); len(got) != 0 || len(h.rest.Calls()) != 0 {
		t.Errorf("after turning it on: queued %v, calls %v; want none", got, h.rest.Calls())
	}
}

// TestRewardRolesBeforeMode: the switch leads the role rewards section, the mode it leaves unused after it.
func TestRewardRolesBeforeMode(t *testing.T) {
	t.Parallel()
	fields := SettingsSpec().Fields
	got := make([]string, 0, len(fields))
	for _, f := range fields {
		got = append(got, f.Info().Key)
	}
	if i := slices.Index(got, keyRewardRoles); i < 0 || got[i+1] != keyRewardMode || slices.Contains(got, "shadow") {
		t.Errorf("fields %q", got)
	}
}
