package cmdsync

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/omit"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discorderr"
	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/permissions"
)

const (
	// checkEvery is how often the job compares the commands with the registered ones. Another list is
	// registered once two checks in a row found it, so a burst of changes makes one registration.
	checkEvery = 5 * time.Second
	// maxChanges is how many changes are registered in a day: Discord lets 200 commands be created in
	// one, and a change may bring back several.
	maxChanges = 40
	// callTimeout bounds one try, the wait for a rate limit included.
	callTimeout = 30 * time.Second
	// failedGap is the wait after a failed try once retryDelays are used up.
	failedGap = 10 * time.Minute
)

// retryDelays are the waits after the first failed tries in a row.
func retryDelays() []time.Duration { return []time.Duration{20 * time.Second, 40 * time.Second} }

// entry is what can change of a registered command.
type entry struct {
	paths string // the paths offered, one a line
	// hidden is whether Discord shows it only to holders of perms (default_member_permissions), 0
	// for administrators only.
	hidden bool
	perms  discord.Permissions
}

// changes is what the job remembers between two checks of the commands.
type changes struct {
	stay  int              // the module's, when tries and next were set
	seen  map[string]entry // the change found last time; nil: none
	made  []time.Time      // when changes were registered, the last day's
	tries int              // failed in a row
	next  time.Time        // nothing is sent before
}

// check registers the commands when they aren't what Discord last accepted, or when the last try failed:
// it may have landed. What Discord accepted once is replaced by a list found twice in a row, at most
// maxChanges times a day. Nothing is sent out of the server or while the roles aren't cached.
func (m *Module) check(ctx context.Context, c *changes) {
	if m.perms.Report().Server == permissions.MembershipOut {
		m.out(ctx)
		return
	}
	cmds, as, known := m.listing()
	if !known {
		c.seen = nil
		return
	}
	stay, sent := m.accepted()
	if c.stay != stay {
		*c = changes{stay: stay, made: c.made}
	}
	now := time.Now()
	c.made = slices.DeleteFunc(c.made, func(t time.Time) bool { return now.Sub(t) >= duration.Day })
	change := sent != nil
	switch {
	case change && c.tries == 0 && maps.Equal(as, sent):
		c.seen = nil
		m.record(stay, State{Registered: true})
	case change && !maps.Equal(as, c.seen):
		c.seen = as
	case now.Before(c.next):
	case change && len(c.made) >= maxChanges:
		m.record(stay, State{Registered: true, Limited: true, Retry: c.made[0].Add(duration.Day)})
	default:
		m.set(ctx, c, cmds, as)
	}
}

// accepted is what Discord last accepted (sent), forgotten when the bot was added to the server again since,
// and the stay it belongs to.
func (m *Module) accepted() (stay int, sent map[string]entry) {
	g, _ := m.cache.Guild(m.guildID)
	m.mu.Lock()
	defer m.mu.Unlock()
	if !g.JoinedAt.IsZero() && !g.JoinedAt.Equal(m.joined) {
		if !m.joined.IsZero() {
			m.forget(State{})
		}
		m.joined = g.JoinedAt
	}
	return m.stay, m.sent
}

// forget drops what Discord accepted, which is gone with the bot's place in the server. m.mu is held.
func (m *Module) forget(st State) {
	m.state, m.sent = st, nil
	m.stay++
}

// record sets the state, unless what Discord accepted was forgotten since stay.
func (m *Module) record(stay int, st State) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stay == stay {
		m.state = st
	}
}

// out marks the bot not in the server, with one warning.
func (m *Module) out(ctx context.Context) {
	m.mu.Lock()
	known := m.state.NotInServer
	if !known {
		m.forget(State{NotInServer: true})
	}
	m.mu.Unlock()
	if !known {
		m.warnAccess(ctx)
	}
}

func (m *Module) warnAccess(ctx context.Context) {
	m.log.WarnContext(ctx, "not in the server or the bot lacks the applications.commands scope",
		slog.Uint64("guild_id", uint64(m.guildID)), slog.String("invite_url", m.invite()))
}

// set replaces the server's commands with cmds, one try, and records the outcome in the state and in c.
// The next try after a failure waits longer each time, and at least as long as Discord asked.
func (m *Module) set(ctx context.Context, c *changes, cmds []discord.ApplicationCommandCreate, as map[string]entry) {
	call, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	_, err := m.rest.SetGuildCommands(m.appID, m.guildID, cmds, rest.WithCtx(call))
	if ctx.Err() != nil && err != nil {
		return // stopping: the next start registers them
	}
	c.tries++
	if err == nil {
		m.log.InfoContext(ctx, "commands registered", slog.Int("commands", len(cmds)), slog.Int("try", c.tries))
		c.seen, c.tries, c.next = nil, 0, time.Time{}
		if !m.accept(c.stay, as) {
			return
		}
		if c.made = append(c.made, time.Now()); len(c.made) == maxChanges {
			m.log.WarnContext(ctx, "last change of the commands for a day", slog.Int("changes", maxChanges))
		}
		return
	}
	wait := failedGap
	if d := retryDelays(); c.tries <= len(d) {
		wait = d[c.tries-1]
	}
	wait = max(wait, discorderr.RetryAfter(err))
	c.next = time.Now().Add(wait)
	level := slog.LevelWarn
	if c.tries == len(retryDelays())+1 || refused(err) {
		level = slog.LevelError
	}
	m.log.Log(ctx, level, "register commands failed", slog.Int("try", c.tries), slog.Duration("retry_in", wait), slog.Any("err", err))
	if m.failed(c, cmds, err) {
		m.warnAccess(ctx)
	}
}

