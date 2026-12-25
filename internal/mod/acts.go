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
	"github.com/disgoorg/omit"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discorderr"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/readback"
)

// The cores of the member actions, those that act on Discord and then open their case.

// Spans and limits of the member actions.
const (
	// softbanDeleteSpan is the history a softban deletes when the moderator gives none.
	softbanDeleteSpan = duration.Day
	// maxAuditReason is the most characters Discord keeps of an audit log reason.
	maxAuditReason = 512
)

// dmTiming is when a member action DMs the member.
type dmTiming int

const (
	dmNever  dmTiming = iota // the action sends none (untimeout, unban)
	dmBefore                 // before the action, which leaves no shared server (kick, ban, softban)
	dmAfter                  // after the case is opened, so the DM carries its number (timeout)
)

// memberAct is one member action whose checks have passed.
type memberAct struct {
	action  string // the case action
	actor   Actor
	target  Target
	reason  string // "" for none
	server  string // the server's name, for the DM
	dm      dmTiming
	dmOn    bool // the moderator left the DM on
	expires *time.Time
	fields  []discord.EmbedField // the DM's fields
	// run carries it out; nil is Module.act. A ban command's (withBan) picks what to do by the ban
	// the user has.
	run func(ctx context.Context, a memberAct) (Outcome, core.Msg, error)
	// record opens the action's case with what else the action changes; nil only opens it.
	record func(ctx context.Context, c cases.New) (cases.Case, error)
	// do makes the Discord calls with the audit log reason; an error only if the action itself
	// failed. Of out it may change what was done instead of action (softban).
	do func(ctx context.Context, audit string, out *Outcome) error
}

// PrepareTimeout checks timing t out for o.Duration (1s to duration.MaxTimeout). Run opens a
// timeout case ending then and DMs the member after it.
func (m *Module) PrepareTimeout(_ context.Context, a Actor, t Target, o Options) (Prepared, core.Msg, error) {
	p, _, refusal, err := m.prepareTimeout(a, t, o, targetRules{member: true, botRank: true, actorRank: true})
	return p, refusal, err
}

// prepareTimeout is PrepareTimeout under rules; until is the end the timeout will set.
func (m *Module) prepareTimeout(a Actor, t Target, o Options, rules targetRules) (p Prepared, until time.Time, refusal core.Msg, err error) {
	p, refusal, err = m.prepareAct(a, t, o, cmdTimeout, rules, func(act *memberAct) core.Msg {
		d, invalid := readDuration(o.Duration)
		switch {
		case invalid != nil:
			return msgDurationInvalid()
		case d < time.Second || d > duration.MaxTimeout:
			return msgDurationRange(time.Second, duration.MaxTimeout)
		}
		until = m.now().Add(d)
		act.dm, act.expires = dmAfter, &until
		act.fields = m.endsField(until)
		act.do = func(ctx context.Context, audit string, _ *Outcome) error {
			return m.timeout(ctx, t.ID, &until, audit)
		}
		return core.Msg{}
	})
	return p, until, refusal, err
}

// PrepareUntimeout checks lifting t's timeout; a member who isn't timed out is refused. It sends
// no DM.
func (m *Module) PrepareUntimeout(_ context.Context, a Actor, t Target, o Options) (Prepared, core.Msg, error) {
	return m.prepareAct(a, t, o, cmdUntimeout, targetRules{member: true, botRank: true, actorRank: true}, func(act *memberAct) core.Msg {
		if until := t.Member.CommunicationDisabledUntil; until == nil || !until.After(m.now()) {
			return msgNotTimedOut()
		}
		act.do = func(ctx context.Context, audit string, _ *Outcome) error {
			return m.timeout(ctx, t.ID, nil, audit)
		}
		return core.Msg{}
	})
}

