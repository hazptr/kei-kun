package dashboard

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"golang.org/x/oauth2"
)

// The sign-in flow (ADR 0006 §6).
const (
	loginLifetime  = 10 * time.Minute // a login started longer ago fails as expired
	stateBytes     = 32
	discordTimeout = 10 * time.Second // the token exchange and /users/@me together
	maxUserBody    = 64 << 10         // the most of /users/@me read
)

// Where a callback lands when it doesn't sign in: the SPA's sign-in screen words each outcome,
// read from the signinParam query key.
const (
	signinParam       = "signin"
	signinCancelled   = "/?signin=cancelled"   // the user cancelled on Discord (access_denied)
	signinExpired     = "/?signin=expired"     // no, a tampered, an expired, a reused or another process's login cookie; a state mismatch; a request Discord refused
	signinDenied      = "/?signin=denied"      // not staff
	signinBusy        = "/?signin=busy"        // the sign-in limits, or Discord's 429
	signinUnavailable = "/?signin=unavailable" // Discord failed, refused the client, or answered another error
	signinBlocked     = "/?signin=blocked"     // too many failed sign-ins from the client address (backoff)
)

// discordBase is the origin of Discord's OAuth2 and API endpoints.
const discordBase = "https://discord.com"

// endpoints are the Discord URLs the sign-in uses: fixed in code (tests point them at a fake).
type endpoints struct {
	authorize, token, me string
}

func discordEndpoints(base string) endpoints {
	return endpoints{
		authorize: base + "/oauth2/authorize",
		token:     base + "/api/oauth2/token",
		me:        base + "/api/v10/users/@me",
	}
}

// oauthConfig is the OAuth2 client: the application ID as client ID, the secret sent by HTTP
// Basic, scope identify, the base URL's callback as redirect URI.
func (d *Dashboard) oauthConfig() *oauth2.Config {
	return &oauth2.Config{
		ClientID:     d.clientID.String(),
		ClientSecret: d.cfg.clientSecret,
		Endpoint: oauth2.Endpoint{
			AuthURL: d.endpoints.authorize, TokenURL: d.endpoints.token, AuthStyle: oauth2.AuthStyleInHeader,
		},
		RedirectURL: d.cfg.BaseURL + callbackRoute,
		Scopes:      []string{"identify"},
	}
}

// login answers GET /auth/login?next=<path>: 303 blocked for a client address the backoff
// blocks; within the sign-in start limits (per client address and overall), a random state, a
// PKCE verifier and the validated next sealed into the login cookie for 10 minutes, then 303
// to Discord's consent screen; past them 303 busy. It stores nothing but the counts and calls
// nothing.
func (d *Dashboard) login(w http.ResponseWriter, r *http.Request) {
	c := d.clientOf(r)
	if d.backoff.blocked(c.key, d.now()) {
		d.log.DebugContext(r.Context(), "sign-in start blocked", slog.String("request_id", stateOf(r).id))
		seeOther(w, signinBlocked)
		return
	}
	if !d.takeLogin(c.key) {
		d.log.DebugContext(r.Context(), "sign-in start limited", slog.String("request_id", stateOf(r).id))
		seeOther(w, signinBusy)
		return
	}
	state := make([]byte, stateBytes)
	_, _ = rand.Read(state) // crypto/rand.Read never fails
	ls := loginState{
		State:    base64.RawURLEncoding.EncodeToString(state),
		Verifier: oauth2.GenerateVerifier(),
		Next:     safeNext(r.URL.Query().Get("next")),
		Expires:  d.now().Add(loginLifetime).Unix(),
	}
	sealed, err := d.seal.seal(ls)
	if err == nil {
		err = setCookie(w, d.cfg.cookie(loginCookie, sealed, loginLifetime))
	}
	if err != nil {
		d.log.ErrorContext(r.Context(), "start sign-in", slog.String("request_id", stateOf(r).id), slog.Any("err", err))
		d.internalError(w, r, stateOf(r).id)
		return
	}
	seeOther(w, d.oauthConfig().AuthCodeURL(ls.State, oauth2.S256ChallengeOption(ls.Verifier),
		oauth2.SetAuthURLParam("prompt", "none")))
}

