package mod

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discorderr"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/logpost"
)

// Temporary bans (ADR 0025 §2) and what every ban command does first. A temporary ban is a row of
// scheduled_actions, written before the ban, and the ban's own reason, which starts with a marker
// naming the row. What becomes of a row is decided by reading the ban, never by remembering what
// was done: settle, for the commands and for the loop that ends the bans (expiry.go) alike.

// banMarker starts the reason of a temporary ban, before its row's ID. It is never translated: a
// ban is told by it.
const banMarker = "Tempban"

// firstLook is how long after a temporary ban's row is written the loop looks at its ban, if
// nothing recorded it by then; long enough for a ban Discord is still working on to be there.
const firstLook = time.Minute

// banState is a ban as Discord has it.
type banState int

const (
	banNone  banState = iota // not banned
	banOurs                  // the pending row's temporary ban
	banOther                 // any other ban
)

// standing is a user's ban with their pending row settled.
type standing struct {
	state banState
	row   unban // the pending row, its case open; set exactly when state is banOurs
}

// errBanUnread is a ban read back after it was placed, without an answer or not there yet: it may
// stand.
var (
	errBanUnread = errors.New("ban not read back")
	// errBanUnsure is no ban where one may still be on its way (unbanPayload.Certain).
	errBanUnsure = errors.New("ban may still be placed")
)

// readBan reads user's ban; marker is their pending row's, "" without one. Any failure is
// errDiscordUnavailable.
func (m *Module) readBan(ctx context.Context, user snowflake.ID, marker string) (banState, error) {
	b, err := m.rest.GetBan(m.guild, user, rest.WithCtx(ctx))
	switch {
	case err == nil:
		if marker != "" && b.Reason != nil && (*b.Reason == marker || strings.HasPrefix(*b.Reason, marker+" ")) {
			return banOurs, nil
		}
		return banOther, nil
	case discorderr.Classify(err).Code == rest.JSONErrorCodeUnknownBan:
		return banNone, nil
	default:
		return banNone, fmt.Errorf("ban of %d: %w: %w", user, errDiscordUnavailable, err)
	}
}

// withBan runs a ban command's action on user under their ban lock, with their ban read and their
// pending row settled. If either fails, or the lock isn't free before ctx ends, fn doesn't run.
func (m *Module) withBan(ctx context.Context, user snowflake.ID, fn func(standing) (Outcome, core.Msg, error),
) (Outcome, core.Msg, error) {
	unlock, err := m.locks.lock(ctx, user)
	if err != nil {
		return Outcome{}, core.Msg{}, fmt.Errorf("%w: %w", errDiscordUnavailable, err)
	}
	defer unlock()
	row, pending, err := pendingUnban(ctx, m.db, m.guild, user)
	if err != nil {
		return Outcome{}, core.Msg{}, err
	}
	state, err := m.readBan(ctx, user, row.Marker)
	if err != nil {
		return Outcome{}, core.Msg{}, err
	}
	st := standing{state: state}
	if pending {
		st, err = m.settle(ctx, row, state)
		if errors.Is(err, errBanUnsure) {
			return Outcome{}, msgStillChecking(), nil
		}
		if err != nil {
			return Outcome{}, core.Msg{}, err
		}
	}
	return fn(st)
}

// settle brings row, pending, in line with state, its user's ban as just read (ADR 0025 §3's
// table), short of lifting a ban whose end has come. The caller holds the user's ban lock.
//
//   - Ours: its case is opened if it has none. Unless the bot itself banned the user since,
//     anti-spam say: then the ban is permanent.
//   - Another ban: ours is gone and this one permanent.
//   - No ban: the bot lifted it, if it had started to; else someone did. One never seen may still
//     come: errBanUnsure until the row is certain, or the ban would stay without a row to end it.
func (m *Module) settle(ctx context.Context, row unban, state banState) (standing, error) {
	switch state {
	case banOurs:
		_, newer, err := m.cases.BanSince(ctx, m.db, m.guild, row.target, row.created)
		if err != nil {
			return standing{}, fmt.Errorf("later ban of %d: %w", row.target, err)
		}
		if newer {
			return standing{state: banOther}, m.nowPermanent(ctx, row)
		}
		if row.caseID == 0 {
			var c cases.Case
			if row, c, err = m.openTempban(ctx, row, row.DM); err != nil {
				return standing{}, err
			}
			m.post(ctx, c)
		}
		return standing{state: banOurs, row: row}, nil
	case banOther:
		if row.caseID == 0 { // it never was a temporary ban: another came first
			return standing{state: banOther}, m.cancelUnban(ctx, row, cases.EndPermanent)
		}
		return standing{state: banOther}, m.nowPermanent(ctx, row)
	default:
		if row.started {
			return standing{state: banNone}, m.finishUnban(ctx, row)
		}
		if row.caseID == 0 && m.now().Before(row.Certain) {
			return standing{}, errBanUnsure
		}
		return standing{state: banNone}, m.cancelUnban(ctx, row, cases.EndLifted)
	}
}