// PrepareKick checks kicking t. Run DMs the member first.
func (m *Module) PrepareKick(_ context.Context, a Actor, t Target, o Options) (Prepared, core.Msg, error) {
	return m.prepareKick(a, t, o, targetRules{member: true, botRank: true, actorRank: true})
}

// prepareKick is PrepareKick under rules. In an item of the saved commands' queue the call is observed
// under its route.
func (m *Module) prepareKick(a Actor, t Target, o Options, rules targetRules) (Prepared, core.Msg, error) {
	return m.prepareAct(a, t, o, cmdKick, rules, func(act *memberAct) core.Msg {
		act.dm = dmBefore
		act.do = func(ctx context.Context, audit string, _ *Outcome) error {
			err := m.rest.RemoveMember(m.guild, t.ID, rest.WithReason(audit), rest.WithCtx(ctx))
			actionq.Observe(ctx, routeKick, err)
			if err = m.confirm(ctx, cmdKick, t.ID, err, func(ctx context.Context) (bool, error) {
				_, readErr := m.memberNow(ctx, t.ID)
				if discorderr.UnknownMember(readErr) {
					return true, nil
				}
				return false, readErr
			}); err != nil {
				return fmt.Errorf("kick %d: %w", t.ID, err)
			}
			return nil
		}
		return core.Msg{}
	})
}

// PrepareBan checks banning t, in the server or not, deleting o.DeleteMessages (0 to 7d, default
// 0) of their messages. Run refuses a user already banned, DMs them (one who isn't a member
// shares no server with the bot, so gets none: off) and bans them.
func (m *Module) PrepareBan(_ context.Context, a Actor, t Target, o Options) (Prepared, core.Msg, error) {
	return m.prepareAct(a, t, o, cmdBan, targetRules{botRank: true, actorRank: true}, func(act *memberAct) core.Msg {
		span, refusal := deleteSpan(o.DeleteMessages, 0, 0)
		if refused(refusal) {
			return refusal
		}
		act.dm, act.dmOn = dmBefore, act.dmOn && t.Member != nil
		act.run = func(ctx context.Context, a memberAct) (Outcome, core.Msg, error) {
			return m.withBan(ctx, t.ID, func(st standing) (Outcome, core.Msg, error) {
				switch st.state {
				case banOurs:
					return m.makePermanent(ctx, a, st.row)
				case banOther:
					return Outcome{}, msgAlreadyBanned(), nil
				default:
					return m.act(ctx, a)
				}
			})
		}
		act.do = func(ctx context.Context, audit string, _ *Outcome) error {
			if err := m.ban(ctx, cmdBan, t.ID, span, audit); err != nil {
				return fmt.Errorf("ban %d: %w", t.ID, err)
			}
			return nil
		}
		return core.Msg{}
	})
}

// PrepareSoftban checks banning t, deleting o.DeleteMessages (1s to 7d, default 1d) of their
// messages, and lifting the ban. Run refuses a user already banned and DMs the member first; a ban whose lift fails stands and its
// case is a ban (Outcome.LiftErr).
func (m *Module) PrepareSoftban(_ context.Context, a Actor, t Target, o Options) (Prepared, core.Msg, error) {
	return m.prepareAct(a, t, o, cmdSoftban, targetRules{member: true, botRank: true, actorRank: true}, func(act *memberAct) core.Msg {
		span, refusal := deleteSpan(o.DeleteMessages, time.Second, softbanDeleteSpan)
		if refused(refusal) {
			return refusal
		}
		act.dm = dmBefore
		act.run = func(ctx context.Context, a memberAct) (Outcome, core.Msg, error) {
			return m.withBan(ctx, t.ID, func(st standing) (Outcome, core.Msg, error) {
				if st.state != banNone {
					return Outcome{}, msgAlreadyBanned(), nil
				}
				return m.act(ctx, a)
			})
		}
		act.do = func(ctx context.Context, audit string, out *Outcome) error {
			return m.softban(ctx, t.ID, span, audit, out)
		}
		return core.Msg{}
	})
}