// maxErrorCode is the most of Discord's error parameter logged.
const maxErrorCode = 64

// callback answers GET /auth/callback. The login cookie is cleared whatever happens. A
// blocked client address lands on blocked before anything else is looked at. The cookie must
// open and hold the state the query carries, else expired; a state used once already is
// expired; then
// Discord's error parameter (access_denied: cancelled; any other: unavailable), the code
// exchanged within the global cap and /users/@me read with the token, which is then dropped;
// the access check decides. Allowed: a new session and 303 to the sealed next. Otherwise 303
// to the sign-in screen with the outcome; once the cookie opened and held the state (this
// browser started the sign-in), the session the browser still sends is ended too, never
// before (a blocked, cookie-less, tampered or other-state callback keeps it). Once the cookie opened and held the state, a denied or expired outcome counts against
// the client address (backoff, within client.countsFailure); a sign-in clears its failures.
func (d *Dashboard) callback(w http.ResponseWriter, r *http.Request) {
	if err := setCookie(w, d.cfg.cookie(loginCookie, "", 0)); err != nil {
		d.log.ErrorContext(r.Context(), "clear login cookie", slog.Any("err", err))
	}
	id := slog.String("request_id", stateOf(r).id)
	c := d.clientOf(r)
	if d.backoff.blocked(c.key, d.now()) {
		d.log.DebugContext(r.Context(), "sign-in callback blocked", id)
		seeOther(w, signinBlocked) // the session stays: a blocked address may be a lure's victim
		return
	}
	q := r.URL.Query()
	ls, ok := d.openLogin(r)
	if !ok || subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(ls.State)) != 1 {
		d.log.DebugContext(r.Context(), "sign-in expired", id)
		d.failSignIn(w, r, c, signinExpired)
		return
	}
	c.verified = true
	if !d.useState(ls) {
		d.log.DebugContext(r.Context(), "sign-in state reused", id)
		d.failSignIn(w, r, c, signinExpired)
		return
	}
	if q.Has("error") {
		if code := q.Get("error"); code != "access_denied" {
			d.log.InfoContext(r.Context(), "sign-in error from Discord", id, slog.String("error", truncate(code, maxErrorCode)))
			d.failSignIn(w, r, c, signinUnavailable)
			return
		}
		d.log.DebugContext(r.Context(), "sign-in cancelled", id)
		d.failSignIn(w, r, c, signinCancelled)
		return
	}
	code := q.Get("code")
	if code == "" {
		d.log.DebugContext(r.Context(), "sign-in without code", id)
		d.failSignIn(w, r, c, signinExpired)
		return
	}
	if !d.takeExchange() {
		d.log.WarnContext(r.Context(), "sign-in busy", id)
		d.failSignIn(w, r, c, signinBusy)
		return
	}
	userID, err := d.identify(r.Context(), code, ls.Verifier)
	if err != nil {
		d.failSignIn(w, r, c, d.signInFailed(r, err))
		return
	}
	d.admitSignIn(w, r, c, userID, ls.Next)
}

