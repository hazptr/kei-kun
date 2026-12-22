package dashboard_test

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/access/accesstest"
	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// fakeDiscord is Discord's OAuth2 side: authorize (the test plays the browser and the consent
// screen), the token endpoint checking Basic auth, the code, the redirect URI and the PKCE
// verifier against the challenge, and /users/@me with the bearer token.
type fakeDiscord struct {
	t        *testing.T
	srv      *httptest.Server
	clientID string
	redirect string

	mu          sync.Mutex
	grants      map[string]*grant // by code
	tokens      map[string]snowflake.ID
	tokenCalls  int
	meCalls     int
	tokenStatus int    // answer the token endpoint with this status (0: normally)
	tokenError  string // and this OAuth2 error code
	meStatus    int    // answer /users/@me with this status (0: normally)
	tokenDelay  time.Duration
	issued      []string // codes and states handed out
	verifiers   []string // code_verifiers received
}

type grant struct {
	challenge, redirect string
	user                snowflake.ID
	used                bool
}

func newFakeDiscord(t *testing.T, baseURL string) *fakeDiscord {
	t.Helper()
	f := &fakeDiscord{
		t: t, clientID: testClientID.String(), redirect: baseURL + "/auth/callback",
		grants: map[string]*grant{}, tokens: map[string]snowflake.ID{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/oauth2/token", f.token)
	mux.HandleFunc("GET /api/v10/users/@me", f.me)
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

// authorize checks the consent screen's URL the dashboard redirected to and, as Discord does
// once the user agrees, issues a code for user bound to the URL's challenge. It returns the
// code and the state to send back.
func (f *fakeDiscord) authorize(loc string, user snowflake.ID) (code, state string) {
	f.t.Helper()
	u, err := url.Parse(loc)
	if err != nil {
		f.t.Fatal(err)
	}
	q := u.Query()
	if got := u.Scheme + "://" + u.Host + u.Path; got != f.srv.URL+"/oauth2/authorize" {
		f.t.Errorf("authorize URL %s", got)
	}
	for k, want := range map[string]string{
		"response_type": "code", "client_id": f.clientID, "scope": "identify", "redirect_uri": f.redirect,
		"code_challenge_method": "S256", "prompt": "none",
	} {
		if got := q.Get(k); got != want {
			f.t.Errorf("authorize %s = %q, want %q", k, got, want)
		}
	}
	if s, err := base64.RawURLEncoding.DecodeString(q.Get("state")); err != nil || len(s) != 32 {
		f.t.Errorf("state %q: want 32 random bytes", q.Get("state"))
	}
	if len(q.Get("code_challenge")) != 43 {
		f.t.Errorf("code_challenge %q", q.Get("code_challenge"))
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	code = rand.Text()
	f.grants[code] = &grant{challenge: q.Get("code_challenge"), redirect: q.Get("redirect_uri"), user: user}
	f.issued = append(f.issued, code, q.Get("state"))
	return code, q.Get("state")
}

func oauthError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `{"error":%q}`, code)
}

func (f *fakeDiscord) token(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tokenCalls++
	time.Sleep(f.tokenDelay)
	if v := r.PostFormValue("code_verifier"); v != "" {
		f.verifiers = append(f.verifiers, v)
	}
	if f.tokenStatus != 0 {
		oauthError(w, f.tokenStatus, f.tokenError)
		return
	}
	id, secret, ok := r.BasicAuth()
	if !ok || id != f.clientID || secret != testSecret {
		oauthError(w, http.StatusUnauthorized, "invalid_client")
		return
	}
	if err := r.ParseForm(); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	g, ok := f.grants[r.PostForm.Get("code")]
	if r.PostForm.Get("grant_type") != "authorization_code" || r.PostForm.Has("client_secret") {
		oauthError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	if !ok || g.used {
		oauthError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	g.used = true // single use, also when the rest is wrong
	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	if base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge || r.PostForm.Get("redirect_uri") != g.redirect {
		oauthError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	tok := rand.Text()
	f.tokens[tok] = g.user
	w.Header().Set("Content-Type", "application/json")
	_, _ = fmt.Fprintf(w, `{"access_token":%q,"token_type":"Bearer","expires_in":604800,"refresh_token":"r","scope":"identify"}`, tok)
}

func (f *fakeDiscord) me(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.meCalls++
	if f.meStatus != 0 {
		w.WriteHeader(f.meStatus)
		return
	}
	user, ok := f.tokens[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = fmt.Fprintf(w, `{"id":"%d","username":"u%d","global_name":null,"avatar":null}`, user, user)
}

func (f *fakeDiscord) set(fn func(f *fakeDiscord)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

func (f *fakeDiscord) calls() (token, me int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tokenCalls, f.meCalls
}

// oauthEnv is a dashboard with the real access check over discordtest.Rest (accessGuild) and
// sign-in against a fake Discord.
type oauthEnv struct {
	*harness
	discord *fakeDiscord
	rest    *discordtest.Rest
	base    string
	wrap    func(dashboard.Access) dashboard.Access
	proxies string
	header  string
	caps    *accesstest.Access // the access service every restart uses

	mu    sync.Mutex
	seen  []string // every cookie value set or sent
	addrs int      // client addresses handed out (fresh)
}

type oauthOpts struct {
	db      bool                                    // a test database; else every store call fails
	shared  *accesstest.Doc                         // the access document; nil: staffAccess
	invalid bool                                    // no valid access document: owner and Administrators only
	baseURL string                                  // "": http://localhost:8080
	wrap    func(dashboard.Access) dashboard.Access // wraps the access check
	proxies string                                  // DASHBOARD_TRUSTED_PROXIES
	header  string                                  // DASHBOARD_REAL_IP_HEADER
}

func newOAuthEnv(t *testing.T, o oauthOpts) *oauthEnv {
	t.Helper()
	if o.baseURL == "" {
		o.baseURL = "http://" + testHost
	}
	h := &harness{t: t, logs: &logs{}, clock: newClock()}
	h.host = strings.TrimPrefix(strings.TrimPrefix(o.baseURL, "https://"), "http://")
	var dbtx db.DBTX = noDB{}
	if o.db {
		h.pool = testdb.Pool(t)
		dbtx = h.pool
	}
	e := &oauthEnv{harness: h, rest: accessGuild(), base: o.baseURL, wrap: o.wrap, proxies: o.proxies, header: o.header}
	e.discord = newFakeDiscord(t, o.baseURL)
	e.caps = testCaps(t, staffAccess())
	switch {
	case o.invalid:
		e.caps = accesstest.Invalid(t, accesstest.Declaring("dashboard", dashboard.Capabilities(), nil))
	case o.shared != nil:
		e.caps = testCaps(t, o.shared)
	}
	e.d = e.restart(dbtx)
	t.Cleanup(e.checkLogs)
	return e
}

// checkLogs fails the test if any log record holds the client secret, a code, a state, a
// token, a verifier or a cookie value.
func (e *oauthEnv) checkLogs() {
	e.discord.mu.Lock()
	secrets := slices.Concat([]string{testSecret}, e.discord.issued, e.discord.verifiers)
	for tok := range e.discord.tokens {
		secrets = append(secrets, tok)
	}
	e.discord.mu.Unlock()
	e.mu.Lock()
	secrets = append(secrets, e.seen...)
	e.mu.Unlock()
	e.logs.mu.Lock()
	defer e.logs.mu.Unlock()
	for _, r := range e.logs.all {
		line := r.msg + fmt.Sprint(r.attrs)
		for _, s := range secrets {
			if len(s) >= 8 && strings.Contains(line, s) {
				e.t.Errorf("log %q holds a secret, code, state, token, verifier or cookie", line)
			}
		}
	}
}

// restart builds a new dashboard on the same Discord, database and clock: a new process.
func (e *oauthEnv) restart(dbtx db.DBTX) *dashboard.Dashboard {
	e.t.Helper()
	cfg, err := dashboard.ParseConfig(dashboard.Vars{
		BaseURL: e.base, Listen: "127.0.0.1:0", WebDir: fixture(e.t),
		ClientSecret: testSecret, TrustedProxies: e.proxies, RealIPHeader: e.header,
	})
	if err != nil {
		e.t.Fatal(err)
	}
	access := dashboard.NewAccess(e.rest, testGuild)
	if e.wrap != nil {
		access = e.wrap(access)
	}
	deps := testDeps(e.t, slog.New(logHandler{l: e.logs}), dbtx, access)
	deps.Now, deps.Caps = e.clock.Now, e.caps
	d, err := dashboard.New(cfg, deps)
	if err != nil {
		e.t.Fatal(err)
	}
	dashboard.SetDiscord(d, e.discord.srv.URL)
	return d
}

// get sends a GET with cks from the default client address.
func (e *oauthEnv) get(target string, cks ...*http.Cookie) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.send(e.t.Context(), "192.0.2.1:1234", target, cks...)
}

// send sends a GET on ctx from addr with cks, remembering every cookie value for checkLogs.
func (e *oauthEnv) send(ctx context.Context, addr, target string, cks ...*http.Cookie) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.sendWith(ctx, addr, nil, target, cks...)
}

// sendWith is send with the request headers hdr.
func (e *oauthEnv) sendWith(ctx context.Context, addr string, hdr http.Header, target string, cks ...*http.Cookie,
) *httptest.ResponseRecorder {
	e.t.Helper()
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	r.Host = e.host
	r.RemoteAddr = addr
	for k, vs := range hdr {
		r.Header[k] = vs
	}
	for _, ck := range cks {
		if ck != nil {
			r.AddCookie(ck)
			e.remember(ck.Value)
		}
	}
	rec := httptest.NewRecorder()
	dashboard.Handler(e.d).ServeHTTP(rec, r)
	for _, ck := range rec.Result().Cookies() {
		e.remember(ck.Value)
	}
	return rec
}

func (e *oauthEnv) remember(v string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.seen = append(e.seen, v)
}

// fresh is a client address no request came from yet.
func (e *oauthEnv) fresh() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.addrs++
	return fmt.Sprintf("10.%d.%d.1:4000", e.addrs/250, e.addrs%250)
}

// cookieNamed is the cookie resp sets named name, or __Host-name.
func cookieNamed(rec *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == name || ck.Name == "__Host-"+name {
			return ck
		}
	}
	return nil
}

// login starts a sign-in landing on next: the login cookie and Discord's consent URL.
func (e *oauthEnv) login(next string) (*http.Cookie, string) {
	e.t.Helper()
	target := "/auth/login"
	if next != "" {
		target += "?next=" + url.QueryEscape(next)
	}
	resp := e.send(e.t.Context(), e.fresh(), target) // no start limit in the way
	if resp.Code != http.StatusSeeOther {
		e.t.Fatalf("login: status %d", resp.Code)
	}
	ck := cookieNamed(resp, "kei_login")
	if ck == nil {
		e.t.Fatal("login: no login cookie")
	}
	return ck, resp.Header().Get("Location")
}

// callback sends Discord's redirect back with code and state, from a fresh client address
// (no backoff in the way).
func (e *oauthEnv) callback(code, state string, cks ...*http.Cookie) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.send(e.t.Context(), e.fresh(), callbackURL(code, state), cks...)
}

func callbackURL(code, state string) string {
	return "/auth/callback?" + url.Values{"code": {code}, "state": {state}, "iss": {"https://discord.com"}}.Encode()
}

// signIn runs the whole flow for user, landing on next.
func (e *oauthEnv) signIn(user snowflake.ID, next string, cks ...*http.Cookie) *httptest.ResponseRecorder {
	e.t.Helper()
	ck, loc := e.login(next)
	code, state := e.discord.authorize(loc, user)
	return e.callback(code, state, append([]*http.Cookie{ck}, cks...)...)
}

// dropsSession checks that a callback cleared the session cookie the browser sent.
func dropsSession(t *testing.T, name string, resp *httptest.ResponseRecorder) {
	t.Helper()
	if ck := cookieNamed(resp, "kei_session"); ck == nil || ck.MaxAge >= 0 {
		t.Errorf("%s: session cookie not cleared: %v", name, ck)
	}
}

// lands checks a callback's answer: 303 to want, the login cookie cleared.
func lands(t *testing.T, name string, resp *httptest.ResponseRecorder, want string) {
	t.Helper()
	if resp.Code != http.StatusSeeOther || resp.Header().Get("Location") != want {
		t.Errorf("%s: %d to %q, want 303 to %q", name, resp.Code, resp.Header().Get("Location"), want)
	}
	if ck := cookieNamed(resp, "kei_login"); ck == nil || ck.MaxAge >= 0 {
		t.Errorf("%s: login cookie not cleared: %v", name, ck)
	}
	if resp.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("%s: Cache-Control %q", name, resp.Header().Get("Cache-Control"))
	}
}

// TestLoginRedirect: /auth/login seals its state into a 10-minute HttpOnly cookie and sends the
// browser to Discord with PKCE S256, scope identify and prompt=none; each login is new.
func TestLoginRedirect(t *testing.T) {
	t.Parallel()
	for _, base := range []string{"http://" + testHost, "https://" + testHost} {
		e := newOAuthEnv(t, oauthOpts{baseURL: base})
		resp := e.get("/auth/login?next=%2Fm%2Fsettings")
		if resp.Code != http.StatusSeeOther || resp.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: %d, Cache-Control %q", base, resp.Code, resp.Header().Get("Cache-Control"))
		}
		name := "kei_login"
		if strings.HasPrefix(base, "https") {
			name = "__Host-kei_login"
		}
		ck := cookieNamed(resp, name)
		if ck == nil || ck.Name != name || !ck.HttpOnly || ck.Path != "/" || ck.SameSite != http.SameSiteLaxMode ||
			ck.MaxAge != 600 || ck.Secure != strings.HasPrefix(base, "https") || ck.Domain != "" {
			t.Fatalf("%s: login cookie %+v", base, ck)
		}
		if strings.Contains(ck.Value, "m/settings") {
			t.Errorf("%s: login cookie readable", base)
		}
		e.discord.authorize(resp.Header().Get("Location"), staffID) // checks every parameter
		_, again := e.login("")
		u1, _ := url.Parse(resp.Header().Get("Location"))
		u2, _ := url.Parse(again)
		if u1.Query().Get("state") == u2.Query().Get("state") || u1.Query().Get("code_challenge") == u2.Query().Get("code_challenge") {
			t.Errorf("%s: state or challenge repeated across logins", base)
		}
		if token, me := e.discord.calls(); token != 0 || me != 0 {
			t.Errorf("%s: login called Discord", base)
		}
	}
}