// PrepareUnban checks lifting t's ban, a temporary one included. It sends no DM; Run refuses a user
// who isn't banned.
func (m *Module) PrepareUnban(_ context.Context, a Actor, t Target, o Options) (Prepared, core.Msg, error) {
	return m.prepareAct(a, t, o, cmdUnban, targetRules{unchecked: true}, func(act *memberAct) core.Msg {
		act.run = func(ctx context.Context, a memberAct) (Outcome, core.Msg, error) {
			return m.withBan(ctx, t.ID, func(st standing) (Outcome, core.Msg, error) {
				switch st.state {
				case banOurs:
					return m.liftTempban(ctx, a, st.row)
				case banOther:
					return m.act(ctx, a)
				default:
					return Outcome{}, msgNotBanned(), nil
				}
			})
		}
		act.do = func(ctx context.Context, audit string, _ *Outcome) error {
			if err := m.unban(ctx, cmdUnban, t.ID, audit); err != nil {
				return fmt.Errorf("unban %d: %w", t.ID, err)
			}
			return nil
		}
		return core.Msg{}
	})
}

// prepareAct checks a member action: the target, the reason, the action's own options (own, which
// also completes the action) and the bot's permission, in that order.
func (m *Module) prepareAct(a Actor, t Target, o Options, action string, rules targetRules, own func(*memberAct) core.Msg,
) (Prepared, core.Msg, error) {
	if r, err := m.targetRefusal(a, t, rules); err != nil || refused(r) {
		return Prepared{}, r, err
	}
	reason := strings.TrimSpace(o.Reason)
	if r := textRefusal(reason, core.Msg{}, msgReasonLong(cases.MaxReason)); refused(r) { // empty is none
		return Prepared{}, r, nil
	}
	act := memberAct{action: action, actor: a, target: t, reason: reason, dmOn: !o.NoDM}
	if r := own(&act); refused(r) {
		return Prepared{}, r, nil
	}
	if r, err := m.botPermissionRefusal(t, action); err != nil || refused(r) {
		return Prepared{}, r, err
	}
	var err error
	if act.server, err = m.serverName(); err != nil {
		return Prepared{}, core.Msg{}, err
	}
	run := m.act
	if act.run != nil {
		run = act.run
	}
	return Prepared{run: func(ctx context.Context) (Outcome, core.Msg, error) { return run(ctx, act) }}, core.Msg{}, nil
}

// act carries out a member action: the DM first for kick, ban and softban, the Discord calls, the
// case (with the DM's fate, or pending for a DM still to come), the DM after it for a timeout,
// then the post. An action Discord didn't carry out opens no case.
func (m *Module) act(ctx context.Context, a memberAct) (Outcome, core.Msg, error) {
	out := Outcome{Asked: a.action, Action: a.action, DM: a.initialDM()}
	dm := cases.DMContent{Action: a.action, Server: a.server, Body: discordfmt.EscapeText(a.reason), Fields: a.fields}
	if a.dm == dmBefore && out.DM == cases.DMPending {
		out.DM = m.dmFirst(ctx, a.target.ID, dm)
	}
	audit := discordfmt.Truncate(m.locales.ForServer().Text(logReason(a.actor.Username, a.reason)), maxAuditReason)
	if out.Err = a.do(ctx, audit, &out); out.Err != nil {
		m.log.WarnContext(ctx, "member action failed", slog.String("action", a.action), slog.Bool("unanswered", out.Unanswered()),
			slog.Uint64("user", uint64(a.target.ID)), slog.String("dm", string(out.DM)), slog.Any("err", out.Err))
		return out, core.Msg{}, nil
	}
	out.Done = true

	// What follows outlives ctx, which the action may have spent, each step on its own deadline.
	opening, cancel := bookkeeping(ctx)
	defer cancel()
	record := a.record
	if record == nil {
		record = func(ctx context.Context, c cases.New) (cases.Case, error) { return m.open(ctx, a.actor, a.target, c) }
	}
	c, err := record(opening, cases.New{
		Action: out.Action, ModeratorID: a.actor.Member.UserID, Reason: a.reason, Source: a.actor.Via, ExpiresAt: a.expires, DM: out.DM,
	})
	if err != nil {
		m.log.ErrorContext(ctx, "open case", slog.String("action", out.Action), slog.Uint64("user", uint64(a.target.ID)),
			slog.Any("err", err))
		return out, core.Msg{}, nil
	}
	out.Case = c.Number
	if a.dm == dmAfter {
		sending, cancel := bookkeeping(ctx)
		defer cancel()
		m.sendPending(sending, &out, c, a.target, dm)
	}
	m.post(ctx, c)
	return out, core.Msg{}, nil
}

