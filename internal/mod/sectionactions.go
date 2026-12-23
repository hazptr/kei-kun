package mod

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discorderr"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The Moderation section's actions (ADR 0025 §10): each route runs the core its command runs. One about
// a person runs it on the member who acts and the target as Discord has both at that moment.

// memberActions are the actions about a person, in the order a case offers them.
func memberActions() []string {
	return []string{
		ActionWarn, ActionNote, ActionTimeout, ActionUntimeout, ActionKick, ActionBan, ActionTempban, ActionSoftban, ActionUnban,
	}
}

// memberCap is the capability an action about a person takes, as its command's.
func memberCap(action string) core.CapID {
	switch action {
	case ActionWarn, ActionNote:
		return CapWarn
	case ActionTimeout, ActionUntimeout:
		return CapTimeout
	case ActionKick:
		return CapKick
	default:
		return CapBan
	}
}

// caseActions are what v may do from a case.
func caseActions(v webapi.Viewer) []string {
	out := []string{}
	if v.Can(CapCasesEdit) {
		out = append(out, ActionReason)
	}
	for _, action := range memberActions() {
		if v.Can(memberCap(action)) {
			out = append(out, action)
		}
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
	return m.actOnce(r, req.Once, ActionWarn, m.PrepareWarn, Options{Reason: req.Reason, NoDM: noDM(req.DM)})
}

// noteMember answers POST /members/{user}/note.
func (m *Module) noteMember(r *http.Request, req Note) (ActionResult, error) {
	return m.actOnce(r, req.Once, ActionNote, m.PrepareNote, Options{Reason: req.Text})
}

// timeoutMember answers POST /members/{user}/timeout.
func (m *Module) timeoutMember(r *http.Request, req Timeout) (ActionResult, error) {
	return m.actOnce(r, req.Once, ActionTimeout, m.PrepareTimeout,
		Options{Reason: req.Reason, NoDM: noDM(req.DM), Duration: req.Duration})
}

// untimeoutMember answers POST /members/{user}/untimeout.
func (m *Module) untimeoutMember(r *http.Request, req Lift) (ActionResult, error) {
	return m.actOnce(r, req.Once, ActionUntimeout, m.PrepareUntimeout, Options{Reason: req.Reason})
}

// kickMember answers POST /members/{user}/kick.
func (m *Module) kickMember(r *http.Request, req Kick) (ActionResult, error) {
	return m.actOnce(r, req.Once, ActionKick, m.PrepareKick, Options{Reason: req.Reason, NoDM: noDM(req.DM)})
}

// banMember answers POST /members/{user}/ban.
func (m *Module) banMember(r *http.Request, req Ban) (ActionResult, error) {
	return m.actOnce(r, req.Once, ActionBan, m.PrepareBan, req.options())
}

// tempbanMember answers POST /members/{user}/tempban.
func (m *Module) tempbanMember(r *http.Request, req Tempban) (ActionResult, error) {
	return m.actOnce(r, req.Once, ActionTempban, m.PrepareTempban, Options{
		Reason: req.Reason, NoDM: noDM(req.DM), Duration: req.Duration, DeleteMessages: req.DeleteMessages,
	})
}

// softbanMember answers POST /members/{user}/softban.
func (m *Module) softbanMember(r *http.Request, req Ban) (ActionResult, error) {
	return m.actOnce(r, req.Once, ActionSoftban, m.PrepareSoftban, req.options())
}

// unbanMember answers POST /members/{user}/unban.
func (m *Module) unbanMember(r *http.Request, req Lift) (ActionResult, error) {
	return m.actOnce(r, req.Once, ActionUnban, m.PrepareUnban, Options{Reason: req.Reason})
}

func (b Ban) options() Options {
	return Options{Reason: b.Reason, NoDM: noDM(b.DM), DeleteMessages: b.DeleteMessages}
}

// noDM reads a request's dm: absent is on.
func noDM(dm *bool) bool { return dm != nil && !*dm }

// actOnce runs an action about the person {user}, once for the viewer's requests with the same id: the
// others get its result (MaxOnce). Doing it again would warn, time out or move an end a second time, and
// after a missing answer from Discord nobody can tell whether it was done.
func (m *Module) actOnce(r *http.Request, id, action string, prepare prepareFunc, o Options) (ActionResult, error) {
	user, err := targetID(r)
	if err != nil {
		return ActionResult{}, err
	}
	o = o.trimmed()
	var out Outcome
	switch {
	case len(id) > MaxOnce:
		return ActionResult{}, &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadRequest}
	case id == "":
		if out, err = m.outcomeOf(r, action, user, prepare, o); err != nil {
			return ActionResult{}, err
		}
		return actionResult(out), nil
	}
	out, same, err := m.once.do(r.Context(), onceKey{viewer: webapi.ViewerOf(r).UserID, id: id},
		onceAsk{action: action, user: user, options: o}, func() (Outcome, error) { return m.outcomeOf(r, action, user, prepare, o) })
	switch {
	case err != nil && out.Asked == "": // not tried
		return ActionResult{}, err
	case err != nil && !same: // the first answer, but it isn't about what this one asked for
		return ActionResult{}, err
	case !same:
		return ActionResult{}, &webapi.Error{Status: http.StatusConflict, Code: CodeRefused, Msg: msgAlreadyDone(strconv.Itoa(out.Case))}
	}
	m.audit(r, out, user.String()) // the first request wrote its own row
	if err != nil {
		return ActionResult{}, err
	}
	return actionResult(out), nil
}

