package dashboard_test

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/healthtest"
)

// signInFrom runs the whole flow for user from the client address addr with the headers hdr:
// /auth/login, Discord's consent, /auth/callback. A login that doesn't go to Discord is
// returned as it is.
func (e *oauthEnv) signInFrom(addr string, hdr http.Header, user snowflake.ID) *httptest.ResponseRecorder {
	e.t.Helper()
	resp := e.sendWith(e.t.Context(), addr, hdr, "/auth/login")
	ck := cookieNamed(resp, "kei_login")
	if ck == nil {
		return resp
	}
	code, state := e.discord.authorize(resp.Header().Get("Location"), user)
	return e.sendWith(e.t.Context(), addr, hdr, callbackURL(code, state), ck)
}

// isBlocked checks that addr's /auth/login answers blocked with no cookie and without calling
// Discord.
func (e *oauthEnv) isBlocked(name, addr string, hdr http.Header) {
	e.t.Helper()
	before, _ := e.discord.calls()
	resp := e.sendWith(e.t.Context(), addr, hdr, "/auth/login")
	if resp.Code != http.StatusSeeOther || resp.Header().Get("Location") != "/?signin=blocked" ||
		cookieNamed(resp, "kei_login") != nil {
		e.t.Errorf("%s: login %d to %q, want 303 blocked without a cookie", name, resp.Code, resp.Header().Get("Location"))
	}
	if after, _ := e.discord.calls(); after != before {
		e.t.Errorf("%s: Discord called while blocked", name)
	}
}

// checkNoAddrs fails the test if a log record holds one of addrs.
func (e *oauthEnv) checkNoAddrs(addrs ...string) {
	e.t.Helper()
	e.logs.mu.Lock()
	defer e.logs.mu.Unlock()
	for _, r := range e.logs.all {
		line := r.msg + fmt.Sprint(r.attrs)
		for _, a := range addrs {
			if strings.Contains(line, a) {
				e.t.Errorf("log %q holds the client address %s", line, a)
			}
		}
	}
}

// verifiedFail sends a callback from addr with hdr whose login cookie opens and holds the
// state but carries no code: expired, a failure the backoff counts, without Discord or a
// database. The login starts from a fresh address.
func (e *oauthEnv) verifiedFail(addr string, hdr http.Header) *httptest.ResponseRecorder {
	e.t.Helper()
	ck, loc := e.login("")
	_, state := e.discord.authorize(loc, staffID)
	return e.sendWith(e.t.Context(), addr, hdr, "/auth/callback?state="+url.QueryEscape(state), ck)
}

// refusedCode sends a callback from addr whose login cookie opens and holds the state, with a
// code Discord refuses (invalid_grant): expired after one exchange.
func (e *oauthEnv) refusedCode(addr string, hdr http.Header) *httptest.ResponseRecorder {
	e.t.Helper()
	ck, loc := e.login("")
	_, state := e.discord.authorize(loc, staffID)
	return e.sendWith(e.t.Context(), addr, hdr, callbackURL("not-a-code", state), ck)
}

// startsLogin checks that addr's /auth/login goes to Discord with a login cookie.
func (e *oauthEnv) startsLogin(name, addr string, hdr http.Header) {
	e.t.Helper()
	resp := e.sendWith(e.t.Context(), addr, hdr, "/auth/login")
	if cookieNamed(resp, "kei_login") == nil {
		e.t.Errorf("%s: login %d to %q, want Discord", name, resp.Code, resp.Header().Get("Location"))
	}
}

const (
	abuser    = "198.51.100.7:5000"
	bystander = "203.0.113.9:5000"
)