// dmFirstTimeout bounds the DM before an action, so that one that hangs leaves the action its time.
const dmFirstTimeout = 5 * time.Second

// dmFirst sends user the DM before the action it tells of.
func (m *Module) dmFirst(ctx context.Context, user snowflake.ID, dm cases.DMContent) cases.DM {
	ctx, cancel := context.WithTimeout(ctx, dmFirstTimeout)
	defer cancel()
	return m.cases.SendDM(ctx, user, cases.DMModerator, cases.DMEmbed(dm))
}

// initialDM is the case's DM state before any DM is sent: none for an action that sends none,
// off when the moderator (or a ban, for a non-member) turned it off, else pending.
func (a memberAct) initialDM() cases.DM {
	switch {
	case a.dm == dmNever:
		return cases.DMNone
	case a.dmOn:
		return cases.DMPending
	default:
		return cases.DMOff
	}
}

// timeout sets the member's timeout to end at until, or lifts it for nil. In an item of the saved
// commands' queue the call is observed under its route.
func (m *Module) timeout(ctx context.Context, target snowflake.ID, until *time.Time, audit string) error {
	_, err := m.rest.UpdateMember(m.guild, target, discord.MemberUpdate{CommunicationDisabledUntil: omit.New(until)},
		rest.WithReason(audit), rest.WithCtx(ctx))
	actionq.Observe(ctx, routeTimeout, err)
	if err = m.confirm(ctx, cmdTimeout, target, err, func(ctx context.Context) (bool, error) {
		mem, readErr := m.memberNow(ctx, target)
		if readErr != nil {
			return false, readErr
		}
		if until == nil {
			now := mem.CommunicationDisabledUntil
			return now == nil || !now.After(m.now()), nil
		}
		return readback.Timeout(mem, *until), nil
	}); err != nil {
		return fmt.Errorf("timeout of %d: %w", target, err)
	}
	return nil
}

// confirm is err, Discord's answer to action on user, or nil when that wasn't clear (a lost connection, a
// 5xx) and landed, which reads back what action changes, finds it done: it then gets its case like any
// other. It is read once, on a deadline of its own, as action may have spent ctx.
func (m *Module) confirm(ctx context.Context, action string, user snowflake.ID, err error,
	landed func(ctx context.Context) (bool, error),
) error {
	ctx, cancel := bookkeeping(ctx)
	defer cancel()
	done, readErr := readback.Landed(ctx, m.readWait, err, landed)
	attrs := []any{slog.String("action", action), slog.Uint64("user", uint64(user)), slog.Any("err", err)}
	switch {
	case readErr != nil: // it may stand, without a case
		m.log.ErrorContext(ctx, "member action not confirmed", append(attrs, slog.Any("read_err", readErr))...)
		return err
	case !done:
		return err
	}
	m.log.WarnContext(ctx, "member action done, its answer lost", attrs...)
	return nil
}

