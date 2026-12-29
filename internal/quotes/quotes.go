// Package quotes posts a member's message as a picture (ADR 0040): the Quote message command, in the
// message's own channel, with a Remove button for its author and for who quoted it, and /quotes, where a
// member refuses to be quoted. A quote goes when its original does. The quotes table says what is
// posted and what has still to be deleted, so neither a restart nor a failure of Discord loses it.
package quotes

import (
	"context"
	"image"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/card"
	"github.com/hazptr/kei-kun/internal/cardlook"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/msgtext"
	"github.com/hazptr/kei-kun/internal/posthere"
)

// Name is the module's name and settings group.
const Name = "quotes"

// needed is what a quote takes in its channel besides writing there: its file, and asking for the original.
const needed = discord.PermissionAttachFiles | discord.PermissionReadMessageHistory

// Permissions is what the module needs from Discord. Deleting its own messages needs none.
const Permissions = discord.PermissionViewChannel | discord.PermissionSendMessages | discord.PermissionSendMessagesInThreads | needed

// Command names and button patterns.
const (
	// CmdQuote is the message command's English name, its path ("/Quote") and gate key.
	CmdQuote = "Quote"

	cmdQuotes = "quotes"

	removePattern = "/remove/{message}/{author}/{by}"
	refusePath    = "/refuse"
	allowPath     = "/allow"
)

const (
	// keepFor is how long it is kept what was quoted.
	keepFor = 365 * 24 * time.Hour
	// expireEvery is how often older rows are deleted.
	expireEvery = 24 * time.Hour
	// queueBytes bounds the deletions waiting for their handler (ADR 0014 G9).
	queueBytes = 4 << 20
	// stuckAfter is how long a deletion may wait before health says so.
	stuckAfter = 15 * time.Minute
)

// discordREST is what the module calls on Discord besides answering interactions.
type discordREST interface {
	GetMessage(channelID, messageID snowflake.ID, opts ...rest.RequestOpt) (*discord.Message, error)
	DeleteMessage(channelID, messageID snowflake.ID, opts ...rest.RequestOpt) error
}

// guildCache is what the module reads from the gateway caches: the names a message mentions, its author,
// and what everyone can see.
type guildCache interface {
	Member(guildID, userID snowflake.ID) (discord.Member, bool)
	Role(guildID, roleID snowflake.ID) (discord.Role, bool)
	Channel(channelID snowflake.ID) (discord.GuildChannel, bool)
	MemberPermissionsInChannel(channel discord.GuildChannel, member discord.Member) discord.Permissions
}

// locales picks each output's printer (i18n.Locales).
type locales interface {
	ForInteraction(i discord.Interaction) *i18n.Printer
	ForServer() *i18n.Printer
	Descriptions(m core.Msg) map[discord.Locale]string
}

// drawer draws a quote (card.Renderer).
type drawer interface {
	Drawable(text msgtext.Text) error
	Quote(ctx context.Context, t card.Theme, v *card.Quote) ([]byte, error)
}

// pictures fetches avatars and custom emoji (avatars.Fetcher).
type pictures interface {
	Get(ctx context.Context, paths []string, px int) []*image.RGBA
}

// lookSource is how the server's cards look (cardlook.Store).
type lookSource interface {
	Look(ctx context.Context) (cardlook.Look, error)
	Image(ctx context.Context) ([]byte, error)
}

// Deps are the module's dependencies.
type Deps struct {
	Settings core.Source[Settings]
	Pool     *pgxpool.Pool
	GuildID  snowflake.ID // the bound server
	REST     discordREST
	Caches   guildCache
	Locales  locales
	Draw     drawer
	Pictures pictures
	Look     lookSource
	// PostHere has the cooldown of the posts members have the bot make.
	PostHere *posthere.Service
	// Global pauses the deletions while a global rate-limit reset is pending (main's restlimit.Limiter); nil
	// never does.
	Global actionq.GlobalLimit
	Now    func() time.Time
	Log    *slog.Logger
}

// Module is the quotes module.
type Module struct {
	settings core.Source[Settings]
	db       *store
	guild    snowflake.ID
	rest     discordREST
	caches   guildCache
	locales  locales
	draw     drawer
	pictures pictures
	look     lookSource
	limits   *limits
	global   actionq.GlobalLimit
	now      func() time.Time
	log      *slog.Logger

	// woken ends the job's wait: a quote is to be deleted.
	woken core.Wake
	// missed is that deletions may have been missed, so the newest quotes' originals have to be looked for:
	// those in unchecked, from nextCheck on. Only the job uses these two.
	missed    atomic.Bool
	unchecked []original
	nextCheck time.Time
}