// TestBackoffEndToEnd: 5 callbacks with a valid login and a code Discord refuses block the
// address for 15 minutes: /auth/login and /auth/callback answer blocked and Discord sees
// nothing more; another address is unaffected; the block is logged once at info without the
// address.
func TestBackoffEndToEnd(t *testing.T) {
	t.Parallel()
	e := newOAuthEnv(t, oauthOpts{shared: staffAccess()})
	for i := range 5 {
		lands(t, fmt.Sprint("refused code ", i+1), e.refusedCode(abuser, nil), "/?signin=expired")
	}
	token, me := e.discord.calls()
	e.isBlocked("after 5 failures", abuser, nil)
	resp := e.refusedCode(abuser, nil)
	lands(t, "callback while blocked", resp, "/?signin=blocked")
	if t2, m2 := e.discord.calls(); t2 != token || m2 != me {
		t.Errorf("Discord called while blocked: token %d->%d, users/@me %d->%d", token, t2, me, m2)
	}
	e.startsLogin("other address", bystander, nil)
	lands(t, "other address's callback", e.refusedCode(bystander, nil), "/?signin=expired")
	if t2, _ := e.discord.calls(); t2 != token+1 {
		t.Errorf("other address's callback: token calls %d, want %d", t2, token+1)
	}
	e.clock.Advance(15*time.Minute - time.Second)
	e.isBlocked("before 15 minutes", abuser, nil)
	e.clock.Advance(time.Second)
	e.startsLogin("after the block", abuser, nil)
	rs := e.logs.find("sign-in blocked")
	if len(rs) != 1 || rs[0].level != slog.LevelInfo || len(rs[0].attrs["client_hash"]) != 12 || rs[0].attrs["block"] != "15m0s" {
		t.Errorf("block logs %+v, want one at info with a 12-digit hash and 15m0s", rs)
	}
	e.checkNoAddrs("198.51.100.7", "203.0.113.9")
}

// TestBackoffSuccessClears: a sign-in drops the address's failures (4, a sign-in and 4 more
// don't block) but keeps its block history (the next block within 24 hours is 30 minutes).
// Needs the database for the sign-ins.
func TestBackoffSuccessClears(t *testing.T) {
	t.Parallel()
	e := newOAuthEnv(t, oauthOpts{db: true, shared: staffAccess()})
	fail := func(n int) {
		t.Helper()
		for i := range n {
			lands(t, fmt.Sprint("refused ", i+1), e.signInFrom(abuser, nil, memberID), "/?signin=denied")
		}
	}
	fail(4)
	lands(t, "sign-in", e.signInFrom(abuser, nil, staffID), "/")
	fail(4)
	lands(t, "sign-in after 8 failures", e.signInFrom(abuser, nil, staffID), "/")
	e.clock.Advance(time.Minute) // past the start limit
	fail(5)
	e.isBlocked("blocked", abuser, nil)
	e.clock.Advance(15 * time.Minute)
	lands(t, "sign-in after the block", e.signInFrom(abuser, nil, staffID), "/")
	fail(5)
	e.clock.Advance(15 * time.Minute)
	e.isBlocked("second block, 30 minutes", abuser, nil)
	e.clock.Advance(15 * time.Minute)
	e.startsLogin("after the second block", abuser, nil)
}

