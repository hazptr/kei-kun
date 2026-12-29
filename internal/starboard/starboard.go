// Package starboard is the starboard module (ADR 0042): it shows the messages members gave enough ⭐, or
// reactions with any emoji, and the bot's quotes of messages, in one channel, with their stars, and takes them off again with their original, their stars or their channel.
// Events only note a message; a queue asks Discord for its stars, posts and deletes. Who starred is never stored, and a message is only shown where everyone who sees the starboard
// can read it. The starboard_posts table says what is posted, so a crash leaves no second post.
package starboard

import (
	"context"
	"errors"
	"iter"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/pickers"
	"github.com/hazptr/kei-kun/internal/shadowlog"
)

// Name is the module's name and settings group.
const Name = "starboard"

const (
	// Permissions is what the module's own calls need: posting, and reading messages and who reacted to
	// them. A voice channel takes Connect besides; one the bot can't join is left out.
	Permissions = discord.PermissionViewChannel | discord.PermissionSendMessages | readHistory
	// readHistory: a post that may have landed is found in the starboard's history.
	readHistory = discord.PermissionReadMessageHistory
)

// star is the emoji that counts, or that with any emoji is shown for want of another.
const star = "⭐"

const (
	// maxAgeDays is how old a message may be to be posted.
	maxAgeDays = 30
	maxAge     = maxAgeDays * 24 * time.Hour
	// readyEvery is how often the module looks whether it can start to count: the server and its members
	// cached, and its rows read.
	readyEvery = 5 * time.Second
	// behindAfter is how long a message may wait for its look before health says so.
	behindAfter = 10 * time.Minute
	// expireEvery is how often the rows of old messages that were taken off are deleted.
	expireEvery = 24 * time.Hour
	// The handlers wait for nothing: one shard, and room for 6 of the largest edits.
	eventShards = 1
	eventBytes  = 4 << 20
)

const (
	// Two looks at once, and a worker that is always there for deletions: they don't wait for looks.
	queueWorkers = lookWorkers + 1
	lookWorkers  = 2
	// maxItems is every look that may wait, and maxRemovals deletions: the queue never drops one.
	maxItems    = maxWaiting + maxChanged + maxRemovals
	maxRemovals = 100
	itemBytes   = 512 // an item is a message's ID and its closures
	// itemTimeout bounds one look; callTimeout each of its calls.
	itemTimeout = 2 * time.Minute
	callTimeout = 10 * time.Second
	saveTimeout = 5 * time.Second

	// routeMessages is the route of every call.
	routeMessages actionq.Route = "messages"
	classLook     actionq.Class = "look"
)

var routes = []actionq.Route{routeMessages} //nolint:gochecknoglobals // shared by every item, never written

// queueConfig is the queue's configuration: room for every message that waits, paused by global and on
// transient failures. A look and a deletion read what to do when they run, so none is stale.
func queueConfig(global actionq.GlobalLimit) actionq.Config {
	return actionq.Config{
		Workers: queueWorkers, MaxItems: maxItems, MaxBytes: maxItems * itemBytes, Timeout: itemTimeout, Bookkeeping: saveTimeout,
		Caps:         map[actionq.Class]int{classLook: lookWorkers},
		BacklogDepth: maxWaiting / 2, BacklogAge: time.Minute, Global: global, Pause: actionq.DefaultPause(),
	}
}

// discordREST is what the module does on Discord: the no-retry client (restlimit.NoRetry), so that a 429
// comes back with its code, and the edits of old posts held back by one don't hold a worker.
type discordREST interface {
	GetMessage(channelID, messageID snowflake.ID, opts ...rest.RequestOpt) (*discord.Message, error)
	GetMessages(channelID, around, before, after snowflake.ID, limit int, opts ...rest.RequestOpt) ([]discord.Message, error)
	GetReactions(channelID, messageID snowflake.ID, emoji string, reactionType discord.MessageReactionType, after, limit int,
		opts ...rest.RequestOpt) ([]discord.User, error)
	CreateMessage(channelID snowflake.ID, mc discord.MessageCreate, opts ...rest.RequestOpt) (*discord.Message, error)
	UpdateMessage(channelID, messageID snowflake.ID, mu discord.MessageUpdate, opts ...rest.RequestOpt) (*discord.Message, error)
	DeleteMessage(channelID, messageID snowflake.ID, opts ...rest.RequestOpt) error
	emojiREST
}

