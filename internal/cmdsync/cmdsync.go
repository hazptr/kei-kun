// Package cmdsync registers the bot's slash and message commands as guild commands for the bound server:
// once at start, and again from its job on each of the server's GUILD_CREATEs (every READY, and
// a join after the bot was added, removed and re-added). A bot whose commands Discord refuses for want
// of access stays up, logs the invite link and reports Degraded until a registration succeeds.
package cmdsync

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/omit"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/permissions"
)

// retryDelays are the waits between a wake's tries: three tries over a minute.
func retryDelays() []time.Duration { return []time.Duration{20 * time.Second, 40 * time.Second} }

// setter replaces the application's guild commands (the client's Rest).
type setter interface {
	SetGuildCommands(appID, guildID snowflake.ID, cmds []discord.ApplicationCommandCreate,
		opts ...rest.RequestOpt) ([]discord.ApplicationCommand, error)
}

// registry is the host's slash and message commands, the capability gating each command path,
// and the required permissions (host.Host).
type registry interface {
	Commands() []discord.ApplicationCommandCreate
	CommandCap(path string) (core.CapID, bool)
	Permissions() discord.Permissions
}

// catalog is the declared capabilities (access.Service).
type catalog interface {
	Capability(c core.CapID) (core.Capability, bool)
}

// membership is whether the bot is in the server (permissions.Check).
type membership interface {
	Report() permissions.Report
}

// State is the commands' registration as last seen.
type State struct {
	// Registered is set once a registration succeeded, until one fails or the bot is removed.
	Registered bool
	// NotInServer is set while the last failure was an access refusal or the bot was removed:
	// it isn't in the server or lacks the applications.commands scope.
	NotInServer bool
	// Failed is set after any other failure, with Cause, Discord's message; "" when it didn't
	// answer.
	Failed bool
	Cause  string
}

// Module registers the commands. Create it with New.
type Module struct {
	rest    setter
	appID   snowflake.ID
	guildID snowflake.ID
	host    registry
	caps    catalog
	perms   membership
	log     *slog.Logger
	// wake asks the job to register the commands, naming the trigger; one wake waits at most.
	wake chan string
	// sleep waits between tries; tests replace it.
	sleep func(ctx context.Context, d time.Duration) error

	mu    sync.Mutex
	state State
	// warned is set once the access refusal was logged, until a registration succeeds.
	warned bool
}

var (
	_ core.Listener = (*Module)(nil)
	_ core.Worker   = (*Module)(nil)
	_ core.Reporter = (*Module)(nil)
	_ core.Limited  = (*Module)(nil)
)

// New returns the module for the application appID in guildID, registering h's commands
// through r (the client's Rest), each command's picker visibility derived from caps (Commands).
// perms tells health whether the bot has to be added to the server or only lacks the scope.
func New(r setter, appID, guildID snowflake.ID, h registry, caps catalog, perms membership, log *slog.Logger) *Module {
	return &Module{
		rest: r, appID: appID, guildID: guildID, host: h, caps: caps, perms: perms, sleep: sleep,
		wake: make(chan string, 1),
		log:  log.With(slog.String("module", "cmdsync")),
	}
}

// Name implements core.Module.
func (m *Module) Name() string { return "cmdsync" }

// State returns the commands' registration as last seen.
func (m *Module) State() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state
}

// Commands are the host's slash and message commands as registered (ADR 0018 §6, ADR 0022 §1):
// a command whose every path (its root, or each subcommand, in groups too) is gated by a Required
// capability, all with one Permission, has default_member_permissions set to that Permission,
// so Discord's picker shows it only to members who may run it by hand; every other command (a
// path ungated or Public, a capability without a required permission, paths that disagree)
// leaves it unset, visible to everyone, the bot's gate refusing whoever lacks the capability.
// Registration is static: a grant change re-registers nothing.
func (m *Module) Commands() []discord.ApplicationCommandCreate {
	cmds := m.host.Commands()
	for i, c := range cmds {
		switch c := c.(type) {
		case discord.SlashCommandCreate:
			if p, ok := m.required(slashPaths(c)); ok {
				c.DefaultMemberPermissions = omit.NewPtr(p)
				cmds[i] = c
			}
		case discord.MessageCommandCreate:
			if p, ok := m.required([]string{"/" + c.Name}); ok {
				c.DefaultMemberPermissions = omit.NewPtr(p)
				cmds[i] = c
			}
		}
	}
	return cmds
}

// PickerCaps are the capabilities gating a command Commands registers with
// default_member_permissions: Discord's picker hides it from members without the capability's
// Permission whoever the capability is granted to (ADR 0018 §6), which the Access page notes.
func (m *Module) PickerCaps() map[core.CapID]bool {
	out := map[core.CapID]bool{}
	mark := func(paths []string) {
		if _, ok := m.required(paths); !ok {
			return
		}
		for _, p := range paths {
			if c, ok := m.host.CommandCap(p); ok {
				out[c] = true
			}
		}
	}
	for _, c := range m.host.Commands() {
		switch c := c.(type) {
		case discord.SlashCommandCreate:
			mark(slashPaths(c))
		case discord.MessageCommandCreate:
			mark([]string{"/" + c.Name})
		}
	}
	return out
}

