// Package emoji adds and manages the server's emoji (ADR 0022): /emoji add takes custom emoji,
// their Discord CDN links and 7TV and BTTV links, /emoji 7tv searches 7TV, /emoji upload takes
// an image file, and the Add emoji message command the custom emoji in a message;
// /emoji-manage renames and deletes; the dashboard's Emoji page shows the server's emoji and
// slots, adds by Search, Paste and Upload, and renames, restricts to roles and deletes. Every
// add runs one core (add.go): an admission slot, the image downloaded before any lock, then the
// list and the create under the module's lock through a client that never waits on or retries
// a 429. Every rename, roles change and delete runs another (manage.go) under the same lock.
// /suggest-emoji keeps an emoji a member suggests for staff to decide on (suggest.go), alone or by a vote, a
// Discord poll (vote.go), which can add its winners by itself (voteend.go). The uses of the server's emoji are counted from members' messages and reactions (uses.go);
// /emojis lists the most used ones (top.go).
package emoji

import (
	"context"
	"iter"
	"log/slog"
	"net/http"
	"regexp"
	"sync"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sync/semaphore"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/logpost"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/posthere"
)

// Name is the module's name.
const Name = "emoji"

// Permissions is what the module's own calls need: creating emoji (Create Expressions), and
// renaming, restricting and deleting them (Manage Expressions), its own creations included; a vote's; and
// Post here's.
const Permissions = posthere.Permissions | discord.PermissionCreateGuildExpressions | discord.PermissionManageGuildExpressions | votePermissions

// timeout bounds every interaction of the module: the commands, the message command and the
// modals (§6): 4 adds at their worst, far more at their usual few seconds.
const timeout = 5 * time.Minute

// emojiREST is what the module calls on Discord: the no-retry client (restlimit.NoRetry), so a
// 429 comes back at once instead of being waited out under the lock.
type emojiREST interface {
	GetEmojis(guildID snowflake.ID, opts ...rest.RequestOpt) ([]discord.Emoji, error)
	CreateEmoji(guildID snowflake.ID, emojiCreate discord.EmojiCreate, opts ...rest.RequestOpt) (*discord.Emoji, error)
	UpdateEmoji(guildID, emojiID snowflake.ID, emojiUpdate discord.EmojiUpdate, opts ...rest.RequestOpt) (*discord.Emoji, error)
	DeleteEmoji(guildID, emojiID snowflake.ID, opts ...rest.RequestOpt) error

	// The votes'.
	GetApplicationEmojis(applicationID snowflake.ID, opts ...rest.RequestOpt) ([]discord.Emoji, error)
	CreateApplicationEmoji(applicationID snowflake.ID, emojiCreate discord.EmojiCreate, opts ...rest.RequestOpt) (*discord.Emoji, error)
	DeleteApplicationEmoji(applicationID, emojiID snowflake.ID, opts ...rest.RequestOpt) error
	CreateMessage(channelID snowflake.ID, messageCreate discord.MessageCreate, opts ...rest.RequestOpt) (*discord.Message, error)
	GetMessage(channelID, messageID snowflake.ID, opts ...rest.RequestOpt) (*discord.Message, error)
	GetMessages(channelID, around, before, after snowflake.ID, limit int, opts ...rest.RequestOpt) ([]discord.Message, error)
	ExpirePoll(channelID, messageID snowflake.ID, opts ...rest.RequestOpt) (*discord.Message, error)
	DeleteMessage(channelID, messageID snowflake.ID, opts ...rest.RequestOpt) error
}

// guildCache is what the module reads from the gateway caches: the server's boost level and
// features (its slots), its roles (an emoji's roles), the bot's own permissions, a channel's too, and which
// emoji are the server's.
type guildCache interface {
	core.RoleCache
	Channel(channelID snowflake.ID) (discord.GuildChannel, bool)
	MemberPermissionsInChannel(channel discord.GuildChannel, member discord.Member) discord.Permissions
	Roles(guildID snowflake.ID) iter.Seq[discord.Role]
	Emoji(guildID, emojiID snowflake.ID) (discord.Emoji, bool)
}

// identity is the bot's own user ID; 0 until READY, so read it per use.
type identity interface {
	ID() snowflake.ID
}

// poster queues the mod-log line (logpost.Poster).
type poster interface {
	Enqueue(ctx context.Context, channelID snowflake.ID, post logpost.Post)
}

// locales picks each output's printer (i18n.Locales).
type locales interface {
	ForInteraction(i discord.Interaction) *i18n.Printer
	ForServer() *i18n.Printer
	ForRequest(r *http.Request) *i18n.Printer
	Descriptions(m core.Msg) map[discord.Locale]string
}

// resolver names the members who suggested (people.Resolver).
type resolver interface {
	Resolve(ctx context.Context, ids []snowflake.ID, hints map[snowflake.ID]people.Person) map[snowflake.ID]people.Person
}

// Deps are the module's dependencies.
type Deps struct {
	GuildID snowflake.ID // the bound server
	AppID   snowflake.ID // the bot's application, which holds the images of the votes
	// REST is the no-retry client (restlimit.NoRetry over the process's limiter).
	REST   emojiREST
	Caches guildCache
	Self   identity
	Posts  poster
	Shared core.Source[core.Shared] // the mod log and the server's language
	// Settings are the emoji group: the sources switched on.
	Settings core.Source[Settings]
	Locales  locales
	Pool     *pgxpool.Pool // the suggestions and the uses
	People   resolver
	// PostHere puts /emojis' private answer in the channel.
	PostHere *posthere.Service
	// HTTP is the fetcher's client: NewHTTPClient in production.
	HTTP    httpDoer
	Version string
	Now     func() time.Time
	Log     *slog.Logger
}

