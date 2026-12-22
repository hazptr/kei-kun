package mod

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/disgoorg/disgo/discord"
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
	if v.Can(CapBan) {
		out = append(out, ActionTempban)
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
	if req.BaseReason == nil {
		return Case{}, &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadRequest}
	}
	a, err := viewerActor(r)
	if err != nil {
		return Case{}, err
	}
	prep, refusal, err := m.PrepareReason(r.Context(), a, c.Number, req.Reason, req.BaseReason)
	_, err = m.carryOut(r, "", prep, refusal, err)
	if errors.Is(err, cases.ErrReasonChanged) {
		return Case{}, &webapi.Error{Status: http.StatusConflict, Code: webapi.CodeConflict}
	}
	if err != nil {
		return Case{}, err
	}
	return m.caseView(r, c.Number)
}

// warnMember answers POST /members/{user}/warn.
func (m *Module) warnMember(r *http.Request, req Warn) (ActionResult, error) {
	return m.actOnce(r, req.Once, ActionWarn, m.PrepareWarn, Options{Reason: req.Reason, NoDM: req.DM != nil && !*req.DM})
}

// noteMember answers POST /members/{user}/note.
func (m *Module) noteMember(r *http.Request, req Note) (ActionResult, error) {
	return m.actOnce(r, req.Once, ActionNote, m.PrepareNote, Options{Reason: req.Text})
}

// tempbanMember answers POST /members/{user}/tempban. A second request would open another case
// about the ban's new end, so it goes through actOnce.
func (m *Module) tempbanMember(r *http.Request, req Tempban) (ActionResult, error) {
	return m.actOnce(r, req.Once, ActionTempban, m.PrepareTempban, Options{
		Reason: req.Reason, NoDM: req.DM != nil && !*req.DM, Duration: req.Duration, DeleteMessages: req.DeleteMessages,
	})
}

// actOn runs an action about the person {user}: a member action's route is this with its Prepare
// and the options it read from the body.
func (m *Module) actOn(r *http.Request, prepare prepareFunc, o Options) (ActionResult, error) {
	out, err := m.outcomeOf(r, prepare, o)
	if err != nil {
		return ActionResult{}, err
	}
	return actionResult(out), nil
}

// actOnce is actOn for an action a second request would do again, unlike one that finds the member
// kicked already: of the requests with the viewer's same id only one does it, and the others get
// its result (MaxOnce).
func (m *Module) actOnce(r *http.Request, id, action string, prepare prepareFunc, o Options) (ActionResult, error) {
	switch {
	case id == "":
		return m.actOn(r, prepare, o)
	case len(id) > MaxOnce:
		return ActionResult{}, &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadRequest}
	}
	user := r.PathValue("user")
	out, same, err := m.once.do(r.Context(), onceKey{viewer: webapi.ViewerOf(r).UserID, id: id},
		onceAsk{action: action, user: user, options: o}, func() (Outcome, error) { return m.outcomeOf(r, prepare, o) })
	switch {
	case err != nil:
		return ActionResult{}, err
	case !same:
		return ActionResult{}, &webapi.Error{Status: http.StatusConflict, Code: CodeRefused, Msg: msgAlreadyDone(strconv.Itoa(out.Case))}
	}
	m.audit(r, out, user) // the first request wrote its own row
	return actionResult(out), nil
}

// outcomeOf is actOn's action, as it came out.
func (m *Module) outcomeOf(r *http.Request, prepare prepareFunc, o Options) (Outcome, error) {
	a, err := viewerActor(r)
	if err != nil {
		return Outcome{}, err
	}
	t, err := m.lookupTarget(r)
	if err != nil {
		return Outcome{}, err
	}
	prep, refusal, err := prepare(r.Context(), a, t, o)
	return m.carryOut(r, t.ID.String(), prep, refusal, err)
}

// actionResult is an action that was done, on the wire.
func actionResult(out Outcome) ActionResult {
	res := ActionResult{DM: string(out.DM), Change: out.Change}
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

// carryOut runs a prepared action for a request and puts it in the audit trail; target is the user's
// ID, or the channel's. A refusal, from Prepare or Run, is 409 refused with the command's text; an action
// Discord refused 502 discord_failed, and one it gave no clear answer to 502 discord_no_answer, both
// in the audit trail too; one not tried because Discord couldn't be read 503 discord_unavailable.
func (m *Module) carryOut(r *http.Request, target string, prep Prepared, refusal core.Msg, err error) (Outcome, error) {
	var out Outcome
	if err == nil && !refused(refusal) {
		ctx, cancel := attached(r.Context())
		defer cancel()
		out, refusal, err = prep.Run(ctx)
	}
	if failure := m.notTried(r, target, refusal, err); failure != nil {
		return Outcome{}, failure
	}
	m.audit(r, out, target)
	switch {
	case out.Unanswered():
		return Outcome{}, &webapi.Error{Status: http.StatusBadGateway, Code: CodeDiscordNoAnswer, Msg: out.Answer()}
	case !out.Done:
		return Outcome{}, &webapi.Error{Status: http.StatusBadGateway, Code: CodeDiscordFailed, Msg: out.Answer()}
	}
	return out, nil
}

// notTried is why an action did nothing, in its Prepare or its Run, for the request's viewer; nil when
// it goes on.
func (m *Module) notTried(r *http.Request, target string, refusal core.Msg, err error) error {
	switch {
	case errors.Is(err, errDiscordUnavailable):
		m.log.WarnContext(r.Context(), "action not tried", slog.String("target", target), slog.Any("err", err))
		return &webapi.Error{Status: http.StatusServiceUnavailable, Code: webapi.CodeDiscordUnavailable}
	case err != nil:
		return err
	case refused(refusal):
		return &webapi.Error{Status: http.StatusConflict, Code: CodeRefused, Msg: refusal}
	}
	return nil
}

// audit puts what an action about user came to in the request's row of the audit trail.
func (m *Module) audit(r *http.Request, out Outcome, user string) {
	webapi.SetAuditSummary(r, m.locales.ForServer().Text(out.auditSummary(user)))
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

// lookupTimeout bounds the reads of a target, which leaves the request time to act.
const lookupTimeout = 5 * time.Second

// lookupTarget reads the person {user} from Discord. Unknown Member is someone not in the server,
// for the action's own rules to take or refuse, so their account is read for whether it is a bot;
// an ID no account has is 404 not_found; any other failure is 503 discord_unavailable, since the
// checks can't be made.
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
		var u *discord.User
		if u, err = m.rest.GetUser(id, rest.WithCtx(ctx)); err == nil {
			return Target{ID: id, Bot: u.Bot || u.System}, nil
		}
	}
	switch {
	case discorderr.Classify(err).Code == rest.JSONErrorCodeUnknownUser:
		return Target{}, notFound
	case r.Context().Err() != nil:
		return Target{}, fmt.Errorf("target %d: %w", id, err)
	}
	m.log.WarnContext(ctx, "read target", slog.Uint64("user", uint64(id)), slog.Any("err", err))
	return Target{}, &webapi.Error{Status: http.StatusServiceUnavailable, Code: webapi.CodeDiscordUnavailable}
}
