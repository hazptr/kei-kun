package dashboard_test

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/cache"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/permissions"
)

const setupInvite = "https://discord.com/oauth2/authorize?client_id=1&scope=bot+applications.commands&permissions=8"

// bindingState is the guard's setup state, changeable while served.
type bindingState struct {
	mu            sync.Mutex
	known, public bool
}

func (s *bindingState) SetupState() (known, publicBot bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.known, s.public
}

func (s *bindingState) set(known, public bool) {
	s.mu.Lock()
	s.known, s.public = known, public
	s.mu.Unlock()
}

// setupDeps are the setup variant's dependencies over st, with the bot's user in self.
func setupDeps(tb testing.TB, st *bindingState, self cache.SelfUserCache, c *clock) dashboard.SetupDeps {
	tb.Helper()
	deps := dashboard.SetupDeps{
		Log: slog.New(slog.DiscardHandler), Now: time.Now, State: st, InviteURL: setupInvite,
		SelfCache: self, SelfREST: &fakeSelfREST{err: errNoDiscord}, Locales: i18n.NewLocales(i18ntest.Catalog(tb), core.Fixed(core.Shared{})),
	}
	if c != nil {
		deps.Now = c.Now
	}
	return deps
}

// newSetup is the setup variant on a fixture, listening on listen ("": any port).
func newSetup(tb testing.TB, listen string, deps dashboard.SetupDeps) *dashboard.Dashboard {
	tb.Helper()
	if listen == "" {
		listen = "127.0.0.1:0"
	}
	cfg, err := dashboard.ParseConfig(dashboard.Vars{BaseURL: "http://" + testHost, Listen: listen, WebDir: fixture(tb), ClientSecret: testSecret})
	if err != nil {
		tb.Fatal(err)
	}
	d, err := dashboard.NewSetup(cfg, deps)
	if err != nil {
		tb.Fatal(err)
	}
	return d
}

// newSetupOn is the setup variant on base (http on testHost, or https on dash.example) and the
// host its requests name.
func newSetupOn(tb testing.TB, base string, deps dashboard.SetupDeps) (*dashboard.Dashboard, string) {
	tb.Helper()
	cfg, err := dashboard.ParseConfig(dashboard.Vars{BaseURL: base, WebDir: fixture(tb), ClientSecret: testSecret})
	if err != nil {
		tb.Fatal(err)
	}
	d, err := dashboard.NewSetup(cfg, deps)
	if err != nil {
		tb.Fatal(err)
	}
	return d, strings.TrimPrefix(strings.TrimPrefix(base, "https://"), "http://")
}

// send sends method target to host with ck (nil: none), without a session.
func send(tb testing.TB, d *dashboard.Dashboard, host, method, target string, ck *http.Cookie) *httptest.ResponseRecorder {
	tb.Helper()
	r := httptest.NewRequestWithContext(tb.Context(), method, target, nil)
	r.Host = host
	if ck != nil {
		r.AddCookie(ck)
	}
	rec := httptest.NewRecorder()
	dashboard.Handler(d).ServeHTTP(rec, r)
	return rec
}

