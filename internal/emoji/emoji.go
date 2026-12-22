// Package emoji adds and manages the server's emoji (ADR 0022): /emoji add takes custom emoji,
// their Discord CDN links and 7TV and BTTV links, /emoji 7tv searches 7TV, /emoji upload takes
// an image file, and the Add emoji message command the custom emoji in a message;
// /emoji-manage renames and deletes; the dashboard's Emoji page shows the server's emoji and
// slots, adds by Search, Paste and Upload, and renames, restricts to roles and deletes. Every
// add runs one core (add.go): an admission slot, the image downloaded before any lock, then the
// list and the create under the module's lock through a client that never waits on or retries
// a 429. Every rename, roles change and delete runs another (manage.go) under the same lock.
package emoji

import (
	"context"
	"iter"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"golang.org/x/sync/semaphore"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/logpost"
)

// Name is the module's name.
const Name = "emoji"

// Permissions is what the module's own calls need: creating emoji (Create Expressions), and
// renaming, restricting and deleting them (Manage Expressions), its own creations included.
const Permissions = discord.PermissionCreateGuildExpressions | discord.PermissionManageGuildExpressions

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
}

// guildCache is what the module reads from the gateway caches: the server's boost level and
// features (its slots), its roles (an emoji's roles) and the bot's own permissions.
type guildCache interface {
	core.RoleCache
	Roles(guildID snowflake.ID) iter.Seq[discord.Role]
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

// Deps are the module's dependencies.
type Deps struct {
	GuildID snowflake.ID // the bound server
	// REST is the no-retry client (restlimit.NoRetry over the process's limiter).
	REST   emojiREST
	Caches guildCache
	Self   identity
	Posts  poster
	Shared core.Source[core.Shared] // the mod log and the server's language
	// Settings are the emoji group: the sources switched on.
	Settings core.Source[Settings]
	Locales  locales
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
)

// New returns the module.
func New(d Deps) *Module {
	log := d.Log.With(slog.String("module", Name))
	f := newFetcher(d.HTTP, d.Version)
	return &Module{
		guild: d.GuildID, rest: d.REST, caches: d.Caches, self: d.Self, posts: d.Posts, shared: d.Shared,
		set: d.Settings, locales: d.Locales, fetch: f, seven: newSevenTV(f, d.Now, log), shown: newShownSet(d.Now), now: d.Now, log: log,
		admit: semaphore.NewWeighted(admissions), manage: semaphore.NewWeighted(1), lock: semaphore.NewWeighted(1),
	}
}

// Name implements core.Module.
func (*Module) Name() string { return Name }

// Permissions implements core.Permissioned.
func (*Module) Permissions() discord.Permissions { return Permissions }

// Limits implements core.Limited: the modals' and components' timeout, the commands' own.
func (*Module) Limits() core.Limits { return core.Limits{Timeout: timeout} }

// Health implements core.Reporter: OK, with the slots from the last list and its age, and the
// writes' backoff while it runs; Degraded while 7TV's backoff runs (7TV: unreachable, since when
// and the last failure's class) or its search pause has held for more than a minute. A full
// server is a field value, not Degraded: it is the server's state, not the bot's fault (§11). A
// missing Create or Manage Expressions is the host's permissions row.
func (m *Module) Health(context.Context) core.Health {
	var h core.Health
	now := m.now()
	st := m.seven.status()
	var details []string
	if !st.DownUntil.IsZero() {
		details = append(details, "7TV: unreachable since "+st.DownSince.UTC().Format(time.RFC3339)+" ("+st.DownClass+")")
		h.Fields = append(h.Fields, core.Field{Name: "7TV backoff until", Value: st.DownUntil.UTC().Format(time.RFC3339)})
	}
	if !st.PausedUntil.IsZero() {
		if now.Sub(st.PausedSince) > pausedHealthAfter {
			details = append(details, "7TV: search paused")
		}
		h.Fields = append(h.Fields, core.Field{Name: "7TV search paused until", Value: st.PausedUntil.UTC().Format(time.RFC3339)})
	}
	if len(details) > 0 {
		h.State, h.Detail = core.StateDegraded, strings.Join(details, "; ")
	}
	if list, at, ok := m.cachedList(); ok {
		s, a := m.slotCounts(list)
		h.Fields = append(h.Fields, core.Field{Name: "Slots", Value: slotText(s, a) + " (" +
			duration.Format(now.Sub(at).Truncate(time.Second)) + " ago)"})
	}
	if until := m.pausedUntil(); !until.IsZero() {
		h.Fields = append(h.Fields, core.Field{Name: "Writes paused until", Value: until.UTC().Format(time.RFC3339)})
	}
	return h
}

// slotText is "static 37/50, animated 12/50".
func slotText(s, a Slots) string {
	var b strings.Builder
	b.WriteString("static ")
	b.WriteString(ratio(s))
	b.WriteString(", animated ")
	b.WriteString(ratio(a))
	return b.String()
}

func ratio(s Slots) string {
	return itoa(s.Used) + "/" + itoa(s.Max)
}
