package mod

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discorderr"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/logpost"
)

// The cores (ADR 0025 §1, ADR 0013 §11): every action is a Prepare, holding every check, and its
// Run, carrying it out. The commands and the dashboard's routes call the same two and differ only
// in how they learn the Actor and the Target and how they show the Outcome. The action's
// capability is checked before either runs, by the host's gate and the route's Need, both through
// the access service on the same declaration (Capabilities).

// Actor is who acts, as the surface knows them at that moment: the interaction's member, or for an
// action of the dashboard about a person the member Discord has then (actingMember). For its other
// actions it is the session's member, refreshed within 30 s (ADR 0018 §8).
type Actor struct {
	Username string      // for Discord's audit log, "By <username>: …"
	Member   core.Member // who, and the roles the hierarchy compares
	Via      string      // the source their cases carry: cases.SourceBot or cases.SourceDashboard
}

// Target is who is acted on, as the surface read them: the interaction's resolved user, or
// Discord's answer (lookupTarget). Never the member cache, which a gateway gap leaves stale.
type Target struct {
	ID     snowflake.ID
	Bot    bool            // a bot or system user
	Member *discord.Member // nil: not in the server
}

// Options are what a moderator gives an action; each Prepare reads those its action has.
type Options struct {
	Reason string // the reason, or a note's text
	NoDM   bool   // don't DM the member
	// Duration is a timeout's or temporary ban's length, as written ("1h30m").
	Duration string
	// DeleteMessages is how far back a ban deletes messages, as written; "" for the action's
	// default.
	DeleteMessages string
}

// trimmed is o without the space around its texts, which no Prepare counts.
func (o Options) trimmed() Options {
	o.Reason, o.Duration, o.DeleteMessages = strings.TrimSpace(o.Reason), strings.TrimSpace(o.Duration), strings.TrimSpace(o.DeleteMessages)
	return o
}

// Prepared is an action whose checks passed; Run carries it out.
type Prepared struct {
	run func(ctx context.Context) (Outcome, core.Msg, error)
	// after is what follows a run that did the action and that an answer needn't wait for; nil for nothing.
	after func(ctx context.Context)
}

// Outcome is what Run did.
type Outcome struct {
	Asked  string // the action asked for: a case action, or ActionReason
	Action string // the action done and recorded; a softban whose ban couldn't be lifted is a ban
	Case   int    // the case opened or edited; 0 if it couldn't be recorded
	DM     cases.DM
	// DMUnrecorded: the case says the DM is pending, since its fate couldn't be stored.
	DMUnrecorded bool
	// Done: the action happened. When it didn't, Err is why Discord's call failed; unless that is
	// Unanswered, nothing was done.
	Done bool
	Err  error
	// LiftErr is why a softban's ban couldn't be lifted; nil when it was. The action is a ban then,
	// though one without a clear answer (discorderr) may be lifted all the same.
	LiftErr error
	// Change is what a ban command did to a temporary ban already there, one of the Change
	// constants; "" for an action of its own.
	Change string
	// Msg is what Answer says, for an action with an answer of its own; zero for the general one.
	Msg core.Msg
	// Audit is the audit trail's line, for an action with one of its own; zero for the general one.
	Audit core.Msg
	// Row is a channel action's row as the action left it; the zero row for any other action.
	Row channelAction
}

// Unanswered reports whether Discord gave no clear answer to the action (a timeout, a lost
// connection, a server error): it may have happened.
func (o Outcome) Unanswered() bool {
	switch {
	case o.Done:
		return false
	case errors.Is(o.Err, errBanUnread): // whatever the read's error says, the ban was placed
		return true
	default:
		return !discorderr.Classify(o.Err).Definite()
	}
}

// errDiscordUnavailable is a read of Discord an action needs before it does anything, failed: the
// action wasn't tried.
var errDiscordUnavailable = errors.New("discord unavailable")