// openTempban opens row's case, about a ban that stands, and gives it to the row.
func (m *Module) openTempban(ctx context.Context, row unban, dm cases.DM) (unban, cases.Case, error) {
	var c cases.Case
	err := db.InTx(ctx, m.db, func(tx pgx.Tx) (err error) {
		if c, err = m.cases.Create(ctx, tx, cases.New{
			GuildID: m.guild, Action: cmdTempban, TargetID: row.target, ModeratorID: row.Moderator, Reason: row.Reason,
			Source: row.Source, ExpiresAt: &row.runAt, DM: dm,
		}); err != nil {
			return fmt.Errorf("open case: %w", err)
		}
		row, err = setUnbanCase(ctx, tx, row, c.ID)
		return err
	})
	if err != nil {
		return unban{}, cases.Case{}, fmt.Errorf("temporary ban of %d: %w", row.target, err)
	}
	return row, c, nil
}

// cancelUnban ends row without the bot lifting its ban, its case closed as how.
func (m *Module) cancelUnban(ctx context.Context, row unban, how string) error {
	return m.closeUnban(ctx, row, unbanCancelled, how, nil)
}

// nowPermanent ends row, whose temporary ban another ban replaced, and says so in the mod log.
func (m *Module) nowPermanent(ctx context.Context, row unban) error {
	number, err := m.caseNumber(ctx, row)
	if err != nil {
		return err
	}
	if err := m.cancelUnban(ctx, row, cases.EndPermanent); err != nil {
		return err
	}
	known, n := caseText(number)
	m.postLine(ctx, msgLogPermanent(discordfmt.UserLine(row.target, ""), known, n))
	return nil
}

// finishUnban ends row, whose ban the bot lifted at its end, with an unban case of the bot's.
func (m *Module) finishUnban(ctx context.Context, row unban) error {
	number, err := m.caseNumber(ctx, row)
	if err != nil {
		return err
	}
	return m.closeUnban(ctx, row, unbanDone, cases.EndOver, &cases.New{
		Action: cmdUnban, ModeratorID: m.self.ID(), Reason: m.endedReason(number), Source: cases.SourceExpiry,
	})
}

// closeUnban is one transaction: row ends as state, next (nil for none) is opened, and row's case is
// closed as how, by next. The posts follow it.
func (m *Module) closeUnban(ctx context.Context, row unban, state, how string, next *cases.New) error {
	c, err := m.replaceUnban(ctx, row, how, next, func(tx pgx.Tx, _ cases.Case) error {
		return endUnban(ctx, tx, row, state, m.now())
	})
	if err != nil {
		return err
	}
	if next != nil {
		m.post(ctx, c)
	}
	return nil
}

// replaceUnban is one transaction about row: next (nil for none) is opened, change made with it, and
// row's case, if it has one, closed as how, by next. A case closed already stays as it is, which
// never keeps a row from ending. The closed case's post follows the commit; next's is the caller's.
func (m *Module) replaceUnban(ctx context.Context, row unban, how string, next *cases.New,
	change func(tx pgx.Tx, next cases.Case) error,
) (cases.Case, error) {
	var opened, closed cases.Case
	var isClosed bool
	err := db.InTx(ctx, m.db, func(tx pgx.Tx) (err error) {
		if next != nil {
			next.GuildID, next.TargetID = m.guild, row.target
			if opened, err = m.cases.Create(ctx, tx, *next); err != nil {
				return fmt.Errorf("open %s case: %w", next.Action, err)
			}
		}
		err = change(tx, opened)
		if err != nil {
			return err
		}
		if row.caseID == 0 {
			return nil
		}
		if closed, isClosed, err = m.cases.Close(ctx, tx, row.caseID, cases.End{How: how, Case: opened.Number}); err != nil {
			return fmt.Errorf("close case: %w", err)
		}
		return nil
	})
	if err != nil {
		return cases.Case{}, fmt.Errorf("temporary ban of %d: %w", row.target, err)
	}
	if isClosed {
		m.refresh(ctx, closed)
	}
	return opened, nil
}

// caseNumber is the number of row's case; 0 without one.
func (m *Module) caseNumber(ctx context.Context, row unban) (int, error) {
	if row.caseID == 0 {
		return 0, nil
	}
	c, ok, err := m.cases.ByID(ctx, m.db, row.caseID)
	if err != nil {
		return 0, fmt.Errorf("case of scheduled unban %d: %w", row.id, err)
	}
	if !ok {
		return 0, fmt.Errorf("case of scheduled unban %d: not found", row.id)
	}
	return c.Number, nil
}