// accept records that Discord accepted as, unless the bot was removed since stay, and reports whether
// it replaces a list accepted before.
func (m *Module) accept(stay int, as map[string]entry) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	change := m.sent != nil
	if m.stay == stay {
		m.state, m.sent = State{Registered: true}, as
	}
	return change
}

// failed records a failed try, and reports whether it is the first one refused for want of access.
// After any other failure the commands Discord accepted before are still there.
func (m *Module) failed(c *changes, cmds []discord.ApplicationCommandCreate, err error) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stay != c.stay {
		return false
	}
	first := !m.state.NotInServer
	switch {
	case NotInGuild(err):
		m.state, m.sent = State{NotInServer: true, Retry: c.next}, nil
		return first
	case m.sent != nil:
		m.state = State{Registered: true, Outdated: true, Cause: cause(err), Retry: c.next}
	default:
		m.state = State{Failed: true, Cause: cause(err), Retry: c.next}
	}
	if refused(err) {
		m.state.Refused, m.state.Cause = true, refusal(err, cmds)
	}
	return false
}

// Commands are the host's slash and message commands as they are registered now (listing).
func (m *Module) Commands() []discord.ApplicationCommandCreate {
	cmds, _, _ := m.listing()
	return cmds
}

// PickerCaps are the capabilities gating a command Discord's picker hides, each with the permissions
// it is shown to (Administrator for administrators only), which the Access page notes.
func (m *Module) PickerCaps() map[core.CapID][]discord.Permissions {
	cmds, as, _ := m.listing()
	out := map[core.CapID][]discord.Permissions{}
	for _, c := range cmds {
		e := as[c.CommandName()]
		if !e.hidden {
			continue
		}
		if e.perms == 0 {
			e.perms = discord.PermissionAdministrator
		}
		for _, path := range commandPaths(c) {
			if id, ok := m.host.CommandCap(path); ok && !slices.Contains(out[id], e.perms) {
				out[id] = append(out[id], e.perms)
			}
		}
	}
	return out
}

// listing is the commands as Discord should have them now, and by name what can change of each: only
// the paths offered (core.Command.Offered), and whom Discord should show a command to (ADR 0018 §6).
// One whose every path needs one and the same permission is for its holders; any other has a
// stand-in. known is false while the roles aren't cached: what depends on them is then as last
// registered, or visible.
func (m *Module) listing() (cmds []discord.ApplicationCommandCreate, as map[string]entry, known bool) {
	everyone, known := m.cache.Role(m.guildID, m.guildID)
	m.mu.Lock()
	sent := m.sent
	m.mu.Unlock()
	cmds, as = []discord.ApplicationCommandCreate{}, map[string]entry{}
	for _, all := range m.host.Commands() {
		c, ok := m.offered(all)
		if !ok {
			continue
		}
		name, paths := c.CommandName(), commandPaths(c)
		perms, hidden := m.required(paths)
		switch {
		case hidden:
		case known:
			perms, hidden = m.standIn(paths, everyone)
		default:
			perms, hidden = sent[name].perms, sent[name].hidden
		}
		if hidden {
			c = shownTo(c, perms)
		}
		cmds = append(cmds, c)
		as[name] = entry{paths: strings.Join(paths, "\n"), hidden: hidden, perms: perms}
	}
	return cmds, as, known
}

// offered is c without the subcommands that aren't offered; false when nothing is left of it.
func (m *Module) offered(c discord.ApplicationCommandCreate) (discord.ApplicationCommandCreate, bool) {
	slash, ok := c.(discord.SlashCommandCreate)
	base := "/" + c.CommandName()
	if !ok || slices.Equal(commandPaths(c), []string{base}) {
		return c, m.host.Offered(base)
	}
	var left []discord.ApplicationCommandOption
	for _, o := range slash.Options {
		switch o := o.(type) {
		case discord.ApplicationCommandOptionSubCommand:
			if m.host.Offered(base + "/" + o.Name) {
				left = append(left, o)
			}
		case discord.ApplicationCommandOptionSubCommandGroup:
			o.Options = slices.DeleteFunc(slices.Clone(o.Options), func(sub discord.ApplicationCommandOptionSubCommand) bool {
				return !m.host.Offered(base + "/" + o.Name + "/" + sub.Name)
			})
			if len(o.Options) > 0 {
				left = append(left, o)
			}
		default: // Discord takes no other option beside subcommands
		}
	}
	slash.Options = left
	return slash, len(left) > 0
}

