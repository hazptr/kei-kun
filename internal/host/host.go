// Package host runs modules (ADR 0003): registration, the one disgo event listener, the
// interaction router, per-module shards, the message chain, jobs, health and shutdown. Only
// cmd/kei-kun and tests import it.
//
// The client runs disgo's events synchronously and adds the host as its only listener.
// OnEvent runs on the gateway loop, so it never blocks: it drops other guilds' events and
// hands each subscriber's handler to that module's shard with a non-blocking send. Each module
// has Shards goroutines, each with a FIFO bounded at MaxQueue/Shards; events with the same key
// (mixed, so real snowflakes spread evenly) go to the same shard and so run in gateway order,
// one at a time. A full queue drops the event for that module only; a core.DropObserver is
// told of its protected drops once per period and at Shutdown (ADR 0014 G17). Interactions
// bypass the shards: each runs on its own goroutine through the root handler.Mux, where every
// Command and Interactive mount gets a middleware that sets its context, tracks the
// acknowledgement and answers errors.
//
// Lifecycle: New, Register, Chain, Commands (to sync), Start, OnEvent from disgo, Shutdown.
// Register and Chain are not safe for concurrent use and fail after Start.
package host

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/dropnote"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/memsize"
)

// Config is the host's bootstrap configuration.
type Config struct {
	// GuildID is the one guild served; events from others are dropped. With 0 (the setup host)
	// every guild event and interaction is dropped and Register takes only modules without
	// Listener, Commander, MessageCommander, Interactive or Trigger.
	GuildID snowflake.ID
	// Intents are the gateway intents the client runs with; Register fails for an event
	// that needs another.
	Intents gateway.Intents
	// Shards is the number of goroutines per module (and for the chain); 0 means 8. A module
	// overrides it with core.Limited.
	Shards int
	// MaxQueue bounds the events waiting per module, split evenly over its shards (never more
	// shards than MaxQueue); 0 means 10 000.
	MaxQueue int
	// MaxQueueBytes bounds the estimated size of the events a module's shards hold, the
	// running ones included, split evenly over its shards; 0 means 24 MiB. A module overrides
	// it with core.Limited.
	MaxQueueBytes int64
	// Inline runs each event and interaction to completion inside OnEvent, without shard or
	// interaction goroutines (jobs still run on their own). Tests only: it lets a test drive
	// the whole path step by step.
	Inline bool
	// Locales picks the printer of the host's own interaction replies (i18n.NewLocales):
	// required for a guild host (Start fails without it); the setup host answers none.
	Locales locales
	// Access answers the gates of command paths and component patterns (access.Service, ADR
	// 0018 §1); Members resolves an interaction's member for it (the client's Caches). Register
	// fails for a module with commands, components or capabilities without them.
	Access  accessChecker
	Members core.MemberCache
	// Modules are what the bot says of each module, by name: its label, its settings group and,
	// for a feature module, its mode (ADR 0020 §1). Register fails for a module without an entry.
	// It applies Shadow's rules to a module in Shadow: none of its commands or components are
	// registered, and the chain turns its verdict into Pass. A module that is Off is a stand-in:
	// the permissions check leaves it out (ActivePermissions). With no map (tests) every module is
	// a core service labelled by its name. Services has the core services' entries.
	Modules map[string]core.ModuleInfo
}

// locales picks the printer of an interaction reply (i18n.Locales): ForInteraction for one
// only its user sees, ForServer for an edit of a message others see.
type locales interface {
	ForInteraction(i discord.Interaction) *i18n.Printer
	ForServer() *i18n.Printer
}

