package binding

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"sync"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/gwext"
)

// Leave reasons: the reason attribute of "binding: left server".
const (
	reasonPublicBot   = "public_bot"
	reasonBeforeCheck = "joined_before_check"
	reasonCheckFailed = "check_failed"
	reasonOtherServer = "other_server"
)

// checker answers the application check (AppCheck).
type checker interface {
	Check(ctx context.Context) (Answer, error)
}

// binder stores the binding (Store): one transaction, returning the stored binding (another
// writer's if it won) and whether this call inserted it.
type binder interface {
	Bind(ctx context.Context, guild snowflake.ID) (Binding, bool, error)
}

// leaver leaves a server (the client's Rest).
type leaver interface {
	LeaveGuild(guildID snowflake.ID, opts ...rest.RequestOpt) error
}

// chunker requests a server's members over the gateway (the client's MemberChunkingManager).
type chunker interface {
	RequestMembersWithFilter(ctx context.Context, guildID snowflake.ID, presences bool, keep func(discord.Member) bool) ([]discord.Member, error)
}

// guildCache is the servers the gateway caches know and their members (the client's Caches).
type guildCache interface {
	Guild(guildID snowflake.ID) (discord.CacheGuild, bool)
	Guilds() iter.Seq[discord.CacheGuild]
	UnreadyGuildIDs() []snowflake.ID
	UnavailableGuildIDs() []snowflake.ID
	Members(guildID snowflake.ID) iter.Seq[discord.Member]
	MembersLen(guildID snowflake.ID) int
	AddMember(member discord.Member)
	RemoveMember(guildID, userID snowflake.ID) (discord.Member, bool)
	SelfUser() (discord.OAuth2User, bool)
}

// GuardDeps is what NewGuard needs.
type GuardDeps struct {
	Log *slog.Logger     // required
	Now func() time.Time // nil: time.Now
	// Bound is the stored binding's server; 0 while unbound.
	Bound   snowflake.ID
	Store   binder     // required
	Check   checker    // required: AppCheck
	Rest    leaver     // required: the client's Rest
	Caches  guildCache // required: the client's Caches
	Members chunker    // required: the client's MemberChunkingManager
}

// check reports the first missing dependency.
func (deps GuardDeps) check() error {
	switch {
	case deps.Log == nil:
		return errors.New("no logger")
	case deps.Store == nil:
		return errors.New("no store")
	case deps.Check == nil:
		return errors.New("no application check")
	case deps.Rest == nil:
		return errors.New("no rest client")
	case deps.Caches == nil:
		return errors.New("no caches")
	case deps.Members == nil:
		return errors.New("no member chunking")
	default:
		return nil
	}
}

// State is the setup state.
type State struct {
	// Known is set once a READY was seen and, while unbound, an application check answered.
	Known bool
	// PublicBot is the last answer's bot_public; false while bound (no checks).
	PublicBot bool
	// Bound is the bound server; 0 while unbound.
	Bound snowflake.ID
}

// Guard binds the first eligible server the bot is added to and leaves every other one
// (ADR 0012 §2). It is the client's listener for guild lifecycle events, the module binding
// (job guard, health) and the source of the setup state. Its state outlives each run of the job,
// so one Guard is registered on the setup host and then on the full host. Create it with
// NewGuard.
type Guard struct {
	log     *slog.Logger
	store   binder
	check   checker
	rest    leaver
	caches  guildCache
	chunker chunker
	// wake asks the job to work the pending map; one wake waits at most.
	wake chan struct{}
	now  func() time.Time
	// boundCh is closed on binding.
	boundCh chan struct{}

	mu    sync.Mutex
	bound snowflake.ID
	// pending holds one decision or leave per server; the latest event wins.
	pending map[snowflake.ID]entry
	seq     uint64
	// online is set once a READY was seen.
	online bool
	// answered is set once a check answered; public is the last answer, lastOK whether the
	// last check answered.
	answered bool
	public   bool
	lastOK   bool
	// lastCheck and lastAnswered are local times of the last check and the last answered one.
	lastCheck    time.Time
	lastAnswered time.Time
	// failing is the failure of the current run of failed checks; "" while checks answer.
	failing string
	// privateSince is Discord's time of the first private answer in an unbroken run of
	// answered checks, plus sinceMargin; zero outside such a run.
	privateSince time.Time
	// membersDue asks the job for the member list; list is the running one, nil for none; listed
	// is MembersListed.
	membersDue bool
	list       *memberList
	listed     bool
	// chunk is the last part of any member list the gateway brought.
	chunk gwext.GuildMembersChunk
	// listFailures counts the lists in a row that failed, and the next waits until listAfter.
	listFailures int
	listAfter    time.Time
	left         int
}

// entry is a server's pending decision (unbound) or leave.
type entry struct {
	// seq identifies the event that wrote it, so the job never resolves a newer one.
	seq  uint64
	name string
	// joinedAt is when the bot joined; decisions only.
	joinedAt time.Time
	leave    bool
	reason   string
	// failed is set when a leave failed; the tick clears it.
	failed bool
	// fromCache marks a leave taken from the caches at the bind rather than from an event.
	fromCache bool
}

var (
	_ bot.EventListener = (*Guard)(nil)
	_ core.Worker       = (*Guard)(nil)
	_ core.Reporter     = (*Guard)(nil)
)

