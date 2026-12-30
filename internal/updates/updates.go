// Package updates is the status updates module (ADR 0044): what staff keep in a status channel about what is
// broken, as posts of the bot's. They write an update on the dashboard or with /update, and the bot posts it in the channel of
// the settings, keeps the post at what the row says, publishes it to following servers and deletes it when the
// update ends. The row is what should be, the post what is: a change is stored first, and whatever is left to
// do in Discord is done by the job, so a crash in between is finished after the start.
package updates

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"
	"uuid"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extmatch"
	"github.com/hazptr/kei-kun/internal/gwext"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/pickers"
)

// Name is the module's name and settings group.
const Name = "updates"

// Permissions is what the module's own calls need: posting, editing and publishing (View Channels, Send
// Messages), and looking for a post (Read Message History). Deleting its own posts needs none.
const Permissions = discord.PermissionViewChannel | discord.PermissionSendMessages | toFind

// toFind is what the look for a post takes. Without it Discord answers as if it weren't there.
const toFind = discord.PermissionReadMessageHistory

// queueBytes bounds the deletions waiting for their handler (ADR 0014 G9).
const queueBytes = 4 << 20

// discordREST is what the module does on Discord with the client's REST API, which waits a rate limit out.
type discordREST interface {
	CreateMessage(channelID snowflake.ID, mc discord.MessageCreate, opts ...rest.RequestOpt) (*discord.Message, error)
	DeleteMessage(channelID, messageID snowflake.ID, opts ...rest.RequestOpt) error
	GetMessage(channelID, messageID snowflake.ID, opts ...rest.RequestOpt) (*discord.Message, error)
	GetMessages(channelID, around, before, after snowflake.ID, limit int, opts ...rest.RequestOpt) ([]discord.Message, error)
}

// limitedREST is what Discord limits by the hour, with the no-retry client (restlimit.NoRetry): a 429 comes
// back with how long to wait, and nothing else waits meanwhile.
type limitedREST interface {
	UpdateMessage(channelID, messageID snowflake.ID, mu discord.MessageUpdate, opts ...rest.RequestOpt) (*discord.Message, error)
	CrosspostMessage(channelID, messageID snowflake.ID, opts ...rest.RequestOpt) (*discord.Message, error)
}

// extensionIndex is what the module reads of the extension repositories (extindex.Service).
type extensionIndex interface {
	Search(ctx context.Context, q db.DBTX, in extindex.SearchQuery) ([]extindex.Found, error)
	Listed(ctx context.Context, q db.DBTX, pkgs []string) (map[string][]extindex.Listing, error)
	Extensions(ctx context.Context) (exts []extmatch.Extension, cut bool, err error)
}

// guildCache is what the module reads from the gateway caches (the client's Caches): whether the server is
// there, its channels, and the bot's permissions in them.
type guildCache interface {
	pickers.ChannelCache
	core.RoleCache
	IsGuildUnready(guildID snowflake.ID) bool
	IsGuildUnavailable(guildID snowflake.ID) bool
}

// identity is the bot's own user ID, 0 until known (the client).
type identity interface {
	ID() snowflake.ID
}

// locales picks each output's printer (i18n.Locales).
type locales interface {
	ForServer() *i18n.Printer
	ForInteraction(i discord.Interaction) *i18n.Printer
	ForRequest(r *http.Request) *i18n.Printer
	Descriptions(m core.Msg) map[discord.Locale]string
}

// peopleResolver names the users the dashboard shows (people.Resolver); from requests only.
type peopleResolver interface {
	Resolve(ctx context.Context, ids []snowflake.ID, hints map[snowflake.ID]people.Person) map[snowflake.ID]people.Person
}

// Deps are the module's dependencies.
type Deps struct {
	Settings core.Source[Settings]
	Pool     *pgxpool.Pool
	GuildID  snowflake.ID // the bound server
	REST     discordREST
	NoRetry  limitedREST
	Index    extensionIndex
	Caches   guildCache
	Self     identity
	Status   sharedUpdates // told of the updates that are up
	Locales  locales
	People   peopleResolver
	Now      func() time.Time
	Log      *slog.Logger
}

// Module is the status updates module.
type Module struct {
	settings core.Source[Settings]
	pool     *pgxpool.Pool
	guild    snowflake.ID
	rest     discordREST
	noRetry  limitedREST
	index    extensionIndex
	caches   guildCache
	self     identity
	status   sharedUpdates
	locales  locales
	people   peopleResolver
	clock    func() time.Time
	log      *slog.Logger

	// off: only the dashboard section is there (EnterOff), and nothing is done in Discord.
	off bool
	// sending holds one token: whoever changes an update, a request or the job, holds it over the row and the
	// calls to Discord, for one update at a time.
	sending chan struct{}
	wake    core.Wake  // something is left to do in Discord
	telling sync.Mutex // held over a read of the updates and its publishing (tell)

	mu sync.Mutex // guards what is below
	// session counts what may have hidden deletions: a start, a new session, dropped events. seen is in which
	// one each post was last known to be there.
	session int
	seen    map[uuid.UUID]int
	// deletes counts the deletions in the server.
	deletes int
	tries   map[work]try
	holds   map[hold]time.Time
}

