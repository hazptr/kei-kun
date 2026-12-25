// Package levels is the levels module (ADR 0015): members earn XP for chatting and reach levels
// on a fixed curve. The chain step decides each award
// in memory, a job flushes the unsaved counts to the database in batches under a sequence that
// counts every batch exactly once, Drain writes the last batch at shutdown, and the members whose
// XP was dropped are posted to the mod log. Members who leave keep their XP, marked left by the
// leave handler and back by the join handler, and a job corrects the marks against the member
// cache. The flush's level-ups are announced, and members get the reward roles of
// the levels they reach through a durable outbox of role syncs run on an action queue.
// /rank shows a member's level, XP and rank, /leaderboard the members by XP, in all or this week's (week.go),
// both as images (cards.go), and the dashboard's Levels section configures the reward roles
// and the cards' look. Staff change a member's XP with /xp or on the member's page
// (change.go).
package levels

import (
	"cmp"
	"context"
	"iter"
	"log/slog"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sync/semaphore"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/dropnote"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/logpost"
	"github.com/hazptr/kei-kun/internal/memsize"
	"github.com/hazptr/kei-kun/internal/posthere"
	"github.com/hazptr/kei-kun/internal/shadowlog"
)

// poster queues posts to log channels (logpost.Poster).
type poster interface {
	Enqueue(ctx context.Context, channelID snowflake.ID, post logpost.Post)
}

// serverLocale renders text everyone reads (i18n.Locales).
type serverLocale interface {
	ForServer() *i18n.Printer
}

// gatewayCaches are the caches the module reads: channels for the chain step, members for
// reconcile, members and roles for the role syncs, the server's roles for the Rewards page.
type gatewayCaches interface {
	channelCache
	memberCache
	core.RoleCache
	roleLister
}

// roleLister lists the server's roles (the client's Caches).
type roleLister interface {
	Roles(guildID snowflake.ID) iter.Seq[discord.Role]
}

