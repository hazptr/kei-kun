// Package cmdsync registers the bot's slash and message commands as guild commands for the bound server.
// Its job compares what Discord should have (listing.go) with what Discord last accepted, and registers
// the commands when they differ: once the server's roles are cached after a start, after the bot was
// added again, and once settings or roles change which commands there should be or whom they are
// shown to. A registration that fails is tried again until it lands. Meanwhile, and while Discord refuses
// the bot access, the bot stays up and is Degraded.
package cmdsync

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discorderr"
	"github.com/hazptr/kei-kun/internal/permissions"
	"github.com/hazptr/kei-kun/internal/restlimit"
)

// setter replaces the application's guild commands (the client's Rest).
type setter interface {
	SetGuildCommands(appID, guildID snowflake.ID, cmds []discord.ApplicationCommandCreate,
		opts ...rest.RequestOpt) ([]discord.ApplicationCommand, error)
}

// registry is the host's slash and message commands, whether each command path is offered now and the
// capability gating it, and the required permissions (host.Host).
type registry interface {
	Commands() []discord.ApplicationCommandCreate
	Offered(path string) bool
	CommandCap(path string) (core.CapID, bool)
	Permissions() discord.Permissions
}

// catalog is the declared capabilities and whom each is granted to (access.Service).
type catalog interface {
	Capability(c core.CapID) (core.Capability, bool)
	GrantedTo(c core.CapID) (roles []snowflake.ID, everyone, hand bool)
}

// serverCache is the server and its roles (the client's Caches).
type serverCache interface {
	Guild(guildID snowflake.ID) (discord.CacheGuild, bool)
	Role(guildID, roleID snowflake.ID) (discord.Role, bool)
}

// membership is whether the bot is in the server (permissions.Check).
type membership interface {
	Report() permissions.Report
}

// State is the commands' registration as last seen. The zero State is not registered yet.
type State struct {
	// Registered is set while Discord has the commands.
	Registered bool
	// NotInServer is set while the bot isn't in the server or Discord refuses it access.
	NotInServer bool
	// Failed is set after any other failure, with Cause, Discord's message; "" when it didn't
	// answer.
	Failed bool
	// Outdated is set beside Registered while a change of the commands didn't go through, with Cause.
	Outdated bool
	// Limited is set beside Registered while a change waits for the daily limit (maxChanges).
	Limited bool
	// Refused is set beside Failed or Outdated when Discord refused the commands for what is in them,
	// which only another version of the bot changes.
	Refused bool
	Cause   string
	// Retry is the next try, zero for none.
	Retry time.Time
}

// Module registers the commands. Create it with New.
type Module struct {
	rest    setter
	appID   snowflake.ID
	guildID snowflake.ID
	host    registry
	caps    catalog
	cache   serverCache
	perms   membership
	log     *slog.Logger
	// wake asks the job to check the commands now; one wake waits at most.
	wake chan struct{}

	mu    sync.Mutex
	state State
	// sent are the commands Discord last accepted; nil when it has none that are known of: before
	// the first registration, and once the bot left the server or lost access to it.
	sent map[string]entry
	// joined is when the bot was added to the server, zero while that isn't known.
	joined time.Time
	// stay counts the times sent was forgotten, so a registration that a removal overtook isn't recorded.
	stay int
}

var (
	_ core.Listener = (*Module)(nil)
	_ core.Worker   = (*Module)(nil)
	_ core.Reporter = (*Module)(nil)
	_ core.Limited  = (*Module)(nil)
)

