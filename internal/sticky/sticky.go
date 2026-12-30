// Package sticky is the sticky messages module (ADR 0024): a message the bot keeps at the bottom
// of a channel, posted again below new messages, with its old copy deleted. Staff manage the
// stickies on the dashboard. They are kept in memory with the messages since their last post, so a
// message in the server costs a map lookup; a queue does the Discord work, one channel at a time.
package sticky

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/gwext"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/reply"
	"github.com/hazptr/kei-kun/internal/shadowlog"
)

// Name is the module's name.
const Name = "sticky"

// Permissions is what the module's own calls need: posting stickies (View Channels, Send Messages,
// Embed Links) and reading what follows them (Read Message History). Deleting its own messages
// needs none.
const Permissions = discord.PermissionViewChannel | discord.PermissionSendMessages |
	discord.PermissionEmbedLinks | discord.PermissionReadMessageHistory

const (
	// tickEvery is how often the job looks for due stickies.
	tickEvery = time.Second
	// reloadEvery is how often it retries a failed load.
	reloadEvery = 30 * time.Second
)

// discordREST is what the module does on Discord (the client's REST API).
type discordREST interface {
	CreateMessage(channelID snowflake.ID, mc discord.MessageCreate, opts ...rest.RequestOpt) (*discord.Message, error)
	UpdateMessage(channelID, messageID snowflake.ID, mu discord.MessageUpdate, opts ...rest.RequestOpt) (*discord.Message, error)
	DeleteMessage(channelID, messageID snowflake.ID, opts ...rest.RequestOpt) error
	GetMessages(channelID, around, before, after snowflake.ID, limit int, opts ...rest.RequestOpt) ([]discord.Message, error)
}

// guildCache is what the module reads from the gateway caches (the client's Caches): whether the
// server is there, its channels, and the bot's permissions in them.
type guildCache interface {
	core.RoleCache
	IsGuildUnready(guildID snowflake.ID) bool
	IsGuildUnavailable(guildID snowflake.ID) bool
	Channel(channelID snowflake.ID) (discord.GuildChannel, bool)
	ChannelsForGuild(guildID snowflake.ID) iter.Seq[discord.GuildChannel]
	MemberPermissionsInChannel(channel discord.GuildChannel, member discord.Member) discord.Permissions
}

// identity is the bot's own user ID, 0 until known (the client).
type identity interface {
	ID() snowflake.ID
}

// locales picks each output's printer (i18n.Locales).
type locales interface {
	ForServer() *i18n.Printer
	ForRequest(r *http.Request) *i18n.Printer
}

// peopleResolver names the users the dashboard shows (people.Resolver); from requests only.
type peopleResolver interface {
	Resolve(ctx context.Context, ids []snowflake.ID, hints map[snowflake.ID]people.Person) map[snowflake.ID]people.Person
}

// shadowLog keeps what the module would have done (shadowlog.Recorder). Record never waits.
type shadowLog interface {
	Record(ctx context.Context, e shadowlog.Entry)
}

// Deps are the module's dependencies.
type Deps struct {
	Pool    *pgxpool.Pool
	GuildID snowflake.ID // the bound server
	REST    discordREST
	Caches  guildCache
	Self    identity
	Locales locales
	People  peopleResolver
	// Global pauses the queue while a global rate-limit reset is pending (main's
	// restlimit.Limiter); nil never pauses.
	Global actionq.GlobalLimit
	Would  shadowLog // keeps what Shadow would have done
	Now    func() time.Time
	Log    *slog.Logger
}

// Module is the sticky messages module.
type Module struct {
	pool    *pgxpool.Pool
	guild   snowflake.ID
	rest    discordREST
	caches  guildCache
	self    identity
	locales locales
	people  peopleResolver
	would   shadowLog
	now     func() time.Time
	log     *slog.Logger
	queue   *actionq.Queue // the Discord work, keyed by channel
	// inShadow: the module runs in Shadow (ADR 0020 §1), set by EnterShadow before it is
	// registered and fixed for the run.
	inShadow bool
	// off: only the dashboard section is there (ADR 0032 §7), set by EnterOff.
	off    bool
	shadow reply.Throttle // Shadow's "would post" lines

	// writing holds one token: what reads or writes the definitions and then changes them in
	// memory (a load, a change, the removal of a deleted row) holds it, so memory follows the
	// database's order.
	writing chan struct{}
	stale   atomic.Bool // a change's commit was lost, or a load failed: load again
	loadAt  time.Time   // no load before then; the job's own

	mu       sync.Mutex // guards what follows, never held across I/O
	loaded   bool
	stickies map[snowflake.ID]*entry // by channel
	posts    int64                   // posts since the start
}

