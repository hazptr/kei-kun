// Package extannounce posts the extension index's changes (ADR 0010, ADR 0017 §5): it hands the
// change log's rows into its own outbox under its own cursor, then sends the outbox to the
// channels of its settings. It reads the index through extindex's calls only.
package extannounce

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/failtext"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/shadowlog"
)

// The job's schedule and the outbox's retention (ADR 0010 §7, §10; ADR 0017 §5).
const (
	runEvery      = 30 * time.Second
	handoffRows   = 5                // change sets handed off per transaction
	handoffBudget = 60 * time.Second // handing off per run
	sentPostTTL   = 30 * 24 * time.Hour
	maxListed     = 500                // sent rows kept with their changes for the list
	unsentPostTTL = 7 * 24 * time.Hour // an unsent row is dropped past this
	droppedFor    = time.Hour          // health is Degraded this long after a drop or an expiry
	purgeEvery    = 24 * time.Hour
	degradedAfter = 3 // attempts before a channel's failure degrades health
)

// index is what the module reads of the extension index (extindex.Service).
type index interface {
	Repository(ctx context.Context, q db.DBTX, url string) (extindex.Repo, time.Time, extindex.RepoState, error)
	Filter() extindex.Filter
	Changes(ctx context.Context, q db.DBTX, after int64, limit int) ([]extindex.ChangeSet, int64, error)
	Head(ctx context.Context, q db.DBTX) (int64, error)
}

// answerLocales renders answers in the member's locale (i18n.Locales).
type answerLocales interface {
	ForInteraction(i discord.Interaction) *i18n.Printer
}

// shadowLog keeps what the module would have done (shadowlog.Recorder). Record never waits.
type shadowLog interface {
	Record(ctx context.Context, e shadowlog.Entry)
}

// Module announces the index's changes.
type Module struct {
	settings core.Source[Settings]
	pool     *pgxpool.Pool
	guild    snowflake.ID
	idx      index
	rest     poster
	chans    channelCache
	locales  answerLocales
	would    shadowLog
	now      func() time.Time
	log      *slog.Logger
	// kept is the posts whose lists were opened last.
	kept *keptPosts
	// handoffCtx is a run's handoff context: ctx bounded by handoffBudget.
	handoffCtx func(ctx context.Context) (context.Context, context.CancelFunc)
	// sendBudget is a run's sending context: ctx bounded by sendBudget.
	sendBudget func(ctx context.Context) (context.Context, context.CancelFunc)
	// callCtx is one message's context: the run's sending context bounded by sendTimeout.
	callCtx func(ctx context.Context) (context.Context, context.CancelFunc)
	// purged is the last purge; expiredAt the cursor an expiry was last logged at; both read and
	// written by the job only.
	purged    time.Time
	expiredAt int64
	// dropped is the last drop of unsent posts, expired the last expiry, for health; nil before.
	dropped atomic.Pointer[dropMark]
	expired atomic.Pointer[time.Time]
	// inShadow: the module runs in Shadow (ADR 0020 §1), set by EnterShadow before it is
	// registered and fixed for the run: each post is rendered, logged as would announce and
	// deleted unsent. wouldAnnounce counts them since the start.
	inShadow      bool
	wouldAnnounce atomic.Int64
}

// dropMark is a run that dropped unsent posts.
type dropMark struct {
	at    time.Time
	posts int
}

var (
	_ core.Shadowable   = (*Module)(nil)
	_ core.Resumer      = (*Module)(nil)
	_ core.Worker       = (*Module)(nil)
	_ core.Interactive  = (*Module)(nil)
	_ core.Reporter     = (*Module)(nil)
	_ core.Permissioned = (*Module)(nil)
)

// New returns the module for guild. idx is the extension index; r sends posts and chans finds
// channels (the client's REST API and caches); locales picks an answer's language; would
// keeps what Shadow would post; now is the clock.
func New(settings core.Source[Settings], pool *pgxpool.Pool, guild snowflake.ID, idx index, r poster,
	chans channelCache, locales answerLocales, would shadowLog, now func() time.Time, log *slog.Logger,
) *Module {
	return &Module{
		settings: settings, pool: pool, guild: guild, idx: idx, rest: r, chans: chans, locales: locales, would: would, now: now,
		kept: newKeptPosts(),
		handoffCtx: func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(ctx, handoffBudget)
		},
		sendBudget: func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(ctx, sendBudget)
		},
		callCtx: func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(ctx, sendTimeout)
		},
		log: log.With(slog.String("module", Name)),
	}
}

// Name implements core.Module.
func (*Module) Name() string { return Name }

// EnterShadow implements core.Shadowable: from here posts are rendered and logged, never sent.
// Called once, before the host starts it.
func (m *Module) EnterShadow() { m.inShadow = true }