var (
	_ core.Commander        = (*Module)(nil)
	_ core.MessageCommander = (*Module)(nil)
	_ core.Interactive      = (*Module)(nil)
	_ core.Listener         = (*Module)(nil)
	_ core.DropObserver     = (*Module)(nil)
	_ core.Limited          = (*Module)(nil)
	_ core.Worker           = (*Module)(nil)
	_ core.Permissioned     = (*Module)(nil)
	_ core.Reporter         = (*Module)(nil)
)

// New returns the module.
func New(d Deps) *Module {
	return &Module{
		settings: d.Settings, db: &store{pool: d.Pool, guild: d.GuildID, now: d.Now}, guild: d.GuildID, rest: d.REST, caches: d.Caches,
		locales: d.Locales, draw: d.Draw, pictures: d.Pictures, look: d.Look, limits: newLimits(d.PostHere, d.Now), global: d.Global,
		now: d.Now, log: d.Log.With(slog.String("module", Name)), woken: core.NewWake(),
	}
}

// Name implements core.Module.
func (*Module) Name() string { return Name }

// OriginalOf is the message that message is a quote of, 0 when it is no quote that is up (starboard.Deps.QuoteOf).
func (m *Module) OriginalOf(ctx context.Context, message snowflake.ID) (snowflake.ID, error) {
	return m.db.originalOf(ctx, message)
}

// OffNote is the note the module's mode control shows under Off.
func OffNote() core.Msg { return msgOffNote() }

// Permissions implements core.Permissioned.
func (*Module) Permissions() discord.Permissions { return Permissions }

// Limits implements core.Limited.
func (*Module) Limits() core.Limits { return core.Limits{QueueBytes: queueBytes} }

// MessageCommands implements core.MessageCommander: Quote, open to everyone.
func (m *Module) MessageCommands() []core.MessageCommand {
	return []core.MessageCommand{{
		Create: discord.MessageCommandCreate{
			Name: CmdQuote, NameLocalizations: m.locales.Descriptions(msgCmdQuote()),
			Contexts: []discord.InteractionContextType{discord.InteractionContextTypeGuild},
		},
		Handle: m.quote,
		Cap:    core.Public,
	}}
}

// Commands implements core.Commander: /quotes, open to everyone.
func (m *Module) Commands() []core.Command {
	return []core.Command{{
		Create: discord.SlashCommandCreate{
			Name: cmdQuotes, Description: msgCmdQuotes().English(), DescriptionLocalizations: m.locales.Descriptions(msgCmdQuotes()),
			Contexts: []discord.InteractionContextType{discord.InteractionContextTypeGuild},
		},
		Caps:  map[string]core.CapID{"/" + cmdQuotes: core.Public},
		Mount: func(r handler.Router) { r.SlashCommand("/"+cmdQuotes, m.slashQuotes) },
	}}
}

// Components implements core.Interactive: a quote's Remove button and the switch of /quotes.
func (m *Module) Components(r handler.Router) {
	r.ButtonComponent(removePattern, m.buttonRemove)
	r.ButtonComponent(refusePath, m.buttonRefuse)
	r.ButtonComponent(allowPath, m.buttonAllow)
}

// ComponentCaps implements core.Interactive. Remove checks who pressed it, the switch is about them.
func (*Module) ComponentCaps() map[string]core.CapID {
	return map[string]core.CapID{removePattern: core.Public, refusePath: core.Public, allowPath: core.Public}
}

// Jobs implements core.Worker: the one that deletes quotes and looks for their originals, and the one
// that forgets old quotes.
func (m *Module) Jobs() []core.Job {
	return []core.Job{
		{Name: "remove", Run: m.removeLoop},
		core.Every("expire", func() time.Duration { return expireEvery }, func(ctx context.Context) error {
			return m.db.expire(ctx, m.now().Add(-keepFor))
		}),
	}
}

// Health implements core.Reporter: the quotes to delete, Degraded while one has waited stuckAfter.
func (m *Module) Health(ctx context.Context) core.Health {
	var h core.Health
	n, oldest, err := m.db.waiting(ctx)
	if err != nil {
		m.log.WarnContext(ctx, "quotes to delete not counted", slog.Any("err", err))
		h.Add(core.NoStatus())
		return h
	}
	if n > 0 && m.now().Sub(oldest) >= stuckAfter {
		h.Add(core.Problem{State: core.StateDegraded, Text: msgHealthStuck()})
	}
	h.Queues = []core.QueueHealth{{Label: msgHealthQueue(), Waiting: n, OldestAt: oldest}}
	return h
}