var (
	_ core.Shadowable   = (*Module)(nil)
	_ core.Listener     = (*Module)(nil)
	_ core.DropObserver = (*Module)(nil)
	_ core.Worker       = (*Module)(nil)
	_ core.Drainer      = (*Module)(nil)
	_ core.Reporter     = (*Module)(nil)
	_ core.Permissioned = (*Module)(nil)
	_ core.Capable      = (*Module)(nil)
)

// New returns the module.
func New(d Deps) *Module {
	log := d.Log.With(slog.String("module", Name))
	return &Module{
		pool: d.Pool, guild: d.GuildID, rest: d.REST, caches: d.Caches, self: d.Self, locales: d.Locales, people: d.People,
		would: d.Would, now: d.Now, log: log, queue: actionq.New(queueConfig(d.Global), d.Now, log), writing: make(chan struct{}, 1),
		stickies: map[snowflake.ID]*entry{},
	}
}

// Name implements core.Module.
func (*Module) Name() string { return Name }

// EnterShadow implements core.Shadowable: from here the module logs what it would post and calls
// Discord for nothing. Called once, before the host starts the module.
func (m *Module) EnterShadow() { m.inShadow = true }

// EnterOff leaves the module its dashboard section alone, for a feature that is Off: nothing is posted,
// edited or removed until it runs again. Called once, instead of registering the module.
func (m *Module) EnterOff(context.Context) { m.off = true }

// Permissions implements core.Permissioned.
func (*Module) Permissions() discord.Permissions { return Permissions }

// Jobs implements core.Worker: the job that loads the stickies and queues the due ones, and the
// queue's workers (actions, which outlive it until Drain).
func (m *Module) Jobs() []core.Job {
	return []core.Job{core.Every("due", func() time.Duration { return tickEvery }, m.tick), m.queue.Job()}
}

// Drain implements core.Drainer: it does the queued work within ctx and stops the queue's workers.
func (m *Module) Drain(ctx context.Context) error {
	return m.queue.Drain(ctx) //nolint:wrapcheck // the host names the module
}

// Listen implements core.Listener: every message of the server, in the order of its channel,
// claimed or dropped by the message chain or not; deletes; and a new session, which may have
// missed either. No handler calls Discord or the database.
func (m *Module) Listen(subs *core.Subscriptions) {
	core.On(subs, func(e *events.GuildMessageCreate) snowflake.ID { return e.ChannelID }, m.onMessage)
	core.On(subs, func(e *events.GuildMessageDelete) snowflake.ID { return e.ChannelID }, m.onDelete)
	core.On(subs, func(e *gwext.GuildMessageDeleteBulk) snowflake.ID { return e.ChannelID }, m.onBulkDelete)
	core.On(subs, func(e *events.GuildReady) snowflake.ID { return e.GuildID }, m.onReady)
}

func (m *Module) onMessage(_ context.Context, e *events.GuildMessageCreate) error {
	counts := m.counts(e.ChannelID, &e.Message)
	m.with(e.ChannelID, func(s *entry) { s.onMessage(e.MessageID, counts, m.now()) })
	return nil
}

// counts reports whether msg, in channel, moves the sticky there: a member's message does, and in
// an announcement channel the bot's own, stickies aside. Another bot's or a webhook's never does,
// so two sticky bots can't chase each other.
func (m *Module) counts(channel snowflake.ID, msg *discord.Message) bool {
	if isMember(msg) {
		return true
	}
	if !isOwn(msg, m.self.ID()) {
		return false
	}
	ch, ok := m.caches.Channel(channel)
	return ok && ch.Type() == discord.ChannelTypeGuildNews
}

func (m *Module) onDelete(_ context.Context, e *events.GuildMessageDelete) error {
	m.with(e.ChannelID, func(s *entry) { s.onDelete([]snowflake.ID{e.MessageID}, m.now()) })
	return nil
}

func (m *Module) onBulkDelete(_ context.Context, e *gwext.GuildMessageDeleteBulk) error {
	m.with(e.ChannelID, func(s *entry) { s.onDelete(e.MessageIDs, m.now()) })
	return nil
}

func (m *Module) onReady(context.Context, *events.GuildReady) error {
	m.recheck()
	return nil
}

// EventsDropped implements core.DropObserver: a dropped delete may have been a copy's.
func (m *Module) EventsDropped(_ context.Context, d core.EventDrops) {
	for _, name := range []string{"GuildMessageDelete", "GuildMessageDeleteBulk", "GuildReady"} {
		if d.Events[name] > 0 {
			m.recheck()
			return
		}
	}
}