// Resume implements core.Resumer (ADR 0020 §4): after a time the module didn't run (Off, Down,
// or never), the outbox's unsent posts are deleted and the cursor moves to the change log's head,
// in one transaction, so nothing from that time is posted. Called once, before the host starts
// it.
func (m *Module) Resume(ctx context.Context) error {
	var dropped int64
	err := db.InTx(ctx, m.pool, func(tx pgx.Tx) error {
		n, err := deleteUnsentPosts(ctx, tx, m.guild)
		if err != nil {
			return err
		}
		head, err := m.idx.Head(ctx, tx)
		if err != nil {
			return fmt.Errorf("read change log head: %w", err)
		}
		cursor, err := readCursor(ctx, tx, m.guild)
		if err != nil {
			return err
		}
		dropped = n
		if head > cursor {
			return setCursor(ctx, tx, m.guild, head)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("resume: %w", err)
	}
	m.log.InfoContext(ctx, "resumed: older changes skipped", slog.Int64("unsent_deleted", dropped))
	return nil
}

// Jobs implements core.Worker: the send job every 30 s.
func (m *Module) Jobs() []core.Job {
	return []core.Job{core.Every("send", func() time.Duration { return runEvery }, m.run)}
}

// run is one run: the change log handed off, the outbox sent (while posts are off, its unsent
// rows deleted instead, so turning posts on again posts only what changes from then on), then
// the daily purge. Only the database's errors are returned.
func (m *Module) run(ctx context.Context) error {
	s := m.settings.Current()
	if err := m.handoff(ctx, &s); err != nil {
		return err
	}
	if err := m.send(ctx, &s); err != nil && !errors.Is(err, errBudget) {
		return err // after the job's context ended too: the host ignores it then
	}
	if ctx.Err() == nil {
		return m.purge(ctx)
	}
	return nil
}

// handoff moves change log rows into the outbox (ADR 0017 §5), a transaction of at most
// handoffRows change sets at a time (handOne), until fewer come back or the budget is spent.
func (m *Module) handoff(ctx context.Context, s *Settings) error {
	budget, cancel := m.handoffCtx(ctx)
	defer cancel()
	for budget.Err() == nil {
		var n int
		err := db.InTx(budget, m.pool, func(tx pgx.Tx) error {
			var err error
			n, err = m.handOne(ctx, budget, tx, s)
			return err
		})
		if err != nil {
			if budget.Err() != nil && ctx.Err() == nil {
				return nil // the budget, not the database: the next run goes on
			}
			return fmt.Errorf("hand off changes: %w", err)
		}
		if n < handoffRows {
			return nil
		}
	}
	return nil
}

// handOne is one handoff transaction: it reads the cursor and the next handoffRows change sets
// after it, inserts a row per set while posts are on (none while off) and moves the cursor to
// the last set read, or past the purged IDs when rows after it expired unread, so an expiry is
// noted once and the cursor doesn't stay behind the purge. The cursor and the rows commit
// together, so a failure leaves both as they were. It returns the number of sets read.
func (m *Module) handOne(ctx, budget context.Context, tx pgx.Tx, s *Settings) (int, error) {
	cursor, err := readCursor(budget, tx, m.guild)
	if err != nil {
		return 0, err
	}
	cs, purged, err := m.idx.Changes(budget, tx, cursor, handoffRows)
	if err != nil {
		return 0, fmt.Errorf("read changes: %w", err)
	}
	next := cursor
	if purged > cursor {
		m.noteExpired(ctx, cursor)
		next = purged
	}
	if len(cs) > 0 && s.Enabled {
		due := m.now()
		for i := range cs {
			if err := insertPost(budget, tx, m.guild, &cs[i], due); err != nil {
				return 0, err
			}
		}
	}
	if len(cs) > 0 {
		next = max(next, cs[len(cs)-1].ID)
	}
	if next == cursor {
		return 0, nil
	}
	return len(cs), setCursor(budget, tx, m.guild, next)
}

// dropUnsent deletes every unsent outbox row while posts are off, logged at info with their
// number.
func (m *Module) dropUnsent(ctx context.Context) error {
	n, err := deleteUnsentPosts(ctx, m.pool, m.guild)
	if err != nil {
		return err
	}
	if n > 0 {
		m.log.InfoContext(ctx, "unsent posts deleted: posts are off", slog.Int64("posts", n))
	}
	return nil
}

// noteExpired records that change log rows after cursor were purged before they were handed
// off: logged at warn once per cursor, health Degraded for an hour.
func (m *Module) noteExpired(ctx context.Context, cursor int64) {
	if cursor == m.expiredAt && m.expired.Load() != nil {
		return
	}
	m.expiredAt = cursor
	now := m.now()
	m.expired.Store(&now)
	m.log.WarnContext(ctx, "changes expired before they were announced", slog.Int64("cursor", cursor))
}

// purge runs once a day: sent posts older than 30 days deleted, and those past the newest
// maxListed that keep their changes; the lists in memory go with them. Unsent posts past 7 days are
// dropped by every run's send.
func (m *Module) purge(ctx context.Context) error {
	now := m.now()
	if now.Sub(m.purged) < purgeEvery {
		return nil
	}
	if _, err := deleteSentPosts(ctx, m.pool, m.guild, now.Add(-sentPostTTL)); err != nil {
		return err
	}
	if _, err := capListedPosts(ctx, m.pool, m.guild, maxListed); err != nil {
		return err
	}
	m.kept.clear()
	m.purged = now
	return nil
}

// Health implements core.Reporter (ADR 0010 §10, ADR 0017 §7): Off while posts are off, with the
// unsent posts the next run deletes; otherwise the unsent posts, in Shadow those logged as would
// announce, a group per channel whose next post waits after a failed attempt and each route whose
// URL is no repository; a problem per repository whose posts have no channel, per channel that
// keeps failing, and for an hour after posts were dropped or changes expired.
func (m *Module) Health(ctx context.Context) core.Health {
	var h core.Health
	if err := m.report(ctx, &h); err != nil {
		m.log.WarnContext(ctx, "read posts for health", slog.Any("err", err))
		h.Add(core.NoStatus())
	}
	return h
}

func (m *Module) report(ctx context.Context, h *core.Health) error {
	s := m.settings.Current()
	if !s.Enabled {
		h.Headline(msgHealthPosts(), msgHealthOff())
		n, err := countUnsent(ctx, m.pool, m.guild)
		if err == nil && n > 0 {
			h.Figure(msgHealthDeleting(), core.Count(n))
		}
		return err
	}
	if m.inShadow {
		h.Headline(msgHealthWould(), core.Count(m.wouldAnnounce.Load()))
	}
	heads, err := unsentHeads(ctx, m.pool, m.guild)
	if err != nil {
		return err
	}
	unsent := 0
	routes := s.routes()
	chans := map[string]snowflake.ID{}
	var noChannel []core.Problem
	for _, hd := range heads {
		unsent += hd.Pending
		r, _, state, err := m.idx.Repository(ctx, m.pool, hd.URL)
		if err != nil {
			return fmt.Errorf("read repository %s: %w", hd.URL, err)
		}
		if state != extindex.RepoPresent {
			continue
		}
		if ch := s.channelFor(routes, hd.URL); ch != 0 {
			chans[hd.URL] = ch
			continue
		}
		noChannel = append(noChannel, core.Problem{
			State: core.StateDegraded, Subject: core.Literal(extindex.ShownRepo(r)), Text: msgHealthNoChannel(),
			Fix: core.FixSetting(Name, "routes"),
		})
	}
	var unused []core.Value
	for _, rt := range s.Routes {
		_, _, state, err := m.idx.Repository(ctx, m.pool, rt.URL)
		if err != nil {
			return fmt.Errorf("read repository %s: %w", rt.URL, err)
		}
		if state == extindex.RepoRemoved {
			unused = append(unused, core.Literal(rt.URL))
		}
	}
	h.Figure(msgHealthUnsent(), core.Count(unsent))
	if len(unused) > 0 {
		h.Figure(msgHealthUnusedRoutes(), core.NewList(unused))
	}
	h.AddAll(noChannel)
	waitingHealth(h, channelHeads(heads, chans))
	m.lossHealth(h)
	return nil
}

// waitingHealth adds a group per channel whose next post waits after a failed attempt, and a problem
// for one whose own fault it is (channelReason), or from the third attempt.
func waitingHealth(h *core.Health, chans []chanHead) {
	var groups []core.Group
	var problems []core.Problem
	for _, c := range chans {
		if c.head.Attempts == 0 {
			continue
		}
		ch := core.ChannelID(c.channel)
		if c.head.WaitChannel != 0 {
			ch = core.ChannelID(c.head.WaitChannel) // the channel that failed, when the repository has moved since
		}
		reason := failtext.Msg(c.head.LastError)
		groups = append(groups, core.Group{Title: ch, State: core.StateDegraded, Figures: []core.Figure{
			{Label: msgHealthUnsent(), Value: core.Count(c.pending)},
			{Label: msgHealthError(), Value: reason},
			{Label: msgHealthAttempts(), Value: core.Count(c.head.Attempts)},
			{Label: msgHealthNext(), Value: core.At(c.head.NextAt)},
		}})
		if channelReason(c.head.LastError) || c.head.Attempts >= degradedAfter {
			problems = append(problems, core.Problem{
				State: core.StateDegraded, Subject: ch, Text: reason, Retry: c.head.NextAt,
				Fix: core.FixSetting(Name, "channel"),
			})
		}
	}
	h.AddGroups(groups)
	h.AddAll(problems)
}

// lossHealth adds a problem for an hour (droppedFor) after unsent posts were dropped, and after
// changes expired before they were announced.
func (m *Module) lossHealth(h *core.Health) {
	now := m.now()
	if d := m.dropped.Load(); d != nil && now.Sub(d.at) < droppedFor {
		h.Add(core.Problem{State: core.StateDegraded, Text: msgHealthDropped(d.posts)})
	}
	if at := m.expired.Load(); at != nil && now.Sub(*at) < droppedFor {
		h.Add(core.Problem{State: core.StateDegraded, Text: msgHealthExpired()})
	}
}
