package levels

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/disgoorg/snowflake/v2"
)

// The flush (ADR 0015 §5): every flushEvery the job moves the buffer's unsaved counts into a
// batch and writes it in one transaction that advances the guild's levels_flush.seq from N - 1 to
// N, so batch N has landed exactly when the row reads N. A batch whose transaction failed is kept
// and settled first by the next run (or Drain) against the stored seq: discarded when it landed,
// written again when it didn't. So an ambiguous commit never counts twice and a failed one never
// counts zero times. A kept batch whose number isn't known to be right (the seq didn't load, or
// a conditional advance matched nothing and no reload numbered it again) is kept unnumbered
// (n = 0): never judged landed, numbered on the seq read in the transaction that writes it.
//
// A write finds the members whose level rose and, in its transaction, queues a level-up sync for
// those who crossed a rewarded level (§7). The job's runs hand the level-ups to rolesync and the
// announcements (§16) once they committed; Drain's are not announced (their syncs wait in the
// table), and a kept batch found to have landed has none here.

const (
	// flushEvery is the flush job's interval: a crash loses at most this much XP.
	flushEvery = 10 * time.Second
	// flushTimeout bounds one flush transaction.
	flushTimeout = 15 * time.Second
	// drainGrace is the most Drain leaves before its deadline for the notice of lost XP (at
	// most half of what is left), as the queues cut their drain.
	drainGrace = 5 * time.Second
	// warnEvery spaces the flush failed warnings.
	warnEvery = time.Minute
)

// errSeqMismatch is a conditional advance that matched no row: the stored seq isn't this
// process's.
var errSeqMismatch = errors.New("flush sequence mismatch")