// TestLoginLimited: one client address starts 10 sign-ins a minute; the 11th is busy with no
// cookie, while other addresses still start.
func TestLoginLimited(t *testing.T) {
	t.Parallel()
	e := newOAuthEnv(t, oauthOpts{})
	for i := range 10 {
		if resp := e.get("/auth/login"); resp.Code != http.StatusSeeOther || cookieNamed(resp, "kei_login") == nil {
			t.Fatalf("start %d: %d", i+1, resp.Code)
		}
	}
	resp := e.get("/auth/login")
	if resp.Header().Get("Location") != "/?signin=busy" || cookieNamed(resp, "kei_login") != nil {
		t.Errorf("11th start: %d to %q", resp.Code, resp.Header().Get("Location"))
	}
	e.login("") // another address
	e.clock.advance(time.Minute)
	if resp := e.get("/auth/login"); cookieNamed(resp, "kei_login") == nil {
		t.Error("refused in the next minute")
	}
}

// TestSignIn: staff sign in, landing on next with a new session; Admin comes from the owner
// and Administrator.
func TestSignIn(t *testing.T) {
	t.Parallel()
	e := newOAuthEnv(t, oauthOpts{db: true, shared: staffAccess()})
	ck, loc := e.login("/m/settings?group=antispam#top")
	code, state := e.discord.authorize(loc, staffID)
	resp := e.callback(code, state, ck)
	lands(t, "staff", resp, "/m/settings?group=antispam")
	sess := cookieNamed(resp, "kei_session")
	if sess == nil {
		t.Fatal("no session cookie")
	}
	me, status := e.me(sess)
	if status != http.StatusOK || me.User.ID != staffID || me.User.Name != "Staff Nick" || me.User.Avatar != "stf" || me.User.Admin {
		t.Errorf("me = %+v, %d", me, status)
	}
	for _, user := range []snowflake.ID{ownerID, adminID} {
		rec := e.signIn(user, "")
		lands(t, "admin", rec, "/")
		if me, _ := e.me(cookieNamed(rec, "kei_session")); me.User.ID != user || !me.User.Admin {
			t.Errorf("user %d: me = %+v, want Admin", user, me)
		}
	}
	// A sign-in with a session cookie still set replaces that session.
	resp = e.signIn(staffID, "//evil.example", sess)
	lands(t, "again", resp, "/")
	if _, status := e.me(sess); status != http.StatusUnauthorized {
		t.Errorf("old session still works: %d", status)
	}
	if n := e.sessions(staffID); n != 1 {
		t.Errorf("staff sessions = %d, want 1", n)
	}
	want := []string{
		"12 GET /auth/callback NULL 303 Signed in", "10 GET /auth/callback NULL 303 Signed in",
		"11 GET /auth/callback NULL 303 Signed in", "12 GET /auth/callback NULL 303 Signed in",
	}
	if got := e.audit(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("audit rows %q, want %q", got, want)
	}
}