// memberNow is user as Discord has them.
func (m *Module) memberNow(ctx context.Context, user snowflake.ID) (*discord.Member, error) {
	mem, err := m.rest.GetMember(m.guild, user, rest.WithCtx(ctx))
	if err != nil {
		return nil, fmt.Errorf("member %d: %w", user, err)
	}
	return mem, nil
}

// ban bans target for action, deleting span of their messages. The caller holds their ban lock and found no
// ban, so one that is there with the audit reason is this one.
func (m *Module) ban(ctx context.Context, action string, target snowflake.ID, span time.Duration, audit string) error {
	err := m.rest.AddBan(m.guild, target, span, rest.WithReason(audit), rest.WithCtx(ctx))
	return m.confirm(ctx, action, target, err, func(ctx context.Context) (bool, error) {
		b, err := m.rest.GetBan(m.guild, target, rest.WithCtx(ctx))
		return readback.Ban(b, err, audit)
	})
}

// unban lifts target's ban for action. The caller holds their ban lock and found the ban, so when it is gone
// this lifted it.
func (m *Module) unban(ctx context.Context, action string, target snowflake.ID, audit string) error {
	err := m.rest.DeleteBan(m.guild, target, rest.WithReason(audit), rest.WithCtx(ctx))
	return m.confirm(ctx, action, target, err, func(ctx context.Context) (bool, error) {
		_, err := m.rest.GetBan(m.guild, target, rest.WithCtx(ctx))
		return readback.Unbanned(err)
	})
}

// softban bans the member, deleting span of their messages, and lifts the ban on its own
// deadline. If the lift fails, or Discord gives it no clear answer, what is certain is the ban: the
// action done is a ban, out.LiftErr why, and the failure is logged.
func (m *Module) softban(ctx context.Context, target snowflake.ID, span time.Duration, audit string, out *Outcome) error {
	if err := m.ban(ctx, cmdSoftban, target, span, audit); err != nil {
		return fmt.Errorf("softban %d: ban: %w", target, err)
	}
	// The ban stands, so lifting it outlives ctx, which the ban may have spent.
	ctx, cancel := bookkeeping(ctx)
	defer cancel()
	if err := m.unban(ctx, cmdSoftban, target, audit); err != nil {
		m.log.ErrorContext(ctx, "softban: lift ban", slog.Uint64("user", uint64(target)), slog.Any("err", err))
		out.Action, out.LiftErr = cmdBan, err
	}
	return nil
}

// causeOf reads why Discord refused an action, for the answer.
func causeOf(err error) failCause {
	var re *rest.Error
	if !errors.As(err, &re) {
		return causeOther
	}
	switch re.Code {
	case rest.JSONErrorCodeLackPermissionsToPerformAction:
		return causePermissions
	case rest.JSONErrorCodeUnknownMember:
		return causeNotMember
	case rest.JSONErrorCodeUnknownBan:
		return causeNotBanned
	case rest.JSONErrorCodeUnknownUser:
		return causeUnknownUser
	default:
		return causeOther
	}
}

// readDuration reads a duration as typed, at most as long as a command's option takes.
func readDuration(s string) (time.Duration, error) {
	if s = strings.TrimSpace(s); len(s) > maxDurationText {
		return 0, fmt.Errorf("duration of %d bytes", len(s))
	}
	return duration.Parse(s) //nolint:wrapcheck // names the text
}

// deleteSpan reads how far back to delete messages: def for "", else whole seconds from lo to
// duration.MaxBanDelete (Discord deletes whole seconds).
func deleteSpan(s string, lo, def time.Duration) (time.Duration, core.Msg) {
	if s == "" {
		return def, core.Msg{}
	}
	d, err := readDuration(s)
	switch {
	case err != nil:
		return 0, msgDeleteInvalid()
	case d < lo || d > duration.MaxBanDelete:
		return 0, msgDeleteRange(lo, duration.MaxBanDelete)
	case d%time.Second != 0:
		return 0, msgDeleteSeconds()
	}
	return d, core.Msg{}
}
