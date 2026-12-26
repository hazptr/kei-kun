// Package botmsg is the bot messages module (ADR 0041): staff write a text or an embed on the
// dashboard, the bot posts it in a channel they could write in themselves, and they edit and delete it
// there later. A message is stored before it is sent, so a press never sends twice.
package botmsg

import (
	"context"
	"iter"
	"log/slog"
	"net/http"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/gwext"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/people"
)

// Name is the module's name.
const Name = "botmsg"

// Permissions is what the module's own calls need: posting and editing messages (View Channels, Send
// Messages, Embed Links) and looking for one whose post had no answer (Read Message History). Deleting
// its own messages needs none.
const Permissions = discord.PermissionViewChannel | discord.PermissionSendMessages |
	discord.PermissionEmbedLinks | discord.PermissionReadMessageHistory

// pingPermission is what pinging a role takes that not everyone may ping, of the sender and of the bot. The
// module doesn't ask for it: a server gives it in the channel where it wants such pings.
const pingPermission = discord.PermissionMentionEveryone

// queueBytes bounds the deletions waiting for their handler (ADR 0014 G9).
const queueBytes = 4 << 20

// discordREST is what the module does on Discord (the client's REST API), from requests only.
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
	Roles(guildID snowflake.ID) iter.Seq[discord.Role]
	Channel(channelID snowflake.ID) (discord.GuildChannel, bool)
	ChannelsForGuild(guildID snowflake.ID) iter.Seq[discord.GuildChannel]
	MemberPermissionsInChannel(channel discord.GuildChannel, member discord.Member) discord.Permissions
}

// identity is the bot's own user ID (the client).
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

// Deps are the module's dependencies.
type Deps struct {
	Pool    *pgxpool.Pool
	GuildID snowflake.ID // the bound server
	REST    discordREST
	Caches  guildCache
	Self    identity
	Locales locales
	People  peopleResolver
	Now     func() time.Time
	Log     *slog.Logger
}

// Module is the bot messages module.
type Module struct {
	pool    *pgxpool.Pool
	guild   snowflake.ID
	rest    discordREST
	caches  guildCache
	self    identity
	locales locales
	people  peopleResolver
	clock   func() time.Time
	log     *slog.Logger

	// sending holds one token: whoever changes a message holds it over the row and the call to Discord,
	// so one at a time does in the whole bot.
	sending chan struct{}
}

var (
	_ core.Listener     = (*Module)(nil)
	_ core.Limited      = (*Module)(nil)
	_ core.Permissioned = (*Module)(nil)
	_ core.Capable      = (*Module)(nil)
)

// New returns the module.
func New(d Deps) *Module {
	return &Module{
		pool: d.Pool, guild: d.GuildID, rest: d.REST, caches: d.Caches, self: d.Self, locales: d.Locales, people: d.People,
		clock: d.Now, log: d.Log.With(slog.String("module", Name)), sending: make(chan struct{}, 1),
	}
}

// Name implements core.Module.
func (*Module) Name() string { return Name }

// Permissions implements core.Permissioned.
func (*Module) Permissions() discord.Permissions { return Permissions }

// Limits implements core.Limited: the handlers use the database.
func (*Module) Limits() core.Limits { return core.Limits{QueueBytes: queueBytes} }

// now is the time as the database keeps it, so a stored time equals the one in memory.
func (m *Module) now() time.Time { return m.clock().UTC().Truncate(time.Microsecond) }

// Listen implements core.Listener: a message deleted in Discord leaves the list. One missed is noticed
// at its next change.
func (m *Module) Listen(subs *core.Subscriptions) {
	core.On(subs, func(e *events.GuildMessageDelete) snowflake.ID { return e.ChannelID }, func(ctx context.Context, e *events.GuildMessageDelete) error {
		return m.onDeleted(ctx, []snowflake.ID{e.MessageID})
	})
	core.On(subs, func(e *gwext.GuildMessageDeleteBulk) snowflake.ID { return e.ChannelID }, func(ctx context.Context, e *gwext.GuildMessageDeleteBulk) error {
		return m.onDeleted(ctx, e.MessageIDs)
	})
}

func (m *Module) onDeleted(ctx context.Context, ids []snowflake.ID) error {
	ctx, cancel := db.Bound(ctx)
	defer cancel()
	n, err := messagesDeleted(ctx, m.pool, ids)
	if n > 0 {
		m.log.DebugContext(ctx, "bot messages deleted in Discord", slog.Int64("messages", n))
	}
	return err
}