// TestTwoLoginsOneBrowser: the second login's cookie replaces the first's, so the first
// callback is expired and the second signs in.
func TestTwoLoginsOneBrowser(t *testing.T) {
	t.Parallel()
	e := newOAuthEnv(t, oauthOpts{db: true, shared: staffAccess()})
	_, locA := e.login("/m/a")
	ckB, locB := e.login("/m/b")
	codeA, stateA := e.discord.authorize(locA, staffID)
	codeB, stateB := e.discord.authorize(locB, staffID)
	lands(t, "first", e.callback(codeA, stateA, ckB), "/?signin=expired")
	lands(t, "second", e.callback(codeB, stateB, ckB), "/m/b")
	if token, _ := e.discord.calls(); token != 1 {
		t.Errorf("token calls %d, want 1", token)
	}
}

// TestSignInRefused: a member who isn't staff, one pending screening and a stranger are
// refused: no session, every session they had deleted, the refusal audited.
func TestSignInRefused(t *testing.T) {
	t.Parallel()
	e := newOAuthEnv(t, oauthOpts{db: true, shared: staffAccess()})
	old, err := dashboard.SignIn(t.Context(), e.d, nil, memberID, dashboard.Staff{Name: "was staff"})
	if err != nil {
		t.Fatal(err)
	}
	for _, user := range []snowflake.ID{memberID, pendingID, strangerID, managerID} {
		resp := e.signIn(user, "/m/settings")
		lands(t, user.String(), resp, "/?signin=denied")
		if cookieNamed(resp, "kei_session") != nil {
			t.Errorf("user %d: session cookie set", user)
		}
		if n := e.sessions(user); n != 0 {
			t.Errorf("user %d: %d sessions", user, n)
		}
	}
	if _, status := e.me(old); status != http.StatusUnauthorized {
		t.Errorf("refused member's old session: %d", status)
	}
	got := strings.Join(e.audit(), "\n")
	for _, user := range []snowflake.ID{memberID, pendingID, strangerID, managerID} {
		if !strings.Contains(got, fmt.Sprintf("%d GET /auth/callback NULL 303 Sign-in refused", user)) {
			t.Errorf("no refusal row for %d:\n%s", user, got)
		}
	}
	if rs := e.logs.find("sign-in refused"); len(rs) != 4 || rs[0].level != slog.LevelInfo || rs[0].attrs["user_id"] != memberID.String() {
		t.Errorf("refusal logs %+v", rs)
	}
}