// guildCache is what the module reads from the gateway caches (the client's Caches).
type guildCache interface {
	core.RoleCache
	Channel(channelID snowflake.ID) (discord.GuildChannel, bool)
	Emoji(guildID, emojiID snowflake.ID) (discord.Emoji, bool)
	Roles(guildID snowflake.ID) iter.Seq[discord.Role]
	MembersLen(guildID snowflake.ID) int
	MemberPermissionsInChannel(channel discord.GuildChannel, member discord.Member) discord.Permissions
}

// memberListing reports whether the member list of the gateway session has been read (binding.Guard):
// before, who left while there was none may still be cached.
type memberListing interface{ MembersListed() bool }

// gatewayState is whether the gateway is connected (the client's gateway): while it isn't, the caches stand still.
type gatewayState interface{ Status() gateway.Status }

// identity is the bot's own user ID, 0 until known (the client).
type identity interface {
	ID() snowflake.ID
}

// locales gives a post its language (i18n.Locales).
type locales interface {
	ForServer() *i18n.Printer
}

// shadowLog keeps what the module would have done (shadowlog.Recorder). Record never waits.
type shadowLog interface {
	Record(ctx context.Context, e shadowlog.Entry)
}

// Deps are the module's dependencies.
type Deps struct {
	Settings core.Source[Settings]
	Pool     *pgxpool.Pool
	GuildID  snowflake.ID // the bound server
	AppID    snowflake.ID // the bot's application, which holds the copies of emoji
	REST     discordREST
	Fetch    fetcher // downloads emoji from Discord's CDN, without a retry
	Caches   guildCache
	Members  memberListing
	Gateway  gatewayState
	Self     identity
	Locales  locales
	// QuoteOf is the message that message, one of the bot's own, is a quote of; 0: it is none, or no quote may go up.
	QuoteOf func(ctx context.Context, message snowflake.ID) (snowflake.ID, error)
	// Global pauses the queue while a global rate-limit reset is pending (main's restlimit.Limiter); nil
	// never pauses.
	Global actionq.GlobalLimit
	Would  shadowLog // keeps what Shadow would have done
	Now    func() time.Time
	Log    *slog.Logger
}

// Module is the starboard module.
type Module struct {
	settings core.Source[Settings]
	db       *store
	guild    snowflake.ID
	rest     discordREST
	caches   guildCache
	members  memberListing
	gateway  gatewayState
	self     identity
	locales  locales
	quoteOf  func(ctx context.Context, message snowflake.ID) (snowflake.ID, error)
	would    shadowLog
	now      func() time.Time
	log      *slog.Logger
	queue    *actionq.Queue // the looks and the deletions, keyed by message

	looks  *schedule
	copies *copies   // of emoji the bot can't use; none are made in Shadow
	posts  *posts    // empty in Shadow, which leaves those of an earlier run as they are
	woken  core.Wake // a message is to be looked at sooner than the job waits
	hourly hourly
	// inShadow: the module runs in Shadow (ADR 0020 §1), set by EnterShadow before it is registered.
	inShadow bool
	recorded seen          // Shadow's messages
	refused  atomic.Uint64 // the channel Discord refused a post in, none posted since; 0: none
	// missed: edits and deletions may have been missed, so the newest posts' originals are read again.
	missed atomic.Bool
	// gap: the caches had one, so what they said of the channels before it doesn't count.
	gap    atomic.Bool
	closed closings
	job    jobState
}

// jobState is what only the job uses.
type jobState struct {
	loaded bool // the rows are read
	// open are the messages whose post may have been sent, by an earlier run.
	open map[snowflake.ID]snowflake.ID
	// swept is when the table was last asked for posts to delete.
	swept time.Time
	closing
	originals
}

