package reports

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discorderr"
)

// lookupTimeout bounds a member's lookup, which runs before the modal: Discord waits 3 seconds for that.
const lookupTimeout = 2 * time.Second

// channel is where reports go, by the caches; nil with what is wrong with it. Everyone being able to
// read it counts as wrong: they would see who reported whom. While the server isn't cached there is
// neither.
func (m *Module) channel(set Settings) (discord.GuildChannel, *core.Problem) {
	problem := func(subject core.Value, text core.Msg) *core.Problem {
		return &core.Problem{State: core.StateDegraded, Subject: subject, Text: text, Fix: core.FixSetting(Name, KeyChannel)}
	}
	if set.Channel == 0 {
		return nil, problem(nil, msgHealthNoChannel())
	}
	me, err := core.CachedMember(m.caches, m.guild, m.self.ID())
	if _, ok := m.caches.Guild(m.guild); !ok || err != nil {
		return nil, nil
	}
	ch, ok := m.caches.Channel(set.Channel)
	if !ok || ch.GuildID() != m.guild {
		return nil, problem(nil, msgHealthGone())
	}
	at := core.ChannelID(set.Channel)
	if m.sees(ch, discord.Member{GuildID: m.guild}) {
		return nil, problem(at, msgHealthPublic())
	}
	if missing := Permissions.Remove(m.caches.MemberPermissionsInChannel(ch, me)); missing != 0 {
		return nil, problem(at, msgHealthMissing(strings.Join(core.PermissionNames(missing), ", ")))
	}
	return ch, nil
}

// sees reports whether mem can see ch. A member without roles or an ID is everyone.
func (m *Module) sees(ch discord.GuildChannel, mem discord.Member) bool {
	return m.caches.MemberPermissionsInChannel(ch, mem).Has(discord.PermissionViewChannel)
}

// reads reports whether user can read ch, from the cache or, for a member it doesn't hold, from
// Discord. Who isn't in the server can't.
func (m *Module) reads(ctx context.Context, ch discord.GuildChannel, user snowflake.ID) (bool, error) {
	if mem, err := core.CachedMember(m.caches, m.guild, user); err == nil {
		return m.sees(ch, mem), nil
	}
	ctx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	mem, err := m.rest.GetMember(m.guild, user, rest.WithCtx(ctx))
	switch {
	case discorderr.UnknownMember(err):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("look up the reported member: %w", err)
	}
	mem.GuildID = m.guild
	if _, err := core.MemberFromCache(m.caches, m.guild, user, mem); err != nil {
		return false, fmt.Errorf("reported member: %w", err)
	}
	return m.sees(ch, *mem), nil
}

// pingProblem is why the role can't be pinged in ch; nil for none.
func (m *Module) pingProblem(role snowflake.ID, ch discord.GuildChannel) *core.Problem {
	p := core.Problem{State: core.StateDegraded, Fix: core.FixSetting(Name, keyRole)}
	r, ok := m.caches.Role(m.guild, role)
	if !ok {
		p.Text = msgHealthRoleGone()
		return &p
	}
	me, err := core.CachedMember(m.caches, m.guild, m.self.ID())
	if err != nil || r.Mentionable || m.caches.MemberPermissionsInChannel(ch, me).Has(pingPermission) {
		return nil
	}
	p.Subject, p.Text = core.RoleID(role), msgHealthMissing(core.PermissionName(pingPermission))
	return &p
}
