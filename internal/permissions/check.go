package permissions

import (
	"context"
	"strings"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
)

// Membership is whether the bot is in the server, as the gateway last said.
type Membership int

// Memberships.
const (
	// MembershipUnknown: no READY yet.
	MembershipUnknown Membership = iota
	// MembershipIn: the server is cached, listed in READY and not yet sent, or unavailable in an
	// outage.
	MembershipIn
	// MembershipOut: after READY, none of those (READY didn't list it, or a GUILD_DELETE removed
	// it; gwext reconciles the cache on both).
	MembershipOut
)

// required is the bot's required set (host.Host): Permissions, every module's, which the invite
// link grants; ActivePermissions, those of the modules that aren't Off (ADR 0020 §1), which the
// check compares with the bot's.
type required interface {
	Permissions() discord.Permissions
	ActivePermissions() discord.Permissions
}

// guildCache is the caches the check reads: the bot's member and roles, and whether the server
// is listed but not yet sent (after READY) or unavailable (an outage).
type guildCache interface {
	core.RoleCache
	IsGuildUnready(guildID snowflake.ID) bool
	IsGuildUnavailable(guildID snowflake.ID) bool
}

// identity is the bot's own user ID (the client); it is 0 until READY, so read it per use.
type identity interface {
	ID() snowflake.ID
}

// Report is the bot's permissions against its required set.
type Report struct {
	// Server is whether the bot is in the server, from the caches.
	Server Membership
	// Checked is false while the caches can't tell: before the server or the bot's member and
	// roles are cached, or when the bot isn't in the server.
	Checked bool
	// Missing names the permissions of the modules that aren't Off the bot lacks, in display
	// order (core.PermissionNames); nil when it lacks none or Checked is false.
	Missing []string
	// InviteURL adds the bot with the whole required set, Off modules' too (InviteURL).
	InviteURL string
	// role is the name of the bot's managed role while turning a missing permission on there helps;
	// "" otherwise.
	role string
	// problem is what health says while Checked is false.
	problem core.Problem
}

// Check is the permissions module: its health row compares the bot's server-wide permissions
// with the required set, computed from the caches on every call.
type Check struct {
	appID   snowflake.ID
	guildID snowflake.ID
	need    required
	caches  guildCache
	self    identity
}

var _ core.Reporter = (*Check)(nil)

// NewCheck returns the module for the application appID in guildID: need is the required set
// (the host), caches and self give the bot's own member.
func NewCheck(appID, guildID snowflake.ID, need required, caches guildCache, self identity) *Check {
	return &Check{appID: appID, guildID: guildID, need: need, caches: caches, self: self}
}

// Name implements core.Module.
func (c *Check) Name() string { return "permissions" }

// Report compares the bot's permissions with the required set now.
func (c *Check) Report() Report {
	need := c.need.ActivePermissions()
	r := Report{InviteURL: InviteURL(c.appID, c.guildID, c.need.Permissions()), Server: MembershipIn}
	notRead := core.Problem{State: core.StateDegraded, Text: msgHealthNotRead()}
	self := c.self.ID()
	if _, ok := c.caches.Guild(c.guildID); !ok {
		switch {
		case self == 0:
			r.Server = MembershipUnknown
			r.problem = notRead
		case c.caches.IsGuildUnready(c.guildID) || c.caches.IsGuildUnavailable(c.guildID):
			r.problem = notRead
		default:
			r.Server = MembershipOut
			r.problem = core.Problem{
				State: core.StateDegraded, Text: msgHealthNotInServer(), Fix: &core.Fix{Invite: r.InviteURL, Join: true},
			}
		}
		return r
	}
	if self == 0 { // cached before READY: only in tests
		r.Server = MembershipUnknown
		r.problem = notRead
		return r
	}
	have, err := core.EffectivePermissions(c.caches, c.guildID, self)
	if err != nil {
		r.problem = notRead
		return r
	}
	missing := need.Remove(have)
	r.Checked = true
	r.Missing = core.PermissionNames(missing)
	// A role that has them all already leaves only a timeout, which ends by itself.
	if role, ok := c.managedRole(self); ok && missing.Remove(role.Permissions) != 0 {
		r.role = role.Name
	}
	return r
}

// managedRole is the role Discord made for the bot when it was added; false when it was added
// without permissions and has none.
func (c *Check) managedRole(self snowflake.ID) (discord.Role, bool) {
	m, ok := c.caches.Member(c.guildID, self)
	if !ok {
		return discord.Role{}, false
	}
	for _, id := range m.RoleIDs {
		if r, ok := c.caches.Role(c.guildID, id); ok && r.Tags != nil && r.Tags.BotID != nil && *r.Tags.BotID == self {
			return r, true
		}
	}
	return discord.Role{}, false
}

// Health implements core.Reporter: OK with every required permission; Degraded with the missing
// ones and the role to turn them on in, while the bot isn't in the server, with the link that adds
// it, or while the caches can't tell. A missing one has no link: the invite screen doesn't change the
// role of a bot that is in the server.
func (c *Check) Health(context.Context) core.Health {
	var h core.Health
	r := c.Report()
	switch {
	case !r.Checked:
		h.Add(r.problem)
	case len(r.Missing) > 0:
		text := msgHealthMissing(strings.Join(r.Missing, ", "))
		if r.role != "" {
			text = msgHealthMissingInRole(strings.Join(r.Missing, ", "), r.role)
		}
		h.Add(core.Problem{State: core.StateDegraded, Text: text})
	}
	return h
}
