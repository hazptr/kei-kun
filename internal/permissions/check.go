package permissions

import (
	"context"
	"strings"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
)

// Health detail lines and field names.
const (
	detailNoServer = "Server not cached"
	detailNoMember = "Bot member not cached"
	fieldMissing   = "Missing"
	fieldInvite    = "Invite"
)

// required is the bot's required set (host.Host's Permissions).
type required interface {
	Permissions() discord.Permissions
}

// identity is the bot's own user ID (the client); it is 0 until READY, so read it per use.
type identity interface {
	ID() snowflake.ID
}

// Report is the bot's permissions against its required set.
type Report struct {
	// Checked is false while the caches can't tell: before the server or the bot's member and
	// roles are cached, or when the bot isn't in the server.
	Checked bool
	// Missing names the required permissions the bot lacks, in display order (core.PermissionNames); nil
	// when it lacks none or Checked is false.
	Missing []string
	// InviteURL grants the required set (InviteURL).
	InviteURL string
	// detail is the health row's detail when Checked is false.
	detail string
}

// Check is the permissions module: its health row compares the bot's server-wide permissions
// with the required set, computed from the caches on every call.
type Check struct {
	appID   snowflake.ID
	guildID snowflake.ID
	need    required
	caches  core.RoleCache
	self    identity
}

var _ core.Reporter = (*Check)(nil)

// NewCheck returns the module for the application appID in guildID: need is the required set
// (the host), caches and self give the bot's own member.
func NewCheck(appID, guildID snowflake.ID, need required, caches core.RoleCache, self identity) *Check {
	return &Check{appID: appID, guildID: guildID, need: need, caches: caches, self: self}
}

// Name implements core.Module.
func (c *Check) Name() string { return "permissions" }

// Report compares the bot's permissions with the required set now.
func (c *Check) Report() Report {
	need := c.need.Permissions()
	r := Report{InviteURL: InviteURL(c.appID, c.guildID, need)}
	if _, ok := c.caches.Guild(c.guildID); !ok {
		r.detail = detailNoServer
		return r
	}
	self := c.self.ID()
	if self == 0 {
		r.detail = detailNoMember
		return r
	}
	have, err := core.EffectivePermissions(c.caches, c.guildID, self)
	if err != nil {
		r.detail = detailNoMember
		return r
	}
	r.Checked = true
	r.Missing = core.PermissionNames(need.Remove(have))
	return r
}

// Health implements core.Reporter: OK with every required permission; Degraded with the
// missing ones and the invite link, or while the caches can't tell.
func (c *Check) Health(context.Context) core.Health {
	r := c.Report()
	switch {
	case !r.Checked:
		return core.Health{State: core.StateDegraded, Detail: r.detail, Fields: []core.Field{
			{Name: fieldInvite, Value: r.InviteURL},
		}}
	case len(r.Missing) > 0:
		return core.Health{State: core.StateDegraded, Fields: []core.Field{
			{Name: fieldMissing, Value: strings.Join(r.Missing, ", ")},
			{Name: fieldInvite, Value: r.InviteURL},
		}}
	default:
		return core.Health{State: core.StateOK}
	}
}
