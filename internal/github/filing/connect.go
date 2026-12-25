package filing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/secrets"
)

// The refusals no field is to blame for.
var (
	errNotConnected = errors.New("no github account connected")
	errRevoking     = errors.New("last token still being revoked")
)

// changedError is a token of another account than the one confirmed.
type changedError struct{ login string }

func (e *changedError) Error() string { return "token belongs to @" + e.login }

// userType is the type of a person's account, and of a project's own.
const userType = "User"

// who is the account tok belongs to, refused unless it is a user.
func (s *Service) who(ctx context.Context, tok secrets.Value) (user, error) {
	u, err := s.Client.user(ctx, tok)
	if errors.Is(err, errRejected) {
		return user{}, refuse(fieldToken, msgTokenRejected())
	}
	if err != nil {
		return user{}, err
	}
	if u.Type != userType {
		return user{}, refuse(fieldToken, msgTokenNotUser())
	}
	return u, nil
}

// inspectEntered is inspect of names, with whether issues can be opened. A token GitHub refuses
// halfway, revoked just now, is refused as who does.
func (s *Service) inspectEntered(ctx context.Context, tok secrets.Value, names []string) ([]found, error) {
	ts, err := s.inspect(ctx, tok, entered(names), true)
	if errors.Is(err, errRejected) {
		return nil, refuse(fieldToken, msgTokenRejected())
	}
	if err == nil { // each has to be known before it is stored
		err = unread(ts)
	}
	return ts, err
}

// checked is a check's result.
type checked struct {
	user     user
	avatar   string
	previous *account // the account connected now, when it is another one
	targets  []found
}

// check answers what GitHub says of pasted (nil: the stored token) and names, and stores nothing.
func (s *Service) check(ctx context.Context, pasted *secrets.Value, names []string) (checked, error) {
	c, a, err := s.ask(ctx, pasted, names, nil)
	if err != nil {
		return checked{}, err
	}
	if a.id == c.user.ID {
		c.avatar = a.avatar
		return c, nil
	}
	c.avatar = fetchAvatar(ctx, s.Avatars, c.user.Avatar, s.Client.agent)
	if a.id != 0 {
		c.previous = &a
	}
	return c, nil
}

// ask is what GitHub says of pasted (nil: the stored token) and names, and the account connected now,
// zero without one. confirmed is the account the token has to belong to; nil: any.
func (s *Service) ask(ctx context.Context, pasted *secrets.Value, names []string, confirmed *int64) (checked, account, error) {
	want, err := targetNames(names)
	if err != nil {
		return checked{}, account{}, err
	}
	a, connected, err := readAccount(ctx, s.Pool, s.GuildID)
	if err != nil {
		return checked{}, account{}, err
	}
	tok, err := s.given(ctx, pasted, &a, connected)
	if err != nil {
		return checked{}, account{}, err
	}
	u, err := s.who(ctx, tok)
	if err != nil {
		return checked{}, account{}, s.refusedStored(ctx, err, &a, pasted == nil)
	}
	if confirmed != nil && u.ID != *confirmed {
		return checked{}, account{}, &changedError{login: u.Login}
	}
	ts, err := s.inspectEntered(ctx, tok, want)
	if err != nil {
		return checked{}, account{}, s.refusedStored(ctx, err, &a, pasted == nil)
	}
	return checked{user: u, targets: ts}, a, nil
}

// given is the token a request is about: the pasted one, its shape checked, or the stored one.
func (s *Service) given(ctx context.Context, pasted *secrets.Value, a *account, connected bool) (secrets.Value, error) {
	if pasted != nil {
		return *pasted, s.tokenShape(*pasted)
	}
	if !connected {
		return secrets.Value{}, errNotConnected
	}
	return s.token(ctx, a)
}

// refusedStored notes a refused stored token in the account's state and returns err.
func (s *Service) refusedStored(ctx context.Context, err error, a *account, isStored bool) error {
	if _, ok := errors.AsType[refusal](err); !ok || !isStored {
		return err
	}
	if serr := s.reject(ctx, a); serr != nil {
		return serr
	}
	return err
}

// reject puts the account in state rejected.
func (s *Service) reject(ctx context.Context, a *account) error {
	changed, err := setAccountState(ctx, s.Pool, s.GuildID, a.connectedAt, StateRejected, s.stamp())
	if err != nil {
		return err
	}
	a.state = StateRejected
	if changed {
		s.Log.WarnContext(ctx, "github refused the filing account's token", slog.String("login", a.login))
	}
	return nil
}