// Module is the levels module.
type Module struct {
	settings core.Source[Settings]
	shared   core.Source[core.Shared]
	access   scopeChecker
	db       flushDB
	caches   channelCache
	rest     discordREST
	posts    poster
	locales  answerLocales
	wouldLog shadowLog
	now      func() time.Time
	log      *slog.Logger
	// start is now() when the module was made: mono measures from it.
	start time.Time

	// guild is the bound server. members writes left_at; reconcile reads memberCache and xp a
	// page of pageSize rows (reconcilePage) at a time, readyWake makes it due after a GuildReady
	// and reconcileWake runs it now (after an import); it runs only while listing says the cache is right.
	guild         snowflake.ID
	members       membersDB
	memberCache   memberCache
	listing       memberListing
	pageSize      int
	readyWake     chan struct{}
	reconcileWake chan struct{}

	// evMu orders the handlers against reconcile's writes and markPendingLeft (members.go).
	// events is each member's last join or leave handled (mono), kept until a reconcile run
	// starts after it; pendingLeft the leaves that found no row.
	evMu        sync.Mutex
	events      map[snowflake.ID]time.Time
	pendingLeft map[snowflake.ID]struct{}

	buf *buffer

	// queue sends the announcements, keyed by channel; size estimates what an item holds.
	queue  *actionq.Queue
	size   func(v any) int64
	limits *announceLimits
	// announced, announceDropped and wouldAnnounce count members since the start: announced,
	// dropped (a limit, a pause, the queue, a failed send) and logged in Shadow.
	announced, announceDropped, wouldAnnounce atomic.Int64
	// unknownChannel is the channel a send last found unknown (Discord's 10003), until a send
	// there succeeds; 0 none.
	unknownChannel atomic.Uint64
	// The role rewards (roles.go): roles keeps the syncs, rest and self make them, roleCache
	// answers members, roles and the bot's place; roleQueue runs them, syncWake makes rolesync
	// due, queued (under syncMu) are the members whose sync is queued or running.
	roles     rolesDB
	self      identity
	roleCache core.RoleCache
	// roleList lists the server's roles for the Rewards page (section.go).
	roleList roleLister
	// imports runs the Amari import for the Import page (importsection.go); importBusy is held
	// while one upload is read and run.
	imports    importDB
	importBusy atomic.Bool
	// importing is the import being written, for GET /import; nil: none.
	importing atomic.Pointer[ImportRun]
	// changes writes staff's XP changes (change.go).
	changes   changeDB
	roleQueue *actionq.Queue
	syncWake  chan struct{}
	syncMu    sync.Mutex
	queued    map[snowflake.ID]struct{}
	// rewardSnap is the rewards rolesync last read, for health; would counts shadow's syncs;
	// rolesChanged and rolesRefused count role calls done and refused since the start.
	rewardSnap                 atomic.Pointer[[]reward]
	would                      wouldSync
	rolesChanged, rolesRefused atomic.Int64

	// rankDB answers /rank and board reads /leaderboard's pages; postHere puts the answers
	// of both in the channel (rank.go, leaderboard.go). cards draws them, people names their members; previews is
	// held by the one dashboard preview drawn at a time, uploading while a background is read
	// (cardsection.go).
	rankDB   rankDB
	board    leaderboardDB
	postHere *posthere.Poster
	// cardTimeout bounds making and sending one card.
	cardTimeout time.Duration
	cards       *cards
	people      namer
	fixed       fixedCounter
	// styles keeps the looks members pick for their own cards (style.go).
	styles     styleDB
	styleTurns styleTurns
	previews   *semaphore.Weighted
	uploading  atomic.Bool

	// notRecorded collects the members the buffer refused (kindNotRecorded); lost those whose
	// XP Drain could not write (kindLost).
	notRecorded, lost *dropnote.Period
	// base is the flush job's context without its cancellation, for the not-recorded notice
	// posted from its period's timer; context.Background() until the job starts.
	base atomic.Pointer[context.Context]
	// jobs is the flush job's context, or EnterOff's: a written import ends with it (importsection.go);
	// context.Background() until the job starts.
	jobs atomic.Pointer[context.Context]

	// sem is held by the flush job's run, an XP change (change.go) and Drain, one at a time; the flush state below is
	// theirs.
	sem chan struct{}
	// seq is the last batch known landed, once loaded (seqLoaded); kept is a batch whose
	// transaction failed, not known to have landed or not, or unnumbered (n = 0) when the number
	// it would carry isn't known to be right.
	seq       int64
	seqLoaded bool
	kept      *batch
	// ups are the level-ups saved since the last announcement, for the flush job's next.
	ups []levelUp
	// unclear are the XP changes no try of which got an answer (at most maxUnclear): asked for
	// again, one that turns out to have landed is still to be posted.
	unclear map[xpRequest]struct{}
	// failures counts the failed runs since the last warning, warned is its time (mono).
	failures int
	warned   time.Time

	// keptRows is len(kept.rows), for health.
	keptRows atomic.Int64
	// refused counts the messages the bound refused, refusedAt the last (mono, unix ms);
	// parentUnknown the messages in a channel the cache lacked; scopeMisses those whose author
	// the cache couldn't resolve for levels.no_xp.
	refused, refusedAt, parentUnknown, scopeMisses atomic.Int64

	// testBeforeTake, when set, runs in the flush just before the buffer's batch is taken;
	// testBeforeWrites in reconcile between a page's reads and its writes.
	testBeforeTake, testBeforeWrites func()

	mu sync.Mutex
	// lastFlush is the last run that left nothing unwritten; failingSince the first failed run
	// since then (zero while not failing). Both mono.
	lastFlush, failingSince time.Time
	// skipped is the last reconcile's skip for a partial member cache.
	skipped reconcileSkip

	// inShadow: the module runs in Shadow (ADR 0020 §1), set by EnterShadow before it is
	// registered and fixed for the run: XP counts, role changes and announcements are logged and
	// not made, whatever levels.reward_roles says.
	inShadow bool
	// off: only the dashboard section is there (ADR 0032 §7), set by EnterOff: XP changes and role
	// syncs are refused.
	off bool
}

var (
	_ core.Shadowable   = (*Module)(nil)
	_ core.Trigger      = (*Module)(nil)
	_ core.Listener     = (*Module)(nil)
	_ core.Limited      = (*Module)(nil)
	_ core.Worker       = (*Module)(nil)
	_ core.Drainer      = (*Module)(nil)
	_ core.Reporter     = (*Module)(nil)
	_ core.Permissioned = (*Module)(nil)
	_ core.Commander    = (*Module)(nil)
	_ core.Interactive  = (*Module)(nil)
	_ core.Capable      = (*Module)(nil)
)