// slashPaths are a slash command's paths as the host gates them: "/<name>/<sub>" and
// "/<name>/<group>/<sub>" for its subcommands, "/<name>" when it has none.
func slashPaths(c discord.SlashCommandCreate) []string {
	base := "/" + c.Name
	var out []string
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

// Sync registers the commands at start: one try. A refusal with Missing Access or Unknown Guild
// returns nil (the bot stays up and registers them on the server's GUILD_CREATE), after one
// warning with the invite link; any other failure is returned, and ends the start.
func (m *Module) Sync(ctx context.Context) error {
	err := m.set(ctx)
	switch {
	case err == nil:
		return nil
	case NotInGuild(err):
		return nil
	default:
		return fmt.Errorf("register commands: %w", err)
	}
}

// set replaces the guild's commands with the host's once and records the outcome, with the
// warning for the first access refusal.
func (m *Module) set(ctx context.Context) error {
	_, err := m.rest.SetGuildCommands(m.appID, m.guildID, m.Commands(), rest.WithCtx(ctx))
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case err == nil:
		m.state, m.warned = State{Registered: true}, false
		return nil
	case NotInGuild(err):
		m.state = State{NotInServer: true}
		if !m.warned {
			m.warned = true
			m.log.WarnContext(ctx, "not in the server or the bot lacks the applications.commands scope",
				slog.Uint64("guild_id", uint64(m.guildID)), slog.String("invite_url", m.invite()))
		}
	case ctx.Err() == nil:
		m.state = State{Failed: true, Cause: cause(err)}
	}
	return err //nolint:wrapcheck // the callers wrap or log it
}

// Jobs implements core.Worker: job sync registers the commands on each wake.
func (m *Module) Jobs() []core.Job {
	return []core.Job{{Name: "sync", Run: m.run}}
}

// run registers the commands on each wake until ctx ends.
func (m *Module) run(ctx context.Context) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case trigger := <-m.wake:
			m.resync(ctx, trigger)
		}
	}
}

// resync registers the commands for a wake (trigger): up to three tries over a minute, each
// logged. After the last failure the commands stay pending until the next wake; ctx ending
// stops the tries.
func (m *Module) resync(ctx context.Context, trigger string) {
	delays := retryDelays()
	for try := 1; ; try++ {
		err := m.set(ctx)
		switch {
		case err == nil:
			m.log.InfoContext(ctx, "commands registered", slog.String("trigger", trigger), slog.Int("try", try))
			return
		case ctx.Err() != nil:
			return
		case try > len(delays):
			m.log.ErrorContext(ctx, "register commands failed", slog.String("trigger", trigger),
				slog.Int("try", try), slog.Any("err", err))
			return
		}
		wait := delays[try-1]
		m.log.WarnContext(ctx, "register commands failed", slog.String("trigger", trigger), slog.Int("try", try),
			slog.Duration("retry_in", wait), slog.Any("err", err))
		if m.sleep(ctx, wait) != nil {
			return
		}
	}
}

// wakeJob asks the job to register the commands; a wake already waiting covers this one.
func (m *Module) wakeJob(trigger string) {
	select {
	case m.wake <- trigger:
	default:
	}
}

// Listen implements core.Listener, keyed by the guild: a GuildJoin (added while running, or
// again after a removal) and a GuildReady (each IDENTIFY, covering a removal or re-add missed
// while the session was lost) wake the job; a GuildLeave (removed from the server) marks the
// commands not in the server.
func (m *Module) Listen(s *core.Subscriptions) {
	core.On(s, func(e *events.GuildJoin) snowflake.ID { return e.GuildID },
		func(context.Context, *events.GuildJoin) error {
			m.wakeJob("guild_join")
			return nil
		})
	core.On(s, func(e *events.GuildReady) snowflake.ID { return e.GuildID },
		func(context.Context, *events.GuildReady) error {
			m.wakeJob("guild_ready")
			return nil
		})
	core.On(s, func(e *events.GuildLeave) snowflake.ID { return e.GuildID },
		func(ctx context.Context, _ *events.GuildLeave) error {
			m.mu.Lock()
			m.state = State{NotInServer: true}
			m.mu.Unlock()
			m.log.WarnContext(ctx, "removed from the server",
				slog.Uint64("guild_id", uint64(m.guildID)), slog.String("invite_url", m.invite()))
			return nil
		})
}

// queueBytes bounds what the module's shards hold: its guild events are ~5 KiB at most
// (disgo's CacheGuild, without channels, roles or members), so 512 KiB a shard at 8 shards
// (ADR 0014 G9).
const queueBytes = 4 << 20

// Limits implements core.Limited.
func (m *Module) Limits() core.Limits { return core.Limits{QueueBytes: queueBytes} }

// Health implements core.Reporter: OK while the commands are registered; otherwise Degraded, with
// the invite link when Discord refused the bot access, or with the last failure.
func (m *Module) Health(context.Context) core.Health {
	var h core.Health
	st := m.State()
	p := core.Problem{State: core.StateDegraded, Text: msgHealthPending()}
	switch {
	case st.Registered:
		return h
	case st.NotInServer:
		p.Fix = &core.Fix{Invite: m.invite(), Join: m.perms.Report().Server == permissions.MembershipOut}
	case st.Failed && st.Cause == "":
		p.Text = msgHealthNoAnswer()
	case st.Failed:
		p.Text = msgHealthRefused(st.Cause)
	}
	h.Add(p)
	return h
}

// invite is the link that adds the bot with the required permissions.
func (m *Module) invite() string {
	return permissions.InviteURL(m.appID, m.guildID, m.host.Permissions())
}

// cause is Discord's message for a REST error, "" for any other.
func cause(err error) string {
	if re, ok := errors.AsType[*rest.Error](err); ok {
		return re.Message
	}
	return ""
}

// NotInGuild reports whether err is Discord refusing a guild request for want of access:
// Missing Access or Unknown Guild.
func NotInGuild(err error) bool {
	var re *rest.Error
	return errors.As(err, &re) &&
		(re.Code == rest.JSONErrorCodeMissingAccess || re.Code == rest.JSONErrorCodeUnknownGuild)
}

// sleep waits d, or until ctx ends.
func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("wait: %w", ctx.Err())
	case <-t.C:
		return nil
	}
}