// New returns the module for the application appID in guildID, registering h's commands
// through r, which must hand a 429 back rather than wait it out (restlimit.NoRetry): those offered now,
// each one's visibility derived from caps and the roles in cache (listing).
// perms tells whether the bot is in the server at all.
func New(r setter, appID, guildID snowflake.ID, h registry, caps catalog, cache serverCache, perms membership, log *slog.Logger) *Module {
	return &Module{
		rest: r, appID: appID, guildID: guildID, host: h, caps: caps, cache: cache, perms: perms,
		wake: make(chan struct{}, 1), log: log.With(slog.String("module", "cmdsync")),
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

// Jobs implements core.Worker: job sync registers the commands when they aren't what Discord has.
func (m *Module) Jobs() []core.Job {
	return []core.Job{{Name: "sync", Run: m.run}}
}

// run checks the commands at once, on each wake and every checkEvery, until ctx ends.
func (m *Module) run(ctx context.Context) error {
	t := time.NewTicker(checkEvery)
	defer t.Stop()
	var c changes
	for {
		m.check(ctx, &c)
		select {
		case <-ctx.Done():
			return nil
		case <-m.wake:
		case <-t.C:
		}
	}
}

// wakeJob asks the job to check the commands now; a wake already waiting covers this one.
func (m *Module) wakeJob() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// Listen implements core.Listener, keyed by the guild: a GuildJoin and a GuildReady, which come once
// the roles are cached, wake the job; a GuildLeave (removed from the server) marks the commands not in
// the server.
func (m *Module) Listen(s *core.Subscriptions) {
	core.On(s, func(e *events.GuildJoin) snowflake.ID { return e.GuildID },
		func(context.Context, *events.GuildJoin) error {
			m.wakeJob()
			return nil
		})
	core.On(s, func(e *events.GuildReady) snowflake.ID { return e.GuildID },
		func(context.Context, *events.GuildReady) error {
			m.wakeJob()
			return nil
		})
	core.On(s, func(e *events.GuildLeave) snowflake.ID { return e.GuildID },
		func(ctx context.Context, _ *events.GuildLeave) error {
			m.mu.Lock()
			m.forget(State{NotInServer: true})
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

// Health implements core.Reporter: OK while the commands are registered as they should be; Down when Discord
// refuses them for what is in them, which nothing but another version cures; otherwise Degraded, with
// the invite link when Discord refused the bot access, or with the last failure, and the next try.
func (m *Module) Health(context.Context) core.Health {
	var h core.Health
	st := m.State()
	p := core.Problem{State: core.StateDegraded, Text: msgHealthPending(), Retry: st.Retry}
	if st.Refused {
		p.State = core.StateDown
	}
	switch {
	case st.Limited:
		p.Text = msgHealthLimited()
	case st.Outdated && st.Cause == "":
		p.Text = msgHealthOutdatedNoAnswer()
	case st.Outdated:
		p.Text = msgHealthOutdated(st.Cause)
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

// cause is Discord's message for a REST error, "" for any other. A call held back is still within the
// wait of an earlier 429.
func cause(err error) string {
	if errors.Is(err, restlimit.ErrNotSent) {
		return "HTTP 429"
	}
	if re, ok := errors.AsType[*rest.Error](err); ok {
		return re.Message
	}
	return ""
}

// refused reports whether Discord refused the commands for what is in them (HTTP 400).
func refused(err error) bool {
	return discorderr.Classify(err).Status == http.StatusBadRequest && !NotInGuild(err)
}

// refusal is Discord's reason for refusing cmds (refused): the first field it names, by its command, and
// what is wrong with it, else its message.
func refusal(err error, cmds []discord.ApplicationCommandCreate) string {
	var path []string
	var text string
	if re, ok := errors.AsType[*rest.Error](err); ok && re != nil {
		var fields map[string]any
		if json.Unmarshal(re.Errors, &fields) == nil {
			path, text = firstError(nil, fields)
		}
	}
	switch {
	case text == "":
		return cmp.Or(cause(err), "HTTP 400")
	case len(path) == 0:
		return text
	}
	if i, err := strconv.Atoi(path[0]); err == nil && i >= 0 && i < len(cmds) {
		path[0] = cmds[i].CommandName()
	}
	return strings.Join(path, ".") + ": " + text
}

// firstError is the first message in a form error's fields, by name, and the path to it.
func firstError(path []string, fields map[string]any) (at []string, text string) {
	if list, ok := fields["_errors"].([]any); ok && len(list) > 0 {
		if e, ok := list[0].(map[string]any); ok {
			text, _ = e["message"].(string)
		}
		return path, text
	}
	for _, k := range slices.Sorted(maps.Keys(fields)) {
		if sub, ok := fields[k].(map[string]any); ok {
			if at, text = firstError(append(slices.Clone(path), k), sub); text != "" {
				return at, text
			}
		}
	}
	return nil, ""
}

// NotInGuild reports whether err is Discord refusing a guild request for want of access:
// Missing Access or Unknown Guild.
func NotInGuild(err error) bool {
	var re *rest.Error
	return errors.As(err, &re) &&
		(re.Code == rest.JSONErrorCodeMissingAccess || re.Code == rest.JSONErrorCodeUnknownGuild)
}
