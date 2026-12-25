package levels

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
)

// Members leaving and rejoining (ADR 0015 §6): a member's xp row is kept when they leave, marked
// by left_at, so it drops off every list and comes back on rejoin. The join and leave handlers
// write left_at by primary key; the reconcile job corrects it against the member cache for leaves
// and joins the bot missed.
//
// The handlers, reconcile's writes and the flush's pending marks are ordered by evMu. A handler
// stamps the member's event (events) under it before its statement, and reconcile leaves out of a
// page's writes every member stamped since its cache reads for the page, writing the rest under
// evMu: a handler stamped before the writes is left out, one stamped during them writes after
// them. A leave that finds no row (the member's XP is still in memory) is recorded (pendingLeft)
// and marked once the flush has written the row; a rejoin first drops the record.

const (
	// reconcileEvery is the reconcile job's interval.
	reconcileEvery = time.Hour
	// reconcileAfterReady is how long after a GuildReady, which starts the member request, the
	// reconcile job runs: the member list has been read by then (else the run is skipped).
	reconcileAfterReady = 2 * time.Minute
	// reconcileRetry is how long after a run skipped for the member cache the next one runs.
	reconcileRetry = 5 * time.Minute
	// reconcilePage is how many xp rows one step of reconcile reads.
	reconcilePage = 1000
	// reconcilePageTimeout bounds one page's statements.
	reconcilePageTimeout = 15 * time.Second
	// cachedPercent is the least share of the guild's MemberCount the member cache must hold for
	// reconcile to run: a cache short by more is partial, and walking it would mark the members
	// it lacks as left.
	cachedPercent = 95
)

// errUnlisted ends a reconcile run whose member cache stopped being right.
var errUnlisted = errors.New("member list not read")

// memberCache is the member cache reconcile reads: the guild's member count, the cached members.
type memberCache interface {
	Guild(guildID snowflake.ID) (discord.CacheGuild, bool)
	MembersLen(guildID snowflake.ID) int
	Member(guildID, userID snowflake.ID) (discord.Member, bool)
}

// memberListing reports whether the member list of the current gateway session has been read
// (binding.Guard): before, who left while there was none may still be cached.
type memberListing interface{ MembersListed() bool }

// membersDB is where left_at is written.
type membersDB interface {
	// markLeft marks the users' rows left; rows already left and users without a row are
	// untouched. It returns the rows changed.
	markLeft(ctx context.Context, users []snowflake.ID) (int64, error)
	// markBack marks the users' rows in the server, as markLeft, and queues a full sync for each
	// row it changed whose XP reaches the lowest rewarded level (§6). It returns the rows changed
	// and the syncs queued.
	markBack(ctx context.Context, users []snowflake.ID) (cleared, queued int64, err error)
	// rejoin marks user's row in the server and queues a full sync when their XP reaches the
	// lowest rewarded level, whether or not the row read as left (§7); a user without a row is
	// untouched. It returns whether a sync was queued.
	rejoin(ctx context.Context, user snowflake.ID) (bool, error)
	// leftPage returns up to limit rows after user after, in user order.
	leftPage(ctx context.Context, after snowflake.ID, limit int) ([]storedMember, error)
}

// storedMember is one xp row as reconcile reads it.
type storedMember struct {
	user snowflake.ID
	left bool
}

// reconcileSkip is the last reconcile run's skip for a partial cache: the members cached and the
// guild's count. Zero when the last run wasn't skipped for it.
type reconcileSkip struct{ cached, count int }

// Listen implements core.Listener: joins and leaves, keyed by the member so each member's are
// handled in gateway order, and GuildReady, after which the member request runs and reconcile is
// due.
func (m *Module) Listen(s *core.Subscriptions) {
	core.On(s, func(e *events.GuildMemberJoin) snowflake.ID { return e.Member.User.ID }, m.onJoin)
	core.On(s, func(e *events.GuildMemberLeave) snowflake.ID { return e.User.ID }, m.onLeave)
	core.On(s, func(e *events.GuildReady) snowflake.ID { return e.GuildID }, m.onReady)
}

