package mod

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discorderr"
	"github.com/hazptr/kei-kun/internal/discordfmt"
)

// The loop that ends temporary bans (ADR 0025 §3): it looks at each row when its wake_at comes and
// lifts the ban once its end has. A look trusts nothing but the row and the ban, so one that
// stopped anywhere is repeated by the next.

const (
	// lookTimeout bounds one look, its waits on Discord's rate limits included.
	lookTimeout = 30 * time.Second
	// lookEvery is the longest the loop sleeps, so a change nothing told it of is seen.
	lookEvery = time.Minute
	// busyDelay is when a row is looked at again whose user's ban lock was held.
	busyDelay = 5 * time.Second
	// identityWait is how long the loop waits for the bot's own ID, there from READY on.
	identityWait = time.Second
	// maxRetry is the longest between a failed look and the next.
	maxRetry = time.Hour
	// failingAfter is how many looks fail in a row before health and the mod log say so.
	failingAfter = 3
)

// Jobs implements core.Worker: the loop that ends temporary bans. Due bans of a downtime, or of a
// time with the module Off, end at once.
func (m *Module) Jobs() []core.Job { return []core.Job{{Name: "unban", Run: m.unbanLoop}} }

func (m *Module) unbanLoop(ctx context.Context) error {
	for ctx.Err() == nil {
		wait, err := m.unbanStep(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil //nolint:nilerr // a stop, not a failure
			}
			return err
		}
		if wait <= 0 {
			continue
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
		case <-m.woken:
		case <-t.C:
		}
		t.Stop()
	}
	return nil
}

// unbanStep looks at one row, if one is due, and returns how long to wait for the next step.
func (m *Module) unbanStep(ctx context.Context) (time.Duration, error) {
	if m.self.ID() == 0 { // an unban case names the bot
		return identityWait, nil
	}
	now := m.now()
	if m.global != nil {
		if d := m.global.Until().Sub(now); d > 0 {
			return min(d, lookEvery), nil
		}
	}
	reading, cancel := db.Bound(ctx)
	defer cancel()
	row, ok, err := nextUnban(reading, m.db, m.guild, now)
	if err != nil {
		return 0, err
	}
	if ok {
		return 0, m.look(ctx, row)
	}
	next, ok, err := nextWake(reading, m.db, m.guild)
	if err != nil {
		return 0, err
	}
	if !ok {
		return lookEvery, nil
	}
	return min(max(next.Sub(now), time.Millisecond), lookEvery), nil
}

// look settles found's user and lifts the ban when its end has come. What fails is recorded on the
// row and comes back later; an error is one that couldn't be recorded, which the host's restart of
// the loop paces.
func (m *Module) look(parent context.Context, found unban) error {
	ctx, cancel := context.WithTimeout(parent, lookTimeout)
	defer cancel()
	unlock, ok := m.locks.tryLock(found.target)
	if !ok {
		return delayUnban(ctx, m.db, found, m.now().Add(busyDelay))
	}
	defer unlock()
	// Whoever had the lock since found was read may have changed the row.
	row, ok, err := pendingUnban(ctx, m.db, m.guild, found.target)
	if err != nil || !ok || row.wakeAt.After(m.now()) {
		return err
	}
	if err := m.lookAt(ctx, row); err != nil {
		return m.lookFailed(parent, row, err)
	}
	return nil
}

// lookAt is look's work, under the user's ban lock.
func (m *Module) lookAt(ctx context.Context, row unban) error {
	state, err := m.readBan(ctx, row.target, row.Marker)
	if err != nil {
		return err
	}
	st, err := m.settle(ctx, row, state)
	if errors.Is(err, errBanUnsure) { // woken early
		return delayUnban(ctx, m.db, row, row.Certain)
	}
	if err != nil || st.state != banOurs {
		return err
	}
	if m.now().Before(row.runAt) {
		return unbanLooked(ctx, m.db, row)
	}
	return m.lift(ctx, st.row)
}

// lift lifts row's ban, whose end has come. started_at is written first: a stop after the unban
// then finds no ban and knows whose doing it was.
func (m *Module) lift(ctx context.Context, row unban) error {
	number, err := m.caseNumber(ctx, row)
	if err != nil {
		return err
	}
	err = startUnban(ctx, m.db, row, m.now())
	if err != nil {
		return err
	}
	err = m.rest.DeleteBan(m.guild, row.target,
		rest.WithReason(discordfmt.Truncate(m.endedReason(number), maxAuditReason)), rest.WithCtx(ctx))
	// What follows outlives ctx, which the unban may have spent.
	ctx, cancel := bookkeeping(ctx)
	defer cancel()
	f := discorderr.Classify(err)
	switch {
	case err == nil, f.Code == rest.JSONErrorCodeUnknownBan: // gone since it was read: over all the same
		return m.finishUnban(ctx, row)
	case f.Definite():
		// Not lifted, so an unban by hand before the next look isn't the bot's.
		return errors.Join(fmt.Errorf("unban %d: %w", row.target, err), stopUnban(ctx, m.db, row))
	default: // the next look tells
		return fmt.Errorf("unban %d: %w", row.target, err)
	}
}