// recheck has every channel read again before its sticky moves.
func (m *Module) recheck() {
	if m.inShadow { // nothing of its own to find
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.stickies {
		e.check = true
	}
}

// with runs fn on channel's entry under the lock; it reports whether there is one.
func (m *Module) with(channel snowflake.ID, fn func(e *entry)) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.stickies[channel]
	if ok {
		fn(e)
	}
	return ok
}

// tick queues an item for each due sticky, or in Shadow logs what it would do. It waits while the
// stickies aren't loaded or the server isn't cached (before READY, in an outage).
func (m *Module) tick(ctx context.Context) error {
	if !m.current(ctx) || m.self.ID() == 0 {
		return nil
	}
	if _, ok := m.caches.Guild(m.guild); !ok {
		return nil
	}
	now := m.now()
	var due []snowflake.ID
	m.mu.Lock()
	for ch, e := range m.stickies {
		switch {
		case !e.due(now, m.cached(ch)):
		case m.inShadow:
			m.wouldLocked(ctx, e, now)
		default:
			e.queued = true
			due = append(due, ch)
		}
	}
	m.mu.Unlock()
	slices.Sort(due)
	for _, ch := range due {
		m.enqueue(ctx, ch)
	}
	return nil
}

// cached reports whether channel exists as far as the gateway cache knows.
func (m *Module) cached(channel snowflake.ID) bool {
	_, ok := m.caches.Channel(channel)
	return ok
}

// wouldLocked logs what e's item would do in Shadow and goes on as if it had. A sticky switched
// off or deleted has nothing posted to remove: what an earlier run On left is the next one's.
func (m *Module) wouldLocked(ctx context.Context, e *entry, now time.Time) {
	if e.wanted() {
		level, attrs := m.shadow.Next(now, slog.LevelInfo, []slog.Attr{slog.Uint64("channel", uint64(e.channel))})
		m.log.LogAttrs(ctx, level, "would post sticky", attrs...)
		text := e.body.Content
		if em := e.body.embeds(); len(em) > 0 {
			text = reply.Shown(text, &em[0])
		}
		m.would.Record(ctx, shadowlog.Entry{
			Kind: shadowlog.KindSticky, Channel: e.channel, Detail: shadowlog.Detail{Text: text},
		})
		e.place(max(snowflake.New(now), e.newest), e.sum, now, now)
	}
	e.posted.old, e.unsynced = 0, false
	if !e.enabled {
		e.posted = posted{}
	}
}

// current reports whether the stickies are loaded and as stored, loading them if not; a failed
// load is tried again after reloadEvery.
func (m *Module) current(ctx context.Context) bool {
	m.mu.Lock()
	loaded := m.loaded
	m.mu.Unlock()
	if loaded && !m.stale.Load() {
		return true
	}
	if now := m.now(); !now.Before(m.loadAt) {
		m.loadAt = now.Add(reloadEvery)
		if err := m.load(ctx); err != nil {
			if ctx.Err() == nil {
				m.log.WarnContext(ctx, "load stickies", slog.Any("err", err))
			}
			return loaded
		}
		m.loadAt = time.Time{}
		return true
	}
	return loaded // what is in memory still runs
}

// ready loads the stickies for a request unless they are loaded and as stored: the job may not have
// yet, and doesn't run while the feature is Off.
func (m *Module) ready(ctx context.Context) error {
	m.mu.Lock()
	loaded := m.loaded
	m.mu.Unlock()
	if loaded && !m.stale.Load() {
		return nil
	}
	return m.load(ctx)
}

// hold takes the writing token; release gives it back.
func (m *Module) hold(ctx context.Context) (release func(), err error) {
	select {
	case m.writing <- struct{}{}:
		return func() { <-m.writing }, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("wait for another change: %w", ctx.Err())
	}
}