// Run carries the action out. A refusal is a check only Run can make (Discord says the user is
// banned already, the case doesn't exist): nothing was done then, nor on an error
// (errDiscordUnavailable: Discord couldn't tell what Run had to know first). An action
// Discord didn't carry out is no error but an Outcome not Done. Once an action happened, its
// bookkeeping no longer depends on ctx.
func (p Prepared) Run(ctx context.Context) (Outcome, core.Msg, error) {
	out, refusal, err := p.run(ctx)
	if err == nil && !refused(refusal) {
		p.follow(ctx)
	}
	return out, refusal, err
}

// follow does what follows a run that did the action.
func (p Prepared) follow(ctx context.Context) {
	if p.after != nil {
		p.after(ctx)
	}
}

// prepareFunc is every Prepare about a person: PrepareNote, PrepareWarn and the member actions'.
// The checks read the interaction or Discord's answer and the caches, so a command can still
// refuse within Discord's 3 s; ctx bounds any read a Prepare needs.
type prepareFunc func(ctx context.Context, a Actor, t Target, o Options) (Prepared, core.Msg, error)

// refused reports whether m is a refusal: the zero Msg is none.
func refused(m core.Msg) bool { return m.ID != "" }

// PrepareReason checks a new reason for case number. Run sets it, recording who and when, and
// queues the edit of the case's post; a case that doesn't exist is Run's refusal. A case whose
// post is gone still gets the reason (cases.Service.RefreshPost). base is the reason the edit was
// made on, nil for none: Run answers cases.ErrReasonChanged when it is another now.
func (m *Module) PrepareReason(_ context.Context, a Actor, number int, reason string, base *string) (Prepared, core.Msg, error) {
	reason = strings.TrimSpace(reason)
	if r := textRefusal(reason, msgReasonEmpty(), msgReasonLong(cases.MaxReason)); refused(r) {
		return Prepared{}, r, nil
	}
	return Prepared{run: func(ctx context.Context) (Outcome, core.Msg, error) {
		c, found, err := m.cases.UpdateReason(ctx, m.db, m.guild, number, cases.ReasonEdit{
			Reason: reason, Base: base, By: a.Member.UserID, At: m.now(),
		})
		if err != nil {
			return Outcome{}, core.Msg{}, fmt.Errorf("reason of case %d: %w", number, err)
		}
		if !found {
			return Outcome{}, caseNotFound(number), nil
		}
		m.cases.RefreshPost(ctx, c)
		return Outcome{Asked: ActionReason, Action: ActionReason, Case: c.Number, Done: true}, core.Msg{}, nil
	}}, core.Msg{}, nil
}

// PrepareNote checks a note (o.Reason) about t: anyone, in the server or not. Run opens the case
// and posts it; nothing is sent to t.
func (m *Module) PrepareNote(_ context.Context, a Actor, t Target, o Options) (Prepared, core.Msg, error) {
	text := strings.TrimSpace(o.Reason)
	if r := textRefusal(text, msgNoteEmpty(), msgNoteLong(cases.MaxReason)); refused(r) {
		return Prepared{}, r, nil
	}
	var c cases.Case
	return Prepared{
		run: func(ctx context.Context) (_ Outcome, _ core.Msg, err error) {
			if c, err = m.open(ctx, a, t, cases.New{Action: ActionNote, Reason: text}); err != nil {
				return Outcome{}, core.Msg{}, err
			}
			return Outcome{Asked: ActionNote, Action: ActionNote, Case: c.Number, Done: true}, core.Msg{}, nil
		},
		after: func(ctx context.Context) { m.post(ctx, c) },
	}, core.Msg{}, nil
}

// PrepareWarn checks a warning of t, a member: not the moderator, a bot, the owner or in
// mod.protected; the hierarchy doesn't count, since nothing is done to them on Discord. Run opens
// the case with its DM pending, sends the DM (the server, the reason, the case's number) unless
// o.NoDM, records what became of it and then posts the case, so the post shows it.
func (m *Module) PrepareWarn(_ context.Context, a Actor, t Target, o Options) (Prepared, core.Msg, error) {
	return m.prepareWarn(a, t, o, targetRules{member: true})
}

