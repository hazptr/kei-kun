package filing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/webapi"
)

const (
	// capView views the setup, as the settings pages; capForms edits the filing group.
	capView  core.CapID = "settings.view"
	capForms core.CapID = "settings.filing"
	// askTimeout bounds a request that asks GitHub about every target, two requests each.
	askTimeout = 2 * time.Minute
	// revokedShown is how long the setup shows that a token was revoked.
	revokedShown = 24 * time.Hour
)

// API registers the setup's routes on the github section's router.
func (s *Service) API(r *webapi.Router) {
	webapi.Get(r.Need(capView), PathAccount, s.getAccount)
	webapi.Get(r.Need(capView), PathForms, s.getForms)
	connect := r.Need(CapConnect)
	ask := webapi.RawOpts{Timeout: askTimeout}
	webapi.Raw(connect, http.MethodPost, PathCheck, plain(s.postCheck), webapi.RawOpts{Timeout: askTimeout, Query: true})
	webapi.Raw(connect, http.MethodPost, PathAccount, plain(s.postConnect), ask)
	webapi.Raw(connect, http.MethodPost, PathTargets, plain(s.postTargets), ask)
	webapi.Raw(connect, http.MethodPost, PathTest, plain(s.postTest), ask)
	webapi.Raw(connect, http.MethodPost, PathDisconnect, plain(s.postDisconnect), webapi.RawOpts{})
	webapi.Raw(connect, http.MethodPost, PathDismiss, plain(s.postDismiss), webapi.RawOpts{})
	webapi.Raw(r.Need(capForms), http.MethodPost, PathRefresh, plain(s.postRefresh), ask)
	webapi.Post(r.Need(capForms), PathButton, s.postButton)
	staff := r.Need(CapFiling)
	webapi.Get(staff, PathFilings, s.getFilings)
	webapi.Get(staff, PathFiling, s.getFiling)
	webapi.Post(staff, PathRetry, s.postRetry)
	webapi.Raw(staff, http.MethodPost, PathClose, plain(s.postClose), ask)
	webapi.Raw(staff, http.MethodPost, PathRemove, plain(s.postRemove), ask)
	webapi.Get(staff, PathBlocks, s.getBlocks)
	webapi.Post(staff, PathBlocks, s.postBlock)
	webapi.Delete(staff, PathBlock, s.deleteBlock)
}

// plain is a Raw handler that writes its errors itself (writeError).
func plain(h http.HandlerFunc) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		h(w, r)
		return nil
	}
}

func (s *Service) getAccount(r *http.Request) (Account, error) { return s.account(r) }

func (s *Service) getForms(r *http.Request) (Forms, error) { return s.formList(r) }

func (s *Service) postCheck(w http.ResponseWriter, r *http.Request) {
	var in Check
	if err := webapi.Decode(r.Body, &in); err != nil {
		s.writeError(w, r, err)
		return
	}
	c, err := s.check(r.Context(), in.Token, in.Targets)
	s.answer(w, r, func() (any, error) { return s.wireChecked(r, &c), err })
}

func (s *Service) postConnect(w http.ResponseWriter, r *http.Request) {
	var in Connect
	if err := webapi.Decode(r.Body, &in); err != nil {
		s.writeError(w, r, err)
		return
	}
	c, err := s.connect(r.Context(), webapi.ViewerOf(r).UserID, &in.Token, in.Targets, in.AccountID)
	if err == nil {
		s.audit(r, msgAuditConnect(c.user.Login, names(c.targets)))
	}
	s.answerAccount(w, r, err)
}

func (s *Service) postTargets(w http.ResponseWriter, r *http.Request) {
	var in SetTargets
	if err := webapi.Decode(r.Body, &in); err != nil {
		s.writeError(w, r, err)
		return
	}
	c, err := s.connect(r.Context(), webapi.ViewerOf(r).UserID, nil, in.Targets, in.AccountID)
	if err == nil {
		s.audit(r, msgAuditTargets(c.user.Login, names(c.targets)))
	}
	s.answerAccount(w, r, err)
}

func (s *Service) postTest(w http.ResponseWriter, r *http.Request) {
	c, err := s.test(r.Context())
	if err == nil {
		s.audit(r, msgAuditTest(c.user.Login))
	}
	s.answer(w, r, func() (any, error) { return s.wireChecked(r, &c), err })
}

func (s *Service) postDisconnect(w http.ResponseWriter, r *http.Request) {
	var in Disconnect
	if err := webapi.Decode(r.Body, &in); err != nil {
		s.writeError(w, r, err)
		return
	}
	login, err := s.disconnect(r.Context(), webapi.ViewerOf(r).UserID, in.Revoke)
	switch {
	case err != nil:
	case in.Revoke:
		s.audit(r, msgAuditDisconnectRevoke(login))
	default:
		s.audit(r, msgAuditDisconnect(login))
	}
	s.answerAccount(w, r, err)
}