var (
	_ core.Commander    = (*Module)(nil)
	_ core.Interactive  = (*Module)(nil)
	_ core.Listener     = (*Module)(nil)
	_ core.DropObserver = (*Module)(nil)
	_ core.Limited      = (*Module)(nil)
	_ core.Worker       = (*Module)(nil)
	_ core.Reporter     = (*Module)(nil)
	_ core.Permissioned = (*Module)(nil)
	_ core.Capable      = (*Module)(nil)
)

// New returns the module.
func New(d Deps) *Module {
	return &Module{
		settings: d.Settings, pool: d.Pool, guild: d.GuildID, rest: d.REST, noRetry: d.NoRetry, index: d.Index, caches: d.Caches,
		self: d.Self, status: d.Status, locales: d.Locales, people: d.People, clock: d.Now, log: d.Log.With(slog.String("module", Name)),
		sending: make(chan struct{}, 1), wake: core.NewWake(),
		session: 1, seen: map[uuid.UUID]int{}, tries: map[work]try{}, holds: map[hold]time.Time{},
	}
}

// Name implements core.Module.
func (*Module) Name() string { return Name }

// Permissions implements core.Permissioned.
func (*Module) Permissions() discord.Permissions { return Permissions }

// Limits implements core.Limited: the handlers use the database.
func (*Module) Limits() core.Limits { return core.Limits{QueueBytes: queueBytes} }

// EnterOff has the module serve its dashboard section only, where drafts can be written (ADR 0032 §7).
func (m *Module) EnterOff(context.Context) { m.off = true }

// now is the time as the database keeps it, so a stored time equals the one in memory.
func (m *Module) now() time.Time { return m.clock().UTC().Truncate(time.Microsecond) }

// Listen implements core.Listener: posts deleted in Discord, and a new session, which may have missed one.
func (m *Module) Listen(subs *core.Subscriptions) {
	core.On(subs, func(e *events.GuildMessageDelete) snowflake.ID { return e.ChannelID }, func(ctx context.Context, e *events.GuildMessageDelete) error {
		return m.onDeleted(ctx, func(ctx context.Context) (int64, error) {
			return postsDeleted(ctx, m.pool, []snowflake.ID{e.MessageID})
		})
	})
	core.On(subs, func(e *gwext.GuildMessageDeleteBulk) snowflake.ID { return e.ChannelID }, func(ctx context.Context, e *gwext.GuildMessageDeleteBulk) error {
		return m.onDeleted(ctx, func(ctx context.Context) (int64, error) { return postsDeleted(ctx, m.pool, e.MessageIDs) })
	})
	core.On(subs, func(e *events.GuildChannelDelete) snowflake.ID { return e.ChannelID }, func(ctx context.Context, e *events.GuildChannelDelete) error {
		return m.onDeleted(ctx, func(ctx context.Context) (int64, error) { return channelDeleted(ctx, m.pool, e.ChannelID) })
	})
	core.On(subs, func(e *events.GuildReady) snowflake.ID { return e.GuildID }, func(context.Context, *events.GuildReady) error {
		m.missed()
		return nil
	})
}

// onDeleted records with drop what was deleted. It is counted first: a post that is being confirmed right now
// is looked for then, as drop doesn't find its message yet.
func (m *Module) onDeleted(ctx context.Context, drop func(ctx context.Context) (int64, error)) error {
	m.mu.Lock()
	m.deletes++
	m.mu.Unlock()
	ctx, cancel := db.Bound(ctx)
	defer cancel()
	n, err := drop(ctx)
	if n > 0 {
		m.log.InfoContext(ctx, "status posts deleted in Discord", slog.Int64("posts", n))
		m.tell(ctx)
	}
	if err != nil {
		m.missed() // the look for each post finds it
	}
	return err
}

// EventsDropped implements core.DropObserver: a dropped one may have been a post's deletion.
func (m *Module) EventsDropped(_ context.Context, d core.EventDrops) {
	for _, name := range []string{"GuildMessageDelete", "GuildMessageDeleteBulk", "GuildChannelDelete", "GuildReady"} {
		if d.Events[name] > 0 {
			m.missed()
			return
		}
	}
}

// missed has the job look for every post again.
func (m *Module) missed() {
	m.mu.Lock()
	m.session++
	m.mu.Unlock()
	m.wake.Signal()
}

// cached reports whether the server is cached whole: before READY, in an outage and while a new session's
// server is on its way a channel the caches lack may exist.
func (m *Module) cached() bool {
	_, ok := m.caches.Guild(m.guild)
	return ok && !m.caches.IsGuildUnready(m.guild) && !m.caches.IsGuildUnavailable(m.guild)
}

// ready reports whether the caches can say what the server has, and who the bot is: not before READY, nor in an outage.
func (m *Module) ready() bool { return m.self.ID() != 0 && m.cached() }

// missing are the permissions of want the bot lacks in ch, by their Discord names; none when the caches can't
// tell, as Discord then does.
func (m *Module) missing(ch discord.GuildChannel, want discord.Permissions) []string {
	me, err := core.CachedMember(m.caches, m.guild, m.self.ID())
	if err != nil {
		return []string{}
	}
	return append([]string{}, core.PermissionNames(want.Remove(m.caches.MemberPermissionsInChannel(ch, me)))...)
}