// TestBackoffNotCounted: none of these count, however many: cancels, a Discord error other
// than access_denied, Discord failing, a Discord 429, busy from the exchange cap, callbacks
// without the login cookie, with another state or a tampered cookie, and subresource loads.
func TestBackoffNotCounted(t *testing.T) {
	t.Parallel()
	e := newOAuthEnv(t, oauthOpts{shared: staffAccess()})
	const n = 6
	withCookie := func(name, want string, query func(code, state string) string, hdr http.Header) {
		t.Helper()
		for i := range n {
			ck, loc := e.login("")
			code, state := e.discord.authorize(loc, staffID)
			resp := e.sendWith(t.Context(), abuser, hdr, "/auth/callback?"+query(code, state), ck)
			lands(t, fmt.Sprint(name, " ", i+1), resp, want)
		}
	}
	full := func(c, s string) string { return strings.TrimPrefix(callbackURL(c, s), "/auth/callback?") }
	stateOnly := func(_, s string) string { return "state=" + url.QueryEscape(s) }
	errorParam := func(code string) func(_, s string) string {
		return func(_, s string) string { return "error=" + code + "&state=" + url.QueryEscape(s) }
	}
	withCookie("cancel", "/?signin=cancelled", errorParam("access_denied"), nil)
	withCookie("server_error", "/?signin=unavailable", errorParam("server_error"), nil)
	e.discord.set(func(f *fakeDiscord) { f.meStatus = 502 })
	withCookie("users/@me 502", "/?signin=unavailable", full, nil)
	e.discord.set(func(f *fakeDiscord) { f.meStatus = 0; f.tokenStatus, f.tokenError = 429, "rate_limited" })
	withCookie("token 429", "/?signin=busy", full, nil)
	e.discord.set(func(f *fakeDiscord) { f.tokenStatus, f.tokenError = 0, "" })
	e.clock.Advance(time.Minute)
	for range 30 { // spend the exchange cap from addresses that don't count (private)
		e.refusedCode(e.fresh(), nil)
	}
	withCookie("exchange cap", "/?signin=busy", full, nil)
	image := http.Header{"Sec-Fetch-Dest": {"image"}, "Sec-Fetch-Site": {"cross-site"}}
	withCookie("image", "/?signin=expired", stateOnly, image)
	withCookie("other state", "/?signin=expired", func(_, s string) string { return "state=" + url.QueryEscape(s+"x") }, nil)
	for i := range n {
		lands(t, fmt.Sprint("no cookie ", i+1), e.send(t.Context(), abuser, callbackURL("c", "s")), "/?signin=expired")
		ck, loc := e.login("")
		_, state := e.discord.authorize(loc, staffID)
		b := []byte(ck.Value)
		b[len(b)/2] ^= 1
		lands(t, fmt.Sprint("tampered ", i+1), e.send(t.Context(), abuser, "/auth/callback?state="+url.QueryEscape(state),
			&http.Cookie{Name: ck.Name, Value: string(b)}), "/?signin=expired")
	}
	e.startsLogin("after all of them", abuser, nil)
	if rs := e.logs.find("sign-in blocked"); len(rs) != 0 {
		t.Errorf("blocked: %+v", rs)
	}
}

// TestBackoffUnusableHeader: behind a trusted proxy, callbacks whose header is missing or
// malformed don't count (they would all share the proxy's address); the header problem is
// logged at warn and shown on the health row.
func TestBackoffUnusableHeader(t *testing.T) {
	t.Parallel()
	e := newOAuthEnv(t, oauthOpts{proxies: "198.51.100.0/24", header: "CF-Connecting-IP"})
	for i := range 6 {
		lands(t, fmt.Sprint("missing ", i+1), e.verifiedFail(abuser, nil), "/?signin=expired")
		lands(t, fmt.Sprint("malformed ", i+1), e.verifiedFail(abuser, http.Header{"Cf-Connecting-Ip": {"nope"}}), "/?signin=expired")
	}
	e.startsLogin("proxy's own address", abuser, nil)
	if rs := e.logs.find("client address header unusable"); len(rs) == 0 || rs[0].level != slog.LevelWarn {
		t.Errorf("header logs %+v, want a warning first", rs)
	}
	if h := e.d.Health(t.Context()); !strings.Contains(healthtest.Problems(&h), "Check the client address header") {
		t.Errorf("health %s", healthtest.Text(&h))
	}
}