// TestNewSetupRefuses: off, or a missing dependency, fails.
func TestNewSetupRefuses(t *testing.T) {
	t.Parallel()
	cfg, err := dashboard.ParseConfig(dashboard.Vars{BaseURL: "http://" + testHost, WebDir: fixture(t), ClientSecret: testSecret})
	if err != nil {
		t.Fatal(err)
	}
	ok := setupDeps(t, &bindingState{}, cache.NewSelfUserCache(), nil)
	if _, err := dashboard.NewSetup(dashboard.Config{}, ok); err == nil {
		t.Error("off: no error")
	}
	for name, mut := range map[string]func(*dashboard.SetupDeps){
		"no logger":  func(d *dashboard.SetupDeps) { d.Log = nil },
		"no state":   func(d *dashboard.SetupDeps) { d.State = nil },
		"no invite":  func(d *dashboard.SetupDeps) { d.InviteURL = "" },
		"no self":    func(d *dashboard.SetupDeps) { d.SelfCache = nil },
		"no selfAPI": func(d *dashboard.SetupDeps) { d.SelfREST = nil },
		"no locales": func(d *dashboard.SetupDeps) { d.Locales = nil },
	} {
		deps := ok
		mut(&deps)
		if _, err := dashboard.NewSetup(cfg, deps); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// TestSetupModeSetupRoute: unbound, GET /api/setup needs no session and says unbound, never in
// the server; the setup link only while known and private; not cached; HEAD answers, POST is
// 405.
func TestSetupModeSetupRoute(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name          string
		known, public bool
		want          string
	}{
		{"not known", false, false, `{"known":false,"bound":false,"publicBot":false,"inServer":false}`},
		{"not known, last answer public", false, true, `{"known":false,"bound":false,"publicBot":true,"inServer":false}`},
		{"private", true, false, `{"known":true,"bound":false,"publicBot":false,"inServer":false,"inviteUrl":"` + setupInvite + `"}`},
		{"public", true, true, `{"known":true,"bound":false,"publicBot":true,"inServer":false}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			d := newSetup(t, "", setupDeps(t, &bindingState{known: tt.known, public: tt.public}, cache.NewSelfUserCache(), nil))
			rec := getSetup(t, d, "192.0.2.1:1234")
			if rec.Code != http.StatusOK || rec.Body.String() != tt.want {
				t.Errorf("%d %s, want %s", rec.Code, rec.Body, tt.want)
			}
			if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
				t.Errorf("Cache-Control %q", cc)
			}
			if sc := rec.Header().Get("Set-Cookie"); sc != "" {
				t.Errorf("Set-Cookie %q", sc)
			}
			if head := doHead(t, d); head.Code != http.StatusOK {
				t.Errorf("HEAD %d", head.Code)
			}
			if rec := do(t, d, http.MethodPost, dashboard.PathSetup, strings.NewReader(`{}`)); rec.Code != http.StatusMethodNotAllowed {
				t.Errorf("POST %d", rec.Code)
			}
		})
	}
}

// TestSetupModeSetupRouteFollowsState: each answer reads the state anew.
func TestSetupModeSetupRouteFollowsState(t *testing.T) {
	t.Parallel()
	st := &bindingState{}
	d := newSetup(t, "", setupDeps(t, st, cache.NewSelfUserCache(), nil))
	if body := getSetup(t, d, "192.0.2.1:1").Body.String(); strings.Contains(body, "inviteUrl") {
		t.Errorf("before: %s", body)
	}
	st.set(true, false)
	if body := getSetup(t, d, "192.0.2.1:1").Body.String(); !strings.Contains(body, setupInvite) {
		t.Errorf("after: %s", body)
	}
}

// TestSetupModeRateLimit: /api/setup keeps its per-address limit; /api/brand its own count.
func TestSetupModeRateLimit(t *testing.T) {
	t.Parallel()
	c := newClock()
	d := newSetup(t, "", setupDeps(t, &bindingState{known: true}, cache.NewSelfUserCache(), c))
	for i := range 60 {
		if rec := getSetup(t, d, "192.0.2.1:1234"); rec.Code != http.StatusOK {
			t.Fatalf("request %d: %d %s", i+1, rec.Code, rec.Body)
		}
	}
	rec := getSetup(t, d, "192.0.2.1:5678")
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "60" ||
		!strings.Contains(rec.Body.String(), `"code":"rate_limited"`) {
		t.Errorf("61st: %d %v %s", rec.Code, rec.Header(), rec.Body)
	}
	if rec := getSetup(t, d, "192.0.2.2:1234"); rec.Code != http.StatusOK {
		t.Errorf("other address: %d", rec.Code)
	}
	if rec := getFrom(t, d, dashboard.PathBrand, "192.0.2.1:1234"); rec.Code != http.StatusOK {
		t.Errorf("brand: %d", rec.Code)
	}
	c.advance(time.Minute)
	if rec := getSetup(t, d, "192.0.2.1:1234"); rec.Code != http.StatusOK {
		t.Errorf("next window: %d", rec.Code)
	}
}

// getFrom sends GET target from addr, without a session.
func getFrom(t *testing.T, d *dashboard.Dashboard, target, addr string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, nil)
	r.Host = testHost
	r.RemoteAddr = addr
	rec := httptest.NewRecorder()
	dashboard.Handler(d).ServeHTTP(rec, r)
	return rec
}

// TestSetupModeOtherAPI: every other /api route, registered on the full dashboard or not, is
// 401 unauthenticated, and a session cookie the browser still sends is cleared, on http and
// https (the __Host- name).
func TestSetupModeOtherAPI(t *testing.T) {
	t.Parallel()
	const want = `{"error":{"code":"unauthenticated","message":"Not signed in.","fields":[]}}`
	for _, tt := range []struct{ base, cookie string }{
		{"http://" + testHost, "kei_session"},
		{"https://dash.example", "__Host-kei_session"},
	} {
		d, host := newSetupOn(t, tt.base, setupDeps(t, &bindingState{known: true}, cache.NewSelfUserCache(), nil))
		for _, rt := range []struct{ method, path string }{
			{http.MethodGet, dashboard.PathMe},
			{http.MethodGet, dashboard.PathStatus},
			{http.MethodPost, dashboard.PathLogout},
			{http.MethodGet, "/api/m/settings/groups"},
			{http.MethodPut, "/api/m/settings/groups/antispam"},
			{http.MethodGet, "/api/nope"},
			{http.MethodDelete, "/api/m/"},
		} {
			where := tt.base + " " + rt.method + " " + rt.path
			rec := send(t, d, host, rt.method, rt.path, &http.Cookie{Name: tt.cookie, Value: "stale"})
			if rec.Code != http.StatusUnauthorized || rec.Body.String() != want {
				t.Errorf("%s: %d %s", where, rec.Code, rec.Body)
			}
			if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
				t.Errorf("%s: Cache-Control %q", where, cc)
			}
			cks := rec.Result().Cookies()
			if len(cks) != 1 || cks[0].Name != tt.cookie || cks[0].Value != "" || cks[0].MaxAge >= 0 {
				t.Errorf("%s: cookies %v", where, cks)
			}
		}
		// Without a session cookie nothing is set.
		if rec := send(t, d, host, http.MethodGet, dashboard.PathMe, nil); rec.Code != http.StatusUnauthorized ||
			rec.Header().Get("Set-Cookie") != "" {
			t.Errorf("%s no cookie: %d %v", tt.base, rec.Code, rec.Header())
		}
		// A path the mux would redirect stays 404, as on the full dashboard.
		if rec := send(t, d, host, http.MethodGet, "/api", nil); rec.Code != http.StatusNotFound {
			t.Errorf("%s /api: %d", tt.base, rec.Code)
		}
	}
}

// TestSetupModeAuth: GET /auth/login and /auth/callback redirect to / with the login cookie
// cleared, on http and https (the __Host- name); other methods aren't redirected.
func TestSetupModeAuth(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ base, cookie string }{
		{"http://" + testHost, "kei_login"},
		{"https://dash.example", "__Host-kei_login"},
	} {
		d, host := newSetupOn(t, tt.base, setupDeps(t, &bindingState{known: true}, cache.NewSelfUserCache(), nil))
		for _, target := range []string{"/auth/login?next=/m/settings", "/auth/callback?code=x&state=y"} {
			where := tt.base + " " + target
			rec := send(t, d, host, http.MethodGet, target, &http.Cookie{Name: tt.cookie, Value: "sealed"})
			if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/" {
				t.Errorf("%s: %d %v", where, rec.Code, rec.Header())
			}
			cks := rec.Result().Cookies()
			if len(cks) != 1 || cks[0].Name != tt.cookie || cks[0].MaxAge >= 0 || cks[0].Value != "" {
				t.Errorf("%s: cookies %v", where, cks)
			}
			if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
				t.Errorf("%s: Cache-Control %q", where, cc)
			}
		}
		rec := send(t, d, host, http.MethodPost, "/auth/login", nil)
		if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Location") != "" || rec.Header().Get("Allow") != "GET, HEAD" {
			t.Errorf("%s POST /auth/login: %d %v", tt.base, rec.Code, rec.Header())
		}
	}
}

// TestSetupModeStatic: the SPA and its files are served with every security header; the host
// check holds.
func TestSetupModeStatic(t *testing.T) {
	t.Parallel()
	d := newSetup(t, "", setupDeps(t, &bindingState{}, cache.NewSelfUserCache(), nil))
	for _, tt := range []struct {
		path   string
		status int
		body   string
	}{
		{"/", http.StatusOK, "<!doctype html>"},
		{"/m/settings", http.StatusOK, "<!doctype html>"},
		{"/assets/app-3f9a1c.js", http.StatusOK, "console.log(1)"},
		{"/assets/missing.js", http.StatusNotFound, ""},
		{"/.env", http.StatusNotFound, ""},
	} {
		rec := do(t, d, http.MethodGet, tt.path, nil)
		if rec.Code != tt.status || !strings.Contains(rec.Body.String(), tt.body) {
			t.Errorf("%s: %d %q", tt.path, rec.Code, rec.Body)
		}
	}
	for _, base := range []string{"http://" + testHost, "https://dash.example"} {
		sd, host := newSetupOn(t, base, setupDeps(t, &bindingState{}, cache.NewSelfUserCache(), nil))
		for _, path := range []string{"/", dashboard.PathSetup, dashboard.PathMe, "/auth/login", "/favicon.png"} {
			h := send(t, sd, host, http.MethodGet, path, nil).Header()
			for _, k := range []string{
				"Content-Security-Policy", "X-Content-Type-Options", "X-Frame-Options", "Referrer-Policy", "Permissions-Policy",
			} {
				if h.Get(k) == "" {
					t.Errorf("%s %s: no %s", base, path, k)
				}
			}
			if h.Get("Cross-Origin-Opener-Policy") != "same-origin" || h.Get("Cross-Origin-Resource-Policy") != "same-origin" {
				t.Errorf("%s %s: COOP %q CORP %q", base, path, h.Get("Cross-Origin-Opener-Policy"), h.Get("Cross-Origin-Resource-Policy"))
			}
			if hsts := h.Get("Strict-Transport-Security"); strings.HasPrefix(base, "https") != (hsts == "max-age=63072000") {
				t.Errorf("%s %s: HSTS %q", base, path, hsts)
			}
		}
	}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, dashboard.PathSetup, nil)
	r.Host = "evil.example"
	rec := httptest.NewRecorder()
	dashboard.Handler(d).ServeHTTP(rec, r)
	if rec.Code != http.StatusMisdirectedRequest {
		t.Errorf("wrong host: %d", rec.Code)
	}
}

// TestSetupModeBrand: /api/brand and /favicon.png show the bot's user, as on the full dashboard.
func TestSetupModeBrand(t *testing.T) {
	t.Parallel()
	self := cache.NewSelfUserCache()
	self.SetSelfUser(botUser("kei", "abc"))
	d := newSetup(t, "", setupDeps(t, &bindingState{}, self, nil))
	rec := do(t, d, http.MethodGet, dashboard.PathBrand, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"known":true`) || !strings.Contains(rec.Body.String(), `"avatar":"abc"`) {
		t.Errorf("brand: %d %s", rec.Code, rec.Body)
	}
	rec = do(t, d, http.MethodGet, "/favicon.png", nil)
	if rec.Code != http.StatusFound || !strings.Contains(rec.Header().Get("Location"), "/avatars/1215000000012582914/abc.png") {
		t.Errorf("favicon: %d %v", rec.Code, rec.Header())
	}
}

// TestSetupModeJobsAndHealth: serve and self, no sweep; health without the sessions field.
func TestSetupModeJobsAndHealth(t *testing.T) {
	t.Parallel()
	d := newSetup(t, "", setupDeps(t, &bindingState{}, cache.NewSelfUserCache(), nil))
	names := make([]string, 0, 2)
	for _, j := range d.Jobs() {
		names = append(names, j.Name)
	}
	if !slices.Equal(names, []string{"serve", "self"}) {
		t.Errorf("jobs = %v", names)
	}
	h, addr, err := startHost(t, d)
	if err != nil {
		t.Fatal(err)
	}
	row := healthRow(t, h)
	if row.Health.State != core.StateOK || fieldValue(row.Health, "Listen") != addr.String() ||
		fieldValue(row.Health, "Web directory") == "" || len(row.Health.Fields) != 2 {
		t.Errorf("health: %+v", row.Health)
	}
	if err := shutdownHost(t, h); err != nil {
		t.Error(err)
	}
}

// fullOn is the full dashboard listening on listen, the bot in the server.
func fullOn(tb testing.TB, listen string) *dashboard.Dashboard {
	tb.Helper()
	cfg, err := dashboard.ParseConfig(dashboard.Vars{BaseURL: "http://" + testHost, Listen: listen, WebDir: fixture(tb), ClientSecret: testSecret})
	if err != nil {
		tb.Fatal(err)
	}
	deps := testDeps(tb, slog.New(slog.DiscardHandler), noDB{}, &fakeAccess{})
	deps.Permissions = report{Server: permissions.MembershipIn}
	d, err := dashboard.New(cfg, deps)
	if err != nil {
		tb.Fatal(err)
	}
	return d
}

// TestSetupHandoff: the setup server holds its address until its host stops; the full dashboard
// then listens on the same address and answers bound.
func TestSetupHandoff(t *testing.T) {
	t.Parallel()
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}

	setup := newSetup(t, "", setupDeps(t, &bindingState{known: true}, cache.NewSelfUserCache(), nil))
	sh, addr, err := startHost(t, setup)
	if err != nil {
		t.Fatalf("setup serving on %v, %v", addr, err)
	}
	listen := addr.String() // the setup server holds it until the handover
	base := "http://" + listen
	if status, body, getErr := get(t.Context(), client, base+dashboard.PathSetup); getErr != nil || status != 200 ||
		!strings.Contains(body, `"bound":false`) {
		t.Fatalf("setup: %d %s %v", status, body, getErr)
	}
	if err = shutdownHost(t, sh); err != nil {
		t.Fatal(err)
	}
	waitRefused(t, listen)

	full := fullOn(t, listen)
	fh, addr, err := startHost(t, full)
	if err != nil || addr.String() != listen {
		t.Fatalf("full serving on %v, %v", addr, err)
	}
	if status, body, getErr := get(t.Context(), client, base+dashboard.PathSetup); getErr != nil || status != 200 ||
		body != `{"known":true,"bound":true,"publicBot":false,"inServer":true}` {
		t.Errorf("full: %d %s %v", status, body, getErr)
	}
	if err = shutdownHost(t, fh); err != nil {
		t.Error(err)
	}
}

// TestSetupHandoffPortBusy: with the address still taken, the full dashboard's serve fails,
// Degraded, and listens once the address is free, on the job's backoff.
func TestSetupHandoffPortBusy(t *testing.T) {
	t.Parallel()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listen := ln.Addr().String()
	full := fullOn(t, listen)
	h, _, err := startHost(t, full)
	if err == nil {
		t.Fatal("listened on a taken address")
	}
	if row := healthRow(t, h); row.Health.State != core.StateDegraded || !strings.Contains(row.Health.Detail, "not serving: listen") {
		t.Errorf("health while taken: %+v", row.Health)
	}
	if err = ln.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	addr, err := dashboard.WaitServing(ctx, full)
	if err != nil || addr.String() != listen {
		t.Fatalf("serving on %v, %v", addr, err)
	}
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	if status, _, err := get(t.Context(), client, fmt.Sprintf("http://%s%s", listen, dashboard.PathSetup)); err != nil || status != 200 {
		t.Errorf("after: %d %v", status, err)
	}
	if err := shutdownHost(t, h); err != nil {
		t.Error(err)
	}
}