var (
	_ core.Shadowable   = (*Module)(nil)
	_ core.Listener     = (*Module)(nil)
	_ core.DropObserver = (*Module)(nil)
	_ core.Limited      = (*Module)(nil)
	_ core.Worker       = (*Module)(nil)
	_ core.Drainer      = (*Module)(nil)
	_ core.Reporter     = (*Module)(nil)
	_ core.Permissioned = (*Module)(nil)
)

// New returns the module.
func New(d Deps) *Module {
	log := d.Log.With(slog.String("module", Name))
	m := &Module{
		settings: d.Settings, db: &store{pool: d.Pool, guild: d.GuildID}, guild: d.GuildID, rest: d.REST, caches: d.Caches,
		members: d.Members, gateway: d.Gateway, self: d.Self, locales: d.Locales, quoteOf: d.QuoteOf, would: d.Would, now: d.Now, log: log,
		queue: actionq.New(queueConfig(d.Global), d.Now, log), looks: newSchedule(), copies: newCopies(&d, log), posts: newPosts(), woken: core.NewWake(),
	}
	m.missed.Store(true) // whatever happened while the bot was away
	return m
}

// Name implements core.Module.
func (*Module) Name() string { return Name }

// OffNote is the note the module's mode control shows under Off.
func OffNote() core.Msg { return msgOffNote() }

// EnterShadow implements core.Shadowable: from here the module counts and checks as before, and records
// what it would post. Called once, before the host starts the module.
func (m *Module) EnterShadow() { m.inShadow = true }

// Permissions implements core.Permissioned.
func (*Module) Permissions() discord.Permissions { return Permissions }

// Limits implements core.Limited.
func (*Module) Limits() core.Limits { return core.Limits{Shards: eventShards, QueueBytes: eventBytes} }

// Jobs implements core.Worker: the one that hands messages to the queue, the queue's workers (which
// outlive it until Drain), and the one that forgets old messages.
func (m *Module) Jobs() []core.Job {
	looks := core.Job{Name: "looks", Run: func(ctx context.Context) error { return core.Loop(ctx, m.woken, m.step) }}
	if m.inShadow {
		return []core.Job{looks, m.queue.Job()}
	}
	return []core.Job{looks, m.queue.Job(), core.Every("expire", func() time.Duration { return expireEvery }, func(ctx context.Context) error {
		return m.db.expire(ctx, m.now().Add(-maxAge))
	})}
}

// Drain implements core.Drainer: it stores which posts are to be deleted, does the queued work within ctx
// and stops the queue's workers. What still waits for its time is counted at the message's next star, or read
// at the next start.
func (m *Module) Drain(ctx context.Context) error {
	before := m.storeFates(ctx)
	err := m.queue.Drain(ctx)
	return errors.Join(before, err, m.storeFates(ctx)) // the looks may have decided more
}

// Listen implements core.Listener: reactions, given and taken back, and what happens to the messages on the
// starboard. An emoji that doesn't count ends in a comparison and a lookup, an edit or a deletion in a lookup; for
// the others the handler notes the message.
func (m *Module) Listen(subs *core.Subscriptions) {
	core.On(subs, func(e *events.GuildMessageReactionAdd) snowflake.ID { return e.MessageID }, m.onAdd)
	core.On(subs, func(e *events.GuildMessageReactionRemove) snowflake.ID { return e.MessageID }, m.onRemove)
	core.On(subs, func(e *events.GuildMessageReactionRemoveEmoji) snowflake.ID { return e.MessageID }, m.onRemoveEmoji)
	core.On(subs, func(e *events.GuildMessageReactionRemoveAll) snowflake.ID { return e.MessageID }, m.onRemoveAll)
	if !m.inShadow {
		m.listenPosts(subs)
	}
}

// isStar reports whether e is the star: an emoji of a server has an ID, whatever its name.
func isStar(e *discord.PartialEmoji) bool { return e.ID == nil && e.Name != nil && *e.Name == star }