// Permissions is what the module needs (ADR 0009): seeing a channel and sending in it and its
// threads, for the level-up announcements (§16) and, with files, the posted cards, and Manage Roles,
// for the reward roles (§7). Fixed whatever the settings.
const Permissions = posthere.Permissions | discord.PermissionManageRoles

// Permissions implements core.Permissioned.
func (*Module) Permissions() discord.Permissions { return Permissions }

// shadowLog keeps what the module would have done (shadowlog.Recorder). Record never waits.
type shadowLog interface {
	Record(ctx context.Context, e shadowlog.Entry)
}

// fixedCounter counts the issues member filed that a merged change closed.
type fixedCounter func(ctx context.Context, member snowflake.ID) (int, error)

// Deps are what the module works with.
type Deps struct {
	Settings core.Source[Settings]
	Shared   core.Source[core.Shared] // names the mod log channel the drop notices go to
	Access   scopeChecker             // answers levels.no_xp
	Pool     *pgxpool.Pool
	GuildID  snowflake.ID
	// Caches answer a thread's parent, whether the announcement channel exists, the cached members and roles.
	Caches gatewayCaches
	// Members says when the cached members are all of the server's and nobody else.
	Members memberListing
	// REST sends the announcements and, with Self (the bot), makes the role changes.
	REST  discordREST
	Self  identity
	Posts poster // queues the notices
	// Locales render the notices, the announcements and the audit-log reasons for the server, /rank's and
	// /leaderboard's answers for the member or the server and their descriptions.
	Locales answerLocales
	// Global pauses both of REST's uses while a global rate-limit reset is pending (main's
	// restlimit.Limiter); nil never pauses.
	Global actionq.GlobalLimit
	Would  shadowLog // keeps what Shadow and the trials would do
	People namer     // names the members on the cards
	// Draw, Avatars and Look make the cards. Shared with every other feature that draws, so main hands
	// all of them the same ones.
	Draw    cardDrawer
	Avatars avatarSource
	Look    lookStore
	// Fixed is how many issues a member filed were fixed: the badge on their card.
	Fixed fixedCounter
	// PostHere posts a member's private card in the channel when they ask for it.
	PostHere *posthere.Service
	// CardTimeout replaces cardTimeout when set: a test that draws many at once under -race needs longer.
	CardTimeout time.Duration
	// Now is the clock: its readings' monotonic part times cooldowns, eviction, the announcement limits and health.
	Now func() time.Time
	Log *slog.Logger
}

// deps are Deps with what New makes itself and tests replace.
type deps struct {
	Deps
	db       flushDB
	members  membersDB
	roles    rolesDB
	rank     rankDB
	board    leaderboardDB
	imports  importDB
	changes  changeDB
	styles   styleDB
	seed     uint64 // the awards' random source
	maxHeld  int    // the buffer's bound
	pageSize int    // reconcile's page
}

// New returns the module.
func New(d Deps) *Module {
	pool, guild := d.Pool, d.GuildID
	return newModule(deps{
		Deps: d, db: pgFlush{pool: pool, guild: guild}, members: pgMembers{pool: pool, guild: guild}, roles: pgRoles{pool: pool, guild: guild},
		rank: pgRank{pool: pool, guild: guild}, board: pgBoard{pool: pool, guild: guild},
		imports: pgImport{pool: pool, guild: guild}, changes: pgChanges{pool: pool, guild: guild},
		styles: pgStyles{pool: pool, guild: guild},
		seed:   rand.Uint64(), maxHeld: maxHeld, pageSize: reconcilePage, //nolint:gosec // seeds the awards
	})
}