const (
	defaultShards   = 8
	defaultMaxQueue = 10_000
	// defaultMaxQueueBytes is 3 MiB a shard at 8 shards: the estimate is at least 0.9× the
	// heap, so an owner holds at most ~26.7 MiB (ADR 0014 G9).
	defaultMaxQueueBytes = 24 << 20
	defaultTimeout       = 30 * time.Second
	// Discord shows nothing past 3 s; 2 s leaves room for the answer itself.
	autocompleteTimeout = 2 * time.Second
	replyTimeout        = 5 * time.Second
	reportTimeout       = 2 * time.Second
	// drainGrace is how long past Shutdown's deadline the host waits for a Drainer that ignores
	// its context before giving up on it.
	drainGrace = 500 * time.Millisecond
	// longRunning is when Health starts showing a call that is still running.
	longRunning   = 10 * time.Second
	dropWarnEvery = time.Minute
	minBackoff    = time.Second
	maxBackoff    = time.Minute
	// chainName and routerName are the host's own health rows; no module may take them.
	chainName  = "chain"
	routerName = "router"
)

// Host runs modules. Create it with New.
type Host struct {
	cfg    Config
	log    *slog.Logger
	events map[reflect.Type]eventInfo
	now    func() time.Time
	sleep  func(ctx context.Context, d time.Duration) error
	// withTimeout bounds every call the host makes; tests replace it to see the timeouts.
	withTimeout func(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc)

	mods     []*module
	subs     map[reflect.Type][]subscriber
	cmds     []discord.ApplicationCommandCreate
	routes   []handler.Route        // mounted on mux, in order, for the route check
	groups   []group                // the command groups among routes
	gates    []Gate                 // every command path's and component pattern's gate
	offered  map[string]func() bool // core.Command.Offered of every command, by path
	mux      *handler.Mux
	chain    *chain
	running  running
	notFound atomic.Int64
	// size estimates the heap an event holds; tests replace it to count the calls.
	size func(ev any) int64

	mu         sync.RWMutex // started and stopping; held while sending, so Shutdown can close queues
	started    bool
	stopping   bool
	discarding atomic.Bool
	active     atomic.Int64 // shard tasks and interactions in progress

	// base is the module context from Start: Start's context without its cancellation,
	// cancelled by Shutdown. OnEvent and the interaction router have no context of their own,
	// so the host keeps it from Start to Shutdown.
	base       context.Context //nolint:containedctx // the module context lives from Start to Shutdown
	cancelBase context.CancelFunc
	cancelJobs context.CancelFunc

	workers      sync.WaitGroup // shard goroutines
	interactions sync.WaitGroup
	jobs         sync.WaitGroup
}

// module is a registered module and what the host keeps for it.
type module struct {
	name    string
	mod     core.Module
	log     *slog.Logger
	timeout time.Duration
	shards  *shards // nil without subscriptions
	jobs    []core.Job
	c       counters
	// info is the module's Config.Modules entry.
	info core.ModuleInfo
	// notes collects the protected drops of a core.DropObserver (ADR 0014 G17); nil for other
	// owners, which record nothing.
	notes *dropnote.Period
}

type subscriber struct {
	m   *module
	sub core.Subscription
}

// New returns a host for cfg; log is the host's logger, tagged per module for module records.
func New(cfg Config, log *slog.Logger) *Host {
	if cfg.Shards <= 0 {
		cfg.Shards = defaultShards
	}
	if cfg.MaxQueue <= 0 {
		cfg.MaxQueue = defaultMaxQueue
	}
	if cfg.MaxQueueBytes <= 0 {
		cfg.MaxQueueBytes = defaultMaxQueueBytes
	}
	h := &Host{
		cfg:    cfg,
		log:    log,
		events: supportedEvents(),
		now:    time.Now,
		sleep:  sleepCtx,
		size:   newSizer().Of,

		withTimeout: context.WithTimeout,
		subs:        make(map[reflect.Type][]subscriber),
		mux:         handler.New(),
		base:        context.Background(), // replaced by Start; no event runs before it
	}
	h.running.m = make(map[uint64]call)
	h.offered = make(map[string]func() bool)
	h.setupMux()
	return h
}

// newSizer is the estimator of an event's bytes (ADR 0014 G9): the client every event points
// at is shared, not held.
func newSizer() *memsize.Sizer { return memsize.New(reflect.TypeFor[*bot.Client]()) }