func (m *Module) onAdd(_ context.Context, e *events.GuildMessageReactionAdd) error {
	if e.Member.User.Bot || e.MessageAuthorID != nil && *e.MessageAuthorID == e.UserID {
		return nil
	}
	if up, counts := m.counting(e.MessageID); counts || isStar(&e.Emoji) {
		m.note(e.MessageID, e.ChannelID, true, up)
	}
	return nil
}

func (m *Module) onRemove(_ context.Context, e *events.GuildMessageReactionRemove) error {
	m.taken(e.MessageID, e.ChannelID, isStar(&e.Emoji))
	return nil
}

func (m *Module) onRemoveEmoji(_ context.Context, e *events.GuildMessageReactionRemoveEmoji) error {
	m.taken(e.MessageID, e.ChannelID, isStar(&e.Emoji))
	return nil
}

func (m *Module) onRemoveAll(_ context.Context, e *events.GuildMessageReactionRemoveAll) error {
	m.taken(e.MessageID, e.ChannelID, true)
	return nil
}

// counting reports whether message is up, and whether any emoji counts for it: as when it was posted, for others
// as the settings say.
func (m *Module) counting(message snowflake.ID) (up, anyEmoji bool) {
	if s, ok := m.posts.get(message); ok {
		return true, s.anyEmoji
	}
	return false, m.settings.Current().Reactions == ReactionsAny
}

// taken notes message, which lost reactions; stars: ⭐ among them. With any emoji that says something only of a
// post, and until the posts are read any message may have one.
func (m *Module) taken(message, channel snowflake.ID, stars bool) {
	up, anyEmoji := m.counting(message)
	counts := stars
	if anyEmoji {
		counts = up
	}
	if counts || !m.inShadow && !m.posts.known() {
		m.note(message, channel, false, up)
	}
}

// note has message looked at soon: a star was added to it, or taken back. A post there is no room for is read
// again with the others.
func (m *Module) note(message, channel snowflake.ID, added, up bool) {
	if !m.looks.note(message, channel, added, up, m.now(), lookAfter) {
		if !up {
			return
		}
		m.missed.Store(true)
	}
	m.woken.Signal()
}

// step does what is due and waits for the next. The posts to delete go first. Nothing is looked at while the
// server and its members aren't cached (after a start, in an outage): the members it doesn't know would count
// as gone, and the channels as closed.
func (m *Module) step(ctx context.Context) (time.Duration, error) {
	if !m.job.loaded {
		if err := m.load(ctx); err != nil {
			m.warn(ctx, "starboard not loaded", err)
			return readyEvery, nil
		}
		m.job.loaded = true
	}
	ready, wait := m.self.ID() != 0 && m.ready(), time.Minute
	if !m.inShadow {
		if ready {
			wait = min(m.checkClosed(ctx), m.checkOriginals())
		}
		wait = min(wait, m.takeOffDue(ctx))
	}
	if !ready {
		m.pauseClosed()
		return min(wait, readyEvery), nil
	}
	for message, channel := range m.job.open {
		m.looks.note(message, channel, true, true, m.now(), 0)
	}
	m.job.open = nil
	due, next := m.looks.take(m.now(), wait, m.posts.isUp)
	for _, l := range due {
		m.enqueue(ctx, l)
	}
	return next, nil
}

// warn logs err, unless the bot stops.
func (m *Module) warn(ctx context.Context, msg string, err error) {
	if ctx.Err() == nil {
		m.log.WarnContext(ctx, msg, slog.Any("err", err)) //nolint:sloglint // the callers' are constants
	}
}

// load reads what an earlier run left: the posts of the last hour, which count towards the limit, those that
// are up, and those that may have been sent or not, which are looked for.
func (m *Module) load(ctx context.Context) error {
	now := m.now()
	made, err := m.db.postedSince(ctx, now.Add(-hour))
	if err != nil {
		return err
	}
	if !m.inShadow {
		list, err := m.db.listed(ctx)
		if err != nil {
			return err
		}
		m.posts.load(list, now)
		m.closed.load(list)
		m.job.open = m.posts.open()
	}
	m.hourly.load(made)
	return nil
}

