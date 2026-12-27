// Package core is the contract between feature modules and the host that runs them
// (ADR 0003): the Module interface and its optional capabilities, the types they use, and
// settings sources. Beyond the contract it holds only the access declarations, the permission and
// hierarchy checks, and field errors (ADR 0003 §1).
//
// A module implements Name and any of the capabilities below, and asserts each one at
// compile time, because a capability whose method signature slips is silently skipped:
//
//	var _ core.Listener = (*Module)(nil)
package core

import (
	"context"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
)

// Module is one feature. Name is the only required method.
type Module interface {
	// Name is stable and unique, [a-z0-9-]: logger tag, settings key, health row, custom-ID
	// prefix.
	Name() string
}

// Commander owns top-level slash commands.
type Commander interface {
	Commands() []Command
}

// Command is one top-level slash command and the handlers for its paths.
type Command struct {
	Create discord.SlashCommandCreate
	// Timeout bounds each interaction; 0 means 30 s (autocomplete always gets 2 s).
	Timeout time.Duration
	// Mount registers one handler per full path of Create ("/tag", "/tag/create", …) and
	// its autocomplete, nothing else: components and modals go in Components. The host fails
	// registration unless each path reaches the handler registered for exactly that path, no
	// earlier command or module takes it, and no route takes a module's components. Mount
	// may not use the router's Mount or With: the host must see every pattern.
	Mount func(r handler.Router)
	// Caps gates every full command path ("/tags/create") on a capability, or marks it
	// Public; the host checks it before the handler runs, for the command and its
	// autocomplete (ADR 0018 §1). Register fails for a path with no entry, a key that is none
	// of the command's paths, and a capability nobody declared.
	Caps map[string]CapID
	// Offered says of a path whether the command can do anything with the settings in force. Without an
	// entry a path always can. While it is false the path isn't in Discord's list (cmdsync), but
	// stays mounted: a member with the old list still gets the handler's answer. For what a setting
	// switches off or leaves out, not for a passing failure. Called every few seconds, so
	// from memory only. Register fails for a key that is none of the command's paths.
	Offered map[string]func() bool
}

// MessageCommander owns message context-menu commands (ADR 0022 §1).
type MessageCommander interface {
	MessageCommands() []MessageCommand
}

// MessageCommand is one message context-menu command. Its path is "/" + Create.Name.
type MessageCommand struct {
	// Create.Name is the English name, a code constant: the route path and Caps key.
	// NameLocalizations come from the catalog. Register fails for a name that is empty,
	// padded with white space, over 32 characters, holds a "/" or is a "{var}", for one whose
	// path is a slash command's root, and for a sixth message command (Discord's limit).
	Create discord.MessageCommandCreate
	// Timeout bounds each interaction; 0 means 30 s, as Command.Timeout.
	Timeout time.Duration
	// Handle runs the command; the host mounts it at the path itself.
	Handle handler.MessageCommandHandler
	// Cap gates the path on a capability or Public, as a Command's Caps entry.
	Cap CapID
	// Offered is a Command's Offered entry for the path; nil: always.
	Offered func() bool
}

// Interactive owns components and modals. The host mounts it under "/<name>", so its custom
// IDs are "/<name>/…" by construction and a pattern "/again" matches "/<name>/again".
type Interactive interface {
	// Components registers the module's components and modals; it may not use the router's
	// Mount or With.
	Components(r handler.Router)
	// ComponentCaps gates every pattern Components registers (buttons, select menus,
	// modals), keyed by the pattern as registered below the module's "/<name>" mount
	// ("/edit/{id}/{since}"), on a capability or Public. Register fails for a pattern with no
	// entry, an entry matching no pattern, an undeclared capability, and two entries that
	// overlap as prefixes with different capabilities.
	ComponentCaps() map[string]CapID
}

// Listener subscribes to gateway events with On. A module that is also a Trigger gets each
// guild message on both paths, concurrently: its GuildMessageCreate handler is an observer.
type Listener interface {
	Listen(s *Subscriptions)
}

// Trigger is a step in the message chain, which decides who answers a guild message. Every
// registered Trigger must be in the chain the host is given.
type Trigger interface {
	OnMessage(ctx context.Context, m *Message) (Verdict, error)
}

// Worker runs background jobs for the process lifetime.
type Worker interface {
	Jobs() []Job
}

// Drainer is a module with work queued past its handlers (an actionq.Queue). The host calls
// Drain after its shards, interactions and jobs have returned, or after it gave up on them at
// Shutdown's deadline, with Shutdown's ctx, concurrently with the other Drainers. Drain runs or
// drops what is queued, and returns by ctx's deadline (at once when ctx has ended); the host
// gives up on one still running half a second past it, naming it in Shutdown's error. It may
// post to logpost but never enqueue into another Drainer.
type Drainer interface {
	Drain(ctx context.Context) error
}

// DropObserver is told when the host dropped protected events meant for it (ADR 0014 G17):
// once per period of drops, from a goroutine of the host's, never the gateway loop, and once
// at shutdown. Like a handler it may only hand work off (ADR 0014 §1): a blocking observer
// stalls Shutdown before every Drainer's Drain.
type DropObserver interface {
	EventsDropped(ctx context.Context, d EventDrops)
}

// EventDrops is one notice of events the host dropped for a module.
type EventDrops struct {
	// Since and Last are the period's first and last protected drop; zero when only Discarded
	// is set.
	Since, Last time.Time
	// Events maps a supported event's name (GuildMessageDelete, GuildMemberLeave, …) to the
	// protected events of that type dropped in the period. Content events (message creates
	// and edits, reactions) are never counted.
	Events map[string]int64
	// Discarded, at shutdown only, counts the events of any type the host discarded unhandled
	// when it missed its deadline: a lower bound, since shards coming free keep discarding.
	Discarded int64
}

// Limited sets a module's dispatch limits; without it the host's defaults apply.
type Limited interface {
	Limits() Limits
}

// Limits bound a module's calls. Zero values mean the host's defaults.
type Limits struct {
	// Timeout bounds each handler, chain step and component call, from when it starts (time
	// spent queued costs none); default 30 s. A Command's own Timeout wins for its
	// interactions.
	Timeout time.Duration
	// Shards is the number of goroutines for the module's subscriptions, overriding
	// host.Config.Shards.
	Shards int
	// QueueBytes bounds the estimated size of the events the module's shards hold, the
	// running ones included, split evenly over its shards; it overrides
	// host.Config.MaxQueueBytes. Registering fails when a shard's part can't hold the largest
	// estimate of an event the module subscribes to.
	QueueBytes int64
}

// Reporter contributes to /status and the dashboard.
type Reporter interface {
	Health(ctx context.Context) Health
}

// Permissioned declares the server permissions a module needs from Discord (ADR 0009). The
// bot's required set, which its invite link asks for and its permissions row checks, is the
// union over the registered modules. The answer is fixed: it doesn't depend on settings, so the
// invite link stays the same and `kei-kun invite` needs no database.
type Permissioned interface {
	Permissions() discord.Permissions
}

// NativeCases says who posts the bans, unbans, kicks and timeouts done outside the bot (ADR 0025
// §9): while Active, each opens a case, whose post is the one in the mod log.
type NativeCases interface {
	Active() bool
}