// slotCache is the last list of the server's emoji and when it was read.
type slotCache struct {
	list []discord.Emoji
	at   time.Time
	// writes counts the writes recorded in list (adds, changes, deletes); a list read that
	// started before one is older than the cache and isn't stored.
	writes uint64
}

// Module is the emoji module.
type Module struct {
	guild   snowflake.ID
	app     snowflake.ID
	rest    emojiREST
	caches  guildCache
	self    identity
	posts   poster
	shared  core.Source[core.Shared]
	set     core.Source[Settings]
	locales locales
	fetch   *fetcher
	seven   *sevenTV
	shown   *shownSet // the emotes the preview route may fetch
	now     func() time.Time
	log     *slog.Logger
	// admit holds the adds in flight, each with its image (§3); manage the one management
	// operation (a rename, a roles change, a batch of deletes); lock runs one list and write at a
	// time.
	admit, manage, lock *semaphore.Weighted

	suggestions suggestionStore
	people      resolver
	suggesting  *semaphore.Weighted // the one suggestion in work, with its image
	tries       tries

	// voting holds the one thing done with a vote at a time: a start, a stop, an add from one, the tidying.
	voting *semaphore.Weighted
	looks  looks
	tidied core.Wake // wakes the job that tidies
	voted  core.Wake // wakes the job that ends the votes
	ending ending

	uses     *uses
	useStore useStorer
	postHere *posthere.Poster // of /emojis
	emojiRef *regexp.Regexp   // emojiRef(), which every message with an emoji is read with

	mu     sync.Mutex
	paused time.Time // the emoji writes' backoff end
	slots  slotCache
}

var (
	_ core.Commander        = (*Module)(nil)
	_ core.MessageCommander = (*Module)(nil)
	_ core.Interactive      = (*Module)(nil)
	_ core.Reporter         = (*Module)(nil)
	_ core.Permissioned     = (*Module)(nil)
	_ core.Capable          = (*Module)(nil)
	_ core.Limited          = (*Module)(nil)
	_ core.Worker           = (*Module)(nil)
	_ core.Trigger          = (*Module)(nil)
	_ core.Listener         = (*Module)(nil)
	_ core.Drainer          = (*Module)(nil)
)

// New returns the module.
func New(d Deps) *Module {
	log := d.Log.With(slog.String("module", Name))
	f := newFetcher(d.HTTP, d.Version)
	return &Module{
		guild: d.GuildID, app: d.AppID, rest: d.REST, caches: d.Caches, self: d.Self, posts: d.Posts, shared: d.Shared,
		set: d.Settings, locales: d.Locales, fetch: f, seven: newSevenTV(f, d.Now, log), shown: newShownSet(d.Now), now: d.Now, log: log,
		admit: semaphore.NewWeighted(admissions), manage: semaphore.NewWeighted(1), lock: semaphore.NewWeighted(1),
		suggestions: suggestionStore{pool: d.Pool, guild: d.GuildID}, people: d.People,
		suggesting: semaphore.NewWeighted(1), tries: tries{last: map[snowflake.ID]time.Time{}},
		voting: semaphore.NewWeighted(1), tidied: core.NewWake(), voted: core.NewWake(),
		uses: newUses(d.Now, maxUsers), useStore: useStore{pool: d.Pool, guild: d.GuildID}, emojiRef: emojiRef(),
		postHere: d.PostHere.Poster(Name, "/post", posthere.Options{}),
	}
}

// Name implements core.Module.
func (*Module) Name() string { return Name }

// Permissions implements core.Permissioned.
func (*Module) Permissions() discord.Permissions { return Permissions }

// Limits implements core.Limited: the modals' and components' timeout, the commands' own, and the reactions' queue.
func (*Module) Limits() core.Limits {
	return core.Limits{Timeout: timeout, Shards: useShards, QueueBytes: useQueueBytes}
}

// Health implements core.Reporter: OK with the slots from the last list and when it was read, and
// the writes' backoff while it runs; Degraded while 7TV's backoff runs or its search pause has held
// for more than a minute, while uses aren't counted or saved, and while the end of a vote is held up. A full server is a figure, not
// Degraded: it is the server's state, not the bot's fault (§11). A missing Create or Manage
// Expressions is the permissions module's.
func (m *Module) Health(context.Context) core.Health {
	var h core.Health
	st := m.seven.status()
	if !st.DownUntil.IsZero() {
		h.Add(core.Problem{State: core.StateDegraded, Text: msgHealthDown(), Retry: st.DownUntil})
	}
	if !st.PausedUntil.IsZero() && m.now().Sub(st.PausedSince) > pausedHealthAfter {
		h.Add(core.Problem{State: core.StateDegraded, Text: msgHealthSearchPaused(), Retry: st.PausedUntil})
	}
	h.AddAll(m.uses.problems())
	h.AddAll(m.ending.problems())
	if list, at, ok := m.cachedList(); ok {
		s, a := m.slotCounts(list)
		h.Headline(msgHealthStatic(), core.Ratio{N: int64(s.Used), Of: int64(s.Max)})
		h.Headline(msgHealthAnimated(), core.Ratio{N: int64(a.Used), Of: int64(a.Max)})
		h.Figure(msgHealthListed(), core.At(at))
	}
	if until := m.pausedUntil(); !until.IsZero() {
		h.Figure(msgHealthWritesPaused(), core.At(until))
	}
	return h
}