// enqueue queues the look l. Dropped, its message waits for its next star.
func (m *Module) enqueue(ctx context.Context, l look) {
	m.queue.Enqueue(ctx, actionq.Item{
		Key: l.message, Name: Name, Class: classLook, Routes: routes, Size: itemBytes,
		Run: func(ctx context.Context) error {
			o := outcome{} // also of a panic
			defer func() {
				m.looks.done(l, o, m.now())
				m.woken.Signal()
			}()
			var err error
			o, err = m.look(ctx, l)
			return err
		},
		Drop: func() int {
			m.looks.done(l, outcome{}, m.now())
			return 1
		},
	})
}

// tooOld reports whether message was sent too long before now to be posted.
func tooOld(message snowflake.ID, now time.Time) bool { return now.Sub(message.Time()) > maxAge }

// missing names the permissions of need the bot lacks in ch; none when the caches can't tell.
func (m *Module) missing(ch discord.GuildChannel, need discord.Permissions) []string {
	me, err := core.CachedMember(m.caches, m.guild, m.self.ID())
	if err != nil {
		return nil
	}
	return core.PermissionNames(need.Remove(m.caches.MemberPermissionsInChannel(ch, me)))
}

// board is the starboard s names, and what keeps posts from it; both nil while the server isn't cached.
func (m *Module) board(s *Settings) (discord.GuildChannel, *core.Problem) {
	fix := core.FixSetting(Name, keyChannel)
	if s.Channel == 0 {
		return nil, &core.Problem{State: core.StateDegraded, Text: msgHealthNoChannel(), Fix: fix}
	}
	if _, ok := m.caches.Guild(m.guild); !ok { // before READY, or in an outage
		return nil, nil
	}
	ch, ok := m.caches.Channel(s.Channel)
	if !ok {
		return nil, &core.Problem{State: core.StateDegraded, Text: msgHealthChannelDeleted(), Fix: fix}
	}
	if missing := m.missing(ch, Permissions); len(missing) > 0 {
		return ch, &core.Problem{
			State: core.StateDegraded, Subject: core.ChannelID(s.Channel), Text: core.MsgMissingPermission(strings.Join(missing, ", ")),
		}
	}
	return ch, nil
}

// Health implements core.Reporter: how many messages are up, what keeps others from it, and the queue.
func (m *Module) Health(ctx context.Context) core.Health {
	var h core.Health
	s := m.settings.Current()
	_, problem := m.board(&s)
	switch {
	case problem != nil:
		h.Add(*problem)
	case s.Channel != 0 && m.refused.Load() == uint64(s.Channel):
		h.Add(core.Problem{State: core.StateDegraded, Subject: core.ChannelID(s.Channel), Text: msgHealthRefused()})
	}
	m.closedHealth(&h)
	if since := m.posts.oldest(); !since.IsZero() && m.now().Sub(since) >= stuckAfter {
		h.Add(core.Problem{State: core.StateDegraded, Text: msgHealthStuck()})
	}
	if m.hourly.reached(m.now()) {
		h.Add(core.Problem{State: core.StateDegraded, Text: msgHealthLimit(maxHourly)})
	}
	if n := m.looks.behind(m.now(), behindAfter); n > 0 && m.ready() {
		h.Add(core.Problem{State: core.StateDegraded, Text: msgHealthBehind(n)})
	}
	if n, err := m.db.up(ctx); err != nil {
		m.log.WarnContext(ctx, "starboard posts not counted", slog.Any("err", err))
		h.Add(core.NoStatus())
	} else {
		h.Headline(msgHealthUp(), core.Count(n))
	}
	_, dropped := m.looks.waitingNow()
	h.Technical(msgHealthDropped(), dropped)
	m.queue.Report(ctx, &h, msgHealthQueue())
	return h
}

// readable reports whether the bot can read the messages of ch and who reacted to them.
func (m *Module) readable(ch discord.GuildChannel) bool {
	return len(m.missing(ch, pickers.ToRead(ch.Type()))) == 0
}