// TestBackoffLure: a page that makes a staff member's browser hit /auth/callback (images,
// a top-level navigation without the login cookie) can't block their address, and a blocked
// callback never ends the session the browser sends.
func TestBackoffLure(t *testing.T) {
	t.Parallel()
	e := newOAuthEnv(t, oauthOpts{shared: staffAccess()})
	const staff = bystander
	sess := &http.Cookie{Name: "kei_session", Value: "c2Vzc2lvbi10b2tlbi1vZi10aGUtc3RhZmYtbWVtYmVy"}
	image := http.Header{"Sec-Fetch-Dest": {"image"}, "Sec-Fetch-Site": {"cross-site"}, "Sec-Fetch-Mode": {"no-cors"}}
	nav := http.Header{"Sec-Fetch-Dest": {"document"}, "Sec-Fetch-Site": {"cross-site"}, "Sec-Fetch-Mode": {"navigate"}}
	for i := range 20 {
		// The login cookie is SameSite=Lax: a cross-site image or navigation never carries one.
		e.sendWith(t.Context(), staff, image, callbackURL(fmt.Sprint("code", i), fmt.Sprint("state", i)))
		e.sendWith(t.Context(), staff, nav, callbackURL(fmt.Sprint("code", i), fmt.Sprint("state", i)))
		// Even an image request that carried a valid login cookie doesn't count.
		ck, loc := e.login("")
		_, state := e.discord.authorize(loc, staffID)
		e.sendWith(t.Context(), staff, image, "/auth/callback?state="+url.QueryEscape(state), ck, sess)
	}
	e.startsLogin("staff after the lure", staff, nil)
	if token, _ := e.discord.calls(); token != 0 {
		t.Errorf("the lure reached Discord %d times", token)
	}
	// Blocked for real (its own failures): the blocked callback keeps the session cookie.
	for range 5 {
		e.verifiedFail(staff, nil)
	}
	resp := e.verifiedFail(staff, nav)
	lands(t, "blocked", resp, "/?signin=blocked")
	if ck := cookieNamed(resp, "kei_session"); ck != nil {
		t.Errorf("blocked callback touched the session cookie: %+v", ck)
	}
	resp = e.sendWith(t.Context(), staff, image, callbackURL("c", "s"), sess)
	if ck := cookieNamed(resp, "kei_session"); ck != nil || resp.Header().Get("Location") != "/?signin=blocked" {
		t.Errorf("blocked image callback: %q, session cookie %+v", resp.Header().Get("Location"), ck)
	}
}

// TestBackoffOffWithoutProxies: with an https base URL and nobody trusted, the backoff is off
// (every client would share the proxy's address): failures never block, start logs a warning
// and the health row is Degraded. Trusting a proxy turns it on.
func TestBackoffOffWithoutProxies(t *testing.T) {
	t.Parallel()
	e := newOAuthEnv(t, oauthOpts{baseURL: "https://" + testHost, shared: staffAccess()})
	for range 10 {
		lands(t, "failure", e.verifiedFail(abuser, nil), "/?signin=expired")
	}
	e.startsLogin("backoff off", abuser, nil)
	if rs := e.logs.find("sign-in backoff off: trusted proxies not set"); len(rs) != 1 || rs[0].level != slog.LevelWarn {
		t.Errorf("start warnings %+v", rs)
	}
	if rs := e.logs.find("client address"); len(rs) != 1 || rs[0].level != slog.LevelInfo ||
		rs[0].attrs["trusted_proxies"] != "none" || rs[0].attrs["header"] != "X-Forwarded-For" {
		t.Errorf("start info %+v", rs)
	}
	if h := e.d.Health(t.Context()); !strings.Contains(healthtest.Problems(&h), "Trusted proxies not set") {
		t.Errorf("health %q", healthtest.Problems(&h))
	}

	on := newOAuthEnv(t, oauthOpts{baseURL: "https://" + testHost, shared: staffAccess(), proxies: "loopback", header: "CF-Connecting-IP"})
	if rs := on.logs.find("sign-in backoff off: trusted proxies not set"); len(rs) != 0 {
		t.Errorf("warned with trusted proxies: %+v", rs)
	}
	if rs := on.logs.find("client address"); len(rs) != 1 ||
		rs[0].attrs["trusted_proxies"] != "127.0.0.0/8,::1/128" || rs[0].attrs["header"] != "Cf-Connecting-Ip" {
		t.Errorf("start info %+v", rs)
	}
	if h := on.d.Health(t.Context()); strings.Contains(healthtest.Problems(&h), "Trusted proxies") {
		t.Errorf("health %q", healthtest.Problems(&h))
	}
}

// TestBackoffLocalPeer: a loopback or private peer whose address no header replaced stands for
// whoever is behind it, so its failures never count.
func TestBackoffLocalPeer(t *testing.T) {
	t.Parallel()
	e := newOAuthEnv(t, oauthOpts{shared: staffAccess()})
	for _, peer := range []string{"127.0.0.1:41000", "[::1]:41000", "172.18.0.2:41000", "[fd12::2]:41000"} {
		for range 10 {
			lands(t, peer, e.verifiedFail(peer, nil), "/?signin=expired")
		}
		e.startsLogin(peer, peer, nil)
	}
}

