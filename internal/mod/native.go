package mod

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/auditlog"
	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/logpost"
)

// Cases for the bans, unbans, kicks and timeouts done outside the bot (ADR 0025 §9). An audit log
// entry's event opens its case at once; a job reads the log for the entries whose event never came:
// the bot was down, the gateway had a gap, the event was dropped or its handler failed. Whichever is
// first opens the case, the others find it (cases.Service.CreateAudit).

const (
	// nativeTick is how often the job looks whether there is something to do.
	nativeTick = time.Second
	// nativeEvery is how often the audit log is read when nothing asks for it: it covers a gap in the
	// gateway's events, which nothing reports.
	nativeEvery = 15 * time.Minute
	// nativePage is how many entries one request reads, Discord's most, and nativePages how many
	// requests a minute has: 1,000 entries.
	nativePage  = 100
	nativePages = 10
	// nativeTimeout bounds one request with the recording of its page.
	nativeTimeout = 30 * time.Second
	// nativeOverlap is how far before its cursor a reading starts, for entries that showed up late.
	nativeOverlap = time.Minute
	// nativeLag is how far behind its last request a reading that found nothing more leaves the cursor, so a
	// quiet server's never grows old, and the bot's clock may be off Discord's by as much.
	nativeLag = 5 * time.Minute
	// nativeMaxAge is how far back entries are read.
	nativeMaxAge = 7 * 24 * time.Hour
	// nativeRaces is how often a page is recorded again because an event's handler was at the same
	// entry; each time the page gets past it.
	nativeRaces = 20
)

// nativeReader is the job's state, its alone but for the atomics.
type nativeReader struct {
	readings []auditReading // one per entry type, until it has no more
	next     time.Time      // when the next reading starts
	retry    time.Time      // no request before it, after a failure
	pages    int            // requests left until refill
	refill   time.Time
	off      bool      // the setting was off, and the cursors aren't yet where it came on
	on       time.Time // when it came on again, while off is set
	follow   time.Time // when the cursors follow the clock next, while off
	blind    bool      // View Audit Log was missing at the last look

	missed atomic.Bool  // an entry's event was lost: read now
	failed atomic.Int32 // failures in a row
}

// auditReading is one entry type's reading under way.
type auditReading struct {
	kind   discord.AuditLogEvent
	cursor snowflake.ID // the stored one
	after  snowflake.ID // where the next page starts
}

// Active implements core.NativeCases: the module runs and the setting is on.
func (m *Module) Active() bool { return m.settings.Current().NativeCases }

var (
	_ core.NativeCases  = (*Module)(nil)
	_ core.DropObserver = (*Module)(nil)
	_ core.Resumer      = (*Module)(nil)
)

// Listen implements core.Listener: the audit log's entries, by target.
func (m *Module) Listen(subs *core.Subscriptions) { core.On(subs, auditlog.Key, m.onAudit) }

// onAudit opens the case of an action taken outside the bot, and has the loop look at the temporary
// ban of a user someone banned or unbanned, the bot included, in one transaction. If it fails, the
// job reads the entry from the log.
func (m *Module) onAudit(ctx context.Context, e *events.GuildAuditLogEntryCreate) error {
	entry := &e.AuditLogEntry
	a, ok := auditlog.Parse(*entry)
	if e.GuildID != m.guild || !ok {
		return nil
	}
	ban := a.Kind == auditlog.KindBan || a.Kind == auditlog.KindUnban
	native := m.Active() && m.outside(a)
	if !native && !ban {
		return nil
	}
	ctx, cancel := db.Bound(ctx)
	defer cancel()
	var (
		c             cases.Case
		opened, woken bool
	)
	err := db.InTx(ctx, m.db, func(tx pgx.Tx) (err error) {
		if native {
			if c, opened, err = m.openNative(ctx, tx, entry.ID, a); err != nil {
				return err
			}
		}
		if ban {
			woken, err = wakeUnban(ctx, tx, m.guild, a.TargetID, m.now())
		}
		return err
	})
	if errors.Is(err, cases.ErrRecordedMeanwhile) { // by the job, which woke the loop too
		return nil
	}
	if err != nil {
		if native {
			m.native.missed.Store(true)
		}
		return fmt.Errorf("audit log entry %d: %w", entry.ID, err)
	}
	if woken {
		m.signal()
	}
	if opened {
		posting, cancel := bookkeeping(ctx) // the commit may have used up the handler's time
		defer cancel()
		m.postNative(posting, c)
	}
	return nil
}