// refresh brings c's post up to date on a deadline of its own, as post.
func (m *Module) refresh(ctx context.Context, c cases.Case) {
	ctx, cancel := bookkeeping(ctx)
	defer cancel()
	m.cases.RefreshPost(ctx, c)
}

// postLine posts one line to the mod log, if there is one, in the server's language.
func (m *Module) postLine(ctx context.Context, line core.Msg) {
	ch := m.shared.Current().Logs.Mod
	if ch == 0 {
		return
	}
	m.posts.Enqueue(context.WithoutCancel(ctx), ch, logpost.Post{Content: m.locales.ForServer().Text(line)})
}

// PrepareTempban checks banning t for o.Duration (duration.MinTempban to duration.MaxTempban), with
// PrepareBan's other checks and options. Run bans them, a tempban case ending then; for a user
// temporarily banned already it only moves the end, and any other ban is refused.
func (m *Module) PrepareTempban(_ context.Context, a Actor, t Target, o Options) (Prepared, core.Msg, error) {
	return m.prepareAct(a, t, o, cmdTempban, targetRules{hierarchy: true}, func(act *memberAct) core.Msg {
		d, err := duration.Parse(strings.TrimSpace(o.Duration))
		switch {
		case err != nil:
			return msgDurationInvalid()
		case d < duration.MinTempban || d > duration.MaxTempban:
			return msgDurationRange(duration.MinTempban, duration.MaxTempban)
		}
		span, refusal := deleteSpan(o.DeleteMessages, 0, 0)
		if refused(refusal) {
			return refusal
		}
		act.dm, act.dmOn = dmBefore, act.dmOn && t.Member != nil
		act.run = func(ctx context.Context, a memberAct) (Outcome, core.Msg, error) {
			return m.withBan(ctx, t.ID, func(st standing) (Outcome, core.Msg, error) {
				switch st.state {
				case banOurs:
					return m.moveEnd(ctx, a, st.row, d)
				case banOther:
					return Outcome{}, msgAlreadyBanned(), nil
				default:
					return m.tempban(ctx, a, d, span)
				}
			})
		}
		return core.Msg{}
	})
}

// tempban bans a.target, who isn't banned, for d, deleting span of their messages: the row, the DM,
// the ban, the ban read back, since another may have come first, and the case. Wherever it stops,
// the row is there for the loop to settle.
func (m *Module) tempban(ctx context.Context, a memberAct, d, span time.Duration) (Outcome, core.Msg, error) {
	out := Outcome{Asked: a.action, Action: a.action, DM: a.initialDM()}
	now := m.now()
	row, err := insertUnban(ctx, m.db, m.guild, a.target.ID, unbanPayload{
		Reason: a.reason, Moderator: a.actor.Member.UserID, Source: a.actor.Via, DM: out.DM,
	}, now.Add(d), now.Add(firstLook))
	if err != nil {
		return Outcome{}, core.Msg{}, err
	}
	m.signal()
	if out.DM == cases.DMPending {
		out.DM = m.cases.SendDM(ctx, a.target.ID, cases.DMModerator, cases.DMEmbed(cases.DMContent{
			Action: a.action, Server: a.server, Body: discordfmt.Escape(a.reason), Fields: m.endsField(row.runAt),
		}))
	}
	audit := discordfmt.Truncate(row.Marker+" · "+m.locales.ForServer().Text(logReason(a.actor.Username, a.reason)), maxAuditReason)
	err = m.rest.AddBan(m.guild, a.target.ID, span, rest.WithReason(audit), rest.WithCtx(ctx))

	// What follows outlives ctx, which the ban may have spent.
	reading, cancel := bookkeeping(ctx)
	defer cancel()
	if err != nil {
		out.Err = fmt.Errorf("ban %d: %w", a.target.ID, err)
		if out.Unanswered() {
			return m.leaveTempban(reading, row, out), core.Msg{}, nil
		}
		m.dropTempban(reading, row)
		m.log.WarnContext(ctx, "member action failed", slog.String("action", a.action), slog.Bool("unanswered", false),
			slog.Uint64("user", uint64(a.target.ID)), slog.String("dm", string(out.DM)), slog.Any("err", out.Err))
		return out, core.Msg{}, nil
	}
	state, err := m.readBan(reading, a.target.ID, row.Marker)
	if err != nil {
		out.Err = fmt.Errorf("%w: %w", errBanUnread, err)
		return m.leaveTempban(reading, row, out), core.Msg{}, nil
	}
	recording, cancel := bookkeeping(ctx)
	defer cancel()
	switch state {
	case banOther:
		m.dropTempban(recording, row)
		if out.DM == cases.DMSent {
			return Outcome{}, msgAlreadyBannedDm(), nil
		}
		return Outcome{}, msgAlreadyBanned(), nil
	case banNone: // lifted at once, or not to be read yet
		out.Err = errBanUnread
		return m.leaveTempban(recording, row, out), core.Msg{}, nil
	case banOurs:
	}
	out.Done = true
	_, c, err := m.openTempban(recording, row, out.DM)
	if err != nil {
		m.log.ErrorContext(ctx, "open case", slog.String("action", a.action), slog.Uint64("user", uint64(a.target.ID)), slog.Any("err", err))
		m.keepDM(ctx, row, out.DM)
		return out, core.Msg{}, nil
	}
	m.signal()
	out.Case = c.Number
	m.post(ctx, c)
	return out, core.Msg{}, nil
}