// shownTo is c with perms as its default_member_permissions.
func shownTo(c discord.ApplicationCommandCreate, perms discord.Permissions) discord.ApplicationCommandCreate {
	switch c := c.(type) {
	case discord.SlashCommandCreate:
		c.DefaultMemberPermissions = omit.NewPtr(perms)
		return c
	case discord.MessageCommandCreate:
		c.DefaultMemberPermissions = omit.NewPtr(perms)
		return c
	}
	return c
}

// commandPaths are c's paths as the host gates them: "/<name>/<sub>" and "/<name>/<group>/<sub>" for a
// slash command's subcommands, "/<name>" for one without and for a message command.
func commandPaths(c discord.ApplicationCommandCreate) []string {
	base := "/" + c.CommandName()
	var out []string
	if c, ok := c.(discord.SlashCommandCreate); ok {
		for _, o := range c.Options {
			switch o := o.(type) {
			case discord.ApplicationCommandOptionSubCommand:
				out = append(out, base+"/"+o.Name)
			case discord.ApplicationCommandOptionSubCommandGroup:
				for _, sub := range o.Options {
					out = append(out, base+"/"+o.Name+"/"+sub.Name)
				}
			default: // a plain option: the command itself is the path
			}
		}
	}
	if len(out) == 0 {
		out = []string{base}
	}
	return out
}

// required is the one Permission the Required capabilities gating every path in paths share;
// false when a path is ungated or Public, its capability undeclared or without a required
// permission, or two paths' permissions differ.
func (m *Module) required(paths []string) (discord.Permissions, bool) {
	var perm discord.Permissions
	for _, p := range paths {
		c, ok := m.host.CommandCap(p)
		if !ok || c == core.Public {
			return 0, false
		}
		cp, ok := m.caps.Capability(c)
		if !ok || !cp.Required || cp.Permission == 0 || perm != 0 && cp.Permission != perm {
			return 0, false
		}
		perm = cp.Permission
	}
	return perm, perm != 0
}

// standIns are the permissions that may stand for a grant to roles, in the order they are tried: what
// moderators' roles usually hold and members' don't.
func standIns() []discord.Permissions {
	return []discord.Permissions{
		discord.PermissionManageMessages, discord.PermissionModerateMembers, discord.PermissionKickMembers,
		discord.PermissionBanMembers, discord.PermissionManageChannels, discord.PermissionManageRoles,
		discord.PermissionManageGuild,
	}
}

// standIn is the first of standIns that everyone who may use one of paths holds and @everyone doesn't;
// 0 when only administrators may use them. False, visible to everyone: a path is ungated, Public
// or granted to @everyone, or no permission fits, as nobody who may use a command may lose it.
func (m *Module) standIn(paths []string, everyone discord.Role) (discord.Permissions, bool) {
	fits := slices.DeleteFunc(standIns(), func(p discord.Permissions) bool { return holds(everyone, p) })
	adminsOnly := true
	for _, path := range paths {
		id, ok := m.host.CommandCap(path)
		if !ok || id == core.Public {
			return 0, false
		}
		cp, ok := m.caps.Capability(id)
		if !ok {
			return 0, false
		}
		ids, all, hand := m.caps.GrantedTo(id)
		if all {
			return 0, false
		}
		if roles := m.existing(ids); len(roles) > 0 || hand {
			adminsOnly = false
			fits = slices.DeleteFunc(fits, func(p discord.Permissions) bool { return !allHold(&cp, roles, hand, p) })
		}
	}
	switch {
	case adminsOnly:
		return 0, true
	case len(fits) == 0:
		return 0, false
	}
	return fits[0], true
}

// existing are the roles of ids. The cache holds every role of the server: one it lacks is deleted,
// and nobody has it.
func (m *Module) existing(ids []snowflake.ID) []discord.Role {
	out := make([]discord.Role, 0, len(ids))
	for _, id := range ids {
		if r, ok := m.cache.Role(m.guildID, id); ok {
			out = append(out, r)
		}
	}
	return out
}

// allHold is whether everyone who may use cp, granted to roles and by hand, surely holds p.
func allHold(cp *core.Capability, roles []discord.Role, hand bool, p discord.Permissions) bool {
	switch {
	case cp.Required && cp.Permission == p:
		return true
	case hand && cp.Permission != p:
		return false
	}
	return !slices.ContainsFunc(roles, func(r discord.Role) bool { return !holds(r, p) })
}

// holds is whether r alone gives its members p.
func holds(r discord.Role, p discord.Permissions) bool {
	return r.Permissions.Has(p) || r.Permissions.Has(discord.PermissionAdministrator)
}