// EventsDropped implements core.DropObserver: the dropped audit entries are read from the log.
func (m *Module) EventsDropped(_ context.Context, d core.EventDrops) {
	if d.Events["GuildAuditLogEntryCreate"] > 0 {
		m.native.missed.Store(true)
	}
}

// Resume implements core.Resumer: what happened while the module didn't run stays without cases.
func (m *Module) Resume(ctx context.Context) error {
	ctx, cancel := db.Bound(ctx)
	defer cancel()
	return m.skipNative(ctx, m.now())
}

// outside reports whether a was taken by anyone but the bot, whose own actions have their cases
// from whoever took them. False while the bot doesn't know its ID, before READY: the job, which
// waits for it, makes up for that.
func (m *Module) outside(a auditlog.Action) bool {
	self := m.self.ID()
	return self != 0 && a.ModeratorID != self
}

// openNative opens the case of the audit log entry id in tx; false if it has one.
func (m *Module) openNative(ctx context.Context, tx pgx.Tx, id snowflake.ID, a auditlog.Action) (cases.Case, bool, error) {
	c, ok, err := m.cases.CreateAudit(ctx, tx, cases.AuditAction{
		GuildID: m.guild, EntryID: id, Action: a.Kind, TargetID: a.TargetID, ModeratorID: a.ModeratorID,
		// Whatever Discord let through: a reason the database refuses would hold up the reading for good.
		Reason:    discordfmt.Truncate(strings.ReplaceAll(a.Reason, "\x00", ""), cases.MaxReason),
		ExpiresAt: a.Until,
	})
	if err != nil {
		return cases.Case{}, false, fmt.Errorf("open %s case: %w", a.Kind, err)
	}
	return c, ok, nil
}

// postNative posts c, just committed, or counts it for its moderator's line.
func (m *Module) postNative(ctx context.Context, c cases.Case) {
	if m.groups.own(c.ModeratorID, c.Action, c.Number, m.now()) {
		m.cases.Post(ctx, c.ID, logpost.Post{})
	}
}

// nativeStep is one tick of the job: it reads the audit log if a reading is due or under way, as far
// as this minute's requests go. Failures are logged and tried again later, at once when View Audit Log is
// back. While the setting is off, and as it comes on, it moves the cursors, which waits for nothing.
func (m *Module) nativeStep(ctx context.Context) {
	r, now := &m.native, m.now()
	if on := m.Active(); !on || r.off {
		m.followClock(ctx, r, now, on)
		return
	}
	switch {
	case m.auditLogDenied():
		r.blind = true
	case r.blind:
		r.blind, r.retry = false, time.Time{}
		r.failed.Store(0)
	}
	if m.self.ID() == 0 || now.Before(r.retry) || (m.global != nil && m.global.Until().After(now)) {
		return
	}
	err := m.nativeWork(ctx, r, now)
	switch {
	case ctx.Err() != nil: // a stop, not a failure
	case err != nil:
		n := int(r.failed.Add(1))
		r.retry = retryAt(now, n-1, now.Add(nativeEvery))
		m.log.WarnContext(ctx, "native cases: audit log not read", slog.Int("attempt", n), slog.Any("err", err))
	default:
		r.failed.Store(0)
	}
}