// connect checks again and stores the account and its targets. pasted nil keeps the stored token
// and changes only the targets. accountID is the account the viewer confirmed.
func (s *Service) connect(ctx context.Context, by snowflake.ID, pasted *secrets.Value, names []string, accountID int64) (checked, error) {
	release, err := hold(ctx, s.changing)
	if err != nil {
		return checked{}, err
	}
	defer release()
	c, a, err := s.ask(ctx, pasted, names, &accountID)
	if err != nil {
		return checked{}, err
	}
	if err := failed(c.targets); err != nil {
		return checked{}, err
	}
	next := account{id: c.user.ID, login: c.user.Login, avatar: a.avatar, expires: c.user.Expires, state: StateOK, checkedAt: s.stamp()}
	if pasted == nil {
		next.connectedAt, next.connectedBy = a.connectedAt, a.connectedBy
	} else {
		next.connectedAt, next.connectedBy = next.checkedAt, by
	}
	if a.id != next.id || a.avatar == "" {
		next.avatar = fetchAvatar(ctx, s.Avatars, c.user.Avatar, s.Client.agent)
	}
	if err := s.store(ctx, by, pasted, &next, a.login, c.targets); err != nil {
		return checked{}, err
	}
	s.note(nil)     // what failed before says nothing of this connection
	s.reads.clear() // another connection may do better
	s.silent.clear()
	s.readForms.Store(true)
	s.kick()
	return c, nil
}

// store writes a connection in one transaction: the token (pasted nil: as it is), the account and
// the targets. A token it replaces is kept under its other name for the job to revoke.
func (s *Service) store(ctx context.Context, by snowflake.ID, pasted *secrets.Value, a *account, before string, ts []found) error {
	return s.inTx(ctx, func(q db.DBTX) error {
		if pasted != nil {
			if err := s.retire(ctx, q, by, before, *pasted); err != nil {
				return err
			}
			if err := s.Secrets.Put(ctx, q, secretToken, *pasted, by); err != nil {
				return err
			}
		}
		if err := putAccount(ctx, q, s.GuildID, a); err != nil {
			return err
		}
		if err := checkedAccount(ctx, q, s.GuildID, a); err != nil {
			return err
		}
		return replaceTargets(ctx, q, s.GuildID, ts)
	})
}

// retire hands the stored token of @login to the job to revoke, unless next is the same token:
// revoking that would end the connection just made. A token that can't be read can't be revoked,
// which the record says.
func (s *Service) retire(ctx context.Context, q db.DBTX, by snowflake.ID, login string, next secrets.Value) error {
	last, ok, err := readRevocation(ctx, q, s.GuildID)
	if err != nil {
		return err
	}
	running := ok && last.running()
	if running {
		if refused := s.notDying(ctx, q, next); refused != nil {
			return refused
		}
	}
	old, err := s.Secrets.Get(ctx, q, secretToken)
	switch {
	case err == nil && old.Equal(next):
		return nil
	case errors.Is(err, secrets.ErrNotFound):
		_, _, derr := deleteRevocation(ctx, q, s.GuildID) // next may be the token it is about
		return derr
	case running:
		return errRevoking // two dying tokens have no place
	case isUnreadable(err):
		now := s.stamp()
		return putRevocation(ctx, q, s.GuildID, &revocation{login: login, state: RevocationStateUnreadable, started: now, finished: now})
	case err != nil:
		return err
	}
	if err := s.Secrets.Put(ctx, q, secretOld, old, by); err != nil {
		return err
	}
	return putRevocation(ctx, q, s.GuildID, &revocation{login: login, state: RevocationStateRunning, started: s.stamp()})
}

// notDying refuses next when it is the token being revoked.
func (s *Service) notDying(ctx context.Context, q db.DBTX, next secrets.Value) error {
	dying, err := s.Secrets.Get(ctx, q, secretOld)
	switch {
	case isUnreadable(err):
		return nil
	case err != nil:
		return err
	case dying.Equal(next):
		return errRevoking
	}
	return nil
}

// disconnect deletes the token, the account and its targets; with revoke the job also revokes the
// token on GitHub. It returns the account's login.
func (s *Service) disconnect(ctx context.Context, by snowflake.ID, revoke bool) (string, error) {
	release, err := hold(ctx, s.changing)
	if err != nil {
		return "", err
	}
	defer release()
	a, err := s.connected(ctx)
	if err != nil {
		return "", err
	}
	if err := s.inTx(ctx, func(q db.DBTX) error { return s.remove(ctx, q, by, a.login, revoke) }); err != nil {
		return "", err
	}
	s.kick()
	return a.login, nil
}

// remove is disconnect's transaction.
func (s *Service) remove(ctx context.Context, q db.DBTX, by snowflake.ID, login string, revoke bool) error {
	if revoke {
		if err := s.retire(ctx, q, by, login, secrets.Value{}); err != nil {
			return err
		}
	}
	if err := s.Secrets.Delete(ctx, q, secretToken); err != nil {
		return err
	}
	return deleteAccount(ctx, q, s.GuildID)
}

