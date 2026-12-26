package dashboard_test

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// TestCSRFNoSideEffects: a forged request is refused before anything changes: no seen_at
// moved, no access check, no audit row, the session kept.
func TestCSRFNoSideEffects(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "", things())
	ck := h.signIn(60, false)
	seen := h.seenAt(ck)
	h.clock.Advance(10 * time.Minute) // touch and recheck both due
	for _, hdr := range []map[string]string{
		{"Sec-Fetch-Site": "cross-site"},
		{dashboard.CSRFHeader: ""},
		{"Content-Type": "text/plain"},
	} {
		expect(t, "forged", h.do(req{method: "POST", path: "/api/m/things/things", ck: ck, header: hdr}), http.StatusForbidden, "csrf")
	}
	if got := h.seenAt(ck); !got.Equal(seen) {
		t.Errorf("seen_at moved to %v", got)
	}
	if n := h.access.callCount(); n != 0 {
		t.Errorf("%d access checks", n)
	}
	if got := h.audit(); len(got) != 1 { // the sign-in
		t.Errorf("audit %q", got)
	}
}

// TestStaleAdmin: an Administrator who lost Administrator is refused a dashboard.setup change at
// the recheck 31 s on, not served by the member the session was signed in with.
func TestStaleAdmin(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "", things())
	ck := h.signIn(61, true)
	expect(t, "admin patch", h.do(req{method: "PATCH", path: "/api/m/things/things/1", ck: ck}), http.StatusOK, "")
	h.clock.Advance(31 * time.Second) // the fake answers non-admin
	expect(t, "patch after losing admin", h.do(req{method: "PATCH", path: "/api/m/things/things/1", ck: ck}),
		http.StatusForbidden, "missing_capability")
	if n := h.access.callCount(); n != 1 {
		t.Errorf("%d checks", n)
	}
	if me, _ := h.me(ck); me.User.Admin {
		t.Error("me still admin")
	}
}

// TestRecheckPerUser: checks of different users run at once, each with its own outcome.
func TestRecheckPerUser(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "", things())
	refused, allowed := h.signIn(62, false), h.signIn(63, false)
	h.clock.Advance(31 * time.Second)
	release, started := make(chan struct{}), make(chan struct{}, 4)
	h.access.set(func(f *fakeAccess) {
		f.hold, f.started, f.refuse = release, started, map[snowflake.ID]bool{62: true}
	})
	var wg sync.WaitGroup
	codes := map[string]int{}
	var mu sync.Mutex
	for name, ck := range map[string]*http.Cookie{"refused": refused, "allowed": allowed} {
		wg.Go(func() {
			c := h.do(req{method: "POST", path: "/api/m/things/things", ck: ck}).Code
			mu.Lock()
			codes[name] = c
			mu.Unlock()
		})
	}
	for range 2 { // both checks in flight together
		select {
		case <-started:
		case <-time.After(10 * time.Second):
			close(release)
			wg.Wait()
			t.Fatal("the second user's check never started: shared with the first")
		}
	}
	close(release)
	wg.Wait()
	if codes["refused"] != http.StatusUnauthorized || codes["allowed"] != http.StatusOK {
		t.Errorf("codes %v", codes)
	}
}

// TestDiscordBackoff: within 10 s of a check Discord failed, the user's requests due a check
// get 503 without asking Discord again; other users still ask.
func TestDiscordBackoff(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "", things())
	ck, other := h.signIn(64, false), h.signIn(65, false)
	h.access.set(func(f *fakeAccess) { f.err = errors.New("discord 502") })
	h.clock.Advance(31 * time.Second)
	post := func(name string, ck *http.Cookie, status, calls int) {
		t.Helper()
		code := ""
		if status == http.StatusServiceUnavailable {
			code = "discord_unavailable"
		}
		expect(t, name, h.do(req{method: "POST", path: "/api/m/things/things", ck: ck}), status, code)
		if n := h.access.callCount(); n != calls {
			t.Errorf("%s: %d checks, want %d", name, n, calls)
		}
	}
	post("first", ck, 503, 1)
	h.clock.Advance(9 * time.Second)
	post("within 10 s", ck, 503, 1)
	post("another user", other, 503, 2)
	h.access.set(func(f *fakeAccess) { f.err = nil })
	h.clock.Advance(time.Second)
	post("after 10 s", ck, 200, 3)
}