// TestFailedCallbackDropsSession: a callback this browser started (its login cookie opened and
// held the state) that doesn't sign in ends the session the browser still sends, whoever it
// belongs to: row deleted, cookie cleared.
func TestFailedCallbackDropsSession(t *testing.T) {
	t.Parallel()
	e := newOAuthEnv(t, oauthOpts{db: true, shared: staffAccess()})
	for _, tt := range []struct {
		name string
		run  func(sess *http.Cookie) *httptest.ResponseRecorder
		want string
	}{
		{"refused code", func(sess *http.Cookie) *httptest.ResponseRecorder {
			ck, loc := e.login("")
			_, state := e.discord.authorize(loc, staffID)
			return e.callback("not-a-code", state, ck, sess)
		}, "/?signin=expired"},
		{"cancelled", func(sess *http.Cookie) *httptest.ResponseRecorder {
			ck, loc := e.login("")
			_, state := e.discord.authorize(loc, staffID)
			return e.get("/auth/callback?error=access_denied&state="+url.QueryEscape(state), ck, sess)
		}, "/?signin=cancelled"},
		{"denied", func(sess *http.Cookie) *httptest.ResponseRecorder {
			return e.signIn(memberID, "", sess)
		}, "/?signin=denied"},
		{"Discord failing", func(sess *http.Cookie) *httptest.ResponseRecorder {
			e.discord.set(func(f *fakeDiscord) { f.meStatus = 502 })
			defer e.discord.set(func(f *fakeDiscord) { f.meStatus = 0 })
			return e.signIn(staffID, "", sess)
		}, "/?signin=unavailable"},
	} {
		sess, err := dashboard.SignIn(t.Context(), e.d, nil, adminID, dashboard.Staff{Name: "admin", Admin: true})
		if err != nil {
			t.Fatal(err)
		}
		resp := tt.run(sess)
		lands(t, tt.name, resp, tt.want)
		dropsSession(t, tt.name, resp)
		if _, status := e.me(sess); status != http.StatusUnauthorized {
			t.Errorf("%s: session still works (%d)", tt.name, status)
		}
	}
}

