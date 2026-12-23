package mod

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
)

// A lockdown of the server (ADR 0025 §8). Starting and ending one is a transaction that records what
// is asked of each channel's lock; the locks' own work (lockwork.go) does it, so whatever stops it is
// taken up again, and a lockdown can be ended from any point.

// lockdownScope is what a lockdown would do to the server's channels.
type lockdownScope struct {
	lock  []snowflake.ID // open ones, in the server's order
	again []lockRef      // being unlocked: made again
	// reopened are locked already, but people can write in them all the same: locked again as /lock
	// would, by their own lock with its plan and end.
	reopened []lockRef
	held     []lockRef      // locked already, or being locked: they stay as they are, past their end too
	already  int            // of held, the channels there are, without threads
	lacking  []snowflake.ID // open ones the bot has no permission to lock: left alone
	scene    lockScene      // the server's roles then; no channel's
}

// count is how many channels it locks.
func (s lockdownScope) count() int { return len(s.lock) + len(s.again) + len(s.reopened) }

// version stands for the channels it locks.
func (s lockdownScope) version() string {
	ids := slices.Clone(s.lock)
	for _, l := range slices.Concat(s.again, s.reopened) {
		ids = append(ids, l.channel)
	}
	slices.Sort(ids)
	h := sha256.New()
	for _, id := range ids {
		_, _ = h.Write(strconv.AppendUint(nil, uint64(id), 10)) // never fails (hash.Hash)
		_, _ = h.Write([]byte{' '})
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// lockdownScope looks at the cached channels, by /lock's own rules but for who makes one open
// (lockScene.public), and at the locks there are.
func (m *Module) lockdownScope(ctx context.Context, q db.DBTX) (lockdownScope, error) {
	var s lockdownScope
	scene, err := m.serverScene()
	if err != nil {
		return s, err
	}
	s.scene = scene
	locks, err := openLocks(ctx, q, m.guild)
	if err != nil {
		return s, err
	}
	has := make(map[snowflake.ID]bool, len(locks))
	for _, l := range locks {
		has[l.channel] = true
		if ch, ok := m.channel(l.channel); ok && !core.IsThread(ch.Type()) {
			scene.overwrites = overwritesOf(ch)
			s.locked(l, scene.public())
		} else if l.state != lockLifting {
			s.held = append(s.held, l)
		}
	}
	for _, ch := range m.lockable() {
		if has[ch.ID()] {
			continue
		}
		if scene.overwrites = overwritesOf(ch); !scene.public() {
			continue
		}
		missing, err := m.botLacksToLock(place{ch: ch, perms: ch})
		switch {
		case err != nil:
			return s, err
		case missing != 0:
			s.lacking = append(s.lacking, ch.ID())
		default:
			s.lock = append(s.lock, ch.ID())
		}
	}
	return s, nil
}

// locked adds l, whose channel is there and no thread; open whether people can write in it.
func (s *lockdownScope) locked(l lockRef, open bool) {
	switch {
	case l.state == lockLifting:
		s.again = append(s.again, l)
	case open && (l.state == lockActive || l.relocked):
		s.reopened = append(s.reopened, l)
	default:
		s.held = append(s.held, l)
		s.already++
	}
}

// lockable are the server's channels that can be locked, but for threads, which close with theirs, in
// the server's order.
func (m *Module) lockable() []discord.GuildChannel {
	var out []discord.GuildChannel
	for ch := range m.caches.ChannelsForGuild(m.guild) {
		if !core.IsThread(ch.Type()) && !refused(lockKindRefusal(place{ch: ch, perms: ch})) {
			out = append(out, ch)
		}
	}
	slices.SortFunc(out, func(x, y discord.GuildChannel) int {
		return cmp.Or(cmp.Compare(x.Position(), y.Position()), cmp.Compare(x.ID(), y.ID()))
	})
	return out
}

// lockdown is the one that lasts; nil for none.
func (m *Module) lockdown(ctx context.Context, q db.DBTX) (*channelAction, error) {
	rows, err := runningLockdowns(ctx, q, m.guild)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		if rows[i].action == ActionLockdown {
			return &rows[i], nil
		}
	}
	return nil, nil //nolint:nilnil // none is an answer
}

// lockdownAsk is a lockdown as its moderator asked for it, and what they were shown.
type lockdownAsk struct {
	length  time.Duration // 0: until it is ended
	reason  string
	version string
}

// previewLockdown is what a lockdown started now would do; refused while there is one, without a role
// that keeps writing, or when it is nothing.
func (m *Module) previewLockdown(ctx context.Context) (lockdownScope, core.Msg, error) {
	if err := resumeLockdown(ctx, m.db, m.guild); err != nil {
		return lockdownScope{}, core.Msg{}, err
	}
	running, err := m.lockdown(ctx, m.db)
	if err != nil {
		return lockdownScope{}, core.Msg{}, err
	}
	if running != nil {
		return lockdownScope{}, msgLockLockdown(), nil
	}
	s, err := m.lockdownScope(ctx, m.db)
	switch {
	case err != nil:
		return s, core.Msg{}, err
	case !s.scene.staffed():
		return s, msgLockdownNoStaff(), nil
	case s.count() == 0:
		return s, msgLockdownNothing(len(s.lacking)), nil
	}
	return s, core.Msg{}, nil
}

// silences reports whether a lockdown takes writing from a too.
func (m *Module) silences(a core.Member) bool {
	return !a.OwnerOrAdmin() && !m.access.In(a, ScopeLockExempt)
}

// errLockdownChanged is a lockdown that would lock other channels than its moderator was shown.
var errLockdownChanged = errors.New("other channels than previewed")

// errNoStaff is a lockdown that would leave nobody but administrators writing.
var errNoStaff = errors.New("no staff roles")

// startLockdown is ask, by a. Run records the lockdown and its locks, and doesn't wait for the work;
// errLockdownChanged when it is no longer what was shown.
func (m *Module) startLockdown(a Actor, ask lockdownAsk) Prepared {
	return Prepared{run: func(ctx context.Context) (Outcome, core.Msg, error) {
		row := newAction(a, 0, ActionLockdown, actionDetails{}, m.now())
		row.reason = ask.reason
		if ask.length != 0 {
			end := row.createdAt.Add(ask.length)
			row.endsAt = &end
		}
		var (
			replaced []channelAction
			err      error
		)
		for range lockTries {
			replaced, err = m.recordLockdown(ctx, &row, ask.version)
			if !errors.Is(err, errLockChanged) {
				break
			}
		}
		switch {
		case errors.Is(err, errLockdownRunning):
			return Outcome{}, msgLockLockdown(), nil
		case errors.Is(err, errNoStaff):
			return Outcome{}, msgLockdownNoStaff(), nil
		case err != nil:
			return Outcome{}, core.Msg{}, err
		}
		m.logLockdown(ctx, row)
		for i := range replaced {
			m.settled(ctx, replaced[i])
		}
		m.locking.signal()
		n := row.details.Lockdown.Channels
		return Outcome{
			Asked: ActionLockdown, Action: ActionLockdown, Done: true, Row: row,
			Msg: msgLockdownStarted(n), Audit: msgAuditLockdown(ActionLockdown, n),
		}, core.Msg{}, nil
	}}
}

// recordLockdown records row and its locks in one transaction, and returns the actions that ends.
func (m *Module) recordLockdown(ctx context.Context, row *channelAction, version string) (replaced []channelAction, err error) {
	if err = pgx.BeginFunc(ctx, m.db, func(tx pgx.Tx) (err error) {
		// First, so that what follows sees a lockdown just ended as over.
		if row.id, err = insertLockdown(ctx, tx, m.guild, *row); err != nil {
			return err
		}
		s, err := m.lockdownScope(ctx, tx)
		if err != nil {
			return err
		}
		if !s.scene.staffed() {
			return errNoStaff
		}
		if s.count() == 0 || s.version() != version {
			return errLockdownChanged // the next preview says so when there is nothing left
		}
		if replaced, err = lockScope(ctx, tx, m.guild, row.id, s, row.createdAt); err != nil {
			return err
		}
		row.details.Lockdown = &lockdownRecord{Channels: s.count()}
		return setDetails(ctx, tx, *row)
	}); err != nil {
		return nil, fmt.Errorf("start lockdown: %w", err)
	}
	return replaced, nil
}

// anyLockdown is which lockdown to end when it doesn't matter.
const anyLockdown = 0

// noLockdown is an end's that only unlocks what is left of one: any that runs is another.
const noLockdown = -1

// errOtherLockdown is the end of another lockdown than the one that runs.
var errOtherLockdown = errors.New("another lockdown runs")

// stopLockdown is a's end of the lockdown id, or anyLockdown. Run turns its locks to be taken back,
// whatever they are at, and doesn't wait for that. Without a lockdown, the channels one that ended is
// still unlocking are tried again now.
func (m *Module) stopLockdown(a Actor, id int64) Prepared {
	return Prepared{run: func(ctx context.Context) (Outcome, core.Msg, error) {
		row, ok, err := m.endLockdown(ctx, newAction(a, 0, ActionLockdownEnd, actionDetails{}, m.now()), id, false)
		if err != nil {
			return Outcome{}, core.Msg{}, err
		}
		if !ok {
			return m.hurryLockdownEnd(ctx)
		}
		m.locking.signal()
		n := row.details.Lockdown.Channels
		return Outcome{
			Asked: ActionLockdownEnd, Action: ActionLockdownEnd, Done: true, Row: row,
			Msg: msgLockdownEnded(n), Audit: msgAuditLockdown(ActionLockdownEnd, n),
		}, core.Msg{}, nil
	}}
}

// hurryLockdownEnd is stopLockdown's Run with no lockdown to end.
func (m *Module) hurryLockdownEnd(ctx context.Context) (Outcome, core.Msg, error) {
	n, id, err := retryLockdownEnd(ctx, m.db, m.guild, m.now())
	if err != nil {
		return Outcome{}, core.Msg{}, err
	}
	if n == 0 {
		return Outcome{}, msgLockdownNone(), nil
	}
	m.locking.signal()
	row, _, err := getAction(ctx, m.db, m.guild, id)
	if err != nil {
		return Outcome{}, core.Msg{}, err
	}
	return Outcome{
		Asked: ActionLockdownEnd, Action: ActionLockdownEnd, Done: true, Row: row,
		Msg: msgLockdownUnlocking(n), Audit: msgAuditLockdown(ActionLockdownEnd, n),
	}, core.Msg{}, nil
}

// endLockdown ends the lockdown id, or anyLockdown, by end, whose row it returns; with due only one
// whose end has come. False when there is none, errOtherLockdown when another runs. The lockdown is
// over then: a channel that can't be unlocked goes on failing on its own, and doesn't keep the next one
// from starting.
func (m *Module) endLockdown(ctx context.Context, end channelAction, id int64, due bool) (channelAction, bool, error) {
	var (
		down          channelAction
		ended, unsaid bool // unsaid: its count wasn't posted
	)
	if err := resumeLockdown(ctx, m.db, m.guild); err != nil {
		return channelAction{}, false, err
	}
	err := pgx.BeginFunc(ctx, m.db, func(tx pgx.Tx) error {
		found, err := m.lockdown(ctx, tx)
		if err != nil || found == nil || due && (found.endsAt == nil || end.createdAt.Before(*found.endsAt)) {
			return err
		}
		if id != anyLockdown && id != found.id {
			return errOtherLockdown
		}
		var ok bool
		if down, ok, err = holdAction(ctx, tx, found.id); err != nil || !ok { // another ended it just now
			return err
		}
		ended = true
		unsaid = !down.details.Lockdown.Counted
		return recordLockdownEnd(ctx, tx, m.guild, &down, &end)
	})
	if err != nil {
		return channelAction{}, false, fmt.Errorf("end lockdown: %w", err)
	}
	if !ended {
		return channelAction{}, false, nil
	}
	m.logLockdown(ctx, end)
	if unsaid {
		m.postAction(ctx, down, m.username(down.moderator))
	}
	return end, true, nil
}

// recordLockdownEnd finishes down, which is running and held, and has end take back its locks.
func recordLockdownEnd(ctx context.Context, tx pgx.Tx, guild snowflake.ID, down, end *channelAction) error {
	end.details.Lockdown = &lockdownRecord{Of: down.id}
	var err error
	if end.id, err = insertAction(ctx, tx, guild, *end); err != nil {
		return err
	}
	n, err := countLockdown(ctx, tx, down.id, down.id)
	if err != nil {
		return err
	}
	if d := down.details.Lockdown; !d.Counted {
		d.Counted, d.Done, d.Failed = true, int(n.Active), int(n.Failed)
	}
	down.state, down.finishedAt = StateDone, &end.createdAt
	if n.Applying != 0 || n.Failed != 0 {
		down.state = StatePartial
	}
	err = finishAction(ctx, tx, *down, end.createdAt)
	if err != nil {
		return err
	}
	if end.details.Lockdown.Channels, err = liftScope(ctx, tx, down.id, end.id, end.createdAt); err != nil {
		return err
	}
	return setDetails(ctx, tx, *end)
}

// tendLockdowns ends the lockdown whose time has come, and records and posts what became of one, or of
// an end, once each of its channels was tried.
func (m *Module) tendLockdowns(ctx context.Context) error {
	if err := resumeLockdown(ctx, m.db, m.guild); err != nil {
		return err
	}
	rows, err := runningLockdowns(ctx, m.db, m.guild)
	if err != nil {
		return err
	}
	for i := range rows {
		row := &rows[i]
		if row.action == ActionLockdown && row.endsAt != nil && !m.now().Before(*row.endsAt) {
			bot := Actor{Member: core.Member{UserID: m.self.ID()}, Via: cases.SourceExpiry}
			if _, _, err = m.endLockdown(ctx, newAction(bot, 0, ActionLockdownEnd, actionDetails{}, m.now()), anyLockdown, true); err != nil {
				return err
			}
			continue
		}
		if row.details.Lockdown.Counted {
			continue
		}
		if err := m.countAction(ctx, row.id); err != nil {
			return err
		}
	}
	return nil
}

// countAction records and posts what the running lockdown, or end of one, id came to; nothing while one
// of its channels is still to be done, or when someone else did. A shutdown doesn't cut it short: a
// commit whose answer was lost would leave the result unposted for good.
func (m *Module) countAction(ctx context.Context, id int64) error {
	ctx, cancel := bookkeeping(ctx)
	defer cancel()
	var (
		row     channelAction
		counted bool
	)
	if err := pgx.BeginFunc(ctx, m.db, func(tx pgx.Tx) error {
		var (
			ok  bool
			err error
		)
		if row, ok, err = holdAction(ctx, tx, id); err != nil || !ok {
			return err
		}
		d, end := row.details.Lockdown, row.action == ActionLockdownEnd
		of := row.id
		if end {
			of = d.Of
		}
		n, err := countLockdown(ctx, tx, of, row.id)
		if err != nil || n.Applying != 0 || end && n.Lifting != 0 {
			return err
		}
		counted, d.Counted = true, true
		if !end {
			d.Done, d.Failed = int(n.Active), int(n.Failed)
			return setDetails(ctx, tx, row)
		}
		at := m.now()
		d.Done, row.state, row.finishedAt = int(n.Ended), StateDone, &at
		return finishAction(ctx, tx, row, at)
	}); err != nil {
		return fmt.Errorf("count lockdown %d: %w", id, err)
	}
	if counted {
		m.logLockdown(ctx, row)
		m.postAction(ctx, row, m.username(row.moderator))
	}
	return nil
}

// logLockdown logs a step of a lockdown or its end.
func (m *Module) logLockdown(ctx context.Context, row channelAction) {
	d := row.details.Lockdown
	m.log.InfoContext(ctx, "lockdown", slog.Int64("id", row.id), slog.String("action", row.action),
		slog.Uint64("by", uint64(row.moderator)), slog.String("state", row.state), slog.Int("channels", d.Channels),
		slog.Bool("counted", d.Counted), slog.Int("done", d.Done), slog.Int("failed", d.Failed))
}