// onJoin clears the member's left_at and, when their XP reaches the lowest rewarded level, queues
// a full sync, which gives a rejoining member their rewards back: one statement under db.Bound,
// touching no row for a member who never earned. A pending leave of theirs is dropped.
func (m *Module) onJoin(ctx context.Context, e *events.GuildMemberJoin) error {
	user := e.Member.User.ID
	m.evMu.Lock()
	m.events[user] = m.mono()
	delete(m.pendingLeft, user)
	m.evMu.Unlock()
	qctx, cancel := db.Bound(ctx)
	defer cancel()
	queued, err := m.members.rejoin(qctx, user)
	if err != nil {
		return fmt.Errorf("member %d joined: %w", user, err)
	}
	if queued {
		m.wakeRolesync()
	}
	return nil
}

// onLeave sets the member's left_at, as onJoin. A member without a row is recorded as a pending
// leave, for the flush that writes XP of theirs still in memory.
func (m *Module) onLeave(ctx context.Context, e *events.GuildMemberLeave) error {
	user := e.User.ID
	m.evMu.Lock()
	m.events[user] = m.mono()
	m.evMu.Unlock()
	qctx, cancel := db.Bound(ctx)
	defer cancel()
	n, err := m.members.markLeft(qctx, []snowflake.ID{user})
	if err != nil {
		return fmt.Errorf("member %d left: %w", user, err)
	}
	if n == 0 {
		m.evMu.Lock()
		m.pendingLeft[user] = struct{}{}
		m.evMu.Unlock()
	}
	return nil
}

// markPendingLeft marks left the rows of the pending leaves, after a flush wrote what the buffer
// held, and drops the records (those of members without a row too). On an error they stay for the
// next flush.
func (m *Module) markPendingLeft(ctx context.Context) {
	m.evMu.Lock()
	defer m.evMu.Unlock()
	if len(m.pendingLeft) == 0 {
		return
	}
	users := slices.Collect(maps.Keys(m.pendingLeft))
	qctx, cancel := db.Bound(ctx)
	defer cancel()
	if _, err := m.members.markLeft(qctx, users); err != nil {
		m.log.WarnContext(ctx, "mark pending leaves failed", slog.Int("members", len(users)), slog.Any("err", err))
		return
	}
	clear(m.pendingLeft)
}

// onReady makes reconcile due reconcileAfterReady from now (a wake already waiting covers it) and
// wakes rolesync, which waits for the guild's cache.
func (m *Module) onReady(context.Context, *events.GuildReady) error {
	select {
	case m.readyWake <- struct{}{}:
	default:
	}
	m.wakeRolesync()
	return nil
}

// wakeReconcile makes reconcile run now (a wake already waiting covers it).
func (m *Module) wakeReconcile() {
	select {
	case m.reconcileWake <- struct{}{}:
	default:
	}
}

// reconcileJob runs reconcile every reconcileEvery, reconcileAfterReady after each GuildReady,
// at once when woken (wakeReconcile), and reconcileRetry after a run skipped for the member cache.
func (m *Module) reconcileJob(ctx context.Context) error {
	t := time.NewTimer(reconcileEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-m.readyWake:
			t.Reset(reconcileAfterReady)
		case <-m.reconcileWake:
			t.Reset(m.runReconcile(ctx))
		case <-t.C:
			t.Reset(m.runReconcile(ctx))
		}
	}
}

// runReconcile runs reconcile once and answers when the next run is due.
func (m *Module) runReconcile(ctx context.Context) time.Duration {
	if m.reconcile(ctx) {
		return reconcileRetry
	}
	return reconcileEvery
}

