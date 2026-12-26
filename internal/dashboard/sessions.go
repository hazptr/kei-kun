package dashboard

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// Session lifetime (ADR 0006 §4).
const (
	sessionIdle     = 24 * time.Hour     // unused by a person this long, a session ends
	sessionLifetime = 7 * 24 * time.Hour // the absolute end, from sign-in
	touchEvery      = 5 * time.Minute    // seen_at is written at most this often
	sweepEvery      = time.Hour
	tokenBytes      = 32
	sessionCountCap = 1000 // Health counts live sessions up to this
	// writeTimeout bounds the dashboard's own writes on a context of their own (audit rows,
	// sign-out).
	ownWriteTimeout = 5 * time.Second
)

// The sign-in routes (ADR 0006 §6); sign-ins are audited under callbackRoute.
const (
	loginRoute    = "/auth/login"
	callbackRoute = "/auth/callback"
)

// session is the request's signed-in session.
type session struct {
	token []byte // the raw token from the cookie; never stored
	hash  []byte // its SHA-256, the row's key
	row   sessionRow
	staff Staff // what the last access check found (the row's, or a recheck's)
}

// tokenHash is the key a token is stored under: its SHA-256.
func tokenHash(token []byte) []byte {
	h := sha256.Sum256(token)
	return h[:]
}

// cookieToken returns the session token the request carries, if it has a well-formed one.
func (d *Dashboard) cookieToken(r *http.Request) ([]byte, bool) {
	ck, err := r.Cookie(d.cfg.cookieName(sessionCookie))
	if err != nil {
		return nil, false
	}
	b, err := base64.RawURLEncoding.DecodeString(ck.Value)
	if err != nil || len(b) != tokenBytes {
		return nil, false
	}
	return b, true
}

// signIn starts a session for userID, whom the access check allowed as st: a new random token
// (every sign-in gets one, and a session the request still carries is deleted), its row, the
// session cookie, and the audit row (route /auth/callback, status 303, the redirect the caller
// sends next). It is the OAuth callback's way in.
func (d *Dashboard) signIn(ctx context.Context, w http.ResponseWriter, r *http.Request, userID snowflake.ID,
	st Staff,
) error {
	if old, ok := d.cookieToken(r); ok {
		if err := d.store.deleteSession(ctx, tokenHash(old)); err != nil {
			return err
		}
	}
	token := make([]byte, tokenBytes)
	_, _ = rand.Read(token) // crypto/rand.Read never fails
	now := d.now()
	if err := d.store.createSession(ctx, tokenHash(token), userID, st, now, now.Add(sessionLifetime)); err != nil {
		return err
	}
	if err := setCookie(w, d.cfg.cookie(sessionCookie, base64.RawURLEncoding.EncodeToString(token), sessionLifetime)); err != nil {
		return err
	}
	d.log.InfoContext(ctx, "signed in", slog.String("user_id", userID.String()), slog.Bool("admin", st.Admin))
	d.audit(ctx, auditEntry{
		userID: userID, via: AuditDashboard, method: http.MethodGet, route: callbackRoute, status: http.StatusSeeOther,
		summary: d.serverText(msgAuditSignedIn()), at: now,
	})
	return nil
}

// signInRefused records a sign-in the access check refused: logged at info and audited.
func (d *Dashboard) signInRefused(ctx context.Context, userID snowflake.ID) {
	d.log.InfoContext(ctx, "sign-in refused", slog.String("user_id", userID.String()))
	d.audit(ctx, auditEntry{
		userID: userID, via: AuditDashboard, method: http.MethodGet, route: callbackRoute, status: http.StatusSeeOther,
		summary: d.serverText(msgAuditSignInRefused()), at: d.now(),
	})
}

// lookup finds the request's live session and records it in the request's state; a request
// without one is refused 401 unauthenticated. It changes nothing: the user is named for the
// audit and seen_at moved only once the request passes CSRF (admit).
func (d *Dashboard) lookup(r *http.Request) (*session, *webapi.Error) {
	token, ok := d.cookieToken(r)
	if !ok {
		return nil, notSignedIn()
	}
	now := d.now()
	hash := tokenHash(token)
	row, found, err := d.store.liveSession(r.Context(), hash, now, now.Add(-sessionIdle))
	if err != nil {
		return nil, d.storeFailed(r, "find session", err)
	}
	if !found {
		return nil, notSignedIn()
	}
	s := &session{token: token, hash: hash, row: row, staff: Staff{
		Name: row.name, Username: row.username, Avatar: row.avatar, Admin: row.admin,
		RoleIDs: row.roleIDs, Permissions: row.permissions, Owner: row.owner, TimeoutUntil: row.timeoutUntil,
	}}
	stateOf(r).session = s
	return s, nil
}

