// Package tags is the tags module (ADR 0016): stored texts a member posts by name, as "!name"
// in a message (the chain step) or with /tag, with aliases, an owner, a uses counter and the
// placeholders of placeholders.go; /tags manages them, and the dashboard's
// Tags section does the same through the same cores. Every tag is kept in memory, so a message
// costs no database read.
package tags

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/memsize"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/posthere"
	"github.com/hazptr/kei-kun/internal/reply"
	"github.com/hazptr/kei-kun/internal/shadowlog"
)

// Permissions is what the module's own calls need: posting tags (View Channels, Send Messages,
// Send Messages in Threads), replying to the message a call answers (Read Message History) and
// deleting the prefix calls of tags set to (Manage Messages: another member's message); and what
// posted answers need.
const Permissions = posthere.Permissions | discord.PermissionReadMessageHistory | discord.PermissionManageMessages

// indexEvery is how often the index job looks for writes by another process (the import).
const indexEvery = 30 * time.Second

// discordREST is what the module does on Discord (the client's REST API).
type discordREST interface {
	CreateMessage(channelID snowflake.ID, mc discord.MessageCreate, opts ...rest.RequestOpt) (*discord.Message, error)
	DeleteMessage(channelID, messageID snowflake.ID, opts ...rest.RequestOpt) error
}

// locales picks each output's printer (i18n.Locales).
type locales interface {
	ForInteraction(i discord.Interaction) *i18n.Printer
	ForServer() *i18n.Printer
	ForRequest(r *http.Request) *i18n.Printer
	Descriptions(m core.Msg) map[discord.Locale]string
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
	Settings core.Source[Settings]
	Pool     *pgxpool.Pool
	GuildID  snowflake.ID // the bound server
	REST     discordREST
	// Access answers tags.manage for the members a restricted tag's roles don't open; Caches
	// builds their member (core.MemberFromCache) and lists the roles the dashboard offers.
	Access  accessChecker
	Caches  guildCache
	Locales locales
	People  peopleResolver // the dashboard's names; nil without the dashboard
	// Global pauses the reply queue while a global rate-limit reset is pending (main's
	// restlimit.Limiter); nil never pauses.
	Global actionq.GlobalLimit
	// Taken are the names the prefix form leaves to another feature, as set now: a tag, or an alias,
	// under one is an unknown name there, whatever that feature's mode (ADR 0034 §6). nil for none.
	// TakenFix is where they are set.
	Taken    func() []string
	TakenFix *core.Fix
	// PostHere puts the private answers of /tag, /tags info and /tags list in the channel.
	PostHere *posthere.Service
	Would    shadowLog // keeps what Shadow would have done
	Now      func() time.Time
	Pick     func(n int) int // {random:…}'s choice: a number in [0, n); nil is random
	Log      *slog.Logger
}

// Module is the tags module.
type Module struct {
	settings core.Source[Settings]
	pool     *pgxpool.Pool
	reader   func(ctx context.Context, fn func(q db.DBTX) error) error
	guild    snowflake.ID
	rest     discordREST
	access   accessChecker
	caches   guildCache
	locales  locales
	people   peopleResolver
	index    *index
	prefixes reply.Prefixes  // tags.prefix, split
	reserved func() []string // Deps.Taken
	takenFix *core.Fix
	cool     *reply.Cooldowns[snowflake.ID] // by channel
	shadow   reply.Throttle                 // shadow mode's "would answer tag" lines
	deletes  reply.Throttle                 // the "tag call not deleted" warnings
	queue    *actionq.Queue                 // the prefix replies, off the chain, keyed by channel
	size     func(any) int64
	renderer renderer
	would    shadowLog
	now      func() time.Time
	log      *slog.Logger
	// inShadow: the module runs in Shadow (ADR 0020 §1), set by EnterShadow before it is
	// registered and fixed for the run: the prefix logs what it would answer.
	inShadow bool
	// off: only the dashboard section is there (ADR 0032 §7), set by EnterOff: the index stays empty.
	off bool
	// Post here (ADR 0033): infoPost copies /tags info's answer, tagPost /tag's under the tags'
	// cooldown too, and listPost posts the list of the tags everyone may use.
	infoPost, tagPost, listPost *posthere.Poster
	// accessMisses counts the tags.manage checks the cache couldn't resolve (read as not
	// holding it); deleteFails the prefix calls a tag set to delete them left in place.
	accessMisses, deleteFails atomic.Int64
}

var (
	_ core.Shadowable   = (*Module)(nil)
	_ core.Commander    = (*Module)(nil)
	_ core.Interactive  = (*Module)(nil)
	_ core.Trigger      = (*Module)(nil)
	_ core.Worker       = (*Module)(nil)
	_ core.Drainer      = (*Module)(nil)
	_ core.Reporter     = (*Module)(nil)
	_ core.Permissioned = (*Module)(nil)
	_ core.Capable      = (*Module)(nil)
)

