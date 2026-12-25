package quotes

import (
	"context"
	"log/slog"
	"time"

	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discorderr"
	"github.com/hazptr/kei-kun/internal/gwext"
)

const (
	// lookTimeout bounds one call of the job's, its waits on Discord's rate limits included.
	lookTimeout = 30 * time.Second
	// lookEvery is the longest the job sleeps, so it sees what nothing told it of: Delete data.
	lookEvery = time.Minute
	// checkNewest is how many quotes' originals are looked for after a gap, and checkEvery spaces out the looks.
	checkNewest = 100
	checkEvery  = time.Second
	// retrySoon is when a call is repeated that Discord didn't answer, and retryRefused a deletion it refused:
	// the bot can't see the channel.
	retrySoon    = time.Minute
	retryRefused = time.Hour
)

// Listen implements core.Listener: deletes, and a new session, which may have missed some.
func (m *Module) Listen(subs *core.Subscriptions) {
	core.On(subs, func(e *events.GuildMessageDelete) snowflake.ID { return e.ChannelID }, func(ctx context.Context, e *events.GuildMessageDelete) error {
		return m.onDeleted(ctx, []snowflake.ID{e.MessageID})
	})
	core.On(subs, func(e *gwext.GuildMessageDeleteBulk) snowflake.ID { return e.ChannelID }, func(ctx context.Context, e *gwext.GuildMessageDeleteBulk) error {
		return m.onDeleted(ctx, e.MessageIDs)
	})
	core.On(subs, func(e *events.GuildReady) snowflake.ID { return e.GuildID }, func(context.Context, *events.GuildReady) error {
		m.check()
		return nil
	})
}

// onDeleted has the job delete the quotes of deleted messages. When that can't be stored, it
// looks for the originals later.
func (m *Module) onDeleted(ctx context.Context, ids []snowflake.ID) error {
	ctx, cancel := db.Bound(ctx)
	defer cancel()
	found, err := m.db.deleted(ctx, ids)
	if err != nil {
		m.check()
		return err
	}
	if found {
		m.woken.Signal()
	}
	return nil
}

// EventsDropped implements core.DropObserver: a dropped delete may have been an original's.
func (m *Module) EventsDropped(_ context.Context, d core.EventDrops) {
	if d.Events["GuildMessageDelete"] > 0 || d.Events["GuildMessageDeleteBulk"] > 0 || d.Events["GuildReady"] > 0 {
		m.check()
	}
}

// check has the job look for the originals of the newest quotes: a deletion may have been missed.
func (m *Module) check() {
	m.missed.Store(true)
	m.woken.Signal()
}

// removeLoop deletes the quotes that are to go, and looks for originals where deletions may have been
// missed. What it deletes is stored first, so a restart goes on with it.
func (m *Module) removeLoop(ctx context.Context) error { return core.Loop(ctx, m.woken, m.step) }

// step looks at one row, if one is due, else for one original, and returns how long to wait for the next.
func (m *Module) step(ctx context.Context) (time.Duration, error) {
	if m.global != nil {
		if d := m.global.Until().Sub(m.now()); d > 0 {
			return min(d, lookEvery), nil
		}
	}
	ctx, cancel := context.WithTimeout(ctx, lookTimeout)
	defer cancel()
	r, ok, err := m.nextLook(ctx)
	if err != nil {
		return 0, err
	}
	wait := lookEvery
	if ok {
		if wait = min(r.lookAt.Sub(m.now()), lookEvery); wait <= 0 {
			return 0, m.lookAt(ctx, r)
		}
	}
	next, err := m.lookForOriginal(ctx)
	return min(wait, next), err
}

func (m *Module) nextLook(ctx context.Context) (row, bool, error) {
	ctx, cancel := db.Bound(ctx)
	defer cancel()
	return m.db.nextLook(ctx)
}

// lookAt deletes the quote of r, which is due. An error is one of the database: the host's restart of the job
// paces the next try.
func (m *Module) lookAt(ctx context.Context, r row) error {
	if r.quote != 0 {
		err := m.rest.DeleteMessage(r.channel, r.quote, rest.WithCtx(ctx))
		if err != nil && !isGone(err) {
			return m.deleteLater(ctx, r, err)
		}
	}
	return m.db.off(ctx, r)
}

// deleteLater puts off deleting r's quote after err.
func (m *Module) deleteLater(ctx context.Context, r row, err error) error {
	f, next := discorderr.Classify(err), retrySoon
	switch f.Kind { //nolint:exhaustive // the rest may work soon
	case discorderr.Cancelled: // the bot stops
		return nil
	case discorderr.Refused:
		next = retryRefused
	}
	m.log.WarnContext(ctx, "quote not deleted", slog.Uint64("channel", uint64(r.channel)), slog.Uint64("quote", uint64(r.quote)), slog.Any("err", err))
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), db.HandlerTimeout) // the call may have spent its time
	defer cancel()
	return m.db.deleteAgain(ctx, r, m.now().Add(next))
}

// lookForOriginal asks Discord for the next original to look for, has its quote deleted when it is gone,
// and returns how long to wait for the one after it.
func (m *Module) lookForOriginal(ctx context.Context) (time.Duration, error) {
	if d := m.nextCheck.Sub(m.now()); d > 0 {
		return d, nil
	}
	if m.missed.Swap(false) {
		bound, cancel := db.Bound(ctx)
		defer cancel()
		list, err := m.db.newest(bound, checkNewest)
		if err != nil { // the deletions don't wait for it
			m.missed.Store(true)
			m.nextCheck = m.now().Add(retrySoon)
			m.log.WarnContext(ctx, "quotes' originals not looked for yet", slog.Any("err", err))
			return retrySoon, nil
		}
		m.unchecked = list
	}
	if len(m.unchecked) == 0 {
		return lookEvery, nil
	}
	m.nextCheck = m.now().Add(checkEvery)
	o := m.unchecked[0]
	_, err := m.rest.GetMessage(o.channel, o.message, rest.WithCtx(ctx))
	switch {
	case isGone(err):
		_, err = m.db.deleted(ctx, []snowflake.ID{o.message})
		if err != nil {
			return 0, err
		}
		m.unchecked = m.unchecked[1:]
		return 0, nil
	case err == nil, discorderr.Classify(err).Kind == discorderr.Refused: // refused: the bot can't see the channel
		m.unchecked = m.unchecked[1:]
	default:
		m.nextCheck = m.now().Add(retrySoon)
		m.log.WarnContext(ctx, "quote's original not looked for yet", slog.Uint64("message", uint64(o.message)), slog.Any("err", err))
	}
	return m.nextCheck.Sub(m.now()), nil
}