// admit records a session that passed CSRF: its user is named for the audit row, and seen_at
// moves for a change or a request a person is behind (ActiveHeader), at most once per touchEvery
// (a failed touch only shortens the idle time left).
func (d *Dashboard) admit(r *http.Request, k webapi.Kind, s *session) {
	stateOf(r).userID = s.row.userID
	now := d.now()
	active := k == webapi.KindChange || r.Header.Get(ActiveHeader) == "1"
	if !active || now.Sub(s.row.seenAt) < touchEvery {
		return
	}
	if err := d.store.touchSession(r.Context(), s.hash, now, now.Add(-touchEvery)); err != nil && r.Context().Err() == nil {
		d.log.WarnContext(r.Context(), "touch session", slog.String("request_id", stateOf(r).id), slog.Any("err", err))
	}
}

// signOut deletes the request's session and clears its cookie.
func (d *Dashboard) signOut(ctx context.Context, w http.ResponseWriter, s *session) error {
	if err := d.store.deleteSession(ctx, s.hash); err != nil {
		return err
	}
	if err := setCookie(w, d.cfg.cookie(sessionCookie, "", 0)); err != nil {
		return err
	}
	d.log.InfoContext(ctx, "signed out", slog.String("user_id", s.row.userID.String()))
	return nil
}

// clearSessionCookie drops a session cookie the request carries but no live session backs.
func (d *Dashboard) clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	if _, err := r.Cookie(d.cfg.cookieName(sessionCookie)); err != nil {
		return
	}
	if err := setCookie(w, d.cfg.cookie(sessionCookie, "", 0)); err != nil {
		d.log.ErrorContext(r.Context(), "clear session cookie", slog.Any("err", err))
	}
}

// sweep is the sweep job's run: it deletes sessions past their absolute end or idle. A failure
// is logged and the next run tries again; at shutdown (ctx ended) it is expected and not logged.
func (d *Dashboard) sweep(ctx context.Context) error {
	now := d.now()
	n, err := d.store.sweepSessions(ctx, now, now.Add(-sessionIdle))
	if err != nil {
		if ctx.Err() == nil {
			d.log.ErrorContext(ctx, "sweep sessions", slog.Any("err", err))
		}
		return nil
	}
	if n > 0 {
		d.log.InfoContext(ctx, "swept sessions", slog.Int64("rows", n))
	}
	return nil
}

// sessionCount is the Sessions field of Health: the live sessions, "1000+" at the cap,
// "unknown" when the count fails.
func (d *Dashboard) sessionCount(ctx context.Context, now time.Time) core.Value {
	n, err := d.store.countSessions(ctx, now, now.Add(-sessionIdle), sessionCountCap)
	switch {
	case err != nil:
		if ctx.Err() == nil {
			d.log.WarnContext(ctx, "count sessions", slog.Any("err", err))
		}
		return msgHealthSessionsUnknown()
	case n >= sessionCountCap:
		return msgHealthSessionsMany(sessionCountCap)
	default:
		return core.Count(n)
	}
}

func notSignedIn() *webapi.Error {
	return &webapi.Error{Status: http.StatusUnauthorized, Code: webapi.CodeUnauthenticated}
}

// statusClientClosed is the status recorded for a request whose client went away before an
// answer was written (nginx's 499); nothing is sent.
const statusClientClosed = 499

// storeFailed turns a failure of the dashboard's own storage (op names the step) into the
// request's refusal: a client that went away gets nothing (statusClientClosed, debug log);
// anything else is logged at error with the request ID and answered 500 internal.
func (d *Dashboard) storeFailed(r *http.Request, op string, err error) *webapi.Error {
	attrs := []slog.Attr{slog.String("request_id", stateOf(r).id), slog.String("op", op), slog.Any("err", err)}
	if errors.Is(err, context.Canceled) && r.Context().Err() != nil {
		d.log.LogAttrs(r.Context(), slog.LevelDebug, "api request cancelled", attrs...)
		return &webapi.Error{Status: statusClientClosed}
	}
	d.log.LogAttrs(r.Context(), slog.LevelError, "dashboard request failed", attrs...)
	return &webapi.Error{Status: http.StatusInternalServerError, Code: webapi.CodeInternal}
}
