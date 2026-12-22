package mod

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/omit"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/logpost"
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
	// check runs before the DM and the action, for a Discord read the action needs (ban: is the
	// user banned already).
	check func(ctx context.Context) (core.Msg, error)
	// do makes the Discord calls with the audit log reason. It returns the action the case
	// records (a softban whose ban couldn't be lifted is a ban), and an error only if the action
	// itself failed.
	do func(ctx context.Context, audit string) (string, error)
}

// PrepareTimeout checks timing t out for o.Duration (1s to duration.MaxTimeout). Run opens a
// timeout case ending then and DMs the member after it.
func (m *Module) PrepareTimeout(_ context.Context, a Actor, t Target, o Options) (Prepared, core.Msg, error) {
	return m.prepareAct(a, t, o, cmdTimeout, targetRules{member: true, hierarchy: true}, func(act *memberAct) core.Msg {
		d, err := duration.Parse(strings.TrimSpace(o.Duration))
		switch {
		case err != nil:
			return msgDurationInvalid()
		case d < time.Second || d > duration.MaxTimeout:
			return msgDurationRange(time.Second, duration.MaxTimeout)
		}
		until := m.now().Add(d)
		act.dm, act.expires = dmAfter, &until
		act.fields = []discord.EmbedField{{Name: m.locales.ForServer().Text(msgDmEnds()), Value: endsText(until)}}
		act.do = func(ctx context.Context, audit string) (string, error) {
			return cmdTimeout, m.timeout(ctx, t.ID, &until, audit)
		}
		return core.Msg{}
	})
}

// PrepareUntimeout checks lifting t's timeout; a member who isn't timed out is refused. It sends
// no DM.
func (m *Module) PrepareUntimeout(_ context.Context, a Actor, t Target, o Options) (Prepared, core.Msg, error) {
	return m.prepareAct(a, t, o, cmdUntimeout, targetRules{member: true, hierarchy: true}, func(act *memberAct) core.Msg {
		if until := t.Member.CommunicationDisabledUntil; until == nil || !until.After(m.now()) {
			return msgNotTimedOut()
		}
		act.do = func(ctx context.Context, audit string) (string, error) {
			return cmdUntimeout, m.timeout(ctx, t.ID, nil, audit)
		}
		return core.Msg{}
	})
}

// PrepareKick checks kicking t. Run DMs the member first.
func (m *Module) PrepareKick(_ context.Context, a Actor, t Target, o Options) (Prepared, core.Msg, error) {
	return m.prepareAct(a, t, o, cmdKick, targetRules{member: true, hierarchy: true}, func(act *memberAct) core.Msg {
		act.dm = dmBefore
		act.do = func(ctx context.Context, audit string) (string, error) {
			if err := m.rest.RemoveMember(m.guild, t.ID, rest.WithReason(audit), rest.WithCtx(ctx)); err != nil {
				return "", fmt.Errorf("kick %d: %w", t.ID, err)
			}
			return cmdKick, nil
		}
		return core.Msg{}
	})
}

// PrepareBan checks banning t, in the server or not, deleting o.DeleteMessages (0 to 7d, default
// 0) of their messages. Run refuses a user already banned, DMs them (one who isn't a member
// shares no server with the bot, so gets none: off) and bans them.
func (m *Module) PrepareBan(_ context.Context, a Actor, t Target, o Options) (Prepared, core.Msg, error) {
	return m.prepareAct(a, t, o, cmdBan, targetRules{hierarchy: true}, func(act *memberAct) core.Msg {
		span, refusal := deleteSpan(o.DeleteMessages, 0, 0)
		if refused(refusal) {
			return refusal
		}
		act.dm, act.dmOn = dmBefore, act.dmOn && t.Member != nil
		act.check = func(ctx context.Context) (core.Msg, error) { return m.banRefusal(ctx, t.ID) }
		act.do = func(ctx context.Context, audit string) (string, error) {
			if err := m.rest.AddBan(m.guild, t.ID, span, rest.WithReason(audit), rest.WithCtx(ctx)); err != nil {
				return "", fmt.Errorf("ban %d: %w", t.ID, err)
			}
			return cmdBan, nil
		}
		return core.Msg{}
	})
}

// PrepareSoftban checks banning t, deleting o.DeleteMessages (1s to 7d, default 1d) of their
// messages, and lifting the ban. Run DMs the member first; a ban whose lift fails stands and its
// case is a ban.
func (m *Module) PrepareSoftban(_ context.Context, a Actor, t Target, o Options) (Prepared, core.Msg, error) {
	return m.prepareAct(a, t, o, cmdSoftban, targetRules{member: true, hierarchy: true}, func(act *memberAct) core.Msg {
		span, refusal := deleteSpan(o.DeleteMessages, time.Second, softbanDeleteSpan)
		if refused(refusal) {
			return refusal
		}
		act.dm = dmBefore
		act.do = func(ctx context.Context, audit string) (string, error) { return m.softban(ctx, t.ID, span, audit) }
		return core.Msg{}
	})
}

