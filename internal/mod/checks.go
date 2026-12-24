package mod

import (
	"fmt"
	"strings"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
)

// The checks the cores share. Each returns the refusal, the zero Msg for none.

// textRefusal is why a reason or note's text is refused: empty (after trimming), over
// cases.MaxReason characters, or with a NUL, which the database can't store. The zero empty takes
// an empty one.
func textRefusal(text string, empty, long core.Msg) core.Msg {
	if text == "" {
		return empty
	}
	if cases.CheckReason(text) != nil {
		return long
	}
	if strings.ContainsRune(text, 0) {
		return msgTextInvalid()
	}
	return core.Msg{}
}

// targetRules are the checks an action applies to its target.
type targetRules struct {
	member    bool // the target must be a member of the server
	botRank   bool // a member target's highest role must be below the bot's
	actorRank bool // and below the actor's
	// exempt are members never acted on besides those in mod.protected; nil for none.
	exempt    func(core.Member) bool
	unchecked bool // none at all (unban: the target isn't a member)
}

// targetRefusal is why an action refuses its target: the actor themselves, a bot, the server
// owner, a user who isn't a member when rules.member is set, a member in mod.protected or one
// rules.exempt names, and a member whose highest role is at or above the bot's (rules.botRank) or, unless
// the actor is the owner, the actor's (rules.actorRank). A target the cache can't apply the rules to is an error, never acted on
// (ADR 0018 §9: mod.protected fails closed by not acting).
func (m *Module) targetRefusal(a Actor, t Target, rules targetRules) (core.Msg, error) {
	if rules.unchecked {
		return core.Msg{}, nil
	}
	if t.ID == a.Member.UserID {
		return msgNotSelf(), nil
	}
	if t.Bot {
		return msgNotBot(), nil
	}
	g, ok := m.caches.Guild(m.guild)
	if !ok {
		return core.Msg{}, fmt.Errorf("guild %d not cached", m.guild)
	}
	if t.ID == g.OwnerID {
		return msgNotOwner(), nil
	}
	if t.Member == nil {
		if rules.member {
			return msgNotMember(), nil
		}
		return core.Msg{}, nil
	}
	// A timeout takes a member's permissions for as long as it runs, not what protects them.
	free := *t.Member
	free.CommunicationDisabledUntil = nil
	mem, err := core.MemberFromCache(m.caches, m.guild, t.ID, &free)
	if err != nil {
		return core.Msg{}, fmt.Errorf("protected check of %d: %w", t.ID, err)
	}
	if m.access.In(mem, ScopeProtected) || rules.exempt != nil && rules.exempt(mem) {
		return msgProtected(), nil
	}
	return m.rankRefusal(a, t, rules, g.OwnerID)
}

// rankRefusal is why the role hierarchy, as far as rules apply it, keeps a or the bot from acting on
// t, a member.
func (m *Module) rankRefusal(a Actor, t Target, rules targetRules, owner snowflake.ID) (core.Msg, error) {
	if rules.botRank {
		if r, err := m.botRankRefusal(t); err != nil || refused(r) {
			return r, err
		}
	}
	if rules.actorRank && a.Member.UserID != owner { // the owner is above every role
		return m.actorRankRefusal(a, t)
	}
	return core.Msg{}, nil
}

// botRankRefusal is why the role hierarchy keeps the bot from acting on t, a member: Discord lets
// nobody act on a member whose highest role is at or above their own.
func (m *Module) botRankRefusal(t Target) (core.Msg, error) {
	refusal, err := core.BotCanAct(m.caches, m.guild, m.self.ID(), 0,
		core.ActTarget{ID: t.ID, Member: true, Roles: t.Member.RoleIDs})
	switch {
	case err != nil:
		return core.Msg{}, fmt.Errorf("hierarchy: %w", err)
	case refusal == core.ActTargetOwner:
		return msgNotOwner(), nil
	case refusal != core.ActAllowed:
		return msgAboveBot(), nil
	}
	return core.Msg{}, nil
}

// actorRankRefusal is why the role hierarchy keeps a from acting on t, a member, as it would in
// Discord. The caller leaves the server owner out.
func (m *Module) actorRankRefusal(a Actor, t Target) (core.Msg, error) {
	actorTop, err := core.HighestRole(m.caches, m.guild, a.Member.RoleIDs)
	if err != nil {
		return core.Msg{}, fmt.Errorf("actor: %w", err)
	}
	top, err := core.HighestRole(m.caches, m.guild, t.Member.RoleIDs)
	if err != nil {
		return core.Msg{}, fmt.Errorf("target: %w", err)
	}
	if !top.Below(actorTop) {
		return msgAboveYou(), nil
	}
	return core.Msg{}, nil
}

// botPermission is the permission the bot needs for each member action.
func botPermission(action string) discord.Permissions {
	switch action {
	case cmdTimeout, cmdUntimeout:
		return discord.PermissionModerateMembers
	case cmdKick:
		return discord.PermissionKickMembers
	default:
		return discord.PermissionBanMembers
	}
}

// botPermissionRefusal is why the bot can't take action on t: it lacks the action's permission
// (core.BotCanAct: server-wide, from its cached roles; Administrator grants all). The hierarchy
// was checked with the target's other rules (botRankRefusal).
func (m *Module) botPermissionRefusal(t Target, action string) (core.Msg, error) {
	perm := botPermission(action)
	refusal, err := core.BotCanAct(m.caches, m.guild, m.self.ID(), perm, core.ActTarget{ID: t.ID})
	switch {
	case err != nil:
		return core.Msg{}, fmt.Errorf("bot permission: %w", err)
	case refusal == core.ActLacksPermission:
		return msgBotLacks(core.PermissionName(perm)), nil
	default: // the owner was refused with the target's rules, or (unban) isn't a member to act on
		return core.Msg{}, nil
	}
}