// TestBackoffExpiredCounts: a reused state and a refused code count like any verified failure;
// the /64 is one client; blocked callbacks reach neither Discord nor the exchange cap.
func TestBackoffExpiredCounts(t *testing.T) {
	t.Parallel()
	e := newOAuthEnv(t, oauthOpts{shared: staffAccess()})
	const addr = "[2001:db8:1:2::7]:5000"
	ck, loc := e.login("")
	_, state := e.discord.authorize(loc, staffID)
	lands(t, "refused code", e.send(t.Context(), addr, callbackURL("not-a-code", state), ck), "/?signin=expired")
	lands(t, "reused state", e.send(t.Context(), addr, callbackURL("not-a-code", state), ck), "/?signin=expired")
	for i := range 3 {
		lands(t, fmt.Sprint("no code ", i+1), e.verifiedFail(addr, nil), "/?signin=expired")
	}
	e.isBlocked("same /64", "[2001:db8:1:2::99]:5000", nil)
	for range 40 {
		lands(t, "blocked", e.send(t.Context(), addr, callbackURL("not-a-code", state), ck), "/?signin=blocked")
	}
	if token, _ := e.discord.calls(); token != 1 {
		t.Errorf("token calls %d, want 1", token)
	}
	for i := range 29 { // the cap is untouched: 29 exchanges remain for the minute
		lands(t, fmt.Sprint("exchange ", i+2), e.callbackFresh("not-a-code"), "/?signin=expired")
	}
	e.checkNoAddrs("2001:db8:1:2:")
}

// callbackFresh runs a login and a callback with code from fresh addresses.
func (e *oauthEnv) callbackFresh(code string) *httptest.ResponseRecorder {
	e.t.Helper()
	ck, loc := e.login("")
	_, state := e.discord.authorize(loc, staffID)
	return e.callback(code, state, ck)
}

// TestBackoffBehindProxy: behind a trusted proxy each client named in its header has its own
// backoff; a peer outside the trusted range can't name another client.
func TestBackoffBehindProxy(t *testing.T) {
	t.Parallel()
	e := newOAuthEnv(t, oauthOpts{baseURL: "https://" + testHost, shared: staffAccess(), proxies: "loopback", header: "cf-connecting-ip"})
	const proxy = "127.0.0.1:41000"
	bad := http.Header{"Cf-Connecting-Ip": {"198.51.100.7"}}
	good := http.Header{"Cf-Connecting-Ip": {"203.0.113.9"}}
	for i := range 5 {
		lands(t, fmt.Sprint("failure ", i+1), e.verifiedFail(proxy, bad), "/?signin=expired")
	}
	e.isBlocked("abuser through the proxy", proxy, bad)
	e.startsLogin("staff through the proxy", proxy, good)
	e.startsLogin("forged header from a direct peer", "192.0.2.50:5000", bad)
	e.checkNoAddrs("198.51.100.7", "203.0.113.9", "192.0.2.50")
}

// TestBackoffConcurrent: concurrent failing callbacks from one address under -race: the
// address ends blocked and the block is logged once.
func TestBackoffConcurrent(t *testing.T) {
	t.Parallel()
	e := newOAuthEnv(t, oauthOpts{shared: staffAccess()})
	type login struct {
		ck    *http.Cookie
		state string
	}
	logins := make([]login, 40)
	for i := range logins {
		ck, loc := e.login("")
		_, state := e.discord.authorize(loc, staffID)
		logins[i] = login{ck, state}
	}
	var wg sync.WaitGroup
	for _, l := range logins {
		wg.Go(func() {
			e.send(t.Context(), abuser, "/auth/callback?state="+url.QueryEscape(l.state), l.ck)
		})
	}
	wg.Wait()
	e.isBlocked("after concurrent failures", abuser, nil)
	if rs := e.logs.find("sign-in blocked"); len(rs) != 1 {
		t.Errorf("%d block logs, want 1", len(rs))
	}
}