func (m *Module) nativeWork(ctx context.Context, r *nativeReader, now time.Time) error {
	if r.missed.Swap(false) {
		r.next = now
	}
	if !now.Before(r.refill) {
		r.pages, r.refill = nativePages, now.Add(time.Minute)
	}
	if len(r.readings) == 0 {
		if now.Before(r.next) {
			return nil
		}
		var err error
		if r.readings, err = m.startReadings(ctx, now); err != nil {
			r.next = now
			return err
		}
		r.next = now.Add(nativeEvery)
	}
	for ; len(r.readings) > 0 && r.pages > 0; r.pages-- {
		rd, more, err := m.readNative(ctx, r.readings[0])
		if err != nil {
			r.pages--
			return err
		}
		// A type with many entries doesn't hold up the others.
		if r.readings = r.readings[1:]; more {
			r.readings = append(r.readings, rd)
		}
	}
	return nil
}

// followClock keeps the cursors at the clock while the setting is off, once a minute, and moves them to
// where it came on (on), so the cases start from then. A failure is tried again in a minute.
func (m *Module) followClock(ctx context.Context, r *nativeReader, now time.Time, on bool) {
	switch {
	case !on && (!r.off || !r.on.IsZero()): // just switched off
		r.on, r.follow = time.Time{}, now
	case on && r.on.IsZero(): // just switched on
		r.on, r.follow = now, now
	}
	r.off, r.readings, r.next = true, nil, now
	if now.Before(r.follow) {
		return
	}
	r.follow = now.Add(time.Minute)
	at := now
	if on {
		at = r.on
	}
	ctx, cancel := db.Bound(ctx)
	defer cancel()
	if err := m.skipNative(ctx, at); err != nil {
		m.log.WarnContext(ctx, "native cases: cursors not moved", slog.Any("err", err))
		return
	}
	if on {
		r.off, r.on = false, time.Time{}
	}
}

// skipNative has the next reading start at now, past what is in the audit log.
func (m *Module) skipNative(ctx context.Context, now time.Time) error {
	return setAuditCursors(ctx, m.db, m.guild, snowflake.New(now.Add(nativeOverlap)), auditlog.EntryTypes()...)
}