// outcomeOf does an action about the person id, as it came out.
func (m *Module) outcomeOf(r *http.Request, action string, id snowflake.ID, prepare prepareFunc, o Options) (Outcome, error) {
	ctx, cancel := context.WithTimeout(r.Context(), lookupTimeout)
	defer cancel()
	a, err := m.actingMember(ctx, r, memberCap(action))
	if err != nil {
		return Outcome{}, err
	}
	t, err := m.lookupTarget(ctx, r, id)
	if err != nil {
		return Outcome{}, err
	}
	prep, refusal, err := prepare(r.Context(), a, t, o)
	return m.carryOut(r, t.ID.String(), prep, refusal, err)
}

// actionResult is an action that was done, on the wire.
func actionResult(out Outcome) ActionResult {
	res := ActionResult{DM: string(out.DM), Change: out.Change}
	if out.LiftErr != nil {
		res.Change = ChangeLiftUnknown
		if discorderr.Classify(out.LiftErr).Definite() {
			res.Change = ChangeNotLifted
		}
	}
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
// in the audit trail too, with the Outcome; one not tried because Discord couldn't be read 503
// discord_unavailable.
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
		return out, &webapi.Error{Status: http.StatusBadGateway, Code: CodeDiscordNoAnswer, Msg: out.Answer()}
	case !out.Done:
		return out, &webapi.Error{Status: http.StatusBadGateway, Code: CodeDiscordFailed, Msg: out.Answer()}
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

// viewerActor is the request's viewer as the actor of a channel action or a reason: the session's
// member, whom the gate read from Discord within the last 30 s.
func viewerActor(r *http.Request) (Actor, error) {
	v := webapi.ViewerOf(r)
	if v.UserID == 0 {
		return Actor{}, errNoViewer
	}
	return Actor{Username: v.Username, Member: v.Member, Via: cases.SourceDashboard}, nil
}

// lookupTimeout bounds the reads of who acts and of the target, which leaves the request time to act.
const lookupTimeout = 5 * time.Second

// actingMember is the request's viewer as the actor of an action about a person, as Discord has them
// now: a command brings its member along, and the session's is up to 30 s old, long enough for a role
// taken away to still ban. need is checked again on it: 403 missing_capability without it or for
// someone who left, 403 timed_out for a member timed out; 503 discord_unavailable when it can't be read.
func (m *Module) actingMember(ctx context.Context, r *http.Request, need core.CapID) (Actor, error) {
	id := webapi.ViewerOf(r).UserID
	if id == 0 {
		return Actor{}, errNoViewer
	}
	mem, err := m.rest.GetMember(m.guild, id, rest.WithCtx(ctx))
	switch {
	case discorderr.UnknownMember(err), discorderr.Classify(err).Code == rest.JSONErrorCodeUnknownUser:
		return Actor{}, m.missingCap(need)
	case err != nil:
		return Actor{}, m.unread(ctx, r, "acting member", id, err)
	}
	who, err := core.MemberFromCache(m.caches, m.guild, id, mem)
	if err != nil {
		return Actor{}, fmt.Errorf("acting member: %w", err)
	}
	if until := mem.CommunicationDisabledUntil; until != nil && until.After(m.now()) && !who.OwnerOrAdmin() {
		return Actor{}, &webapi.Error{Status: http.StatusForbidden, Code: webapi.CodeTimedOut}
	}
	if mem.Pending || !m.access.Can(who, need) {
		return Actor{}, m.missingCap(need)
	}
	return Actor{Username: mem.User.Username, Member: who, Via: cases.SourceDashboard}, nil
}

// missingCap is 403 missing_capability for c.
func (m *Module) missingCap(c core.CapID) error {
	label, _ := m.access.Label(c)
	e := *webapi.ErrMissingCapability(c, label) // a copy: never a typed nil (ADR 0014 G20)
	return &e
}

// targetID is the person {user}; 404 not_found for what can't be a user's ID.
func targetID(r *http.Request) (snowflake.ID, error) {
	id, err := snowflake.Parse(r.PathValue("user"))
	if err != nil || id == 0 || id > 1<<63-1 {
		return 0, &webapi.Error{Status: http.StatusNotFound, Code: webapi.CodeNotFound}
	}
	return id, nil
}

// lookupTarget reads the person id from Discord. Unknown Member is someone not in the server,
// for the action's own rules to take or refuse, so their account is read for whether it is a bot;
// an ID no account has is 404 not_found; any other failure is 503 discord_unavailable, since the
// checks can't be made.
func (m *Module) lookupTarget(ctx context.Context, r *http.Request, id snowflake.ID) (Target, error) {
	u, mem, err := people.Find(ctx, m.rest, m.guild, id)
	switch {
	case err == nil:
		return Target{ID: id, Bot: u.Bot || u.System, Member: mem}, nil
	case errors.Is(err, people.ErrNoUser):
		return Target{}, &webapi.Error{Status: http.StatusNotFound, Code: webapi.CodeNotFound}
	}
	return Target{}, m.unread(ctx, r, "target", id, err)
}

// unread is the answer when Discord couldn't tell about id: 503 discord_unavailable, unless the request
// itself ended.
func (m *Module) unread(ctx context.Context, r *http.Request, what string, id snowflake.ID, err error) error {
	if r.Context().Err() != nil {
		return fmt.Errorf("%s %d: %w", what, id, err)
	}
	m.log.WarnContext(ctx, "member not read", slog.String("who", what), slog.Uint64("user", uint64(id)), slog.Any("err", err))
	return &webapi.Error{Status: http.StatusServiceUnavailable, Code: webapi.CodeDiscordUnavailable}
}