// leaveTempban leaves a ban Discord gave no clear answer about to the loop's look.
func (m *Module) leaveTempban(ctx context.Context, row unban, out Outcome) Outcome {
	m.log.WarnContext(ctx, "temporary ban not confirmed", slog.Uint64("user", uint64(row.target)), slog.Int64("unban", row.id),
		slog.Any("err", out.Err))
	m.keepDM(ctx, row, out.DM)
	sent := "no"
	if out.DM == cases.DMSent {
		sent = "yes"
	}
	out.Msg = msgChecking(sent)
	return out
}

// keepDM records the DM's fate on row, whose case a look will open. Without it that case says the
// DM is pending.
func (m *Module) keepDM(ctx context.Context, row unban, dm cases.DM) {
	ctx, cancel := bookkeeping(ctx)
	defer cancel()
	if err := setUnbanDM(ctx, m.db, row, dm); err != nil {
		m.log.ErrorContext(ctx, "record DM", slog.Int64("unban", row.id), slog.Any("err", err))
	}
}

// dropTempban ends the row of a ban that isn't there; if that fails, a look does.
func (m *Module) dropTempban(ctx context.Context, row unban) {
	if err := m.cancelUnban(ctx, row, cases.EndLifted); err != nil {
		m.log.ErrorContext(ctx, "cancel scheduled unban", slog.Int64("unban", row.id), slog.Any("err", err))
	}
}

// moveEnd has row's temporary ban end in d from now, in a new tempban case.
func (m *Module) moveEnd(ctx context.Context, a memberAct, row unban, d time.Duration) (Outcome, core.Msg, error) {
	end := m.now().Add(d)
	c, err := m.replaceUnban(ctx, row, cases.EndChanged, a.newCase(cmdTempban, &end), func(tx pgx.Tx, c cases.Case) error {
		return moveUnban(ctx, tx, row, end, c.ID)
	})
	if err != nil {
		return Outcome{}, core.Msg{}, err
	}
	m.post(ctx, c)
	m.signal()
	return Outcome{Asked: a.action, Action: cmdTempban, Case: c.Number, Done: true, Change: ChangeEnd}, core.Msg{}, nil
}

// makePermanent makes row's temporary ban a ban: Discord has it already.
func (m *Module) makePermanent(ctx context.Context, a memberAct, row unban) (Outcome, core.Msg, error) {
	c, err := m.replaceUnban(ctx, row, cases.EndPermanent, a.newCase(cmdBan, nil), func(tx pgx.Tx, _ cases.Case) error {
		return endUnban(ctx, tx, row, unbanCancelled, m.now())
	})
	if err != nil {
		return Outcome{}, core.Msg{}, err
	}
	m.post(ctx, c)
	return Outcome{Asked: a.action, Action: cmdBan, Case: c.Number, Done: true, Change: ChangePermanent}, core.Msg{}, nil
}

// liftTempban lifts row's temporary ban by hand, before its end. If the ban is lifted but not
// recorded, or it isn't clear that it is, the loop looks at once.
func (m *Module) liftTempban(ctx context.Context, a memberAct, row unban) (Outcome, core.Msg, error) {
	a.record = func(ctx context.Context, c cases.New) (cases.Case, error) {
		return m.replaceUnban(ctx, row, cases.EndLifted, &c, func(tx pgx.Tx, _ cases.Case) error {
			return endUnban(ctx, tx, row, unbanCancelled, m.now())
		})
	}
	out, refusal, err := m.act(ctx, a)
	if out.Case == 0 {
		waking, cancel := bookkeeping(ctx)
		defer cancel()
		m.wake(waking, row.target)
	}
	return out, refusal, err
}

// newCase is a case about a's target, opened by its moderator, without a DM.
func (a memberAct) newCase(action string, expires *time.Time) *cases.New {
	return &cases.New{
		Action: action, ModeratorID: a.actor.Member.UserID, Reason: a.reason, Source: a.actor.Via, ExpiresAt: expires,
	}
}

// endsField is a DM's Ends field.
func (m *Module) endsField(at time.Time) []discord.EmbedField {
	return []discord.EmbedField{{Name: m.locales.ForServer().Text(msgDmEnds()), Value: endsText(at)}}
}