// reconcile walks the guild's xp rows by primary key, a page at a time, and corrects left_at
// against the member cache: a row of a member the cache lacks is marked left, one of a cached
// member in the server. It is skipped while the guild isn't cached, and while the cache holds
// fewer than cachedPercent of the guild's MemberCount (logged at warn, shown in health; it
// returns true, so the job retries sooner). So it is, quietly, until the member list of the gateway
// session has been read: members who left before it may still be cached. It stops when that changes during the run. A failed page ends the run, logged at warn; the next
// run starts over. A run that went through marks the import it started after (LastImport.Marked). A member
// whose join or leave was handled since a page's cache reads is left to
// the handler.
func (m *Module) reconcile(ctx context.Context) (skipped bool) {
	start := m.mono()
	m.evMu.Lock()
	maps.DeleteFunc(m.events, func(_ snowflake.ID, at time.Time) bool { return at.Before(start) })
	m.evMu.Unlock()
	g, ok := m.memberCache.Guild(m.guild)
	if !ok || g.MemberCount <= 0 {
		m.log.DebugContext(ctx, "reconcile skipped: server not cached")
		m.mu.Lock()
		m.skipped = reconcileSkip{}
		m.mu.Unlock()
		return false
	}
	cached := m.memberCache.MembersLen(m.guild)
	skip := reconcileSkip{}
	if cached*100 < g.MemberCount*cachedPercent {
		skip = reconcileSkip{cached: cached, count: g.MemberCount}
		m.log.WarnContext(ctx, "reconcile skipped: member cache partial",
			slog.Int("cached", cached), slog.Int("member_count", g.MemberCount))
	}
	m.mu.Lock()
	m.skipped = skip
	m.mu.Unlock()
	if skip.count != 0 {
		return true
	}
	if !m.listing.MembersListed() {
		m.log.DebugContext(ctx, "reconcile skipped: member list not read")
		return true
	}
	imported := m.unmarkedImport(ctx)
	var rows, left, back int64
	var after snowflake.ID
	for {
		page, l, b, err := m.reconcilePage(ctx, after)
		rows, left, back = rows+int64(len(page)), left+l, back+b
		if errors.Is(err, errUnlisted) {
			m.log.DebugContext(ctx, "reconcile stopped: member list not read", slog.Int64("rows", rows))
			return true
		}
		if err != nil {
			m.log.WarnContext(ctx, "reconcile failed", slog.Int64("rows", rows), slog.Any("err", err))
			return false
		}
		if len(page) < m.pageSize {
			break
		}
		after = page[len(page)-1].user
	}
	m.log.InfoContext(ctx, "reconciled", slog.Int64("rows", rows), slog.Int64("marked_left", left),
		slog.Int64("marked_back", back))
	if !imported.IsZero() {
		if err := m.imports.marked(ctx, imported); err != nil {
			m.log.WarnContext(ctx, "import not marked", slog.Any("err", err))
		}
	}
	return false
}

// unmarkedImport is when the last import was written, if no reconcile ran through since; zero for none.
func (m *Module) unmarkedImport(ctx context.Context) time.Time {
	last, err := m.imports.last(ctx)
	switch {
	case err != nil:
		m.log.WarnContext(ctx, "last import not read", slog.Any("err", err))
		return time.Time{}
	case last == nil || last.Marked:
		return time.Time{}
	}
	return last.At
}

// cacheListed reports whether the server is cached and its member list read. Both, as an outage takes
// the server, then its members out of the cache, and only then is the list unread.
func (m *Module) cacheListed() bool {
	_, ok := m.memberCache.Guild(m.guild)
	return ok && m.listing.MembersListed()
}

// reconcilePage reads the page of rows after after and corrects it, returning the rows read and
// how many it marked left and back. Members stamped since the page's reads are left out, and nothing
// is written (errUnlisted) when the cache was emptied or a new session began by then.
func (m *Module) reconcilePage(ctx context.Context, after snowflake.ID) ([]storedMember, int64, int64, error) {
	ctx, cancel := context.WithTimeout(ctx, reconcilePageTimeout)
	defer cancel()
	read := m.mono()
	page, err := m.members.leftPage(ctx, after, m.pageSize)
	if err != nil {
		return nil, 0, 0, err
	}
	var gone, back []snowflake.ID
	for _, r := range page {
		_, in := m.memberCache.Member(m.guild, r.user)
		switch {
		case in && r.left:
			back = append(back, r.user)
		case !in && !r.left:
			gone = append(gone, r.user)
		}
	}
	if m.testBeforeWrites != nil {
		m.testBeforeWrites()
	}
	if !m.cacheListed() {
		return page, 0, 0, errUnlisted
	}
	m.evMu.Lock()
	defer m.evMu.Unlock()
	handled := func(u snowflake.ID) bool {
		at, ok := m.events[u]
		return ok && !at.Before(read)
	}
	gone, back = slices.DeleteFunc(gone, handled), slices.DeleteFunc(back, handled)
	var left, came int64
	if len(gone) > 0 {
		if left, err = m.members.markLeft(ctx, gone); err != nil {
			return page, 0, 0, err
		}
	}
	if len(back) > 0 {
		var queued int64
		if came, queued, err = m.members.markBack(ctx, back); err != nil {
			return page, left, 0, err
		}
		if queued > 0 {
			m.wakeRolesync()
		}
	}
	return page, left, came, nil
}
