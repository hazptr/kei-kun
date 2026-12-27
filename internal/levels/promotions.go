package levels

import (
	"cmp"
	"context"
	"log/slog"
	"slices"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
)

// Promotions (ADR 0015 §16): with announce_levels roles, a level-up is announced when it passes a
// reward the bot can give, and names its role.

// findPromotions sets the reward of each of ups, the level-ups of a batch that landed: the highest it
// passed whose role the bot can give, the one rewardHeld picks where a level has two. Whether the member
// holds the role doesn't matter. None is set while promotions aren't announced or no role would be given:
// role changes off, the server not cached yet, or the bot without Manage Roles. A failed read of the
// rewards is logged, and the level-ups stay without one.
func (m *Module) findPromotions(ctx context.Context, ups []levelUp) {
	s := m.settings.Current()
	if !announcing(&s) || s.AnnounceLevels != AnnounceRoles || m.rolesDropped(&s) {
		return
	}
	top, err := m.botTop()
	if err != nil {
		m.log.DebugContext(ctx, "no promotions: guild not cached", slog.Any("err", err))
		return
	}
	if perms, perr := core.EffectivePermissions(m.roleCache, m.guild, m.self.ID()); perr != nil || !perms.Has(discord.PermissionManageRoles) {
		return // the permissions check shows it missing
	}
	qctx, cancel := db.Bound(ctx)
	defer cancel()
	rewards, err := m.roles.rewards(qctx)
	if err != nil {
		m.log.WarnContext(ctx, "promotions not announced", slog.Any("err", err))
		return
	}
	givable := m.givable(ctx, rewards, top)
	for i := range ups {
		u := &ups[i]
		var passed []snowflake.ID
		for _, rw := range rewards {
			if givable[rw.role] && rw.level > u.from && rw.level <= u.level {
				passed = append(passed, rw.role)
			}
		}
		if role, ok := m.rewardHeld(rewards, passed); ok {
			u.reward = rewards[slices.IndexFunc(rewards, func(rw reward) bool { return rw.role == role.ID })]
		}
	}
}

// announcedOf is those of ups that s announces: all of them, or with announce_levels roles the
// promotions, none while role changes are off.
func (m *Module) announcedOf(s *Settings, ups []levelUp) []levelUp {
	if s.AnnounceLevels != AnnounceRoles {
		return ups
	}
	if m.rolesDropped(s) {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(ups), func(u levelUp) bool { return u.reward.role == 0 })
}

// forgetPromotion takes the reward off user's level-up still to be announced: staff changed their XP to
// level, below the reward's, and the sync that follows goes by that.
func (m *Module) forgetPromotion(user snowflake.ID, level int) {
	i, ok := slices.BinarySearchFunc(m.ups, user, func(u levelUp, id snowflake.ID) int { return cmp.Compare(u.user, id) })
	if ok && level < m.ups[i].reward.level {
		m.ups[i].reward = reward{}
	}
}

// promotionsHealth is the problem while promotions are announced and there can be none: no reward, or
// role changes off. Both are fixed on the Rewards page, where reward_roles is. Nothing before the rewards
// were read.
func (m *Module) promotionsHealth(s *Settings, h *core.Health) {
	if s.AnnounceLevels != AnnounceRoles {
		return
	}
	rewards := m.rewardSnap.Load()
	switch {
	case rewards != nil && len(*rewards) == 0:
		h.Add(core.Problem{
			State: core.StateDegraded, Text: msgHealthNoRewards(), Fix: core.FixSetting("levels", keyRewardRoles),
		})
	case m.rolesDropped(s):
		h.Add(core.Problem{
			State: core.StateDegraded, Text: msgHealthPromotionsOff(), Fix: core.FixSetting("levels", keyRewardRoles),
		})
	}
}
