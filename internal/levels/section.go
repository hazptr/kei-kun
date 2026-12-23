package levels

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The dashboard's Levels section (ADR 0015 §11): the role rewards, read by every staff member
// (dashboard.use), added and removed under levels.rewards (Manage Roles required, ADR 0018 §13),
// each route's Need. A reward is refused, field by field, for a role the bot couldn't give
// (@everyone, managed, not below the bot's highest role) or the viewer couldn't give by hand (not
// below their highest role), a role already rewarded, and past MaxRewards. Every change answers
// the rewards as they now are. A change queues no role sync: members who reached the level
// before get the reward at their next full sync, which POST /resync queues for every member as
// `levels resync` does.

var _ webapi.Provider = (*Module)(nil)

// Title implements webapi.Provider.
func (*Module) Title() core.Msg { return msgSectionTitle() }

// Cap implements webapi.Provider: every staff member may view the section (dashboard.use).
func (*Module) Cap() core.CapID { return webapi.CapUse }

// API implements webapi.Provider: the leaderboard, the rewards and a member's levels under dashboard.use, their changes under
// levels.rewards, a member's XP under levels.xp, the cards' look under levels.cards, the Amari import under levels.import.
func (m *Module) API(r *webapi.Router) {
	all, w := r.Need(webapi.CapUse), r.Need(CapRewards)
	webapi.Get(all, PathRewards, m.getRewards)
	webapi.Post(w, PathRewards, m.addReward)
	webapi.Delete(w, PathReward, m.removeReward)
	webapi.Get(w, PathResync, m.resyncPreview)
	webapi.Post(w, PathResync, m.resync)
	webapi.Get(all, PathLeaderboard, m.getLeaderboard)
	webapi.Get(all, PathMember, m.getMember)
	webapi.Post(r.Need(CapXP), PathMemberXP, m.adjustXP)
	m.cardRoutes(r.Need(CapCards))
	m.importRoutes(r.Need(CapImport))
}

// errNotCached is a request before the guild, its roles and the bot's member are cached: 503,
// as Discord unavailable, so the page retries.
func errNotCached() error {
	return &webapi.Error{Status: http.StatusServiceUnavailable, Code: webapi.CodeDiscordUnavailable}
}