// TestSignInSlowDiscord: Discord answering slowly and the client going away during the check
// still leave the session written, on the writes' own context.
func TestSignInSlowDiscord(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	e := newOAuthEnv(t, oauthOpts{db: true, shared: staffAccess(), wrap: func(a dashboard.Access) dashboard.Access {
		return cancelling{Access: a, cancel: cancel}
	}})
	e.discord.set(func(f *fakeDiscord) { f.tokenDelay = 200 * time.Millisecond })
	ck, loc := e.login("/m/x")
	code, state := e.discord.authorize(loc, staffID)
	resp := e.send(ctx, "192.0.2.1:1234", callbackURL(code, state), ck)
	lands(t, "slow", resp, "/m/x")
	if n := e.sessions(staffID); n != 1 {
		t.Errorf("%d sessions, want 1", n)
	}
	if got := e.audit(); len(got) != 1 || !strings.HasSuffix(got[0], "Signed in") {
		t.Errorf("audit rows %q", got)
	}
}

// cancelling is an access check that ends the request's context once it has answered, as a
// client giving up while Discord was slow.
type cancelling struct {
	dashboard.Access
	cancel context.CancelFunc
}

func (c cancelling) Check(ctx context.Context, id snowflake.ID) (dashboard.Staff, error) {
	st, err := c.Access.Check(ctx, id)
	c.cancel()
	return st, err
}