// startReadings starts a reading of each entry type from its cursor: from now without one, and never
// further back than nativeMaxAge, which the mod log is told.
func (m *Module) startReadings(ctx context.Context, now time.Time) ([]auditReading, error) {
	ctx, cancel := db.Bound(ctx)
	defer cancel()
	floor := now.Add(-nativeMaxAge)
	var (
		out    []auditReading
		behind bool
	)
	err := db.InTx(ctx, m.db, func(tx pgx.Tx) error {
		stored, err := auditCursors(ctx, tx, m.guild)
		if err != nil {
			return err
		}
		for _, kind := range auditlog.EntryTypes() {
			cursor, ok := stored[kind]
			switch {
			case !ok:
				cursor = snowflake.New(now.Add(nativeOverlap))
			case cursor.Time().Before(floor):
				cursor, behind = snowflake.New(floor), true
			}
			if cursor != stored[kind] {
				if err := setAuditCursors(ctx, tx, m.guild, cursor, kind); err != nil {
					return err
				}
			}
			out = append(out, auditReading{
				kind: kind, cursor: cursor, after: snowflake.New(cursor.Time().Add(-nativeOverlap)),
			})
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("start reading the audit log: %w", err)
	}
	if behind {
		m.postLine(ctx, msgLogNativeBefore(discordfmt.Full(floor)))
	}
	return out, nil
}

// readNative reads rd's next page and opens its cases; false after the last one.
func (m *Module) readNative(ctx context.Context, rd auditReading) (auditReading, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, nativeTimeout)
	defer cancel()
	asked := m.now()
	log, err := m.rest.GetAuditLog(m.guild, 0, rd.kind, 0, rd.after, nativePage, rest.WithCtx(ctx))
	if err != nil {
		return rd, false, fmt.Errorf("audit log entries of type %d: %w", rd.kind, err)
	}
	entries := slices.DeleteFunc(slices.Clone(log.AuditLogEntries), func(e discord.AuditLogEntry) bool { return e.ID <= rd.after })
	slices.SortFunc(entries, func(a, b discord.AuditLogEntry) int { return cmp.Compare(a.ID, b.ID) })
	next := rd
	if len(entries) == 0 {
		next.cursor = max(rd.cursor, snowflake.New(asked.Add(-nativeLag)))
	} else {
		next.after = entries[len(entries)-1].ID
		next.cursor = max(rd.cursor, next.after)
	}
	opened, err := m.recordNative(ctx, entries, next)
	if err != nil {
		return rd, false, err
	}
	posting, cancel := bookkeeping(ctx)
	defer cancel()
	for i := range opened {
		m.postNative(posting, opened[i])
	}
	return next, len(entries) > 0, nil
}

// recordNative opens the cases of a page of entries and moves the cursor to rd's, in one transaction,
// and returns those opened. An entry whose event is being handled at the same moment ends it, and
// the page is recorded again.
func (m *Module) recordNative(ctx context.Context, entries []discord.AuditLogEntry, rd auditReading) ([]cases.Case, error) {
	for try := 1; ; try++ {
		var (
			opened []cases.Case
			woken  bool
		)
		err := db.InTx(ctx, m.db, func(tx pgx.Tx) (err error) {
			if opened, woken, err = m.openPage(ctx, tx, entries); err != nil {
				return err
			}
			return setAuditCursors(ctx, tx, m.guild, rd.cursor, rd.kind)
		})
		if errors.Is(err, cases.ErrRecordedMeanwhile) && try < nativeRaces {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("record audit log entries of type %d: %w", rd.kind, err)
		}
		if woken {
			m.signal()
		}
		return opened, nil
	}
}

// openPage opens the cases of a page of entries in tx and has the loop look at the temporary bans of
// those banned or unbanned (woken: there are some).
func (m *Module) openPage(ctx context.Context, tx pgx.Tx, entries []discord.AuditLogEntry) (opened []cases.Case, woken bool, err error) {
	for i := range entries {
		a, ok := auditlog.Parse(entries[i])
		if !ok || !m.outside(a) {
			continue
		}
		c, ok, err := m.openNative(ctx, tx, entries[i].ID, a)
		if err != nil {
			return nil, false, fmt.Errorf("audit log entry %d: %w", entries[i].ID, err)
		}
		if !ok {
			continue
		}
		opened = append(opened, c)
		// Only with a case opened, as its number orders this after every other writer of a case and a
		// scheduled unban.
		if a.Kind == auditlog.KindBan || a.Kind == auditlog.KindUnban {
			ok, err := wakeUnban(ctx, tx, m.guild, a.TargetID, m.now())
			if err != nil {
				return nil, false, err
			}
			woken = woken || ok
		}
	}
	return opened, woken, nil
}

// postGroupLines posts the groups that ended, all of them when all is set.
func (m *Module) postGroupLines(ctx context.Context, all bool) {
	for _, g := range m.groups.take(m.now(), all) {
		m.postLine(ctx, msgLogNativeGroup(g.action, g.cases, strconv.Itoa(g.first), strconv.Itoa(g.last)))
	}
}

// auditLogDenied reports whether the bot lacks View Audit Log, by the cache; false before READY has filled it.
func (m *Module) auditLogDenied() bool {
	refusal, err := core.BotCanAct(m.caches, m.guild, m.self.ID(), discord.PermissionViewAuditLog, core.ActTarget{})
	return err == nil && refusal == core.ActLacksPermission
}

// nativeHealth says what keeps native cases from being opened.
func (m *Module) nativeHealth(h *core.Health) {
	if !m.Active() {
		return
	}
	// Without it Discord sends no entries either.
	switch {
	case m.auditLogDenied():
		h.Add(core.Problem{State: core.StateDegraded, Text: msgHealthNativePermission(core.PermissionName(discord.PermissionViewAuditLog))})
	case m.native.failed.Load() >= failingAfter:
		h.Add(core.Problem{State: core.StateDegraded, Text: msgHealthNativeUnread()})
	}
}