// Commands returns every registered slash and message command, offered now or not.
func (h *Host) Commands() []discord.ApplicationCommandCreate {
	out := make([]discord.ApplicationCommandCreate, len(h.cmds))
	copy(out, h.cmds)
	return out
}

// Offered is whether the command path p ("/tags/create") can do anything with the settings in force
// (core.Command.Offered).
func (h *Host) Offered(p string) bool {
	offered, ok := h.offered[p]
	return !ok || offered()
}

// Start starts the shards and jobs. Module contexts derive from ctx without its cancellation
// (values kept, signal ignored); Shutdown cancels them. It fails, starting nothing, when a
// registered Trigger has no chain, when the host already started, or after Shutdown.
//
//nolint:contextcheck // module contexts derive from ctx through WithoutCancel on purpose
func (h *Host) Start(ctx context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch {
	case h.stopping:
		return errors.New("start: the host was shut down")
	case h.started:
		return errors.New("start: already started")
	}
	if h.cfg.GuildID != 0 && h.cfg.Locales == nil {
		return errors.New("start: no locales")
	}
	if names := h.unchained(); len(names) > 0 {
		return fmt.Errorf("start: triggers not in a chain: %s", strings.Join(names, ", "))
	}
	h.started = true
	h.base, h.cancelBase = context.WithCancel(context.WithoutCancel(ctx))
	jobCtx, cancelJobs := context.WithCancel(h.base)
	h.cancelJobs = cancelJobs

	for _, m := range h.mods {
		m.log.InfoContext(ctx, "module registered", slog.Any("capabilities", capabilities(m)))
		if m.shards != nil && !h.cfg.Inline {
			m.shards.start(h)
		}
		for _, j := range m.jobs {
			h.jobs.Go(func() { h.runJob(jobCtx, m, j) })
		}
	}
	if h.chain != nil && !h.cfg.Inline {
		h.chain.shards.start(h)
	}
	return nil
}

// OnEvent is the client's event listener. It never blocks (except with Config.Inline, where
// it runs the event): it drops events of other guilds, unsupported types and events after
// Shutdown began, and queues the rest for every subscriber and the chain.
func (h *Host) OnEvent(ev bot.Event) {
	if ic, ok := ev.(*events.InteractionCreate); ok {
		h.onInteraction(ic)
		return
	}
	t := reflect.TypeOf(ev)
	info, ok := h.events[t]
	if !ok || info.guild(ev) != h.cfg.GuildID {
		return
	}
	for _, run := range h.enqueue(ev, t, info) {
		run()
	}
}

// enqueue queues ev for its subscribers and the chain, or with Config.Inline returns the
// calls for OnEvent to run once the lock is released. The event's size is estimated once, at
// the first push, and charged to every owner that queues it.
func (h *Host) enqueue(ev bot.Event, t reflect.Type, info eventInfo) []task {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if !h.started || h.stopping {
		return nil
	}
	var inline []task
	size := int64(-1)
	sized := func() int64 {
		if size < 0 {
			size = h.size(ev)
		}
		return size
	}
	for _, s := range h.subs[t] {
		run := s.m.task(h, info.name, s.sub, ev)
		if h.cfg.Inline {
			inline = append(inline, run)
			continue
		}
		if k, ok := h.key(s, info.name, ev); ok {
			h.push(s.m.shards, &s.m.c, s.m.log, s.m.notes, k, item{t: run, size: sized()}, info)
		}
	}
	if mc, ok := ev.(*events.GuildMessageCreate); ok && h.chain != nil {
		run := h.chain.task(h, mc)
		if h.cfg.Inline {
			inline = append(inline, run)
		} else {
			h.push(h.chain.shards, &h.chain.c, h.chain.log, nil, mc.Message.Author.ID, item{t: run, size: sized()}, info)
		}
	}
	return inline
}

