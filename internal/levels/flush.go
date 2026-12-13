package levels

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

// The flush (ADR 0015 §5): every flushEvery the job moves the buffer's unsaved counts into a
// batch and writes it in one transaction that advances the guild's levels_flush.seq from N - 1 to
// N, so batch N has landed exactly when the row reads N. A batch whose transaction failed is kept
// and settled first by the next run (or Drain) against the stored seq: discarded when it landed,
// written again when it didn't. So an ambiguous commit never counts twice and a failed one never
// counts zero times. A kept batch whose number isn't known to be right (the seq didn't load, or
// a conditional advance matched nothing and no reload numbered it again) is kept unnumbered
// (n = 0): never judged landed, numbered on the seq read in the transaction that writes it.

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

// acquire takes the flush state for the job's run or Drain; false if ctx ended first.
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
// the job keeps its interval. After a run that wrote everything it marks the pending leaves.
func (m *Module) flush(ctx context.Context) error {
	if !m.acquire(ctx) {
		return nil
	}
	defer m.release()
	if err := m.flushOnce(ctx); err != nil {
		if ctx.Err() != nil { // shutdown: Drain writes what is kept
			m.log.DebugContext(ctx, "flush cancelled", slog.Any("err", err))
			return nil
		}
		m.failed(ctx, err)
		return nil
	}
	m.mu.Lock()
	m.lastFlush, m.failingSince = m.mono(), time.Time{}
	m.mu.Unlock()
	m.markPendingLeft(ctx)
	return nil
}

// flushOnce settles a kept batch, then writes the buffer's batch. A kept batch is settled in its
// own transaction before the buffer's is taken, so a failed run never leaves two batches of
// unknown fate: what the buffer holds meanwhile stays there, under its bound. The batch is taken
// before the seq is loaded, so whatever it holds is numbered on a loaded seq or kept unnumbered.
func (m *Module) flushOnce(ctx context.Context) error {
	if m.kept != nil {
		if err := m.settle(ctx); err != nil {
			return err
		}
	}
	if m.testBeforeTake != nil {
		m.testBeforeTake()
	}
	now := m.mono()
	b := m.buf.take(now.UnixMilli(), m.now().UnixMilli(), m.settings.Current().Cooldown.Milliseconds())
	if len(b.rows) == 0 {
		return nil
	}
	if !m.seqLoaded {
		if err := m.loadSeq(ctx); err != nil {
			m.keep(b)
			return err
		}
	}
	b.n = m.seq + 1
	err := m.write(ctx, b)
	if errors.Is(err, errSeqMismatch) {
		m.log.ErrorContext(ctx, "flush sequence mismatch", slog.Int64("seq", b.n-1))
		b.n = 0
		if err = m.loadSeq(ctx); err == nil {
			b.n = m.seq + 1
			if err = m.write(ctx, b); errors.Is(err, errSeqMismatch) {
				m.log.ErrorContext(ctx, "flush sequence mismatch", slog.Int64("seq", b.n-1))
				b.n = 0
			}
		}
	}
	if err != nil {
		m.keep(b)
		return err
	}
	m.seq = b.n
	return nil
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

// write writes b as batch b.n: errSeqMismatch when the row didn't read b.n - 1.
func (m *Module) write(ctx context.Context, b *batch) error {
	ctx, cancel := context.WithTimeout(ctx, flushTimeout)
	defer cancel()
	err := m.db.inTx(ctx, func(tx flushTx) error { return writeBatch(ctx, tx, b) })
	if err != nil {
		return fmt.Errorf("flush batch %d: %w", b.n, err)
	}
	return nil
}

// writeBatch advances the seq to b.n and adds b's rows.
func writeBatch(ctx context.Context, tx flushTx, b *batch) error {
	ok, err := tx.advance(ctx, b.n)
	if err != nil {
		return err
	}
	if !ok {
		return errSeqMismatch
	}
	return tx.addXP(ctx, b.rows)
}

// settle resolves the kept batch against the stored seq in one transaction: seq = N, it landed
// and is dropped; seq = N - 1, it is written as N; any other seq isn't this process's (a restore,
// a second instance), so the mismatch is logged and the batch renumbered on it and written, which
// counts it once in the database it now writes to. An unnumbered batch is numbered seq + 1 and
// written. On an error it stays kept, under the number it was last tried with.
func (m *Module) settle(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, flushTimeout)
	defer cancel()
	k := m.kept
	landed := false
	err := m.db.inTx(ctx, func(tx flushTx) error {
		var err error
		landed, err = m.settleIn(ctx, tx, k)
		return err
	})
	if err != nil {
		return fmt.Errorf("settle batch %d: %w", k.n, err)
	}
	if landed {
		m.log.InfoContext(ctx, "flush batch had landed", slog.Int64("seq", k.n))
	}
	m.seq, m.seqLoaded = k.n, true
	m.keep(nil)
	return nil
}

// settleIn settles k inside tx: whether it had landed; else it is written (numbered on the
// stored seq when unnumbered, renumbered first on a sequence not its own).
func (m *Module) settleIn(ctx context.Context, tx flushTx, k *batch) (landed bool, err error) {
	seq, err := tx.lockSeq(ctx)
	if err != nil {
		return false, err
	}
	if k.n == 0 {
		k.n = seq + 1
		return false, writeBatch(ctx, tx, k)
	}
	switch seq {
	case k.n:
		return true, nil
	case k.n - 1:
	default:
		m.log.ErrorContext(ctx, "flush sequence mismatch", slog.Int64("seq", seq), slog.Int64("batch", k.n))
		k.n = seq + 1
	}
	return false, writeBatch(ctx, tx, k)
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

// Drain implements core.Drainer (ADR 0015 §5): after the host's shards, so no message arrives any
// more, it writes the kept batch (settled first: dropped when it landed) and a final batch from
// the buffer in one transaction, cut at deadline − min(5 s, remaining/2). If that fails or the
// cut passes, every member of the batches not written is noted into the shutdown period. Last it
// closes both drop periods and posts their notice before returning, so logpost.Close sends it.
func (m *Module) Drain(ctx context.Context) error {
	post := context.WithoutCancel(ctx) // logpost refuses a cancelled context
	if d, ok := ctx.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, d.Add(-min(drainGrace, time.Until(d)/2)))
		defer cancel()
	}
	err := m.drain(ctx)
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
	final := m.buf.take(m.mono().UnixMilli(), m.now().UnixMilli(), 0)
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
			if landed, err = m.settleIn(ctx, tx, k); err != nil {
				return err
			}
			seq = k.n
		}
		if len(final.rows) == 0 {
			return nil
		}
		final.n = seq + 1
		return writeBatch(ctx, tx, final)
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