// TestSignInInvalidAccess: with no valid access document, the owner (without an Administrator
// role) and Administrators still sign in; a staff role counts for nothing.
func TestSignInInvalidAccess(t *testing.T) {
	t.Parallel()
	e := newOAuthEnv(t, oauthOpts{db: true, invalid: true})
	for _, tt := range []struct {
		user snowflake.ID
		want string
	}{{ownerID, "/"}, {adminID, "/"}, {staffID, "/?signin=denied"}} {
		lands(t, tt.user.String(), e.signIn(tt.user, ""), tt.want)
	}
}

// TestSignInReplay: a login cookie is used once: the same callback again answers expired
// without reaching Discord, and the code under a fresh login is refused by Discord.
func TestSignInReplay(t *testing.T) {
	t.Parallel()
	e := newOAuthEnv(t, oauthOpts{db: true, shared: staffAccess()})
	ck, loc := e.login("")
	code, state := e.discord.authorize(loc, staffID)
	lands(t, "first", e.callback(code, state, ck), "/")
	resp := e.callback(code, state, ck)
	lands(t, "replay", resp, "/?signin=expired")
	ck2, loc2 := e.login("")
	_, state2 := e.discord.authorize(loc2, staffID)
	lands(t, "code under another login", e.callback(code, state2, ck2), "/?signin=expired")
	if e.sessions(staffID) != 1 {
		t.Errorf("replay signed in: %d sessions", e.sessions(staffID))
	}
	if token, me := e.discord.calls(); token != 2 || me != 1 {
		t.Errorf("token calls %d, users/@me %d; want 2 and 1", token, me)
	}
}

// TestReplayLockout: replaying one login cookie can't spend the exchange cap: only its first
// callback reaches Discord.
func TestReplayLockout(t *testing.T) {
	t.Parallel()
	e := newOAuthEnv(t, oauthOpts{shared: staffAccess()})
	ck, loc := e.login("")
	_, state := e.discord.authorize(loc, staffID)
	for i := range 40 {
		lands(t, fmt.Sprint("replay ", i), e.callback("not-a-code", state, ck), "/?signin=expired")
	}
	if token, _ := e.discord.calls(); token != 1 {
		t.Errorf("token calls %d, want 1", token)
	}
	// The cap is untouched: a fresh login still exchanges.
	ck2, loc2 := e.login("")
	_, state2 := e.discord.authorize(loc2, staffID)
	lands(t, "fresh", e.callback("not-a-code", state2, ck2), "/?signin=expired")
	if token, _ := e.discord.calls(); token != 2 {
		t.Errorf("token calls %d, want 2", token)
	}
}