// PrepareUnban checks lifting t's ban. It sends no DM; for a user who isn't banned the Outcome is
// Discord's refusal.
func (m *Module) PrepareUnban(_ context.Context, a Actor, t Target, o Options) (Prepared, core.Msg, error) {
	return m.prepareAct(a, t, o, cmdUnban, targetRules{unchecked: true}, func(act *memberAct) core.Msg {
		act.do = func(ctx context.Context, audit string) (string, error) {
			if err := m.rest.DeleteBan(m.guild, t.ID, rest.WithReason(audit), rest.WithCtx(ctx)); err != nil {
				return "", fmt.Errorf("unban %d: %w", t.ID, err)
			}
			return cmdUnban, nil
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
	if utf8.RuneCountInString(reason) > cases.MaxReason {
		return Prepared{}, msgReasonLong(cases.MaxReason), nil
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
	return Prepared{run: func(ctx context.Context) (Outcome, core.Msg, error) { return m.act(ctx, act) }}, core.Msg{}, nil
}

// act carries out a member action: the DM first for kick, ban and softban, the Discord calls, the
// case (with the DM's fate, or pending for a DM still to come), the DM after it for a timeout,
// then the post. An action Discord didn't carry out opens no case.
func (m *Module) act(ctx context.Context, a memberAct) (Outcome, core.Msg, error) {
	if a.check != nil {
		if r, err := a.check(ctx); err != nil || refused(r) {
			return Outcome{}, r, err
		}
	}
	out := Outcome{Asked: a.action, DM: a.initialDM()}
	dm := cases.DMContent{Action: a.action, Server: a.server, Body: discordfmt.Escape(a.reason), Fields: a.fields}
	if a.dm == dmBefore && out.DM == cases.DMPending {
		out.DM = m.cases.SendDM(ctx, a.target.ID, cases.DMModerator, cases.DMEmbed(dm))
	}
	audit := discordfmt.Truncate(m.locales.ForServer().Text(logReason(a.actor.Username, a.reason)), maxAuditReason)
	out.Action, out.Err = a.do(ctx, audit)
	// What follows outlives ctx: once the action stands its case, the timeout's DM and the post.
	ctx, cancel := bookkeeping(ctx)
	defer cancel()
	if out.Err != nil {
		m.log.WarnContext(ctx, "member action failed", slog.String("action", a.action),
			slog.Uint64("user", uint64(a.target.ID)), slog.String("dm", string(out.DM)), slog.Any("err", out.Err))
		return out, core.Msg{}, nil
	}
	out.Done = true

	c, err := m.open(ctx, a.actor, a.target, cases.New{Action: out.Action, Reason: a.reason, ExpiresAt: a.expires, DM: out.DM})
	if err != nil {
		m.log.ErrorContext(ctx, "open case", slog.String("action", out.Action), slog.Uint64("user", uint64(a.target.ID)),
			slog.Any("err", err))
		return out, core.Msg{}, nil
	}
	out.Case = c.Number
	if a.dm == dmAfter && out.DM == cases.DMPending {
		dm.Case = c.Number
		out.DM = m.cases.SendDM(ctx, a.target.ID, cases.DMModerator, cases.DMEmbed(dm))
		if err := m.cases.SetDM(ctx, m.db, c.ID, out.DM); err != nil {
			out.DMUnrecorded = true
			m.log.ErrorContext(ctx, "record DM", slog.Int("case", c.Number), slog.Any("err", err))
		}
	}
	m.cases.Post(ctx, c.ID, logpost.Post{})
	return out, core.Msg{}, nil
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

// timeout sets the member's timeout to end at until, or lifts it for nil.
func (m *Module) timeout(ctx context.Context, target snowflake.ID, until *time.Time, audit string) error {
	if _, err := m.rest.UpdateMember(m.guild, target, discord.MemberUpdate{CommunicationDisabledUntil: omit.New(until)},
		rest.WithReason(audit), rest.WithCtx(ctx)); err != nil {
		return fmt.Errorf("timeout of %d: %w", target, err)
	}
	return nil
}

// softban bans the member, deleting span of their messages, and lifts the ban on its own
// deadline. If the lift fails the ban stands: the case is a ban, and the failure is logged.
func (m *Module) softban(ctx context.Context, target snowflake.ID, span time.Duration, audit string) (string, error) {
	if err := m.rest.AddBan(m.guild, target, span, rest.WithReason(audit), rest.WithCtx(ctx)); err != nil {
		return "", fmt.Errorf("softban %d: ban: %w", target, err)
	}
	// The ban stands, so lifting it outlives ctx, which the ban may have spent.
	ctx, cancel := bookkeeping(ctx)
	defer cancel()
	if err := m.rest.DeleteBan(m.guild, target, rest.WithReason(audit), rest.WithCtx(ctx)); err != nil {
		m.log.ErrorContext(ctx, "softban: lift ban", slog.Uint64("user", uint64(target)), slog.Any("err", err))
		return cmdBan, nil
	}
	return cmdSoftban, nil
}

// banRefusal is "Already banned." for a user with a ban in the server.
func (m *Module) banRefusal(ctx context.Context, target snowflake.ID) (core.Msg, error) {
	_, err := m.rest.GetBan(m.guild, target, rest.WithCtx(ctx))
	var re *rest.Error
	switch {
	case err == nil:
		return msgAlreadyBanned(), nil
	case errors.As(err, &re) && re.Code == rest.JSONErrorCodeUnknownBan:
		return core.Msg{}, nil
	default:
		return core.Msg{}, fmt.Errorf("ban of %d: %w", target, err)
	}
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

// deleteSpan reads how far back to delete messages: def for "", else whole seconds from lo to
// duration.MaxBanDelete (Discord deletes whole seconds).
func deleteSpan(s string, lo, def time.Duration) (time.Duration, core.Msg) {
	if s == "" {
		return def, core.Msg{}
	}
	d, err := duration.Parse(strings.TrimSpace(s))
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
