package tags

import (
	"iter"
	"slices"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
)

// The per-tag options (ADR 0016 amendment tags-options): who may use a tag, and whether a prefix
// call it answered is deleted.

// Options are a tag's options.
type Options struct {
	// AllowedRoles are the roles whose members may use the tag, ascending; empty: everyone.
	// Holders of tags.manage may use every tag. Discord roles directly, not groups: a deliberate
	// exception to ADR 0018 §5 (the amendment says why).
	AllowedRoles []snowflake.ID
	// DeleteCall deletes a prefix call once the tag's reply went out.
	DeleteCall bool
}

// cleanOptions is o with its roles deduplicated and sorted, or the refusal: an ID that is no
// role (0), the server's @everyone (every member: the empty list says that), or more than
// MaxAllowedRoles.
func cleanOptions(o Options, guild snowflake.ID) (Options, core.Msg) {
	roles := slices.Clone(o.AllowedRoles)
	slices.Sort(roles)
	roles = slices.Compact(roles)
	switch {
	case len(roles) > MaxAllowedRoles:
		return Options{}, msgRolesFull(MaxAllowedRoles)
	case slices.Contains(roles, 0):
		return Options{}, msgRolesInvalid()
	case slices.Contains(roles, guild):
		return Options{}, msgRolesEveryone()
	}
	if len(roles) == 0 {
		roles = nil
	}
	return Options{AllowedRoles: roles, DeleteCall: o.DeleteCall}, core.Msg{}
}

// equal reports whether o and p are the same options (both cleaned).
func (o Options) equal(p Options) bool {
	return o.DeleteCall == p.DeleteCall && slices.Equal(o.AllowedRoles, p.AllowedRoles)
}

// accessChecker is what the module asks the access service (access.Service): whether a
// member holds tags.manage, who may use every tag.
type accessChecker interface {
	Can(m core.Member, c core.CapID) bool
}

// guildCache is what the module reads from the gateway caches (the client's Caches): the
// members the access check needs (core.MemberFromCache), the roles the dashboard offers and the members a call mentions.
type guildCache interface {
	core.MemberCache
	Roles(guildID snowflake.ID) iter.Seq[discord.Role]
	Member(guildID, userID snowflake.ID) (discord.Member, bool)
}

// user is a member about to use tags: their roles, and whether they hold tags.manage, worked
// out on the first restricted tag their roles don't open (manager).
type user struct {
	m      *Module
	id     snowflake.ID
	member *discord.Member // nil: no member data, no roles
	known  bool            // manager is worked out
	isMgr  bool
}

// userOf is id as a tags user, member their member data from the event (nil: none).
func (m *Module) userOf(id snowflake.ID, member *discord.Member) *user {
	return &user{m: m, id: id, member: member}
}

// may reports whether u may use t: everyone may use a tag without allowed roles; a restricted
// one, members holding one of its roles and holders of tags.manage.
func (u *user) may(t *entry) bool {
	if len(t.roles) == 0 {
		return true
	}
	if u.member != nil {
		for _, r := range u.member.RoleIDs {
			if _, ok := slices.BinarySearch(t.roles, r); ok {
				return true
			}
		}
	}
	return u.manager()
}

// manager reports whether u holds tags.manage, from the caches (the event's or interaction's
// member roles, the cached guild's owner and roles' permissions). A guild or role the cache
// lacks reads as not holding it: using a restricted tag is a privilege, never granted to a
// member the rule can't be applied to (ADR 0018 §9); the miss is counted.
func (u *user) manager() bool {
	if u.known {
		return u.isMgr
	}
	u.known = true
	mem, err := core.MemberFromCache(u.m.caches, u.m.guild, u.id, u.member)
	if err != nil {
		u.m.accessMisses.Add(1)
		return false
	}
	u.isMgr = u.m.access.Can(mem, CapManage)
	return u.isMgr
}