// TestCallbackRefusals: the callbacks that never reach Discord, the error parameter, and the
// code of another login (its challenge isn't this verifier's).
func TestCallbackRefusals(t *testing.T) {
	t.Parallel()
	e := newOAuthEnv(t, oauthOpts{shared: staffAccess()})
	for _, tt := range []struct {
		name string
		req  func(code, state string, ck *http.Cookie) (string, *http.Cookie)
		want string
	}{
		{"cancelled", func(_, state string, ck *http.Cookie) (string, *http.Cookie) {
			return "error=access_denied&error_description=x&state=" + url.QueryEscape(state), ck
		}, "/?signin=cancelled"},
		{"other error", func(_, state string, ck *http.Cookie) (string, *http.Cookie) {
			return "error=server_error&state=" + url.QueryEscape(state), ck
		}, "/?signin=unavailable"},
		{"error without the cookie", func(_, state string, _ *http.Cookie) (string, *http.Cookie) {
			return "error=access_denied&state=" + url.QueryEscape(state), nil
		}, "/?signin=expired"},
		{"no cookie", func(code, state string, _ *http.Cookie) (string, *http.Cookie) {
			return "code=" + code + "&state=" + url.QueryEscape(state), nil
		}, "/?signin=expired"},
		{"state mismatch", func(code, state string, ck *http.Cookie) (string, *http.Cookie) {
			return "code=" + code + "&state=" + url.QueryEscape(state+"x"), ck
		}, "/?signin=expired"},
		{"no state", func(code, _ string, ck *http.Cookie) (string, *http.Cookie) { return "code=" + code, ck }, "/?signin=expired"},
		{"no code", func(_, state string, ck *http.Cookie) (string, *http.Cookie) {
			return "state=" + url.QueryEscape(state), ck
		}, "/?signin=expired"},
		{"tampered cookie", func(code, state string, ck *http.Cookie) (string, *http.Cookie) {
			b := []byte(ck.Value)
			b[len(b)/2] ^= 1
			return "code=" + code + "&state=" + url.QueryEscape(state), &http.Cookie{Name: ck.Name, Value: string(b)}
		}, "/?signin=expired"},
		{"cookie of another name", func(code, state string, ck *http.Cookie) (string, *http.Cookie) {
			return "code=" + code + "&state=" + url.QueryEscape(state), &http.Cookie{Name: "kei_session", Value: ck.Value}
		}, "/?signin=expired"},
	} {
		ck, loc := e.login("")
		code, state := e.discord.authorize(loc, staffID)
		query, sent := tt.req(code, state, ck)
		lands(t, tt.name, e.send(t.Context(), e.fresh(), "/auth/callback?"+query, sent), tt.want)
	}
	if token, _ := e.discord.calls(); token != 0 {
		t.Errorf("token endpoint called %d times", token)
	}
	if rs := e.logs.find("sign-in error from Discord"); len(rs) != 1 || rs[0].attrs["error"] != "server_error" {
		t.Errorf("error logs %+v", rs)
	}
	for _, msg := range []string{"sign-in expired", "sign-in cancelled", "sign-in without code"} {
		for _, r := range e.logs.find(msg) {
			if r.level != slog.LevelDebug {
				t.Errorf("%q logged at %v", msg, r.level)
			}
		}
	}
	// Expired: 10 minutes after the login.
	ck, loc := e.login("")
	code, state := e.discord.authorize(loc, staffID)
	e.clock.advance(10 * time.Minute)
	lands(t, "expired", e.callback(code, state, ck), "/?signin=expired")
	if token, _ := e.discord.calls(); token != 0 {
		t.Errorf("token endpoint called for an expired login")
	}
	// Another login's code: the verifier doesn't match its challenge.
	_, locA := e.login("")
	ckB, locB := e.login("")
	codeA, _ := e.discord.authorize(locA, staffID)
	_, stateB := e.discord.authorize(locB, staffID)
	lands(t, "other login's code", e.callback(codeA, stateB, ckB), "/?signin=expired")
	if token, me := e.discord.calls(); token != 1 || me != 0 {
		t.Errorf("token %d, users/@me %d; want 1 and 0", token, me)
	}
	if h := e.d.Health(t.Context()); strings.Contains(healthtest.Problems(&h), "Discord") {
		t.Errorf("a refused code made the row Degraded: %s", healthtest.Text(&h))
	}
}

// TestCallbackAcrossRestart: a login started before a restart doesn't open in the new process.
func TestCallbackAcrossRestart(t *testing.T) {
	t.Parallel()
	e := newOAuthEnv(t, oauthOpts{shared: staffAccess()})
	ck, loc := e.login("/m/settings")
	code, state := e.discord.authorize(loc, staffID)
	e.d = e.restart(noDB{})
	lands(t, "after restart", e.callback(code, state, ck), "/?signin=expired")
	if token, _ := e.discord.calls(); token != 0 {
		t.Errorf("token endpoint called")
	}
}

// TestExchangeCapEndToEnd: the 31st callback in a minute is busy without reaching Discord;
// the next minute exchanges again.
func TestExchangeCapEndToEnd(t *testing.T) {
	t.Parallel()
	e := newOAuthEnv(t, oauthOpts{shared: staffAccess()})
	try := func() *httptest.ResponseRecorder {
		ck, loc := e.login("")
		_, state := e.discord.authorize(loc, staffID)
		return e.callback("not-a-code", state, ck)
	}
	for i := range 30 {
		lands(t, fmt.Sprint("callback ", i+1), try(), "/?signin=expired")
	}
	lands(t, "callback 31", try(), "/?signin=busy")
	if token, _ := e.discord.calls(); token != 30 {
		t.Errorf("token calls = %d, want 30", token)
	}
	e.clock.advance(time.Minute)
	lands(t, "next minute", try(), "/?signin=expired")
	if token, _ := e.discord.calls(); token != 31 {
		t.Errorf("token calls = %d, want 31", token)
	}
}