func newModule(d deps) *Module {
	log := d.Log.With(slog.String("module", "levels"))
	m := &Module{
		settings: d.Settings, shared: d.Shared, access: d.Access, guild: d.GuildID, db: d.db, members: d.members, caches: d.Caches,
		memberCache: d.Caches, listing: d.Members, pageSize: d.pageSize, readyWake: make(chan struct{}, 1), reconcileWake: make(chan struct{}, 1),
		events: map[snowflake.ID]time.Time{}, pendingLeft: map[snowflake.ID]struct{}{}, rest: d.REST,
		posts: d.Posts, locales: d.Locales, now: d.Now, log: log, start: d.Now(),
		buf: newBuffer(d.maxHeld, d.seed), sem: make(chan struct{}, 1), unclear: map[xpRequest]struct{}{},
		queue: actionq.New(announceConfig(d.Global), d.Now, log), size: memsize.New().Of, limits: newAnnounceLimits(),
		roles: d.roles, self: d.Self, roleCache: d.Caches, roleList: d.Caches, imports: d.imports, changes: d.changes, syncWake: make(chan struct{}, 1),
		queued: map[snowflake.ID]struct{}{}, roleQueue: actionq.New(roleConfig(d.Global), d.Now, log),
		rankDB: d.rank, board: d.board, postHere: d.PostHere.Poster("levels", "/post", posthere.Options{}),
		cards:       &cards{draw: d.Draw, look: d.Look, avatars: d.Avatars},
		cardTimeout: cmp.Or(d.CardTimeout, cardTimeout), wouldLog: d.Would, people: d.People, previews: semaphore.NewWeighted(1),
		styles: d.styles, styleTurns: newStyleTurns(), fixed: d.Fixed,
	}
	base := context.Background() // replaced by the flush job; a notice before it has no other context
	m.base.Store(&base)
	m.jobs.Store(&base)
	m.notRecorded = dropnote.NewPeriod(dropnote.Options{Now: d.Now, OnClose: m.reportNotRecorded, Log: m.log})
	m.lost = dropnote.NewPeriod(dropnote.Options{Now: d.Now, Log: m.log})
	return m
}

func (m *Module) baseCtx() context.Context { return *m.base.Load() }

// mono is the module's steady clock: its start plus the time since on now's monotonic reading, so
// a step of the wall clock (NTP) neither freezes cooldowns nor holds entries past theirs. Under a
// clock without monotonic readings (a test's manual clock, synctest) it is now.
func (m *Module) mono() time.Time { return m.start.Add(m.now().Sub(m.start)) }

// clocks is the steady clock (mono) and how far the wall clock is ahead of it, in milliseconds.
func (m *Module) clocks() (steady, skew int64) {
	now := m.now()
	steady = m.start.Add(now.Sub(m.start)).UnixMilli()
	return steady, now.UnixMilli() - steady
}

// thisWeek is the week it is now.
func (m *Module) thisWeek() week { return weekOf(m.now()) }

// Name implements core.Module.
func (*Module) Name() string { return "levels" }

// EnterShadow implements core.Shadowable: from here role changes and announcements are logged,
// not made (the host registers none of its commands). Called once, before the host
// starts it.
func (m *Module) EnterShadow() { m.inShadow = true }

// EnterOff leaves the module its dashboard section alone, for a feature that is Off. ctx ends with the
// bot, and an import with it. Called once, instead of registering the module.
func (m *Module) EnterOff(ctx context.Context) {
	m.off = true
	m.jobs.Store(&ctx)
}

// OnMessage implements core.Trigger, last in the chain (ADR 0015 §4): it decides the award in
// memory, with no statement and no Discord call, and always passes. A claimed message counts;
// one an earlier step dropped never arrives.
func (m *Module) OnMessage(_ context.Context, msg *core.Message) (core.Verdict, error) {
	s := m.settings.Current()
	e := msg.Event
	if !memberMessage(&e.Message) {
		return core.Pass, nil
	}
	switch channelPlace(m.caches, s.ExemptChannels, e.ChannelID) {
	case placeExempt:
		return core.Pass, nil
	case placeUnknown:
		m.parentUnknown.Add(1)
		return core.Pass, nil
	case placeEarns:
	}
	user := e.Message.Author.ID
	if m.noXP(user, e.Message.Member) {
		return core.Pass, nil
	}
	now := m.mono()
	if m.buf.observe(user, e.ChannelID, now.UnixMilli(), s.Cooldown.Milliseconds(), s.XPMin, s.XPMax) == awardRefused {
		m.refusedAt.Store(now.UnixMilli())
		m.refused.Add(1)
		m.notRecorded.Note(kindNotRecorded, 1, user)
	}
	return core.Pass, nil
}