func (s *Service) postDismiss(w http.ResponseWriter, r *http.Request) {
	login, err := s.dismiss(r.Context())
	if err == nil && login != "" {
		s.audit(r, msgAuditDismiss(login))
	}
	s.answerAccount(w, r, err)
}

func (s *Service) postRefresh(w http.ResponseWriter, r *http.Request) {
	err := s.refresh(r.Context())
	if err == nil {
		s.audit(r, msgAuditRefresh())
	}
	s.answer(w, r, func() (any, error) {
		if err != nil {
			return nil, err
		}
		return s.formList(r)
	})
}

// test runs the check on the stored connection and reads the forms again.
func (s *Service) test(ctx context.Context) (checked, error) {
	var a account
	c, err := s.look(ctx, &a, true)
	if err != nil {
		return checked{}, err
	}
	s.note(nil)
	s.kick()
	return c, s.syncForms(ctx, &a)
}

// refresh reads the forms again.
func (s *Service) refresh(ctx context.Context) error {
	a, err := s.connected(ctx)
	if err != nil {
		return err
	}
	err = s.syncForms(ctx, &a)
	if errors.Is(err, errRejected) {
		if serr := s.reject(ctx, &a); serr != nil {
			return serr
		}
	}
	return err
}

// connected is the connected account, errNotConnected without one.
func (s *Service) connected(ctx context.Context) (account, error) {
	a, ok, err := readAccount(ctx, s.Pool, s.GuildID)
	if err == nil && !ok {
		err = errNotConnected
	}
	return a, err
}

func names(ts []found) string {
	out := make([]string, len(ts))
	for i := range ts {
		out[i] = ts[i].name
	}
	return strings.Join(out, ", ")
}

func (s *Service) audit(r *http.Request, msg core.Msg) {
	webapi.SetAuditSummary(r, s.Locales.ForServer().Text(msg))
}

// answerAccount answers a change with the connection as it is now, or with err.
func (s *Service) answerAccount(w http.ResponseWriter, r *http.Request, err error) {
	s.answer(w, r, func() (any, error) {
		if err != nil {
			return nil, err
		}
		return s.account(r)
	})
}

func (s *Service) answer(w http.ResponseWriter, r *http.Request, get func() (any, error)) {
	v, err := get()
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	if err := webapi.WriteJSON(w, http.StatusOK, v); err != nil {
		s.Log.DebugContext(r.Context(), "write filing answer", slog.Any("err", err))
	}
}

// writeError writes err's envelope in the viewer's language.
func (s *Service) writeError(w http.ResponseWriter, r *http.Request, err error) {
	we := s.apiError(r, err)
	if we.Code == webapi.CodeInternal {
		s.Log.ErrorContext(r.Context(), "filing route", slog.String("path", r.URL.Path), slog.Any("err", err))
	}
	webapi.WriteError(w, s.Locales.ForRequest(r), we, "")
}

// viewerError is err as the viewer gets it; one of the bot's own, or of a request that has ended,
// stays an error for the dashboard to answer and log.
func (s *Service) viewerError(r *http.Request, err error) error {
	switch we := s.apiError(r, err); {
	case we == nil || we.Code == webapi.CodeInternal:
		return err
	case we.Code == webapi.CodeTimeout:
		return fmt.Errorf("%w: %w", r.Context().Err(), err)
	default:
		return we
	}
}

// apiError is err as the dashboard shows it.
func (s *Service) apiError(r *http.Request, err error) *webapi.Error {
	if we, ok := errors.AsType[*webapi.Error](err); ok {
		return we
	}
	if held, ok := errors.AsType[*heldError](err); ok && held.why == reasonAccount {
		err = errNotConnected
	}
	if errors.Is(err, errRejected) { // wherever in a request GitHub said so
		err = refuse(fieldToken, msgTokenRejected())
	}
	if bad, ok := errors.AsType[refusal](err); ok {
		pr := s.Locales.ForRequest(r)
		we := &webapi.Error{Status: http.StatusUnprocessableEntity, Code: webapi.CodeValidation}
		for _, f := range bad {
			we.Fields = append(we.Fields, webapi.FieldError{Field: f.field, Code: string(f.msg.ID), Message: pr.Text(f.msg)})
		}
		return we
	}
	if ce, ok := errors.AsType[*changedError](err); ok {
		return &webapi.Error{Status: http.StatusConflict, Code: CodeAccountChanged, Msg: msgAccountChanged(ce.login)}
	}
	if le, ok := errors.AsType[*limitError](err); ok {
		wait := max(le.until.Sub(s.Now()), time.Minute).Round(time.Minute)
		return &webapi.Error{Status: http.StatusServiceUnavailable, Code: CodeGitHubUnavailable, Msg: msgGithubLimited(wait)}
	}
	switch {
	case r.Context().Err() != nil:
		return &webapi.Error{Status: http.StatusServiceUnavailable, Code: webapi.CodeTimeout}
	case errors.Is(err, errNotConnected):
		return &webapi.Error{Status: http.StatusConflict, Code: CodeNotConnected, Msg: msgNotConnected()}
	case isUnreadable(err):
		return &webapi.Error{Status: http.StatusConflict, Code: CodeNotConnected, Msg: msgUnreadable()}
	case errors.Is(err, errRevoking):
		return &webapi.Error{Status: http.StatusConflict, Code: CodeRevoking, Msg: msgRevoking()}
	case isGitHub(err):
		return &webapi.Error{Status: http.StatusServiceUnavailable, Code: CodeGitHubUnavailable, Msg: msgGithubUnavailable()}
	}
	return &webapi.Error{Status: http.StatusInternalServerError, Code: webapi.CodeInternal}
}