// dismiss forgets how the last token's revocation ended and returns the token's login, "" when
// there was nothing to forget.
func (s *Service) dismiss(ctx context.Context) (string, error) {
	login, ok, err := deleteRevocation(ctx, s.Pool, s.GuildID)
	if err != nil || ok {
		return login, err
	}
	if _, running, err := readRevocation(ctx, s.Pool, s.GuildID); err != nil || !running {
		return "", err
	}
	return "", errRevoking
}

const (
	// revokeFor is how long a token may work after GitHub took its revocation before it counts as
	// not revoked, and how long GitHub may leave a question open before the setup says so.
	revokeFor = 10 * time.Minute
	// revokeFirst is the wait after the first question; each next one is twice as long, up to
	// retryEvery.
	revokeFirst = 5 * time.Second
)

// late reports whether a running revocation is past its time without GitHub's answer.
func (r *revocation) late(now time.Time) bool {
	since := r.started
	if !r.accepted.IsZero() {
		since = r.accepted
	}
	return r.running() && !now.Before(since.Add(revokeFor))
}

// revokeStep carries on with a token's revocation (ADR 0026 §1): GitHub is asked to revoke it until
// it takes the request, however long that lasts, since the stored copy is the only one; and who the
// token is, until it refuses it. One that GitHub still accepts revokeFor after taking the request
// isn't revoked. The client sends one request at a time, so a request running with the old token
// ends first. running while it isn't over: due.revoke is then when to come back.
func (s *Service) revokeStep(ctx context.Context, due *schedule) (running bool, err error) {
	r, ok, err := readRevocation(ctx, s.Pool, s.GuildID)
	if err != nil || !ok || !r.running() {
		return false, err
	}
	if !r.started.Equal(due.revoking) {
		due.revoking, due.revoke, due.revokeWait = r.started, time.Time{}, revokeFirst
	}
	if s.Now().Before(due.revoke) {
		return true, nil
	}
	old, err := s.Secrets.Get(ctx, s.Pool, secretOld)
	if isUnreadable(err) {
		return false, s.revoked(ctx, &r, RevocationStateUnreadable)
	}
	if err != nil {
		return false, err
	}
	end, err := s.askRevoke(ctx, &r, old, due)
	switch {
	case ctx.Err() != nil:
		return false, fmt.Errorf("revoke token: %w", ctx.Err())
	case end != "":
		return false, s.revoked(ctx, &r, end)
	case err != nil && !isGitHub(err) && !errors.Is(err, errRejected): // a 401 to the request itself decides nothing
		return false, err
	}
	if err != nil {
		s.Log.WarnContext(ctx, "revoke github token", slog.String("login", r.login), slog.Any("err", err))
	}
	due.revokeAgain(&r, s.Now(), err)
	return true, nil
}

// revokeAgain sets when r is carried on with, after GitHub answered err: at the end of revokeFor at
// the latest while that is to come, and not before a limit's end.
func (d *schedule) revokeAgain(r *revocation, now time.Time, err error) {
	d.revoke = now.Add(d.revokeWait)
	d.revokeWait = min(2*d.revokeWait, retryEvery)
	if last := r.accepted.Add(revokeFor); !r.accepted.IsZero() && now.Before(last) {
		d.revoke = earlier(d.revoke, last)
	}
	if le, ok := errors.AsType[*limitError](err); ok && le.until.After(d.revoke) {
		d.revoke = le.until
	}
}

// askRevoke asks GitHub to revoke old, unless it took that already, and whether old still works.
// end is how the revocation ended, "" while it hasn't. An error is GitHub's or the database's.
func (s *Service) askRevoke(ctx context.Context, r *revocation, old secrets.Value, due *schedule) (end RevocationState, err error) {
	var refused error
	if r.accepted.IsZero() {
		if refused = s.Client.revoke(ctx, old); refused == nil {
			r.accepted, due.revokeWait = s.stamp(), revokeFirst
			if aerr := acceptRevocation(ctx, s.Pool, s.GuildID, r.accepted); aerr != nil {
				return "", aerr
			}
		}
	}
	// Asked before GitHub took the request too: the token may have expired or been deleted there.
	_, err = s.Client.user(ctx, old)
	switch {
	case errors.Is(err, errRejected):
		return RevocationStateDone, nil
	case err == nil && !r.accepted.IsZero() && r.late(s.Now()):
		return RevocationStateFailed, nil
	case refused != nil:
		return "", refused
	}
	return "", err
}

// revoked ends r in state and deletes the old token.
func (s *Service) revoked(ctx context.Context, r *revocation, state RevocationState) error {
	err := s.inTx(ctx, func(q db.DBTX) error {
		if err := s.Secrets.Delete(ctx, q, secretOld); err != nil {
			return err
		}
		return finishRevocation(ctx, q, s.GuildID, state, s.stamp())
	})
	if err != nil {
		return err
	}
	level := slog.LevelInfo
	if state != RevocationStateDone {
		level = slog.LevelWarn
	}
	s.Log.Log(ctx, level, "github token revocation over", slog.String("login", r.login), slog.String("state", string(state)))
	return nil
}
