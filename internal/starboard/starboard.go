// Package starboard is the starboard module (ADR 0042): it shows the messages members gave enough ⭐ in
// one channel, with their stars. Events only note a message; a queue asks Discord for its stars and
// posts. Who starred is never stored, and a message is only shown where everyone who sees the starboard
// can read it. The starboard_posts table says what is posted, so a crash leaves no second post.
package starboard

import (
	"context"
	"iter"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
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

// star is the emoji that counts.
const star = "⭐"

const (
	// maxAgeDays is how old a message may be to be posted.
	maxAgeDays = 30
	maxAge     = maxAgeDays * 24 * time.Hour
	// readyEvery is how often the module looks whether it can start to count: the server and its members
	// cached, and its rows read.
	readyEvery = 5 * time.Second
	// expireEvery is how often the rows of old messages that were taken off are deleted.
	expireEvery = 24 * time.Hour
	// The module's only events, reactions, have handlers that wait for nothing: one shard, and room for
	// 1000 of members with 60 roles.
	eventShards = 1
	eventBytes  = 2 << 20
)

const (
	queueWorkers = 2
	itemBytes    = 512 // an item is a message's ID and its closures
	// itemTimeout bounds one look; callTimeout each of its calls.
	itemTimeout = 2 * time.Minute
	callTimeout = 10 * time.Second
	saveTimeout = 5 * time.Second

	// routeMessages is the route of every call.
	routeMessages actionq.Route = "messages"
)

var routes = []actionq.Route{routeMessages} //nolint:gochecknoglobals // shared by every item, never written

// queueConfig is the queue's configuration: room for every message that waits, paused by global and on
// transient failures. A look reads what to do when it runs, so none is stale.
func queueConfig(global actionq.GlobalLimit) actionq.Config {
	return actionq.Config{
		Workers: queueWorkers, MaxItems: maxWaiting, MaxBytes: maxWaiting * itemBytes, Timeout: itemTimeout, Bookkeeping: saveTimeout,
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
}

// guildCache is what the module reads from the gateway caches (the client's Caches).
type guildCache interface {
	core.RoleCache
	Channel(channelID snowflake.ID) (discord.GuildChannel, bool)
	Roles(guildID snowflake.ID) iter.Seq[discord.Role]
	MembersLen(guildID snowflake.ID) int
	MemberPermissionsInChannel(channel discord.GuildChannel, member discord.Member) discord.Permissions
}

// memberListing reports whether the member list of the gateway session has been read (binding.Guard):
// before, who left while there was none may still be cached.
type memberListing interface{ MembersListed() bool }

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
	REST     discordREST
	Caches   guildCache
	Members  memberListing
	Self     identity
	Locales  locales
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
	self     identity
	locales  locales
	would    shadowLog
	now      func() time.Time
	log      *slog.Logger
	queue    *actionq.Queue // the looks, keyed by message

	looks  *schedule
	woken  core.Wake // a message is to be looked at sooner than the job waits
	hourly hourly
	// inShadow: the module runs in Shadow (ADR 0020 §1), set by EnterShadow before it is registered.
	inShadow bool
	recorded seen          // Shadow's messages
	loaded   bool          // the rows are read; the job's own
	refused  atomic.Uint64 // the channel Discord refused a post in, none posted since; 0: none
}

var (
	_ core.Shadowable   = (*Module)(nil)
	_ core.Listener     = (*Module)(nil)
	_ core.Limited      = (*Module)(nil)
	_ core.Worker       = (*Module)(nil)
	_ core.Drainer      = (*Module)(nil)
	_ core.Reporter     = (*Module)(nil)
	_ core.Permissioned = (*Module)(nil)
)

// New returns the module.
func New(d Deps) *Module {
	log := d.Log.With(slog.String("module", Name))
	return &Module{
		settings: d.Settings, db: &store{pool: d.Pool, guild: d.GuildID}, guild: d.GuildID, rest: d.REST, caches: d.Caches,
		members: d.Members, self: d.Self, locales: d.Locales, would: d.Would, now: d.Now, log: log,
		queue: actionq.New(queueConfig(d.Global), d.Now, log), looks: newSchedule(), woken: core.NewWake(),
	}
}

// Name implements core.Module.
func (*Module) Name() string { return Name }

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

// Drain implements core.Drainer: it does the queued work within ctx and stops the queue's workers. What
// still waits for its time is counted at the message's next star.
func (m *Module) Drain(ctx context.Context) error {
	return m.queue.Drain(ctx) //nolint:wrapcheck // the host names the module
}

// Listen implements core.Listener: reactions, given and taken back. Any emoji but the star ends in one
// comparison; for a star the handler notes the message.
func (m *Module) Listen(subs *core.Subscriptions) {
	core.On(subs, func(e *events.GuildMessageReactionAdd) snowflake.ID { return e.MessageID }, m.onAdd)
	core.On(subs, func(e *events.GuildMessageReactionRemove) snowflake.ID { return e.MessageID }, m.onRemove)
	core.On(subs, func(e *events.GuildMessageReactionRemoveEmoji) snowflake.ID { return e.MessageID }, m.onRemoveEmoji)
	core.On(subs, func(e *events.GuildMessageReactionRemoveAll) snowflake.ID { return e.MessageID }, m.onRemoveAll)
}

// isStar reports whether e is the star: an emoji of a server has an ID, whatever its name.
func isStar(e *discord.PartialEmoji) bool { return e.ID == nil && e.Name != nil && *e.Name == star }

func (m *Module) onAdd(_ context.Context, e *events.GuildMessageReactionAdd) error {
	if !isStar(&e.Emoji) || e.Member.User.Bot || e.MessageAuthorID != nil && *e.MessageAuthorID == e.UserID {
		return nil
	}
	m.note(e.MessageID, e.ChannelID, true)
	return nil
}

func (m *Module) onRemove(_ context.Context, e *events.GuildMessageReactionRemove) error {
	if isStar(&e.Emoji) {
		m.note(e.MessageID, e.ChannelID, false)
	}
	return nil
}

func (m *Module) onRemoveEmoji(_ context.Context, e *events.GuildMessageReactionRemoveEmoji) error {
	if isStar(&e.Emoji) {
		m.note(e.MessageID, e.ChannelID, false)
	}
	return nil
}

func (m *Module) onRemoveAll(_ context.Context, e *events.GuildMessageReactionRemoveAll) error {
	m.note(e.MessageID, e.ChannelID, false)
	return nil
}

// note has message looked at soon: a star was added to it, or taken back.
func (m *Module) note(message, channel snowflake.ID, added bool) {
	if m.looks.note(message, channel, added, m.now(), lookAfter) {
		m.woken.Signal()
	}
}

// step hands the messages that are due to the queue, and waits for the next one. It waits while the
// server and its members aren't cached (after a start, in an outage): the members it doesn't know would
// count as gone.
func (m *Module) step(ctx context.Context) (time.Duration, error) {
	if m.self.ID() == 0 || !m.ready() {
		return readyEvery, nil
	}
	if !m.loaded {
		if err := m.load(ctx); err != nil {
			if ctx.Err() == nil {
				m.log.WarnContext(ctx, "starboard not loaded", slog.Any("err", err))
			}
			return readyEvery, nil
		}
		m.loaded = true
	}
	due, wait := m.looks.take(m.now(), time.Minute)
	for _, l := range due {
		m.enqueue(ctx, l)
	}
	return wait, nil
}

// load reads what an earlier run left: the posts of the last hour, which count towards the limit, and
// those that may have been sent or not, which are looked for.
func (m *Module) load(ctx context.Context) error {
	now := m.now()
	made, err := m.db.postedSince(ctx, now.Add(-hour))
	if err != nil {
		return err
	}
	var open map[snowflake.ID]snowflake.ID
	if !m.inShadow {
		if open, err = m.db.open(ctx); err != nil {
			return err
		}
	}
	m.hourly.load(made)
	for message, channel := range open {
		m.looks.note(message, channel, true, now, 0)
	}
	return nil
}

// enqueue queues the look l. Dropped, its message waits for its next star.
func (m *Module) enqueue(ctx context.Context, l look) {
	m.queue.Enqueue(ctx, actionq.Item{
		Key: l.message, Name: Name, Routes: routes, Size: itemBytes,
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
	if m.hourly.reached(m.now()) {
		h.Add(core.Problem{State: core.StateDegraded, Text: msgHealthLimit(maxHourly)})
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