// account is the connection for the viewer of r.
func (s *Service) account(r *http.Request) (Account, error) {
	ctx := r.Context()
	out := Account{State: StateNone, Targets: []Target{}}
	rev, ok, err := readRevocation(ctx, s.Pool, s.GuildID)
	if err != nil {
		return Account{}, err
	}
	if ok {
		out.Revocation = s.wireRevocation(&rev)
	}
	a, ok, err := readAccount(ctx, s.Pool, s.GuildID)
	if err != nil || !ok {
		return out, err
	}
	ts, err := listTargets(ctx, s.Pool, s.GuildID)
	if err != nil {
		return Account{}, err
	}
	out.State, out.Identity = a.state, identity(a.id, a.login, a.avatar)
	out.ExpiresAt, out.ConnectedAt, out.CheckedAt, out.ConnectedBy = toTime(a.expires), &a.connectedAt, &a.checkedAt, &a.connectedBy
	pr := s.Locales.ForRequest(r)
	for i := range ts {
		t := wireTarget(pr, ts[i].id, ts[i].name, ts[i].role, ts[i].problem)
		why, err := s.Index.Unsearched(ctx, s.Pool, ts[i].id)
		if err != nil {
			return Account{}, err //nolint:wrapcheck // named by the index
		}
		if why.ID != "" {
			t.Unsearched = pr.Text(why)
		}
		out.Targets = append(out.Targets, t)
	}
	out.People = s.People.Resolve(ctx, []snowflake.ID{a.connectedBy}, nil)
	return out, nil
}

func (s *Service) wireRevocation(r *revocation) *Revocation {
	switch {
	case r.late(s.Now()):
		return &Revocation{Login: r.login, State: RevocationStateLate}
	case r.state == RevocationStateDone && s.Now().Sub(r.finished) >= revokedShown:
		return nil // old news
	}
	return &Revocation{Login: r.login, State: r.state}
}

func identity(id int64, login, avatar string) *Identity {
	return &Identity{ID: id, Login: login, Avatar: avatar}
}

func wireTarget(pr webapi.Printer, id int64, name string, role Role, p problem) Target {
	t := Target{ID: id, Name: name, Role: role}
	switch role {
	case RoleAdmin, RoleMaintain, RoleWrite:
		t.Writes, t.Labels = true, true
	case RoleTriage:
		t.Labels = true
	case RoleRead, RoleNone:
	}
	if p != "" {
		t.Problem = pr.Text(p.msg())
	}
	return t
}

func (s *Service) wireChecked(r *http.Request, c *checked) Checked {
	pr := s.Locales.ForRequest(r)
	out := Checked{
		Identity: *identity(c.user.ID, c.user.Login, c.avatar), ExpiresAt: toTime(c.user.Expires), OK: true,
		Targets: make([]CheckedTarget, len(c.targets)),
	}
	if c.previous != nil {
		out.Previous = identity(c.previous.id, c.previous.login, c.previous.avatar)
	}
	for i := range c.targets {
		f := &c.targets[i]
		out.Targets[i] = CheckedTarget{Target: wireTarget(pr, f.id, f.name, f.role, f.problem), Opens: f.opens}
		if f.silent != nil {
			out.Targets[i].Opens, out.Targets[i].Problem = OpensUnknown, pr.Text(readMsg(f.silent))
		}
		out.OK = out.OK && out.Targets[i].Problem == ""
	}
	return out
}

// formList are the targets' forms, by target and file.
func (s *Service) formList(r *http.Request) (Forms, error) {
	ts, err := listTargets(r.Context(), s.Pool, s.GuildID)
	if err != nil {
		return Forms{}, err
	}
	pr := s.Locales.ForRequest(r)
	forms := s.parsedForms()
	out := Forms{Items: []Form{}, ReadAt: toTime(oldestRead(ts)), Failed: []FormsFailure{}}
	for i := range ts {
		if f, ok := s.readFailed(&ts[i]); ok {
			out.Failed = append(out.Failed, FormsFailure{Target: ts[i].name, Problem: pr.Text(readMsg(f.err))})
		}
		for _, p := range forms {
			if p.repo != ts[i].id {
				continue
			}
			f := Form{Form: formKey(ts[i].name, p.file), Target: ts[i].name, File: p.file, Name: p.name, URL: p.url}
			if p.err != nil {
				f.Problem = pr.Text(formMsg(p.err))
			}
			out.Items = append(out.Items, f)
		}
	}
	return out, nil
}