// key computes a subscriber's key under recover: a panicking key function drops the event
// for that module only, counted and logged as a panic.
func (h *Host) key(s subscriber, event string, ev bot.Event) (k snowflake.ID, ok bool) {
	if s.sub.Key == nil {
		return 0, true
	}
	defer func() {
		if p := recover(); p != nil {
			s.m.c.panics.Add(1)
			s.m.log.Error("key panicked", slog.String("event", event), slog.Any("panic", p),
				slog.String("stack", string(debug.Stack())))
			ok = false
		}
	}()
	return s.sub.Key(ev), true
}

// push queues it without blocking. A full queue (no slot, or no room for the event's bytes)
// drops the incoming event, never a queued one, which would reorder the key's history:
// counted, and warned at most once a minute with the number dropped since the last warning
// and how many of them were protected. Drops not yet warned about are logged by the first
// successful push a minute after the last warning, by Health, or at Shutdown. A protected
// drop is also noted in notes, the owner's drop period (nil: none, ADR 0014 G17).
func (h *Host) push(s *shards, c *counters, log *slog.Logger, notes *dropnote.Period, k snowflake.ID, it item, info eventInfo) {
	if s.push(k, it, info.class) {
		if c.pending.Load() {
			flushDrops(c, log, h.now(), false)
		}
		return
	}
	if d, warn := c.drop(h.now(), info.class); warn {
		warnDrops(log, d)
	}
	if notes != nil && info.class == protected {
		notes.Note(info.name, 1, 0)
	}
}

func flushDrops(c *counters, log *slog.Logger, now time.Time, force bool) {
	if d := c.flush(now, force); d.all > 0 {
		warnDrops(log, d)
	}
}

func warnDrops(log *slog.Logger, d drops) {
	log.Warn("queue full, events dropped", slog.Int64("dropped", d.all), slog.Int64("protected", d.protected))
}

// capabilities names what the host found in mod's module; drop notices only for an observer
// that gets a drop period (one with subscriptions).
func capabilities(mod *module) []string {
	m := mod.mod
	var out []string
	if _, ok := m.(core.Commander); ok {
		out = append(out, "commands")
	}
	if _, ok := m.(core.MessageCommander); ok {
		out = append(out, "message commands")
	}
	if _, ok := m.(core.Interactive); ok {
		out = append(out, "components")
	}
	if _, ok := m.(core.Listener); ok {
		out = append(out, "listener")
	}
	if _, ok := m.(core.Trigger); ok {
		out = append(out, "trigger")
	}
	if _, ok := m.(core.Worker); ok {
		out = append(out, "jobs")
	}
	if _, ok := m.(core.Drainer); ok {
		out = append(out, "drain")
	}
	if mod.notes != nil {
		out = append(out, "drop notices")
	}
	if _, ok := m.(core.Reporter); ok {
		out = append(out, "health")
	}
	if _, ok := m.(core.Limited); ok {
		out = append(out, "limits")
	}
	if _, ok := m.(core.Permissioned); ok {
		out = append(out, "permissions")
	}
	return out
}

// Permissions is the bot's required set: the union of what the registered modules declare
// (core.Permissioned), Off stand-ins included, so the invite link doesn't change with the modes
// (ADR 0009, ADR 0020 §1).
func (h *Host) Permissions() discord.Permissions {
	return h.permissions(false)
}

// ActivePermissions is what the modules that aren't Off declare: the set the permissions health
// row checks.
func (h *Host) ActivePermissions() discord.Permissions {
	return h.permissions(true)
}

func (h *Host) permissions(skipOff bool) discord.Permissions {
	var p discord.Permissions
	for _, m := range h.mods {
		if skipOff && m.info.Mode == core.ModeOff {
			continue
		}
		if d, ok := m.mod.(core.Permissioned); ok {
			p = p.Add(d.Permissions())
		}
	}
	return p
}

// unchained names registered Triggers when no chain was set.
func (h *Host) unchained() []string {
	if h.chain != nil {
		return nil
	}
	var out []string
	for _, m := range h.mods {
		if _, ok := m.mod.(core.Trigger); ok {
			out = append(out, m.name)
		}
	}
	return out
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("sleep: %w", ctx.Err())
	case <-t.C:
		return nil
	}
}
