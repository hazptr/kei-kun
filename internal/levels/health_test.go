package levels

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/healthtest"
)

// TestHealth: the last save and what isn't saved, the reward roles that can't be given, and the
// announcements.
func TestHealth(t *testing.T) {
	t.Parallel()
	var cases []healthtest.Case
	add := func(name string, h core.Health) {
		cases = append(cases, healthtest.Case{Name: name, Health: h})
	}
	synctest.Test(t, func(t *testing.T) {
		s := roleSettings()
		s.Announce, s.AnnounceChannel = AnnounceChannel, chanB
		h := newRoleHarness(t, s)
		h.db.setRewards(reward{rLow, 1})
		h.say(t, member1, chanA)
		if err := h.m.flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		add("saved", h.m.Health(t.Context()))
	})
	synctest.Test(t, func(t *testing.T) {
		s := roleSettings()
		s.Announce, s.AnnounceChannel = AnnounceChannel, uncached
		h := newRoleHarness(t, s)
		h.db.setRewards(reward{rHigh, 1}, reward{rManaged, 1}, reward{rGone, 2}, reward{discordtest.GuildID, 3})
		h.cacheMember(member1)
		h.db.merge(member1, true, 0)
		h.syncNow(t)
		h.say(t, member1, chanA)
		h.db.fail(faultBefore, faultBefore, faultBefore)
		for range 3 {
			if err := h.m.flush(t.Context()); err != nil {
				t.Fatal(err)
			}
			time.Sleep(degradedFor)
		}
		h.m.refused.Add(5)
		h.m.refusedAt.Store(time.Now().UnixMilli())
		h.m.parentUnknown.Add(1)
		h.m.rolesRefused.Add(2)
		h.m.skipped = reconcileSkip{cached: 94, count: 100}
		add("everything wrong", h.m.Health(t.Context()))
	})
	synctest.Test(t, func(t *testing.T) {
		s := roleSettings()
		s.Announce = AnnounceHere
		h := newRoleHarness(t, s)
		h.m.EnterShadow()
		h.m.wouldAnnounce.Add(3)
		add("shadow", h.m.Health(t.Context()))
	})
	for _, c := range []struct {
		name string
		edit func(s *Settings)
	}{
		{"new roles only, no rewards", func(*Settings) {}},
		{"new roles only, reward roles off", func(s *Settings) { s.RewardRoles = false }},
		{"new roles only, not announced", func(s *Settings) { s.Announce, s.RewardRoles = AnnounceOff, false }},
	} {
		synctest.Test(t, func(t *testing.T) {
			s := promotionSettings()
			c.edit(&s)
			h := newRoleHarness(t, s)
			if s.RewardRoles {
				h.db.setRewards()
			}
			h.syncNow(t)
			add(c.name, h.m.Health(t.Context()))
		})
	}
	healthtest.Golden(t, cases)
}