// load reads every sticky. Those in memory keep what they know of their channel.
func (m *Module) load(ctx context.Context) error {
	release, err := m.hold(ctx)
	if err != nil {
		return err
	}
	defer release()
	var rows []stored
	if err := db.Read(ctx, m.pool, func(q db.DBTX) error {
		var err error
		rows, err = allStickies(ctx, q, m.guild)
		return err
	}); err != nil {
		return fmt.Errorf("load stickies: %w", err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	kept := make(map[snowflake.ID]bool, len(rows))
	for i := range rows {
		kept[rows[i].channel] = true
		m.applyLocked(&rows[i])
	}
	for ch := range m.stickies {
		if !kept[ch] {
			delete(m.stickies, ch)
		}
	}
	m.loaded = true
	m.stale.Store(false)
	return nil
}

// applyLocked puts a stored sticky in memory: one that was there keeps what it knows of its
// channel; a new one's is as stored, to be checked. Shadow starts from an empty channel and
// leaves what is posted alone.
func (m *Module) applyLocked(s *stored) {
	e, ok := m.stickies[s.channel]
	switch {
	case m.inShadow && s.deleted:
		delete(m.stickies, s.channel)
		return
	case !ok && m.inShadow:
		e = &entry{}
		m.stickies[s.channel] = e
	case !ok:
		e = &entry{posted: s.posted, check: true}
		m.stickies[s.channel] = e
	}
	e.definition = s.definition
	// A change is tried at once, whatever failed before.
	e.fails, e.retryAt, e.problem, e.short, e.hold = 0, time.Time{}, nil, 0, time.Time{}
}

// write runs fn, a change of one sticky, in a transaction and then applies what it answers to
// memory, before it returns: the sticky's new row, or its deletion.
func (m *Module) write(ctx context.Context, fn func(q db.DBTX) (stored, error)) error {
	release, err := m.hold(ctx)
	if err != nil {
		return err
	}
	defer release()
	var s stored
	committing := false
	if err := db.InTx(ctx, m.pool, func(tx pgx.Tx) error {
		var err error
		s, err = fn(tx)
		committing = err == nil
		return err
	}); err != nil {
		if committing { // the commit's answer was lost: it may have happened
			m.stale.Store(true)
		}
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !s.deleted {
		m.applyLocked(&s)
		return nil
	}
	e, ok := m.stickies[s.channel]
	switch {
	case !ok:
	case m.inShadow:
		delete(m.stickies, s.channel)
	default: // its item removes the copies, then the row
		e.deleted, e.fails, e.retryAt, e.problem = true, 0, time.Time{}, nil
	}
	return nil
}

// Health implements core.Reporter: how many of the stickies run and how often they were posted, and
// the queue; problems before the first load (tried here when the job hasn't yet), after a failed
// one and per channel that fails.
func (m *Module) Health(ctx context.Context) core.Health {
	var h core.Health
	sum, loaded := m.summary()
	if !loaded && m.load(ctx) == nil { // a failure is logged by the job, which tries it again
		sum, loaded = m.summary()
	}
	if !loaded {
		h.Add(core.Problem{State: core.StateDegraded, Text: msgHealthNotLoaded()})
	} else {
		if m.stale.Load() {
			h.Add(core.Problem{State: core.StateDegraded, Text: msgHealthOutdated()})
		}
		h.Headline(msgHealthActive(), core.Ratio{N: sum.active, Of: sum.total})
		h.Figure(msgHealthPosts(), core.Count(sum.posts))
		h.AddAll(sum.failing)
	}
	m.queue.Report(ctx, &h, msgHealthQueue())
	return h
}

// summary is what Health shows of the stickies.
type summary struct {
	total, active, posts int64
	failing              []core.Problem // each channel that fails, by ID
}

// summary reads the stickies in memory; false before the first load.
func (m *Module) summary() (summary, bool) {
	_, guildCached := m.caches.Guild(m.guild)
	m.mu.Lock()
	defer m.mu.Unlock()
	channels := make([]snowflake.ID, 0, len(m.stickies))
	for ch := range m.stickies {
		channels = append(channels, ch)
	}
	slices.Sort(channels)
	s := summary{posts: m.posts}
	for _, ch := range channels {
		e := m.stickies[ch]
		if !e.deleted {
			s.total++
		}
		if e.wanted() {
			s.active++
		}
		p := core.Problem{State: core.StateDegraded, Subject: core.ChannelID(ch)}
		_, ok := m.caches.Channel(ch)
		switch {
		case e.problem != nil && e.problem.definite:
			p.Text = e.problem.msg
		case e.wanted() && !ok && guildCached:
			p.Text = msgHealthNoChannel()
		default:
			continue
		}
		s.failing = append(s.failing, p)
	}
	return s, m.loaded
}

// problem is why a sticky's last item failed.
type problem struct {
	err      error
	definite bool // Discord refuses it: the same call fails again
	msg      core.Msg
}

func (p *problem) Error() string { return p.err.Error() }
func (p *problem) Unwrap() error { return p.err }

// errMissing is the problem of a channel where the bot lacks permissions, found before any call.
var errMissing = errors.New("permissions missing")