// New returns the module.
func New(d Deps) *Module {
	log := d.Log.With(slog.String("module", "tags"))
	pool := d.Pool
	read := func(ctx context.Context, fn func(q db.DBTX) error) error { return db.Read(ctx, pool, fn) }
	pick := d.Pick
	if pick == nil {
		pick = rand.IntN
	}
	m := &Module{
		settings: d.Settings, pool: d.Pool, reader: read, guild: d.GuildID, rest: d.REST, access: d.Access,
		caches: d.Caches, locales: d.Locales, people: d.People, index: newIndex(d.GuildID, read),
		cool:  reply.NewCooldowns[snowflake.ID](maxChannels),
		queue: actionq.New(replyConfig(d.Global), d.Now, log), size: memsize.New().Of,
		renderer: renderer{now: d.Now, pick: pick}, would: d.Would,
		reserved: d.Taken, takenFix: d.TakenFix,
		now: d.Now, log: log,
	}
	m.infoPost = d.PostHere.Poster("tags", "/post", posthere.Options{Check: m.checkPost})
	m.tagPost = d.PostHere.Poster("tags", "/post-tag", posthere.Options{Cooldown: postCooldown{m}, Check: m.checkPost})
	m.listPost = d.PostHere.Poster("tags", "/post-list", posthere.Options{Answer: m.openList})
	return m
}

// Name implements core.Module.
func (*Module) Name() string { return "tags" }

// EnterShadow implements core.Shadowable: from here the prefix answers nothing and logs what it
// would (the host registers neither /tag nor /tags). Called once, before the host starts it.
func (m *Module) EnterShadow() { m.inShadow = true }

// EnterOff leaves the module its dashboard section alone, for a feature that is Off: nothing keeps the
// tags in memory. Called once, instead of registering the module.
func (m *Module) EnterOff(context.Context) { m.off = true }

// Permissions implements core.Permissioned.
func (*Module) Permissions() discord.Permissions { return Permissions }

// Jobs implements core.Worker: the index job, which loads the tags at start and then every 30 s
// reloads them when another process wrote (tag_state's version moved), and the reply queue's
// workers (actions, which outlive it until Drain).
func (m *Module) Jobs() []core.Job {
	return []core.Job{core.Every("index", func() time.Duration { return indexEvery }, m.refresh), m.queue.Job()}
}

// refresh reloads the index when its version is behind the stored one. A failure is returned,
// so the host restarts the job with backoff.
func (m *Module) refresh(ctx context.Context) error {
	stale, err := m.index.stale(ctx)
	if err != nil || !stale {
		return err
	}
	return m.index.load(ctx)
}

// Drain implements core.Drainer: it sends the queued replies within ctx and stops the reply
// queue's workers.
func (m *Module) Drain(ctx context.Context) error {
	return m.queue.Drain(ctx) //nolint:wrapcheck // the host names the module
}

// Health implements core.Reporter: the tag count, the names another feature took, the prefix off, the
// paused channels, the prefix calls left undeleted, the access checks the cache missed and the
// reply queue. It loads the tags if the index job hasn't yet; a problem while they can't be.
func (m *Module) Health(ctx context.Context) core.Health {
	s := m.settings.Current()
	var h core.Health
	snap := m.index.get()
	if snap == nil {
		if err := m.index.load(ctx); err != nil {
			m.log.WarnContext(ctx, "load tags for health", slog.Any("err", err))
		}
		snap = m.index.get()
	}
	if snap == nil {
		h.Add(core.Problem{State: core.StateDegraded, Text: msgHealthNotLoaded()})
	} else {
		h.Headline(msgHealthTags(), core.Count(snap.tags))
		h.AddAll(m.clashes(snap))
	}
	if n := m.deleteFails.Load(); n > 0 {
		h.Headline(msgHealthNotDeleted(), core.Count(n))
	}
	if s.Prefix == "" {
		h.Figure(msgHealthPrefix(), msgHealthPrefixOff())
	}
	if n := m.cool.Paused(m.now()); n > 0 {
		h.Figure(msgHealthPaused(), core.Count(n))
	}
	h.Technical(msgHealthAccessMisses(), m.accessMisses.Load())
	m.queue.Report(ctx, &h, msgHealthReplies())
	return h
}

// errNotLoaded is a call that needs the index before its first load.
var errNotLoaded = errors.New("tags not loaded yet")

// snapshot is the index, or errNotLoaded before its first load.
func (m *Module) snapshot() (*snapshot, error) {
	s := m.index.get()
	if s == nil {
		return nil, fmt.Errorf("tags: %w", errNotLoaded)
	}
	return s, nil
}
