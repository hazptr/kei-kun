// Package levels is the levels module (ADR 0015): members earn XP for chatting and reach levels
// on a fixed curve. This version (slice L1) counts XP: the chain step decides each award in
// memory, a job flushes the unsaved counts to the database in batches under a sequence that
// counts every batch exactly once, Drain writes the last batch at shutdown, and the members whose
// XP was dropped are posted to the mod log.
package levels

import (
	"context"
	"log/slog"
	"math/rand/v2"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/dropnote"
	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/logpost"
)

// poster queues posts to log channels (logpost.Poster).
type poster interface {
	Enqueue(ctx context.Context, channelID snowflake.ID, post logpost.Post)
}

// serverLocale renders text everyone reads (i18n.Locales).
type serverLocale interface {
	ForServer() *i18n.Printer
}

// Module is the levels module.
type Module struct {
	settings core.Source[Settings]
	shared   core.Source[core.Shared]
	db       flushDB
	caches   channelCache
	posts    poster
	locales  serverLocale
	now      func() time.Time
	log      *slog.Logger
	// start is now() when the module was made: mono measures from it.
	start time.Time

	buf *buffer

	// notRecorded collects the members the buffer refused (kindNotRecorded); lost those whose
	// XP Drain could not write (kindLost).
	notRecorded, lost *dropnote.Period
	// base is the flush job's context without its cancellation, for the not-recorded notice
	// posted from its period's timer; context.Background() until the job starts.
	base atomic.Pointer[context.Context]

	// sem is held by the flush job's run and by Drain, one at a time; the flush state below is
	// theirs.
	sem chan struct{}
	// seq is the last batch known landed, once loaded (seqLoaded); kept is a batch whose
	// transaction failed, not known to have landed or not, or unnumbered (n = 0) when the number
	// it would carry isn't known to be right.
	seq       int64
	seqLoaded bool
	kept      *batch
	// failures counts the failed runs since the last warning, warned is its time (mono).
	failures int
	warned   time.Time

	// keptRows is len(kept.rows), for health.
	keptRows atomic.Int64
	// refused counts the messages the bound refused, refusedAt the last (mono, unix ms);
	// parentUnknown the messages in a channel the cache lacked.
	refused, refusedAt, parentUnknown atomic.Int64

	// testBeforeTake, when set, runs in the flush just before the buffer's batch is taken.
	testBeforeTake func()

	mu sync.Mutex
	// lastFlush is the last run that left nothing unwritten; failingSince the first failed run
	// since then (zero while not failing). Both mono.
	lastFlush, failingSince time.Time
}

var (
	_ core.Trigger  = (*Module)(nil)
	_ core.Worker   = (*Module)(nil)
	_ core.Drainer  = (*Module)(nil)
	_ core.Reporter = (*Module)(nil)
)

// deps are what newModule builds the module from; New fills them for production.
type deps struct {
	settings core.Source[Settings]
	shared   core.Source[core.Shared]
	db       flushDB
	caches   channelCache
	posts    poster
	locales  serverLocale
	now      func() time.Time
	log      *slog.Logger
	seed     uint64 // the awards' random source
	maxHeld  int    // the buffer's bound
}

// New returns the module for guild. shared names the mod log channel the drop notices go to;
// caches answer a thread's parent; posts queues the notices, rendered by locales for the server.
// now is the clock (time.Now): its readings' monotonic part times cooldowns, eviction and health.
func New(settings core.Source[Settings], shared core.Source[core.Shared], pool *pgxpool.Pool, guild snowflake.ID,
	caches channelCache, posts poster, locales serverLocale, now func() time.Time, log *slog.Logger,
) *Module {
	return newModule(deps{
		settings: settings, shared: shared, db: pgFlush{pool: pool, guild: guild}, caches: caches, posts: posts,
		locales: locales, now: now, log: log, seed: rand.Uint64(), maxHeld: maxHeld, //nolint:gosec // seeds the awards
	})
}

func newModule(d deps) *Module {
	m := &Module{
		settings: d.settings, shared: d.shared, db: d.db, caches: d.caches, posts: d.posts, locales: d.locales,
		now: d.now, log: d.log.With(slog.String("module", "levels")), start: d.now(),
		buf: newBuffer(d.maxHeld, d.seed), sem: make(chan struct{}, 1),
	}
	base := context.Background() // replaced by the flush job; a notice before it has no other context
	m.base.Store(&base)
	m.notRecorded = dropnote.NewPeriod(dropnote.Options{Now: d.now, OnClose: m.reportNotRecorded, Log: m.log})
	m.lost = dropnote.NewPeriod(dropnote.Options{Now: d.now, Log: m.log})
	return m
}