// TestRevokedOnRead: a revocation found by a read is audited with a row of its own.
func TestRevokedOnRead(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "", things())
	ck := h.signIn(66, false)
	h.access.set(func(f *fakeAccess) { f.refuse = map[snowflake.ID]bool{66: true} })
	h.clock.Advance(6 * time.Minute)
	expect(t, "read", h.do(req{method: "GET", path: "/api/m/things/things/1", ck: ck}), http.StatusUnauthorized, "revoked")
	if got := h.audit(); len(got) != 2 || got[1] != "66 GET /api/m/things/things/{id} things 401 Access revoked" {
		t.Errorf("audit %q", got)
	}
}

// TestAbortedChange: a change whose client went away before anything was written is audited
// as 499.
func TestAbortedChange(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	h := newHarness(t, "", provider{name: "things", title: "Things", api: func(r *webapi.Router) {
		webapi.Post(r, "/slow", func(r *http.Request, _ struct{}) (string, error) {
			cancel() // the client goes away mid-request
			<-r.Context().Done()
			return "", r.Context().Err()
		})
	}})
	ck := h.signIn(67, false)
	rec := h.doCtx(ctx, req{method: "POST", path: "/api/m/things/slow", ck: ck})
	if rec.Body.Len() != 0 {
		t.Errorf("answered %d %s", rec.Code, rec.Body)
	}
	if got := h.audit(); len(got) != 2 || got[1] != "67 POST /api/m/things/slow things 499 NULL" {
		t.Errorf("audit %q", got)
	}
}

// TestLookupCancelled: a client gone before its session is read gets nothing and logs no error.
func TestLookupCancelled(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "", things())
	ck := h.signIn(68, false)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	rec := h.doCtx(ctx, req{method: "GET", path: dashboard.PathMe, ck: ck})
	if rec.Body.Len() != 0 {
		t.Errorf("answered %d %s", rec.Code, rec.Body)
	}
	if r := h.logs.find("dashboard request failed"); len(r) != 0 {
		t.Errorf("error log %+v", r)
	}
	if r := h.logs.find("api request cancelled"); len(r) != 1 || r[0].level != slog.LevelDebug {
		t.Errorf("debug log %+v", r)
	}
}

// TestSessionGuild: a session belongs to its guild; another guild's dashboard on the same
// database doesn't find it.
func TestSessionGuild(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "")
	ck := h.signIn(69, false)
	cfg, err := dashboard.ParseConfig(dashboard.Vars{BaseURL: "http://" + testHost, Listen: "127.0.0.1:0", WebDir: fixture(t), ClientSecret: testSecret})
	if err != nil {
		t.Fatal(err)
	}
	deps := testDeps(t, slog.New(slog.DiscardHandler), h.pool, h.access)
	deps.Now, deps.GuildID = h.clock.Now, testGuild+1
	other, err := dashboard.New(cfg, deps)
	if err != nil {
		t.Fatal(err)
	}
	if _, status := h.me(ck); status != http.StatusOK {
		t.Fatalf("own guild: %d", status)
	}
	h.d = other
	if _, status := h.me(ck); status != http.StatusUnauthorized {
		t.Errorf("other guild: %d", status)
	}
	if err := dashboard.Sweep(t.Context(), other); err != nil || h.sessions(69) != 1 {
		t.Errorf("other guild's sweep: %v, %d sessions", err, h.sessions(69))
	}
}