// lookFailed records a failed look and when the next comes, and says so in the mod log at the
// failingAfter-th in a row. A look cut short by the bot's stop isn't one.
func (m *Module) lookFailed(parent context.Context, row unban, cause error) error {
	if parent.Err() != nil {
		return nil
	}
	ctx, cancel := bookkeeping(parent)
	defer cancel()
	m.log.WarnContext(ctx, "look at temporary ban failed", slog.Int64("unban", row.id), slog.Uint64("user", uint64(row.target)),
		slog.Int("attempt", row.attempt+1), slog.Any("err", cause))
	n, ok, err := unbanFailed(ctx, m.db, row, cause.Error(), retryAt(m.now(), row.attempt, row.runAt))
	if err != nil || !ok {
		return err
	}
	if n == failingAfter {
		number, err := m.caseNumber(ctx, row)
		if err != nil {
			m.log.ErrorContext(ctx, "read case", slog.Int64("unban", row.id), slog.Any("err", err)) // the line names none
		}
		known, text := caseText(number)
		m.postLine(ctx, msgLogUnbanFailing(discordfmt.UserLine(row.target, ""), known, text, string(causeOf(cause))))
	}
	return nil
}

// retryAt is when a row is looked at again whose look failed at now after failed earlier ones in a
// row: 1, 2, 4 … 60 minutes later, but at its end if that comes first.
func retryAt(now time.Time, failed int, end time.Time) time.Time {
	d := maxRetry
	if failed < 6 { // 2^6 minutes is over maxRetry
		d = time.Minute << max(failed, 0)
	}
	at := now.Add(d)
	if end.After(now) && end.Before(at) {
		return end
	}
	return at
}

// endedReason is the reason of the bot's own unban at the end of the temporary ban of case number,
// in the server's language: its case's and the audit log's.
func (m *Module) endedReason(number int) string {
	return m.locales.ForServer().Text(msgTempbanEnded(strconv.Itoa(number)))
}

// caseText is a case number for a mod-log line's select: whether there is one, and it.
func caseText(number int) (known, text string) {
	if number == 0 {
		return "no", ""
	}
	return "yes", strconv.Itoa(number)
}

// signal wakes the loop: a row's wake_at may have come closer.
func (m *Module) signal() {
	select {
	case m.woken <- struct{}{}:
	default: // one is waiting already
	}
}

// wake has the loop look at user's pending row at once; without it the row's own time comes.
func (m *Module) wake(ctx context.Context, user snowflake.ID) {
	ok, err := wakeUnban(ctx, m.db, m.guild, user, m.now())
	if err != nil {
		m.log.ErrorContext(ctx, "wake scheduled unban", slog.Uint64("user", uint64(user)), slog.Any("err", err))
	}
	if ok {
		m.signal()
	}
}

// Listen implements core.Listener: bans and unbans in the audit log, by anyone, which may have
// changed a temporary ban. A missed one only delays what the dashboard shows.
func (m *Module) Listen(subs *core.Subscriptions) {
	core.On(subs, func(e *events.GuildAuditLogEntryCreate) snowflake.ID {
		if e.AuditLogEntry.TargetID == nil {
			return 0
		}
		return *e.AuditLogEntry.TargetID
	}, m.onAudit)
}

func (m *Module) onAudit(ctx context.Context, e *events.GuildAuditLogEntryCreate) error {
	entry := &e.AuditLogEntry
	if e.GuildID != m.guild || entry.TargetID == nil ||
		(entry.ActionType != discord.AuditLogEventMemberBanAdd && entry.ActionType != discord.AuditLogEventMemberBanRemove) {
		return nil
	}
	ctx, cancel := db.Bound(ctx)
	defer cancel()
	ok, err := wakeUnban(ctx, m.db, m.guild, *entry.TargetID, m.now())
	if ok {
		m.signal()
	}
	return err
}

// Health implements core.Reporter: how many temporary bans there are, Degraded while ending or
// checking some of them keeps failing.
func (m *Module) Health(ctx context.Context) core.Health {
	pending, failing, err := countUnbans(ctx, m.db, m.guild)
	if err != nil {
		return core.Health{State: core.StateDegraded, Detail: "temporary bans: " + err.Error()}
	}
	h := core.Health{Fields: []core.Field{{Name: "Temporary bans", Value: strconv.FormatInt(pending, 10)}}}
	if failing > 0 {
		h.State, h.Detail = core.StateDegraded, "Unban failing: "+strconv.FormatInt(failing, 10)
	}
	return h
}