func (m *Module) baseCtx() context.Context { return *m.base.Load() }

// mono is the module's steady clock: its start plus the time since on now's monotonic reading, so
// a step of the wall clock (NTP) neither freezes cooldowns nor holds entries past theirs. Under a
// clock without monotonic readings (a test's manual clock, synctest) it is now.
func (m *Module) mono() time.Time { return m.start.Add(m.now().Sub(m.start)) }

// Name implements core.Module.
func (*Module) Name() string { return "levels" }

// OnMessage implements core.Trigger, last in the chain (ADR 0015 §4): it decides the award in
// memory, with no statement and no Discord call, and always passes. A claimed message counts;
// one an earlier step dropped never arrives.
func (m *Module) OnMessage(_ context.Context, msg *core.Message) (core.Verdict, error) {
	s := m.settings.Current()
	e := msg.Event
	if !s.Enabled || !memberMessage(&e.Message) {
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
	if exemptMember(e.Message.Member, s.ExemptRoles) {
		return core.Pass, nil
	}
	now := m.mono()
	user := e.Message.Author.ID
	if m.buf.observe(user, e.ChannelID, now.UnixMilli(), s.Cooldown.Milliseconds(), s.XPMin, s.XPMax) == awardRefused {
		m.refusedAt.Store(now.UnixMilli())
		m.refused.Add(1)
		m.notRecorded.Note(kindNotRecorded, 1, user)
	}
	return core.Pass, nil
}

// Jobs implements core.Worker: the flush job, every flushEvery.
func (m *Module) Jobs() []core.Job {
	every := core.Every("flush", func() time.Duration { return flushEvery }, m.flush)
	return []core.Job{{Name: every.Name, Run: func(ctx context.Context) error {
		base := context.WithoutCancel(ctx)
		m.base.Store(&base)
		return every.Run(ctx)
	}}}
}

// degradedFor is how long health stays Degraded after the bound refused a message, and how long
// flushes fail before it degrades.
const degradedFor = time.Minute

// Health implements core.Reporter: the members with unsaved XP and the last flush, the messages
// in channels the cache lacked and those the bound refused; Degraded once flushes have failed for
// a minute (XP not saved for <age>) and for a minute after a refusal (Buffer full). Off while
// disabled, unless Degraded. Never Down.
//
// Unsaved members is approximate while a batch is kept: the larger of the kept batch's members and
// the buffer's members with unsaved counts, so a member in both counts once, and the count is a
// lower bound (exact when one of the two is empty). Telling the overlap apart would walk both.
func (m *Module) Health(_ context.Context) core.Health {
	now := m.mono()
	unsaved := max(m.buf.unsavedMembers(), int(m.keptRows.Load()))
	m.mu.Lock()
	last, failing := m.lastFlush, m.failingSince
	m.mu.Unlock()
	lastText := "Never"
	if !last.IsZero() {
		lastText = ago(now.Sub(last))
	}
	h := core.Health{Fields: []core.Field{
		{Name: "Unsaved members", Value: strconv.Itoa(unsaved)},
		{Name: "Last flush", Value: lastText},
	}}
	if n := m.parentUnknown.Load(); n > 0 {
		h.Fields = append(h.Fields, core.Field{Name: "Parent unknown", Value: strconv.FormatInt(n, 10)})
	}
	if n := m.refused.Load(); n > 0 {
		h.Fields = append(h.Fields, core.Field{Name: "Not recorded", Value: strconv.FormatInt(n, 10)})
	}
	var problems []string
	if !failing.IsZero() && now.Sub(failing) >= degradedFor {
		problems = append(problems, "XP not saved for "+duration.Format(now.Sub(failing).Round(time.Minute)))
	}
	if at := m.refusedAt.Load(); at != 0 && now.Sub(time.UnixMilli(at)) < degradedFor {
		problems = append(problems, "Buffer full")
	}
	switch {
	case len(problems) > 0:
		h.State, h.Detail = core.StateDegraded, strings.Join(problems, ", ")
	case !m.settings.Current().Enabled:
		h.Detail = "Off"
	}
	return h
}

// ago is d as health shows a past time: under a minute "just now", else rounded to minutes.
func ago(d time.Duration) string {
	if d < time.Minute {
		return "just now"
	}
	return duration.Format(d.Round(time.Minute)) + " ago"
}