// admitSignIn runs the access check for a user Discord identified and ends the callback:
// allowed, a session and 303 to next; refused, every session of the user deleted, the refusal
// audited and 303 denied; Discord failing, 303 unavailable and the health row Degraded. The
// writes run on a context of their own, so a slow Discord leaves them their time.
func (d *Dashboard) admitSignIn(w http.ResponseWriter, r *http.Request, c *client, userID snowflake.ID, next string) {
	ctx, cancel := context.WithTimeout(r.Context(), checkTimeout)
	defer cancel()
	st, err := d.access.Check(ctx, userID)
	wctx, wcancel := context.WithTimeout(context.WithoutCancel(r.Context()), ownWriteTimeout)
	defer wcancel()
	switch {
	case errors.Is(err, ErrRefused):
		if _, delErr := d.store.deleteUserSessions(wctx, userID); delErr != nil {
			d.signInError(w, r, "delete sessions", delErr)
			return
		}
		d.signInRefused(wctx, userID)
		d.failSignIn(w, r, c, signinDenied)
		return
	case err != nil:
		d.noteProblem(&d.discordFailedAt)
		d.log.WarnContext(ctx, "sign-in access check failed", slog.String("request_id", stateOf(r).id),
			slog.String("user_id", userID.String()), slog.Any("err", err))
		d.failSignIn(w, r, c, signinUnavailable)
		return
	}
	if err := d.signIn(wctx, w, r, userID, st); err != nil {
		d.signInError(w, r, "sign in", err)
		return
	}
	d.backoff.succeed(c.key)
	seeOther(w, next)
}

// failSignIn ends a callback from c that doesn't sign in: a failure (isFailure) counted
// against c's address when c may count (client.countsFailure); for a verified callback (this
// browser started the sign-in) the session the browser still sends deleted and its cookie
// cleared; then 303 to loc.
func (d *Dashboard) failSignIn(w http.ResponseWriter, r *http.Request, c *client, loc string) {
	if isFailure(loc) && c.countsFailure() {
		d.noteFailure(r, c.key)
	}
	if c.verified {
		d.dropSession(w, r)
	}
	seeOther(w, loc)
}

// dropSession deletes the session the request's cookie holds, on a context of its own (a
// failure is logged at warn), and clears the cookie.
func (d *Dashboard) dropSession(w http.ResponseWriter, r *http.Request) {
	if token, ok := d.cookieToken(r); ok {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), ownWriteTimeout)
		defer cancel()
		if err := d.store.deleteSession(ctx, tokenHash(token)); err != nil {
			d.log.WarnContext(ctx, "drop session", slog.String("request_id", stateOf(r).id), slog.Any("err", err))
		}
	}
	d.clearSessionCookie(w, r)
}

// signInError answers a callback whose own storage failed: logged at error, the request's
// session dropped, 500.
func (d *Dashboard) signInError(w http.ResponseWriter, r *http.Request, op string, err error) {
	d.log.ErrorContext(r.Context(), "sign-in failed", slog.String("request_id", stateOf(r).id),
		slog.String("op", op), slog.Any("err", err))
	d.dropSession(w, r)
	d.internalError(w, r, stateOf(r).id)
}

