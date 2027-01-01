package filing

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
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
	view, connect, forms, staff := r.Need(capView), r.Need(CapConnect), r.Need(capForms), r.Need(CapFiling)
	webapi.GetPlain(view, PathAccount, s.getAccount)
	webapi.GetPlain(view, PathForms, s.getForms)
	webapi.Query(connect.Within(askTimeout), PathCheck, s.postCheck)
	webapi.Post(connect.Within(askTimeout), PathAccount, s.postConnect)
	webapi.Post(connect.Within(askTimeout), PathTargets, s.postTargets)
	webapi.Post(connect.Within(askTimeout), PathTest, s.postTest)
	webapi.Post(connect, PathDisconnect, s.postDisconnect)
	webapi.Post(connect, PathDismiss, s.postDismiss)
	webapi.Post(forms.Within(askTimeout), PathRefresh, s.postRefresh)
	webapi.Post(forms, PathButton, s.postButton)
	webapi.Get(staff, PathFilings, s.getFilings)
	webapi.GetPlain(staff, PathFiling, s.getFiling)
	webapi.Post(staff, PathRetry, s.postRetry)
	webapi.Post(staff.Within(askTimeout).Confirm(), PathClose, s.postClose)
	webapi.Post(staff.Within(askTimeout).Confirm(), PathRemove, s.postRemove)
	webapi.Get(staff, PathBlocks, s.getBlocks)
	webapi.Post(staff.Confirm(), PathBlocks, s.postBlock)
	webapi.Delete(staff, PathBlock, s.deleteBlock)
}

func (s *Service) getAccount(r *http.Request) (Account, error) { return s.account(r) }

func (s *Service) getForms(r *http.Request) (Forms, error) { return s.formList(r) }

func (s *Service) postCheck(r *http.Request, in Check) (Checked, error) {
	c, err := s.check(r.Context(), in.Token, in.Targets)
	if err != nil {
		return Checked{}, s.viewerError(r, err)
	}
	return s.wireChecked(r, &c), nil
}

func (s *Service) postConnect(r *http.Request, in Connect) (Account, error) {
	c, err := s.connect(r.Context(), webapi.ViewerOf(r).UserID, &in.Token, in.Targets, in.AccountID)
	if err != nil {
		return Account{}, s.viewerError(r, err)
	}
	s.audit(r, msgAuditConnect(c.user.Login, names(c.targets)))
	return s.account(r)
}

func (s *Service) postTargets(r *http.Request, in SetTargets) (Account, error) {
	c, err := s.connect(r.Context(), webapi.ViewerOf(r).UserID, nil, in.Targets, in.AccountID)
	if err != nil {
		return Account{}, s.viewerError(r, err)
	}
	s.audit(r, msgAuditTargets(c.user.Login, names(c.targets)))
	return s.account(r)
}

func (s *Service) postTest(r *http.Request, _ struct{}) (Checked, error) {
	c, err := s.test(r.Context())
	if err != nil {
		return Checked{}, s.viewerError(r, err)
	}
	s.audit(r, msgAuditTest(c.user.Login))
	return s.wireChecked(r, &c), nil
}

func (s *Service) postDisconnect(r *http.Request, in Disconnect) (Account, error) {
	login, err := s.disconnect(r.Context(), webapi.ViewerOf(r).UserID, in.Revoke)
	if err != nil {
		return Account{}, s.viewerError(r, err)
	}
	if in.Revoke {
		s.audit(r, msgAuditDisconnectRevoke(login))
	} else {
		s.audit(r, msgAuditDisconnect(login))
	}
	return s.account(r)
}

func (s *Service) postDismiss(r *http.Request, _ struct{}) (Account, error) {
	login, err := s.dismiss(r.Context())
	if err != nil {
		return Account{}, s.viewerError(r, err)
	}
	if login != "" {
		s.audit(r, msgAuditDismiss(login))
	}
	return s.account(r)
}

func (s *Service) postRefresh(r *http.Request, _ struct{}) (Forms, error) {
	if err := s.refresh(r.Context()); err != nil {
		return Forms{}, s.viewerError(r, err)
	}
	s.audit(r, msgAuditRefresh())
	return s.formList(r)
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

// viewerError is err as the viewer gets it. One of the bot's own, or of a request that has ended,
// stays an error for the dashboard to answer and log.
func (s *Service) viewerError(r *http.Request, err error) error {
	if _, ok := errors.AsType[*webapi.Error](err); ok {
		return err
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
		return fmt.Errorf("%w: %w", r.Context().Err(), err)
	case errors.Is(err, errNotConnected):
		return &webapi.Error{Status: http.StatusConflict, Code: CodeNotConnected, Msg: msgNotConnected()}
	case isUnreadable(err):
		return &webapi.Error{Status: http.StatusConflict, Code: CodeNotConnected, Msg: msgUnreadable()}
	case errors.Is(err, errRevoking):
		return &webapi.Error{Status: http.StatusConflict, Code: CodeRevoking, Msg: msgRevoking()}
	case isGitHub(err):
		return &webapi.Error{Status: http.StatusServiceUnavailable, Code: CodeGitHubUnavailable, Msg: msgGithubUnavailable()}
	}
	return err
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
	out.ExpiresAt, out.ConnectedAt, out.CheckedAt, out.ConnectedBy = db.NullTime(a.expires), &a.connectedAt, &a.checkedAt, &a.connectedBy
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
	t := Target{ID: id, Name: name, Role: role, Writes: setsLabels(role) && role != RoleTriage, Labels: setsLabels(role)}
	if p != "" {
		t.Problem = pr.Text(p.msg())
	}
	return t
}

func (s *Service) wireChecked(r *http.Request, c *checked) Checked {
	pr := s.Locales.ForRequest(r)
	out := Checked{
		Identity: *identity(c.user.ID, c.user.Login, c.avatar), ExpiresAt: db.NullTime(c.user.Expires), OK: true,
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

// searchable reports whether p, a form of t, is switched on and has the field the extension search fills in.
func (s *Service) searchable(ctx context.Context, t *target, p *parsed) (bool, error) {
	if s.Settings == nil || !s.switchedOn(t.name, p.file) {
		return false, nil
	}
	sh, err := s.sheet(ctx, s.Pool, &offer{file: p.file, url: p.url, target: *t})
	if err != nil || sh == nil {
		return false, err
	}
	at, err := s.places(ctx, sh)
	return at.extension >= 0, err
}

// formList are the targets' forms, by target and file.
func (s *Service) formList(r *http.Request) (Forms, error) {
	ts, err := listTargets(r.Context(), s.Pool, s.GuildID)
	if err != nil {
		return Forms{}, err
	}
	pr := s.Locales.ForRequest(r)
	forms := s.parsedForms()
	out := Forms{Items: []Form{}, ReadAt: db.NullTime(oldestRead(ts)), Failed: []FormsFailure{}}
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
			} else if f.Extension, err = s.searchable(r.Context(), &ts[i], &p); err != nil {
				return Forms{}, err
			}
			out.Items = append(out.Items, f)
		}
	}
	return out, nil
}