// getRewards answers GET /rewards.
func (m *Module) getRewards(r *http.Request) (Rewards, error) {
	if err := webapi.Params(r); err != nil {
		return Rewards{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	return m.rewardsView(r.Context(), webapi.ViewerOf(r))
}

// rewardsView is the rewards as stored, each role's state and each role's refusal for v.
func (m *Module) rewardsView(ctx context.Context, v webapi.Viewer) (Rewards, error) {
	botTop, err := m.botTop()
	if err != nil {
		return Rewards{}, errNotCached()
	}
	rewards, err := m.roles.rewards(ctx)
	if err != nil {
		return Rewards{}, fmt.Errorf("rewards: %w", err)
	}
	due, retrying, err := m.roles.outbox(ctx)
	if err != nil {
		return Rewards{}, fmt.Errorf("role syncs: %w", err)
	}
	s := m.settings.Current()
	out := Rewards{
		Rewards: make([]Reward, 0, len(rewards)), Roles: []RewardRole{}, Mode: string(s.RewardMode),
		Syncs: m.syncsState(&s), Outbox: Outbox{Due: due, Retrying: retrying},
	}
	levelOf := make(map[snowflake.ID]int, len(rewards))
	for _, rw := range rewards {
		levelOf[rw.role] = rw.level
		row := Reward{Role: rw.role, Level: rw.level}
		if role, ok := m.roleCache.Role(m.guild, rw.role); ok {
			row.Name, row.Color = role.Name, role.Color
		}
		row.State = wireState(m.roleStateOf(rw.role, botTop))
		out.Rewards = append(out.Rewards, row)
	}
	viewerTop, owner := m.viewerTop(v)
	var roles []discord.Role
	for role := range m.roleList.Roles(m.guild) {
		if role.ID != m.guild {
			roles = append(roles, role)
		}
	}
	slices.SortFunc(roles, func(x, y discord.Role) int {
		return cmp.Or(cmp.Compare(y.Position, x.Position), cmp.Compare(x.ID, y.ID))
	})
	for i := range roles {
		role := &roles[i]
		refusal := m.refusal(role, botTop, viewerTop, owner)
		if _, ok := levelOf[role.ID]; ok && refusal == RefusalNone {
			refusal = RefusalRewarded
		}
		out.Roles = append(out.Roles, RewardRole{
			ID: role.ID, Name: role.Name, Color: role.Color, Refusal: refusal, Level: levelOf[role.ID],
		})
	}
	return out, nil
}

// wireState is s on the wire.
func wireState(s roleState) RewardState {
	switch s {
	case roleAboveBot:
		return StateAboveBot
	case roleManaged:
		return StateManaged
	case roleMissing:
		return StateDeleted
	case roleOK:
	}
	return StateOK
}

// viewerTop is v's highest role from the cache (roles it lacks, deleted since the session's last
// check, don't count), and whether v owns the server, which puts them above every role.
func (m *Module) viewerTop(v webapi.Viewer) (core.RoleRank, bool) {
	if v.Member.GuildOwnerID != 0 && v.Member.GuildOwnerID == v.UserID {
		return core.RoleRank{}, true
	}
	var top core.RoleRank
	for _, id := range v.Member.RoleIDs {
		if role, ok := m.roleCache.Role(m.guild, id); ok {
			if rank := (core.RoleRank{Set: true, Position: role.Position, ID: id}); top.Below(rank) {
				top = rank
			}
		}
	}
	return top, false
}

// refusal is why role can't be added as a reward by a viewer whose highest role is viewerTop
// (owner: none applies), ignoring whether it is one already; @everyone is the caller's.
func (m *Module) refusal(role *discord.Role, botTop, viewerTop core.RoleRank, owner bool) Refusal {
	rank := core.RoleRank{Set: true, Position: role.Position, ID: role.ID}
	switch {
	case role.Managed:
		return RefusalManaged
	case !rank.Below(botTop):
		return RefusalAboveBot
	case !owner && !rank.Below(viewerTop):
		return RefusalAboveYou
	}
	return RefusalNone
}

// addReward answers POST /rewards: the rewards with req's added, or 422 validation naming the
// field refused.
func (m *Module) addReward(r *http.Request, req AddReward) (Rewards, error) {
	ctx := r.Context()
	p := m.locales.ForRequest(r)
	refuse := func(field string, msg core.Msg) error {
		return &webapi.Error{
			Status: http.StatusUnprocessableEntity, Code: webapi.CodeValidation, Msg: msg,
			Fields: []webapi.FieldError{{Field: field, Code: string(msg.ID), Message: p.Text(msg)}},
		}
	}
	if req.Level < 1 || req.Level > MaxRewardLevel {
		return Rewards{}, refuse("level", msgRewardLevel(MaxRewardLevel))
	}
	if req.Role == m.guild {
		return Rewards{}, refuse("role", msgRewardEveryone())
	}
	botTop, err := m.botTop()
	if err != nil {
		return Rewards{}, errNotCached()
	}
	role, ok := m.roleCache.Role(m.guild, req.Role)
	if !ok {
		return Rewards{}, refuse("role", msgRewardUnknownRole())
	}
	v := webapi.ViewerOf(r)
	viewerTop, owner := m.viewerTop(v)
	switch m.refusal(&role, botTop, viewerTop, owner) {
	case RefusalManaged:
		return Rewards{}, refuse("role", msgRewardManaged())
	case RefusalAboveBot:
		return Rewards{}, refuse("role", msgRewardAboveBot())
	case RefusalAboveYou:
		return Rewards{}, refuse("role", msgRewardAboveYou())
	case RefusalNone, RefusalRewarded:
	}
	out, err := m.roles.addReward(ctx, req.Role, req.Level, MaxRewards)
	switch {
	case err != nil:
		return Rewards{}, err
	case out.existing > 0:
		return Rewards{}, refuse("role", msgRewardDuplicate(out.existing))
	case out.full:
		return Rewards{}, refuse("", msgRewardFull(MaxRewards))
	}
	webapi.SetAuditSummary(r, m.locales.ForServer().Text(msgAuditRewardAdded(req.Level, roleText(req.Role, role.Name))))
	m.wakeRolesync() // health's rewards
	return m.rewardsView(ctx, v)
}

// removeReward answers DELETE /rewards/{role}: the rewards without it; 404 when it has none.
func (m *Module) removeReward(r *http.Request) (Rewards, error) {
	id, err := snowflake.Parse(r.PathValue("role"))
	if err != nil || id == 0 || strings.HasPrefix(r.PathValue("role"), "+") {
		return Rewards{}, &webapi.Error{Status: http.StatusNotFound, Code: webapi.CodeNotFound}
	}
	ctx := r.Context()
	removed, err := m.roles.removeReward(ctx, id)
	if err != nil {
		return Rewards{}, err
	}
	if !removed {
		return Rewards{}, &webapi.Error{Status: http.StatusNotFound, Code: webapi.CodeNotFound}
	}
	name := ""
	if role, ok := m.roleCache.Role(m.guild, id); ok {
		name = role.Name
	}
	webapi.SetAuditSummary(r, m.locales.ForServer().Text(msgAuditRewardRemoved(roleText(id, name))))
	m.wakeRolesync()
	return m.rewardsView(ctx, webapi.ViewerOf(r))
}

// roleText names a role in an audit summary (written in the server's language): "@name (id)", or the ID alone for a deleted role.
func roleText(id snowflake.ID, name string) string {
	if name == "" {
		return id.String()
	}
	return "@" + name + " (" + id.String() + ")"
}

// syncsState is what role syncs do under s.
func (m *Module) syncsState(s *Settings) SyncsState {
	switch {
	case m.inShadow:
		return SyncsShadow
	case m.rolesDropped(s):
		return SyncsOff
	}
	return SyncsOn
}

// resyncPreview answers GET /resync: the members a resync would queue now (?member=<id>: that
// member alone), counted through the resync's own code (ResyncCount), for the confirmation.
func (m *Module) resyncPreview(r *http.Request) (ResyncPreview, error) {
	if err := webapi.Params(r, "member"); err != nil {
		return ResyncPreview{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	var member snowflake.ID
	if vs, ok := r.URL.Query()["member"]; ok {
		id, err := snowflake.Parse(vs[0])
		if len(vs) != 1 || err != nil || id == 0 || strings.HasPrefix(vs[0], "+") {
			return ResyncPreview{}, &webapi.Error{
				Status: http.StatusBadRequest, Code: webapi.CodeBadRequest, Msg: webapi.MsgBadParam("member"),
			}
		}
		member = id
	}
	n, err := m.roles.resyncCount(r.Context(), member)
	if err != nil {
		return ResyncPreview{}, fmt.Errorf("resync count: %w", err)
	}
	s := m.settings.Current()
	return ResyncPreview{Members: n, Syncs: m.syncsState(&s)}, nil
}

// resync answers POST /resync: a full sync queued for every member in the server whose XP reaches
// the lowest reward, or for req.Member alone whatever their XP, as `levels resync [--member]`
// (Resync) does, rolesync woken to take them; the count and the outbox after. Allowed while levels
// is in Shadow, where the rows are logged; refused with reward_roles off, where they'd be deleted.
func (m *Module) resync(r *http.Request, req ResyncRequest) (Resynced, error) {
	ctx := r.Context()
	if s := m.settings.Current(); m.rolesDropped(&s) {
		msg := msgResyncOff()
		return Resynced{}, &webapi.Error{
			Status: http.StatusUnprocessableEntity, Code: webapi.CodeValidation, Msg: msg,
			Fields: []webapi.FieldError{{Code: string(msg.ID), Message: m.locales.ForRequest(r).Text(msg)}},
		}
	}
	n, err := m.roles.resync(ctx, req.Member)
	if err != nil {
		return Resynced{}, fmt.Errorf("resync: %w", err)
	}
	summary := msgAuditResync(int(n))
	if req.Member != 0 {
		summary = msgAuditResyncMember(req.Member.String())
	}
	webapi.SetAuditSummary(r, m.locales.ForServer().Text(summary))
	m.wakeRolesync()
	due, retrying, err := m.roles.outbox(ctx)
	if err != nil {
		return Resynced{}, fmt.Errorf("role syncs: %w", err)
	}
	return Resynced{Queued: n, Outbox: Outbox{Due: due, Retrying: retrying}}, nil
}