// NewGuard returns the guard, bound to deps.Bound when it isn't 0.
func NewGuard(deps GuardDeps) (*Guard, error) {
	if err := deps.check(); err != nil {
		return nil, fmt.Errorf("binding guard: %w", err)
	}
	g := &Guard{
		log:     deps.Log.With(slog.String("module", "binding")),
		store:   deps.Store,
		check:   deps.Check,
		rest:    deps.Rest,
		caches:  deps.Caches,
		chunker: deps.Members,
		wake:    make(chan struct{}, 1),
		boundCh: make(chan struct{}),
		bound:   deps.Bound,
		pending: map[snowflake.ID]entry{},
		now:     deps.Now,
	}
	if g.now == nil {
		g.now = time.Now
	}
	if deps.Bound != 0 {
		close(g.boundCh)
	}
	return g, nil
}

// Name implements core.Module.
func (g *Guard) Name() string { return "binding" }

// OnEvent implements bot.EventListener. It records READYs and the guild lifecycle events of
// every server and wakes the job; it never blocks and never calls Discord. The bound server's
// GuildReady (each new session), join and GuildAvailable (the end of an outage) make its member list
// due; a READY, an outage and its GuildLeave give up the running one, for which its members' joins
// and leaves are noted. GuildAvailable of another server counts as a join, unless the guard has an
// entry for it: such a server was in READY and has been decided.
func (g *Guard) OnEvent(e bot.Event) {
	// Each case is sent by the seam test (TestListenerNeverCallsDiscord): a new one goes there too.
	switch ev := e.(type) {
	case *events.GuildMemberJoin:
		g.memberJoined(ev.GuildID, ev.Member)
		return
	case *events.GuildMemberLeave:
		g.memberLeft(ev.GuildID, ev.User.ID)
		return
	case *gwext.GuildMembersChunk:
		g.chunkArrived(ev)
		return
	case *events.Ready:
		g.mu.Lock()
		g.online = true
		g.membersDue = false // until the server's GuildReady
		g.giveUpList()
		g.mu.Unlock()
	case *events.GuildJoin:
		g.joined(ev.GuildID, ev.Guild)
	case *events.GuildReady:
		g.joined(ev.GuildID, ev.Guild)
	case *events.GuildAvailable:
		g.available(ev.GuildID, ev.Guild)
	case *events.GuildUnavailable:
		g.gone(ev.GuildID)
	case *events.GuildLeave:
		if g.gone(ev.GuildID) {
			g.log.Warn("binding: removed from bound server", slog.Uint64("guild_id", uint64(ev.GuildID)))
		}
		g.mu.Lock()
		delete(g.pending, ev.GuildID)
		g.mu.Unlock()
	default:
		return
	}
	g.poke()
}

// gone gives up the member list when id, which was left or has an outage, is the bound server, and
// reports whether it is.
func (g *Guard) gone(id snowflake.ID) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.bound == 0 || id != g.bound {
		return false
	}
	g.membersDue = false
	g.giveUpList()
	return true
}

// joined records a GuildJoin or GuildReady: unbound, a decision; bound, a leave of another server,
// or the member list of the bound one.
func (g *Guard) joined(id snowflake.ID, guild discord.CacheGuild) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.record(id, guild)
}

// record is joined with mu held.
func (g *Guard) record(id snowflake.ID, guild discord.CacheGuild) {
	switch {
	case g.bound == 0:
		g.put(id, entry{name: guild.Name, joinedAt: guild.JoinedAt})
	case id != g.bound:
		g.put(id, entry{name: guild.Name, leave: true, reason: reasonOtherServer})
	default:
		g.membersDue = true
		g.listFailures, g.listAfter = 0, time.Time{}
	}
}

// available records a GuildAvailable as a join, unless the guard has an entry for the server.
func (g *Guard) available(id snowflake.ID, guild discord.CacheGuild) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, known := g.pending[id]; !known {
		g.record(id, guild)
	}
}

// put records e for id under a new seq. The caller holds mu.
func (g *Guard) put(id snowflake.ID, e entry) {
	g.seq++
	e.seq = g.seq
	g.pending[id] = e
}

// poke wakes the job; a wake already waiting covers this one.
func (g *Guard) poke() {
	select {
	case g.wake <- struct{}{}:
	default:
	}
}

// Bound returns the bound server once there is one, or ctx's error if it ends first.
func (g *Guard) Bound(ctx context.Context) (snowflake.ID, error) {
	select {
	case <-g.boundCh:
		g.mu.Lock()
		defer g.mu.Unlock()
		return g.bound, nil
	case <-ctx.Done():
		return 0, fmt.Errorf("wait for binding: %w", ctx.Err())
	}
}

// State returns the setup state.
func (g *Guard) State() State {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.bound != 0 {
		return State{Known: g.online, Bound: g.bound}
	}
	return State{Known: g.online && g.answered, PublicBot: g.public}
}

// Health implements core.Reporter, never Down: OK while bound; Degraded while not bound, while
// checks fail or Public Bot is on (unbound), or while leaves are pending or the member list
// can't be read (bound).
func (g *Guard) Health(context.Context) core.Health {
	g.mu.Lock()
	defer g.mu.Unlock()
	leaving := 0
	for _, e := range g.pending {
		if e.leave {
			leaving++
		}
	}
	var h core.Health
	h.Headline(msgHealthLeft(), core.Count(g.left))
	problem := func(text core.Msg) { h.Add(core.Problem{State: core.StateDegraded, Text: text}) }
	switch {
	case g.bound == 0 && g.failing != "":
		problem(msgHealthCheckFailing())
	case g.bound == 0 && g.answered && g.public:
		problem(msgHealthPublicBot())
	case g.bound == 0:
		problem(msgHealthNotBound())
	case leaving > 0:
		problem(msgHealthLeaving(leaving))
	}
	if g.listFailures >= listFailuresShown {
		problem(msgHealthMembersNotRead())
	}
	return h
}
