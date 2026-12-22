package mod

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discorderr"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The Moderation section's actions (ADR 0025 §10): each route runs the core its command runs, on
// the session's member and, for one about a person, the target Discord names at that moment.

// caseActions are what v may do from a case.
func caseActions(v webapi.Viewer) []string {
	out := []string{}
	if v.Can(CapCasesEdit) {
		out = append(out, ActionReason)
	}
	if v.Can(CapWarn) {
		out = append(out, ActionWarn, ActionNote)
	}
	return out
}

// editReason answers PATCH /cases/{n}/reason: the case with its new reason.
func (m *Module) editReason(r *http.Request, req EditReason) (Case, error) {
	// Read first: 404 for a number without a case. Cases are never deleted, so it stays there.
	c, err := m.getCase(r)
	if err != nil {
		return Case{}, err
	}
	a, err := viewerActor(r)
	if err != nil {
		return Case{}, err
	}
	prep, refusal, err := m.PrepareReason(r.Context(), a, c.Number, req.Reason)
	if _, err = m.carryOut(r, "", prep, refusal, err); err != nil {
		return Case{}, err
	}
	return m.caseView(r, c.Number)
}

// warnMember answers POST /members/{user}/warn.
func (m *Module) warnMember(r *http.Request, req Warn) (ActionResult, error) {
	return m.actOn(r, m.PrepareWarn, Options{Reason: req.Reason, NoDM: req.DM != nil && !*req.DM})
}

// noteMember answers POST /members/{user}/note.
func (m *Module) noteMember(r *http.Request, req Note) (ActionResult, error) {
	return m.actOn(r, m.PrepareNote, Options{Reason: req.Text})
}

// actOn runs an action about the person {user}: a member action's route is this with its Prepare
// and the options it read from the body.
func (m *Module) actOn(r *http.Request, prepare prepareFunc, o Options) (ActionResult, error) {
	a, err := viewerActor(r)
	if err != nil {
		return ActionResult{}, err
	}
	t, err := m.lookupTarget(r)
	if err != nil {
		return ActionResult{}, err
	}
	prep, refusal, err := prepare(r.Context(), a, t, o)
	out, err := m.carryOut(r, t.ID.String(), prep, refusal, err)
	if err != nil {
		return ActionResult{}, err
	}
	return actionResult(out), nil
}

// actionResult is an action that was done, on the wire.
func actionResult(out Outcome) ActionResult {
	res := ActionResult{DM: string(out.DM)}
	switch {
	case out.Case == 0:
		res.Problem = ProblemCaseNotRecorded
		return res
	case out.DMUnrecorded:
		res.Problem = ProblemDMNotRecorded
	}
	res.Case = &out.Case
	return res
}

// carryOut runs a prepared action for a request and puts it in the audit trail; user is the
// target's ID. A refusal, from Prepare or Run, is 409 refused with the command's text; an action
// Discord refused 502 discord_failed, and one it gave no clear answer to 502 discord_no_answer.
func (m *Module) carryOut(r *http.Request, user string, prep Prepared, refusal core.Msg, err error) (Outcome, error) {
	var out Outcome
	if err == nil && !refused(refusal) {
		ctx, cancel := attached(r.Context())
		defer cancel()
		out, refusal, err = prep.Run(ctx)
	}
	switch {
	case err != nil:
		return Outcome{}, err
	case refused(refusal):
		return Outcome{}, &webapi.Error{Status: http.StatusConflict, Code: CodeRefused, Msg: refusal}
	case !out.Done && discorderr.Classify(out.Err).Definite():
		return Outcome{}, &webapi.Error{Status: http.StatusBadGateway, Code: CodeDiscordFailed, Msg: out.Answer()}
	case !out.Done:
		return Outcome{}, &webapi.Error{Status: http.StatusBadGateway, Code: CodeDiscordNoAnswer, Msg: msgNoAnswer()}
	}
	webapi.SetAuditSummary(r, m.locales.ForServer().Text(out.auditSummary(user)))
	return out, nil
}

// attached is a request's context without its cancellation: a page closed halfway doesn't cut an
// action short, the request's deadline still does.
func attached(ctx context.Context) (context.Context, context.CancelFunc) {
	free := context.WithoutCancel(ctx)
	if end, ok := ctx.Deadline(); ok {
		return context.WithDeadline(free, end)
	}
	return context.WithTimeout(free, bookkeepingTimeout)
}

// errNoViewer is a change request without a viewer, which the dashboard's gate never lets
// through.
var errNoViewer = errors.New("no viewer")

// viewerActor is the request's viewer as the cores' actor: the session's member, whom the gate
// read from Discord within the last 30 s.
func viewerActor(r *http.Request) (Actor, error) {
	v := webapi.ViewerOf(r)
	if v.UserID == 0 {
		return Actor{}, errNoViewer
	}
	return Actor{Username: v.Username, Member: v.Member, Via: cases.SourceDashboard}, nil
}

// lookupTimeout bounds the read of a target, which leaves the request time to act.
const lookupTimeout = 5 * time.Second

// lookupTarget reads the person {user} from Discord. Unknown Member is someone not in the server,
// for the action's own rules to take or refuse; an ID no account has is 404 not_found; any other
// failure is 503 discord_unavailable, since the checks can't be made.
func (m *Module) lookupTarget(r *http.Request) (Target, error) {
	notFound := &webapi.Error{Status: http.StatusNotFound, Code: webapi.CodeNotFound}
	id, err := snowflake.Parse(r.PathValue("user"))
	if err != nil || id == 0 || id > 1<<63-1 {
		return Target{}, notFound
	}
	ctx, cancel := context.WithTimeout(r.Context(), lookupTimeout)
	defer cancel()
	mem, err := m.rest.GetMember(m.guild, id, rest.WithCtx(ctx))
	switch {
	case err == nil:
		return Target{ID: id, Bot: mem.User.Bot || mem.User.System, Member: mem}, nil
	case discorderr.UnknownMember(err):
		return Target{ID: id}, nil
	case discorderr.Classify(err).Code == rest.JSONErrorCodeUnknownUser:
		return Target{}, notFound
	case r.Context().Err() != nil:
		return Target{}, fmt.Errorf("target %d: %w", id, err)
	}
	m.log.WarnContext(ctx, "read target", slog.Uint64("user", uint64(id)), slog.Any("err", err))
	return Target{}, &webapi.Error{Status: http.StatusServiceUnavailable, Code: webapi.CodeDiscordUnavailable}
}