// Jobs implements core.Worker: the flush job, every flushEvery, reconcile (members.go), rolesync
// (roles.go), and the role queue's and the announcement queue's workers (`role-actions` and
// `actions`, which outlive them until Drain).
func (m *Module) Jobs() []core.Job {
	every := core.Every("flush", func() time.Duration { return flushEvery }, m.flush)
	return []core.Job{
		{Name: every.Name, Run: func(ctx context.Context) error {
			base := context.WithoutCancel(ctx)
			m.base.Store(&base)
			m.jobs.Store(&ctx)
			return every.Run(ctx)
		}},
		{Name: "reconcile", Run: m.reconcileJob},
		{Name: "rolesync", Run: m.rolesyncJob},
		{Name: "role-actions", Run: m.roleQueue.Job().Run},
		m.queue.Job(),
	}
}

// queueBytes bounds what the module's shards hold: member events are ~8 KiB at most, so 512 KiB a
// shard at 8 shards (ADR 0014 G9). The chain's shards are the host's.
const queueBytes = 4 << 20

// Limits implements core.Limited.
func (*Module) Limits() core.Limits { return core.Limits{QueueBytes: queueBytes} }

// degradedFor is how long health stays Degraded after the bound refused a message, and how long
// flushes fail before it degrades.
const degradedFor = time.Minute

// Health implements core.Reporter: the last save of XP and the members with unsaved XP, the messages
// in channels the cache lacked and those the bound refused; a problem once saves have failed for a
// minute, for a minute after a refusal, and while the last reconcile was skipped for a partial
// member cache. The role rewards' counts and queue, with a problem per reward role the bot can't
// give (rolesHealth); with announcements on, their counts and queue, with a problem for a missing
// announcement channel and per channel paused for permissions (announceHealth). Never Down.
//
// Unsaved members is approximate while a batch is kept: the larger of the kept batch's members and
// the buffer's members with unsaved counts, so a member in both counts once, and the count is a
// lower bound (exact when one of the two is empty). Telling the overlap apart would walk both.
func (m *Module) Health(ctx context.Context) core.Health {
	now := m.mono()
	unsaved := max(m.buf.unsavedMembers(), int(m.keptRows.Load()))
	m.mu.Lock()
	last, failing, skipped := m.lastFlush, m.failingSince, m.skipped
	m.mu.Unlock()
	var h core.Health
	h.Headline(msgHealthSaved(), core.At(last))
	h.Technical(msgHealthUnsaved(), int64(unsaved))
	if n := m.refused.Load(); n > 0 {
		h.Headline(msgHealthNotRecorded(), core.Count(n))
	}
	h.Technical(msgHealthParentUnknown(), m.parentUnknown.Load())
	h.Technical(msgHealthScopeMisses(), m.scopeMisses.Load())
	problem := func(text core.Msg) { h.Add(core.Problem{State: core.StateDegraded, Text: text}) }
	if !failing.IsZero() && now.Sub(failing) >= degradedFor {
		problem(msgHealthNotSaved(now.Sub(failing).Round(time.Minute)))
	}
	if at := m.refusedAt.Load(); at != 0 && now.Sub(time.UnixMilli(at)) < degradedFor {
		problem(msgHealthFull())
	}
	if skipped.count != 0 {
		problem(msgHealthSkipped(skipped.cached, skipped.count))
	}
	s := m.settings.Current()
	since, shadow := core.Group{Title: msgHealthSince()}, core.Group{Title: msgHealthShadow()}
	m.rolesHealth(&h, &since, &shadow)
	announcing := s.Announce == AnnounceHere || s.Announce == AnnounceChannel
	if announcing {
		m.announceHealth(&s, now, &h, &since, &shadow)
	}
	h.Groups = append(h.Groups, since)
	if len(shadow.Figures) > 0 {
		h.Groups = append(h.Groups, shadow)
	}
	m.roleQueue.Report(ctx, &h, msgHealthRoleQueue())
	if announcing {
		m.queue.Report(ctx, &h, msgHealthAnnounceQueue())
	}
	return h
}
