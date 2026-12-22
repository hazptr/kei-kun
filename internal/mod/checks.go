package mod

import (
	"fmt"
	"strings"

	"github.com/disgoorg/disgo/discord"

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
	hierarchy bool // a member target's highest role must be below the bot's and the actor's
	unchecked bool // none at all (unban: the target isn't a member)
}

// targetRefusal is why an action refuses its target: the actor themselves, a bot, the server
// owner, a user who isn't a member when rules.member is set, a member in mod.protected, and with
// rules.hierarchy a member whose highest role is at or above the bot's or (unless the actor is
// the owner) the actor's. A target the cache can't apply the rules to is an error, never acted on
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
	mem, err := core.MemberFromCache(m.caches, m.guild, t.ID, t.Member)
	if err != nil {
		return core.Msg{}, fmt.Errorf("protected check of %d: %w", t.ID, err)
	}
	if m.access.In(mem, ScopeProtected) {
		return msgProtected(), nil
	}
	if !rules.hierarchy {
		return core.Msg{}, nil
	}
	return m.hierarchyRefusal(a, t, a.Member.UserID == g.OwnerID)
}

// hierarchyRefusal is why the role hierarchy keeps t, a member, from being acted on: Discord lets
// neither the bot nor a moderator act on a member whose highest role is at or above their own.
// The server owner is above every role.
func (m *Module) hierarchyRefusal(a Actor, t Target, byOwner bool) (core.Msg, error) {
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
	if byOwner {
		return core.Msg{}, nil
	}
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
// was checked with the target's other rules (hierarchyRefusal).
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
