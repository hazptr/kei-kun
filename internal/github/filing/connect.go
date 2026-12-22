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

// checked is a check's result.
type checked struct {
	user     user
	avatar   string
	previous *account // the account connected now, when it is another one
	targets  []found
}

// check answers what GitHub says of pasted (nil: the stored token) and names, and stores nothing.
func (s *Service) check(ctx context.Context, pasted *secrets.Value, names []string) (checked, error) {
	want, err := targetNames(names)
	if err != nil {
		return checked{}, err
	}
	a, connected, err := readAccount(ctx, s.Pool, s.GuildID)
	if err != nil {
		return checked{}, err
	}
	tok, err := s.given(ctx, pasted, &a, connected)
	if err != nil {
		return checked{}, err
	}
	u, err := s.who(ctx, tok)
	if err != nil {
		return checked{}, s.refusedStored(ctx, err, &a, pasted == nil)
	}
	c := checked{user: u}
	if c.targets, err = s.inspect(ctx, tok, entered(want), true); err != nil {
		return checked{}, err
	}
	if connected && a.id == u.ID {
		c.avatar = a.avatar
	} else {
		c.avatar = fetchAvatar(ctx, s.Avatars, u.Avatar, s.Client.agent)
		if connected {
			c.previous = &a
		}
	}
	return c, nil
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
	want, err := targetNames(names)
	if err != nil {
		return checked{}, err
	}
	release, err := hold(ctx, s.changing)
	if err != nil {
		return checked{}, err
	}
	defer release()
	a, connected, err := readAccount(ctx, s.Pool, s.GuildID)
	if err != nil {
		return checked{}, err
	}
	tok, err := s.given(ctx, pasted, &a, connected)
	if err != nil {
		return checked{}, err
	}
	u, err := s.who(ctx, tok)
	if err != nil {
		return checked{}, s.refusedStored(ctx, err, &a, pasted == nil)
	}
	if u.ID != accountID {
		return checked{}, &changedError{login: u.Login}
	}
	c := checked{user: u}
	if c.targets, err = s.inspect(ctx, tok, entered(want), true); err != nil {
		return checked{}, err
	}
	if err := failed(c.targets); err != nil {
		return checked{}, err
	}
	next := account{id: u.ID, login: u.Login, avatar: a.avatar, expires: u.Expires, state: StateOK, checkedAt: s.stamp()}
	if pasted == nil {
		next.connectedAt, next.connectedBy = a.connectedAt, a.connectedBy
	} else {
		next.connectedAt, next.connectedBy = next.checkedAt, by
	}
	if !connected || a.id != u.ID || a.avatar == "" {
		next.avatar = fetchAvatar(ctx, s.Avatars, u.Avatar, s.Client.agent)
	}
	if err := s.store(ctx, by, pasted, &next, a.login, c.targets); err != nil {
		return checked{}, err
	}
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
	running := ok && last.finished.IsZero()
	if running {
		if refused := s.notDying(ctx, q, next); refused != nil {
			return refused
		}
	}
	old, err := s.Secrets.Get(ctx, q, secretToken)
	switch {
	case errors.Is(err, secrets.ErrNotFound), err == nil && old.Equal(next):
		if ok && !running {
			return deleteRevocation(ctx, q, s.GuildID) // told, and over
		}
		return nil
	case running:
		return errRevoking // two dying tokens have no place
	case isUnreadable(err):
		return putRevocation(ctx, q, s.GuildID, revocation{login: login, started: s.stamp(), finished: s.stamp()})
	case err != nil:
		return err
	}
	if err := s.Secrets.Put(ctx, q, secretOld, old, by); err != nil {
		return err
	}
	return putRevocation(ctx, q, s.GuildID, revocation{login: login, started: s.stamp()})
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
	_, err := deleteAccount(ctx, q, s.GuildID)
	return err
}

const (
	// revokeFor is how long GitHub is asked whether a token is revoked before the answer is no.
	revokeFor = 10 * time.Minute
	// revokeFirst and revokeMax are the waits between two questions.
	revokeFirst = 5 * time.Second
	revokeMax   = time.Minute
)

// revokeStep carries on with a token's revocation: GitHub is asked to revoke it until it takes the
// request, then asked who the token is until it refuses it (ADR 0026 §1). The client sends one
// request at a time, so a request running with the old token ends first. running while it isn't
// over: due.revoke is then when to come back.
func (s *Service) revokeStep(ctx context.Context, due *schedule) (running bool, err error) {
	r, ok, err := readRevocation(ctx, s.Pool, s.GuildID)
	if err != nil || !ok || !r.finished.IsZero() {
		return false, err
	}
	if !r.started.Equal(due.revoking) {
		due.revoking, due.revoke, due.revokeTaken, due.revokeWait = r.started, time.Time{}, false, revokeFirst
	}
	if s.Now().Before(due.revoke) {
		return true, nil
	}
	old, err := s.Secrets.Get(ctx, s.Pool, secretOld)
	if isUnreadable(err) {
		return false, s.revoked(ctx, &r, false)
	}
	if err != nil {
		return false, err
	}
	if !due.revokeTaken {
		err = s.Client.revoke(ctx, old)
		due.revokeTaken = err == nil
	}
	if due.revokeTaken {
		if _, err = s.Client.user(ctx, old); errors.Is(err, errRejected) {
			return false, s.revoked(ctx, &r, true)
		}
	}
	if ctx.Err() != nil {
		return false, fmt.Errorf("revoke token: %w", ctx.Err())
	}
	end := r.started.Add(revokeFor)
	if !s.Now().Before(end) {
		s.Log.WarnContext(ctx, "github token not revoked", slog.String("login", r.login), slog.Any("err", err))
		return false, s.revoked(ctx, &r, false)
	}
	due.revoke = earlier(s.Now().Add(due.revokeWait), end)
	due.revokeWait = min(2*due.revokeWait, revokeMax)
	if le, ok := errors.AsType[*limitError](err); ok && le.until.After(due.revoke) {
		due.revoke = earlier(le.until, end)
	}
	return true, nil
}

// revoked ends r and deletes the old token.
func (s *Service) revoked(ctx context.Context, r *revocation, ok bool) error {
	err := s.inTx(ctx, func(q db.DBTX) error {
		if err := s.Secrets.Delete(ctx, q, secretOld); err != nil {
			return err
		}
		return finishRevocation(ctx, q, s.GuildID, ok, s.stamp())
	})
	if err == nil {
		s.Log.InfoContext(ctx, "github token revocation over", slog.String("login", r.login), slog.Bool("revoked", ok))
	}
	return err
}