// TestSignInDiscordFailing: Discord failing at any step lands on unavailable (busy for a 429)
// with no session and the health row Degraded; a client Discord refuses is logged at error;
// another 4xx is the request's fault: expired, logged at debug.
func TestSignInDiscordFailing(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name     string
		setup    func(e *oauthEnv)
		want     string
		degraded bool
	}{
		{"token 500", func(e *oauthEnv) { e.discord.set(func(f *fakeDiscord) { f.tokenStatus = 500 }) }, "/?signin=unavailable", true},
		{"token 429", func(e *oauthEnv) {
			e.discord.set(func(f *fakeDiscord) { f.tokenStatus, f.tokenError = 429, "rate_limited" })
		}, "/?signin=busy", false},
		{"token refuses the client", func(e *oauthEnv) {
			e.discord.set(func(f *fakeDiscord) { f.tokenStatus, f.tokenError = 401, "invalid_client" })
		}, "/?signin=unavailable", true},
		{"token invalid_client as 400", func(e *oauthEnv) {
			e.discord.set(func(f *fakeDiscord) { f.tokenStatus, f.tokenError = 400, "invalid_client" })
		}, "/?signin=unavailable", true},
		{"token invalid_request", func(e *oauthEnv) {
			e.discord.set(func(f *fakeDiscord) { f.tokenStatus, f.tokenError = 400, "invalid_request" })
		}, "/?signin=expired", false},
		{"token unreachable", func(e *oauthEnv) { e.discord.srv.CloseClientConnections(); e.discord.srv.Close() }, "/?signin=unavailable", true},
		{"users/@me 502", func(e *oauthEnv) { e.discord.set(func(f *fakeDiscord) { f.meStatus = 502 }) }, "/?signin=unavailable", true},
		{"users/@me 429", func(e *oauthEnv) { e.discord.set(func(f *fakeDiscord) { f.meStatus = 429 }) }, "/?signin=busy", false},
		{"GetMember 503", func(e *oauthEnv) { e.rest.Fail(discordtest.MethodGetMember, errors.New("503")) }, "/?signin=unavailable", true},
		{"GetGuild 503", func(e *oauthEnv) { e.rest.Fail(discordtest.MethodGetGuild, errors.New("503")) }, "/?signin=unavailable", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newOAuthEnv(t, oauthOpts{shared: staffAccess()})
			ck, loc := e.login("")
			code, state := e.discord.authorize(loc, staffID)
			tt.setup(e)
			resp := e.callback(code, state, ck)
			lands(t, tt.name, resp, tt.want)
			if cookieNamed(resp, "kei_session") != nil {
				t.Error("session cookie set")
			}
			h := e.d.Health(t.Context())
			if got := strings.Contains(healthtest.Problems(&h), "Discord"); got != tt.degraded {
				t.Errorf("Degraded for Discord: %t, want %t (%s)", got, tt.degraded, healthtest.Text(&h))
			}
			if strings.HasPrefix(tt.name, "token invalid_client") || tt.name == "token refuses the client" {
				if rs := e.logs.find("sign-in client refused"); len(rs) != 1 || rs[0].level != slog.LevelError {
					t.Errorf("client refusal logs %+v", rs)
				}
			}
			if tt.name == "token invalid_request" {
				if rs := e.logs.find("sign-in code refused"); len(rs) != 1 || rs[0].level != slog.LevelDebug {
					t.Errorf("refused request logs %+v", rs)
				}
			}
		})
	}
}

// TestUnverifiedCallbackKeepsSession: a callback this browser didn't start (a cross-site
// navigation without the login cookie, a tampered cookie, another state) clears the login
// cookie and lands on expired, but leaves the session valid: a lure page can't sign staff out.
func TestUnverifiedCallbackKeepsSession(t *testing.T) {
	t.Parallel()
	e := newOAuthEnv(t, oauthOpts{db: true, shared: staffAccess()})
	sess, err := dashboard.SignIn(t.Context(), e.d, nil, staffID, dashboard.Staff{Name: "staff", RoleIDs: []snowflake.ID{staffRole}})
	if err != nil {
		t.Fatal(err)
	}
	nav := http.Header{"Sec-Fetch-Dest": {"document"}, "Sec-Fetch-Mode": {"navigate"}, "Sec-Fetch-Site": {"cross-site"}}
	ck, loc := e.login("")
	code, state := e.discord.authorize(loc, staffID)
	tampered := []byte(ck.Value)
	tampered[len(tampered)/2] ^= 1
	for _, tt := range []struct {
		name  string
		query string
		login *http.Cookie
	}{
		{"cross-site navigation without the login cookie", "/auth/callback?code=x&state=y", nil},
		{"tampered login cookie", callbackURL(code, state), &http.Cookie{Name: ck.Name, Value: string(tampered)}},
		{"other state", callbackURL(code, state+"x"), ck},
	} {
		resp := e.sendWith(t.Context(), "198.51.100.7:5000", nav, tt.query, tt.login, sess)
		lands(t, tt.name, resp, "/?signin=expired")
		if c := cookieNamed(resp, "kei_session"); c != nil {
			t.Errorf("%s: session cookie touched: %+v", tt.name, c)
		}
		if _, status := e.me(sess); status != http.StatusOK {
			t.Errorf("%s: session ended (%d)", tt.name, status)
		}
	}
	if token, _ := e.discord.calls(); token != 0 {
		t.Errorf("Discord called %d times", token)
	}
}