// openLogin opens the request's login cookie.
func (d *Dashboard) openLogin(r *http.Request) (loginState, bool) {
	ck, err := r.Cookie(d.cfg.cookieName(loginCookie))
	if err != nil {
		return loginState{}, false
	}
	return d.seal.open(ck.Value, d.now())
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// The ways identify fails.
var (
	errCodeRefused  = errors.New("token endpoint refused the request") // invalid_grant and other 4xx: a used, expired or foreign code
	errDiscordBusy  = errors.New("discord rate limited")               // a 429
	errClientRefuse = errors.New("token endpoint refused the client")  // 401 or invalid_client: the secret or client ID is wrong
)

// identify exchanges code (with the PKCE verifier) for a token and reads the user's ID from
// /users/@me with it, within discordTimeout, on the dashboard's own HTTP client. The token is
// dropped on return: never stored or logged.
func (d *Dashboard) identify(ctx context.Context, code, verifier string) (snowflake.ID, error) {
	ctx, cancel := context.WithTimeout(ctx, discordTimeout)
	defer cancel()
	tok, err := d.oauthConfig().Exchange(context.WithValue(ctx, oauth2.HTTPClient, d.httpClient), code,
		oauth2.VerifierOption(verifier))
	if err != nil {
		return 0, exchangeError(err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.endpoints.me, http.NoBody)
	if err != nil {
		return 0, fmt.Errorf("users/@me request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	resp, err := d.httpClient.Do(req)
	if err != nil {
		return 0, fmt.Errorf("users/@me: %w", redactURLError(err))
	}
	defer func() { _ = resp.Body.Close() }() // read-only; nothing to lose
	switch {
	case resp.StatusCode == http.StatusTooManyRequests:
		return 0, fmt.Errorf("users/@me: %w", errDiscordBusy)
	case resp.StatusCode != http.StatusOK:
		return 0, fmt.Errorf("users/@me: status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxUserBody))
	if err != nil {
		return 0, fmt.Errorf("users/@me: read: %w", err)
	}
	var me struct {
		ID snowflake.ID `json:"id"`
	}
	if err := json.Unmarshal(body, &me); err != nil {
		return 0, fmt.Errorf("users/@me: decode: %w", err)
	}
	if me.ID == 0 {
		return 0, errors.New("users/@me: no user ID")
	}
	return me.ID, nil
}

// exchangeError classifies a failed token exchange without its response body: a 429 is
// errDiscordBusy, a 401 or invalid_client errClientRefuse (the configuration is wrong), any
// other 4xx errCodeRefused (the code is used, expired or not this login's); anything else is
// Discord or the network.
func exchangeError(err error) error {
	var re *oauth2.RetrieveError
	if !errors.As(err, &re) {
		return fmt.Errorf("token exchange: %w", redactURLError(err))
	}
	status := 0
	if re.Response != nil {
		status = re.Response.StatusCode
	}
	code := truncate(re.ErrorCode, maxErrorCode)
	switch {
	case status == http.StatusTooManyRequests:
		return fmt.Errorf("token exchange: %w", errDiscordBusy)
	case status == http.StatusUnauthorized || re.ErrorCode == "invalid_client":
		return fmt.Errorf("token exchange: status %d, %s: %w", status, code, errClientRefuse)
	case status >= 400 && status < 500:
		return fmt.Errorf("token exchange: status %d, %s: %w", status, code, errCodeRefused)
	}
	return fmt.Errorf("token exchange: status %d", status)
}

// redactURLError keeps a transport error's cause without its URL (the endpoints carry nothing
// secret, but no request detail goes in the log).
func redactURLError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return fmt.Errorf("%s: %w", ue.Op, ue.Err)
	}
	return err
}

// signInFailed logs a sign-in identify failed and returns where the callback lands: expired
// for a request Discord refused (logged at debug), busy for a 429, unavailable otherwise, with
// the health row Degraded for a failure on Discord's side or a client Discord refuses (logged
// at error: the configuration is wrong).
func (d *Dashboard) signInFailed(r *http.Request, err error) string {
	attrs := []slog.Attr{slog.String("request_id", stateOf(r).id), slog.Any("err", err)}
	switch {
	case errors.Is(err, errCodeRefused):
		d.log.LogAttrs(r.Context(), slog.LevelDebug, "sign-in code refused", attrs...)
		return signinExpired
	case errors.Is(err, errDiscordBusy):
		d.log.LogAttrs(r.Context(), slog.LevelWarn, "sign-in rate limited", attrs...)
		return signinBusy
	case errors.Is(err, errClientRefuse):
		d.noteProblem(&d.discordFailedAt)
		d.log.LogAttrs(r.Context(), slog.LevelError, "sign-in client refused", attrs...)
		return signinUnavailable
	}
	d.noteProblem(&d.discordFailedAt)
	d.log.LogAttrs(r.Context(), slog.LevelWarn, "sign-in failed on Discord's side", attrs...)
	return signinUnavailable
}

// seeOther redirects with 303 to loc, a URL the dashboard built (Discord's consent screen) or
// a path on this origin.
func seeOther(w http.ResponseWriter, loc string) {
	w.Header().Set("Location", loc)
	w.WriteHeader(http.StatusSeeOther)
}