// acquire takes the flush state for the job's run, an XP change or Drain; false if ctx ended first.
func (m *Module) acquire(ctx context.Context) bool {
	select {
	case m.sem <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

func (m *Module) release() { <-m.sem }

// flush is the flush job's run. A failure is logged and kept for the next run, never returned:
// the job keeps its interval. After a run that wrote everything it marks the pending leaves. Last
// it announces once, the level-ups of both batches and of the saves before XP changes since the last
// run merged (the channel limit would refuse a second message), the settled batch's even when the
// buffer's write failed.
func (m *Module) flush(ctx context.Context) error {
	if !m.acquire(ctx) {
		return nil
	}
	defer m.release()
	_ = m.flushHeld(ctx) // logged and kept
	ups := m.ups
	m.ups = nil
	m.announce(ctx, ups)
	return nil
}

// flushHeld is flush with the flush state held (acquire): the job's, and an XP change's before it
// reads the member's XP (change.go). It returns a failure besides, and leaves the level-ups in m.ups
// for the job to announce: a message from a change would use up the channel's turn.
func (m *Module) flushHeld(ctx context.Context) error {
	ups, err := m.flushOnce(ctx)
	switch {
	case err == nil:
		m.mu.Lock()
		m.lastFlush, m.failingSince = m.mono(), time.Time{}
		m.mu.Unlock()
		m.markPendingLeft(ctx)
	case ctx.Err() != nil: // shutdown: Drain writes what is kept
		m.log.DebugContext(ctx, "flush cancelled", slog.Any("err", err))
	default:
		m.failed(ctx, err)
	}
	m.ups = mergeUps(m.ups, ups)
	return err
}

// flushOnce settles a kept batch, then writes the buffer's batch, and returns the level-ups of
// both, merged. A kept batch is settled in its own transaction before the buffer's is taken, so a
// failed run never leaves two batches of unknown fate: what the buffer holds meanwhile stays
// there, under its bound.
func (m *Module) flushOnce(ctx context.Context) ([]levelUp, error) {
	var settled []levelUp
	if m.kept != nil {
		ups, err := m.settle(ctx)
		if err != nil {
			return nil, err
		}
		settled = ups
	}
	ups, err := m.flushBuffer(ctx)
	return mergeUps(settled, ups), err
}

// flushBuffer writes the buffer's batch and returns its level-ups. The batch is taken before the
// seq is loaded, so whatever it holds is numbered on a loaded seq or kept unnumbered.
func (m *Module) flushBuffer(ctx context.Context) ([]levelUp, error) {
	if m.testBeforeTake != nil {
		m.testBeforeTake()
	}
	now, skew := m.clocks()
	b := m.buf.take(now, m.settings.Current().Cooldown.Milliseconds(), skew)
	if len(b.rows) == 0 {
		return nil, nil
	}
	if !m.seqLoaded {
		if err := m.loadSeq(ctx); err != nil {
			m.keep(b)
			return nil, err
		}
	}
	b.n = m.seq + 1
	ups, err := m.write(ctx, b)
	if errors.Is(err, errSeqMismatch) {
		m.log.ErrorContext(ctx, "flush sequence mismatch", slog.Int64("seq", b.n-1))
		b.n = 0
		if err = m.loadSeq(ctx); err == nil {
			b.n = m.seq + 1
			if ups, err = m.write(ctx, b); errors.Is(err, errSeqMismatch) {
				m.log.ErrorContext(ctx, "flush sequence mismatch", slog.Int64("seq", b.n-1))
				b.n = 0
			}
		}
	}
	if err != nil {
		m.keep(b)
		return nil, err
	}
	m.seq = b.n
	return ups, nil
}

// mergeUps merges the level-ups of an earlier and a later batch, both in user order, into one
// list in user order: a member in both once, at the higher level, in the later batch's channel,
// with the later one's reward if it has one.
func mergeUps(earlier, later []levelUp) []levelUp {
	if len(earlier) == 0 {
		return later
	}
	if len(later) == 0 {
		return earlier
	}
	out := make([]levelUp, 0, len(earlier)+len(later))
	i, j := 0, 0
	for i < len(earlier) && j < len(later) {
		a, b := earlier[i], later[j]
		switch {
		case a.user < b.user:
			out = append(out, a)
			i++
		case b.user < a.user:
			out = append(out, b)
			j++
		default:
			b.level, b.from = max(a.level, b.level), min(a.from, b.from)
			b.reward = cmp.Or(b.reward, a.reward)
			out = append(out, b)
			i++
			j++
		}
	}
	out = append(out, earlier[i:]...)
	return append(out, later[j:]...)
}

// loadSeq reads the stored seq, creating the row with 0 when missing: the process's first flush
// numbers its batches on from it, as does one that found the sequence wasn't its own.
func (m *Module) loadSeq(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, flushTimeout)
	defer cancel()
	var seq int64
	err := m.db.inTx(ctx, func(tx flushTx) error {
		var err error
		seq, err = tx.lockSeq(ctx)
		return err
	})
	if err != nil {
		return fmt.Errorf("load flush seq: %w", err)
	}
	m.seq, m.seqLoaded = seq, true
	return nil
}

// write writes b as batch b.n and returns its level-ups: errSeqMismatch when the row didn't
// read b.n - 1.
func (m *Module) write(ctx context.Context, b *batch) ([]levelUp, error) {
	ctx, cancel := context.WithTimeout(ctx, flushTimeout)
	defer cancel()
	var ups []levelUp
	err := m.db.inTx(ctx, func(tx flushTx) error {
		var err error
		ups, err = writeBatch(ctx, tx, b)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("flush batch %d: %w", b.n, err)
	}
	if b.synced {
		m.findPromotions(ctx, ups)
		m.wakeRolesync()
	}
	return ups, nil
}

// writeBatch advances the seq to b.n, adds b's rows, queues the level-up syncs (b.synced: any
// queued) and returns its level-ups.
func writeBatch(ctx context.Context, tx flushTx, b *batch) ([]levelUp, error) {
	b.synced = false
	ok, err := tx.advance(ctx, b.n)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errSeqMismatch
	}
	got, err := tx.addXP(ctx, b.rows)
	if err != nil {
		return nil, err
	}
	ups := levelUps(b.rows, got)
	if len(ups) > 0 {
		n, err := tx.queueLevelUps(ctx, ups)
		if err != nil {
			return nil, err
		}
		b.synced = n > 0
	}
	return ups, nil
}

// levelUp is a member whose level a batch raised: from the level before it to the level
// reached, and the channel of the award that reached it. reward is the reward it is announced
// for, zero for none, looked for only while promotions are announced (findPromotions).
type levelUp struct {
	user, ch    snowflake.ID
	from, level int
	reward      reward
}

// levelUps are the members of rows (sorted by user) whose XP after the batch, got, is at a higher
// level than before it, got less the row's XP (ADR 0015 §5), in user order, each once. Only the
// batch's own delta counts: XP another writer set raises no level here. At the cap the XP before
// is a lower bound, which can't cross a level short of a delta of millions. got is sorted in
// place.
func levelUps(rows []row, got []stored) []levelUp {
	slices.SortFunc(got, func(a, b stored) int { return cmp.Compare(a.user, b.user) })
	var out []levelUp
	i := 0
	for _, g := range got {
		for i < len(rows) && rows[i].user < g.user {
			i++
		}
		if i == len(rows) {
			break
		}
		if r := &rows[i]; r.user == g.user && r.xp > 0 {
			if from, l := Level(g.xp-int64(r.xp)), Level(g.xp); from < l {
				out = append(out, levelUp{user: r.user, ch: r.ch, from: from, level: l})
			}
		}
	}
	return out
}

// settle resolves the kept batch against the stored seq in one transaction: seq = N, it landed
// and is dropped; seq = N - 1, it is written as N; any other seq isn't this process's (a restore,
// a second instance), so the mismatch is logged and the batch renumbered on it and written, which
// counts it once in the database it now writes to. An unnumbered batch is numbered seq + 1 and
// written. On an error it stays kept, under the number it was last tried with. It returns the
// level-ups of a batch it wrote; one that had landed has none here (its syncs were queued with
// it).
func (m *Module) settle(ctx context.Context) ([]levelUp, error) {
	ctx, cancel := context.WithTimeout(ctx, flushTimeout)
	defer cancel()
	k := m.kept
	k.synced = false
	landed := false
	var ups []levelUp
	err := m.db.inTx(ctx, func(tx flushTx) error {
		var err error
		landed, ups, err = m.settleIn(ctx, tx, k)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("settle batch %d: %w", k.n, err)
	}
	if landed {
		m.log.InfoContext(ctx, "flush batch had landed", slog.Int64("seq", k.n))
	}
	if k.synced {
		m.findPromotions(ctx, ups)
		m.wakeRolesync()
	}
	m.seq, m.seqLoaded = k.n, true
	m.keep(nil)
	return ups, nil
}

// settleIn settles k inside tx: whether it had landed; else it is written (numbered on the
// stored seq when unnumbered, renumbered first on a sequence not its own), with its level-ups.
func (m *Module) settleIn(ctx context.Context, tx flushTx, k *batch) (landed bool, ups []levelUp, err error) {
	seq, err := tx.lockSeq(ctx)
	if err != nil {
		return false, nil, err
	}
	if k.n == 0 {
		k.n = seq + 1
		ups, err = writeBatch(ctx, tx, k)
		return false, ups, err
	}
	switch seq {
	case k.n:
		return true, nil, nil
	case k.n - 1:
	default:
		m.log.ErrorContext(ctx, "flush sequence mismatch", slog.Int64("seq", seq), slog.Int64("batch", k.n))
		k.n = seq + 1
	}
	ups, err = writeBatch(ctx, tx, k)
	return false, ups, err
}

// keep sets the kept batch (nil: none).
func (m *Module) keep(b *batch) {
	m.kept = b
	n := 0
	if b != nil {
		n = len(b.rows)
	}
	m.keptRows.Store(int64(n))
}

// failed records a failed run: health degrades once failures last a minute, and a warning with
// the count goes out at most once a minute.
func (m *Module) failed(ctx context.Context, err error) {
	now := m.mono()
	m.mu.Lock()
	if m.failingSince.IsZero() {
		m.failingSince = now
	}
	m.mu.Unlock()
	m.failures++
	if !m.warned.IsZero() && now.Sub(m.warned) < warnEvery {
		return
	}
	m.log.WarnContext(ctx, "flush failed", slog.Int("count", m.failures), slog.Any("err", err))
	m.failures, m.warned = 0, now
}

// Drain implements core.Drainer (ADR 0015 §5, §7, §16): after the host's shards, so no message
// arrives any more, it writes the kept batch (settled first: dropped when it landed) and a final
// batch from the buffer in one transaction, cut at deadline − min(5 s, remaining/2), while the
// announcement queue and the role queue run what waits until their own cut, beside it. Level-ups
// the last flush finds are not announced; their syncs, and those the role queue doesn't run, keep
// their rows for the next start. If the flush fails or its cut passes, every member of the batches not
// written is noted into the shutdown period. Last it closes both drop periods and posts their
// notice before returning, so logpost.Close sends it.
func (m *Module) Drain(ctx context.Context) error {
	post := context.WithoutCancel(ctx) // logpost refuses a cancelled context
	queued := make(chan error, 1)
	go func() { queued <- m.queue.Drain(ctx) }() // ends by ctx's deadline, the queue's cut
	roles := make(chan error, 1)
	go func() { roles <- m.roleQueue.Drain(ctx) }() // ends by ctx's deadline, the queue's cut
	flushCtx := ctx
	if d, ok := ctx.Deadline(); ok {
		var cancel context.CancelFunc
		flushCtx, cancel = context.WithDeadline(ctx, d.Add(-min(drainGrace, time.Until(d)/2)))
		defer cancel()
	}
	err := m.drain(flushCtx)
	if qerr := <-queued; qerr != nil {
		err = errors.Join(err, fmt.Errorf("announcements: %w", qerr))
	}
	if rerr := <-roles; rerr != nil {
		// What the queue dropped keeps its rows: logged, not an error of the shutdown.
		m.log.InfoContext(post, "role syncs left for the next start", slog.Any("err", rerr))
	}
	var parts []dropPart
	if r, ok := m.notRecorded.Close(); ok {
		parts = append(parts, dropPart{r: r})
	}
	if r, ok := m.lost.Close(); ok {
		parts = append(parts, dropPart{lost: true, r: r})
	}
	m.report(post, parts)
	return err
}

// drain is Drain's write, then the pending leaves are marked. Without the flush state (a flush run
// still holding it at the cut) it notes the final batch's members alone.
func (m *Module) drain(ctx context.Context) error {
	now, skew := m.clocks()
	final := m.buf.take(now, 0, skew)
	if !m.acquire(ctx) {
		m.noteLost(final)
		return fmt.Errorf("drain: %w", context.Cause(ctx))
	}
	defer m.release()
	k := m.kept
	if k == nil && len(final.rows) == 0 {
		m.markPendingLeft(ctx)
		return nil
	}
	landed := false
	err := m.db.inTx(ctx, func(tx flushTx) error {
		landed = false
		seq, err := tx.lockSeq(ctx)
		if err != nil {
			return err
		}
		if k != nil {
			if landed, _, err = m.settleIn(ctx, tx, k); err != nil {
				return err
			}
			seq = k.n
		}
		if len(final.rows) == 0 {
			return nil
		}
		final.n = seq + 1
		_, err = writeBatch(ctx, tx, final) // Drain announces nothing (§5); its syncs wait in the table
		return err
	})
	if err != nil {
		if k != nil && !landed {
			m.noteLost(k)
		}
		m.noteLost(final)
		return fmt.Errorf("drain: final flush: %w", err)
	}
	if k != nil {
		m.seq = k.n
		m.keep(nil)
	}
	if len(final.rows) > 0 {
		m.seq = final.n
	}
	m.markPendingLeft(ctx)
	return nil
}

// noteLost notes b's members into the shutdown period.
func (m *Module) noteLost(b *batch) {
	for i := range b.rows {
		m.lost.Note(kindLost, 1, b.rows[i].user)
	}
}