// prepareWarn is PrepareWarn under rules.
func (m *Module) prepareWarn(a Actor, t Target, o Options, rules targetRules) (Prepared, core.Msg, error) {
	if r, err := m.targetRefusal(a, t, rules); err != nil || refused(r) {
		return Prepared{}, r, err
	}
	reason := strings.TrimSpace(o.Reason)
	if r := textRefusal(reason, msgReasonEmpty(), msgReasonLong(cases.MaxReason)); refused(r) {
		return Prepared{}, r, nil
	}
	server, err := m.serverName()
	if err != nil {
		return Prepared{}, core.Msg{}, err
	}
	dm := cases.DMPending // a stop mid-send shows as such
	if o.NoDM {
		dm = cases.DMOff
	}
	return Prepared{run: func(ctx context.Context) (Outcome, core.Msg, error) {
		c, err := m.open(ctx, a, t, cases.New{Action: ActionWarn, Reason: reason, DM: dm})
		if err != nil {
			return Outcome{}, core.Msg{}, err
		}
		out := Outcome{Asked: ActionWarn, Action: ActionWarn, Case: c.Number, DM: dm, Done: true}
		m.sendPending(ctx, &out, c, t, cases.DMContent{Action: ActionWarn, Server: server, Body: discordfmt.EscapeText(reason)})
		m.post(ctx, c)
		return out, core.Msg{}, nil
	}}, core.Msg{}, nil
}

// sendPending sends t the DM of c, opened with it pending (out.DM; any other sends none), on ctx,
// and records what became of it on a deadline of its own, which a slow DM doesn't shorten.
func (m *Module) sendPending(ctx context.Context, out *Outcome, c cases.Case, t Target, dm cases.DMContent) {
	if out.DM != cases.DMPending {
		return
	}
	dm.Case = c.Number
	out.DM = m.cases.SendDM(ctx, t.ID, cases.DMModerator, cases.DMEmbed(dm))
	ctx, cancel := bookkeeping(ctx)
	defer cancel()
	if err := m.cases.SetDM(ctx, m.db, c.ID, out.DM); err != nil {
		out.DMUnrecorded = true
		m.log.ErrorContext(ctx, "record DM", slog.Int("case", c.Number), slog.Any("err", err))
	}
}

// post posts c on a deadline of its own: the case stands, whatever its action or DM spent.
func (m *Module) post(ctx context.Context, c cases.Case) {
	ctx, cancel := bookkeeping(ctx)
	defer cancel()
	m.cases.Post(ctx, c.ID, logpost.Post{})
}

// open opens c about t, opened by a.
func (m *Module) open(ctx context.Context, a Actor, t Target, c cases.New) (cases.Case, error) {
	c.GuildID, c.TargetID, c.ModeratorID, c.Source = m.guild, t.ID, a.Member.UserID, a.Via
	out, err := m.cases.Create(ctx, m.db, c)
	if err != nil {
		return cases.Case{}, fmt.Errorf("open %s case about %d: %w", c.Action, t.ID, err)
	}
	return out, nil
}

// serverName is the server's name, for the DMs.
func (m *Module) serverName() (string, error) {
	g, ok := m.caches.Guild(m.guild)
	if !ok {
		return "", fmt.Errorf("guild %d not cached", m.guild)
	}
	return g.Name, nil
}

// bookkeepingTimeout bounds each step that follows an action that happened (its case, a timeout's
// DM, the DM's fate, the post, the answer), apart from the caller's own deadline.
const bookkeepingTimeout = 5 * time.Second

// bookkeeping is ctx for what follows an action: without its cancellation and deadline, which a
// rate-limited call may have spent, on a deadline of its own.
func bookkeeping(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), bookkeepingTimeout)
}
