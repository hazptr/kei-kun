package dashboard_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/access/accesstest"
	"github.com/hazptr/kei-kun/internal/clocktest"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/logtest"
	"github.com/hazptr/kei-kun/internal/testdb"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// harness is a dashboard on a test database with a fake access check and a settable clock.
type harness struct {
	t      *testing.T
	d      *dashboard.Dashboard
	logs   *logtest.Log
	pool   *pgxpool.Pool
	clock  *clocktest.Clock
	access *fakeAccess
	doc    *accesstest.Doc // the access document in force
	data   *fakeMemberData
	host   string
	webDir string // the built app
}

func newHarness(t *testing.T, baseURL string, providers ...webapi.Provider) *harness {
	t.Helper()
	return newHarnessWith(t, baseURL, nil, providers...)
}

// newHarnessWith is newHarness with its dependencies changed by over (nil: none).
func newHarnessWith(t *testing.T, baseURL string, over func(*dashboard.Deps), providers ...webapi.Provider) *harness {
	t.Helper()
	if baseURL == "" {
		baseURL = "http://" + testHost
	}
	webDir := fixture(t)
	cfg, err := dashboard.ParseConfig(dashboard.Vars{BaseURL: baseURL, Listen: "127.0.0.1:0", WebDir: webDir, ClientSecret: testSecret})
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, logs: &logtest.Log{}, pool: testdb.Pool(t), clock: newClock(), access: &fakeAccess{}, data: &fakeMemberData{}, doc: staffDoc(), webDir: webDir}
	h.host = strings.TrimPrefix(strings.TrimPrefix(baseURL, "https://"), "http://")
	deps := testDeps(t, slog.New(h.logs), h.pool, h.access)
	deps.Now, deps.Caps, deps.MemberData = h.clock.Now, testCaps(t, h.doc), h.data
	if over != nil {
		over(&deps)
	}
	h.d, err = dashboard.New(cfg, deps, providers...)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// signIn signs user in as a member with testStaffRole, or an Administrator without roles.
func (h *harness) signIn(user snowflake.ID, admin bool) *http.Cookie {
	h.t.Helper()
	st := dashboard.Staff{Name: "signed-" + user.String(), Avatar: "av", Admin: admin, RoleIDs: []snowflake.ID{testStaffRole}}
	if admin {
		st.RoleIDs, st.Permissions = nil, discord.PermissionAdministrator
	}
	ck, err := dashboard.SignIn(h.t.Context(), h.d, nil, user, st)
	if err != nil {
		h.t.Fatal(err)
	}
	return ck
}

// req is one request: a session cookie (nil: none), and for unsafe methods a JSON body, the
// session's CSRF token and a same-origin Sec-Fetch-Site unless the test changes them.
type req struct {
	method, path string
	ck           *http.Cookie
	body         string
	header       map[string]string // set after the defaults; "" deletes
}

func (h *harness) do(q req) *httptest.ResponseRecorder {
	h.t.Helper()
	return h.doCtx(h.t.Context(), q)
}

// doCtx is do on ctx.
func (h *harness) doCtx(ctx context.Context, q req) *httptest.ResponseRecorder {
	h.t.Helper()
	var body io.Reader
	if q.method != http.MethodGet && q.method != http.MethodHead {
		if q.body == "" {
			q.body = "{}"
		}
		body = strings.NewReader(q.body)
	}
	r := httptest.NewRequestWithContext(ctx, q.method, q.path, body)
	r.Host = h.host
	if q.ck != nil {
		r.AddCookie(q.ck)
		if body != nil {
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set(dashboard.CSRFHeader, dashboard.CSRFToken(q.ck))
			r.Header.Set("Sec-Fetch-Site", "same-origin")
		}
	}
	for k, v := range q.header {
		if v == "" {
			r.Header.Del(k)
		} else {
			r.Header.Set(k, v)
		}
	}
	rec := httptest.NewRecorder()
	dashboard.Handler(h.d).ServeHTTP(rec, r)
	return rec
}

// expect checks a response's status and, if code is set, its envelope's code.
func expect(t *testing.T, name string, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if rec.Code != status {
		t.Errorf("%s: status %d, want %d (%s)", name, rec.Code, status, rec.Body)
		return
	}
	if code != "" && !strings.Contains(rec.Body.String(), `"code":"`+code+`"`) {
		t.Errorf("%s: body %s, want code %s", name, rec.Body, code)
	}
}

// me asks /api/me as a page's poll does.
func (h *harness) me(ck *http.Cookie) (dashboard.Me, int) {
	h.t.Helper()
	return h.meWith(ck, nil)
}

// meActive asks /api/me with a person behind the request.
func (h *harness) meActive(ck *http.Cookie) (dashboard.Me, int) {
	h.t.Helper()
	return h.meWith(ck, map[string]string{dashboard.ActiveHeader: "1"})
}

func (h *harness) meWith(ck *http.Cookie, header map[string]string) (dashboard.Me, int) {
	h.t.Helper()
	rec := h.do(req{method: "GET", path: dashboard.PathMe, ck: ck, header: header})
	var me dashboard.Me
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &me); err != nil {
			h.t.Fatal(err)
		}
	}
	return me, rec.Code
}

// sessions counts the stored sessions of user.
func (h *harness) sessions(user snowflake.ID) int {
	h.t.Helper()
	var n int
	if err := h.pool.QueryRow(h.t.Context(),
		`SELECT count(*) FROM dashboard_sessions WHERE guild_id = $1 AND user_id = $2`, int64(testGuild), int64(user),
	).Scan(&n); err != nil {
		h.t.Fatal(err)
	}
	return n
}

// seenAt is the stored seen_at of the session ck holds.
func (h *harness) seenAt(ck *http.Cookie) time.Time {
	h.t.Helper()
	var at time.Time
	if err := h.pool.QueryRow(h.t.Context(), `SELECT seen_at FROM dashboard_sessions WHERE token_hash = $1`,
		dashboard.TokenHash(ck)).Scan(&at); err != nil {
		h.t.Fatal(err)
	}
	return at
}

type auditRow struct {
	user    int64
	method  string
	route   string
	section *string
	status  int
	summary *string
	at      time.Time
}

func (r auditRow) String() string {
	str := func(p *string) string {
		if p == nil {
			return "NULL"
		}
		return *p
	}
	return fmt.Sprintf("%d %s %s %s %d %s", r.user, r.method, r.route, str(r.section), r.status, str(r.summary))
}

// audit returns the audit rows in order, as strings.
func (h *harness) audit() []string {
	h.t.Helper()
	rows, err := h.pool.Query(h.t.Context(),
		`SELECT user_id, method, route, section, status, summary, at FROM dashboard_audit WHERE guild_id = $1 ORDER BY id`,
		int64(testGuild))
	if err != nil {
		h.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var r auditRow
		if err := rows.Scan(&r.user, &r.method, &r.route, &r.section, &r.status, &r.summary, &r.at); err != nil {
			h.t.Fatal(err)
		}
		out = append(out, r.String())
	}
	if err := rows.Err(); err != nil {
		h.t.Fatal(err)
	}
	return out
}

func health(h *harness) core.Health { return h.d.Health(h.t.Context()) }

// sessionsOf is how many sessions hl counts.
func sessionsOf(hl core.Health) string { return healthtest.Figure(&hl, "Sessions") }

// TestSession: a sign-in stores only the token's hash, sets the session cookie for the
// session's lifetime, and /api/me answers with the viewer, the CSRF token and the sections.
func TestSession(t *testing.T) {
	t.Parallel()
	for _, base := range []string{"http://" + testHost, "https://dash.example"} {
		h := newHarness(t, base, things())
		ck := h.signIn(7, true)
		wantName := "kei_session"
		if strings.HasPrefix(base, "https") {
			wantName = "__Host-kei_session"
		}
		if ck.Name != wantName || !ck.HttpOnly || ck.Path != "/" || ck.SameSite != http.SameSiteLaxMode ||
			ck.MaxAge != int((7*24*time.Hour).Seconds()) || ck.Secure != strings.HasPrefix(base, "https") {
			t.Errorf("%s: cookie %+v", base, ck)
		}
		raw, err := base64.RawURLEncoding.DecodeString(ck.Value)
		if err != nil || len(raw) != 32 {
			t.Fatalf("token %q: %d bytes, %v", ck.Value, len(raw), err)
		}
		var stored []byte
		if err := h.pool.QueryRow(t.Context(), `SELECT token_hash FROM dashboard_sessions WHERE user_id = 7`).Scan(&stored); err != nil {
			t.Fatal(err)
		}
		if sum := sha256.Sum256(raw); !bytes.Equal(stored, sum[:]) {
			t.Errorf("%s: stored %x, want the token's SHA-256", base, stored)
		}
		me, status := h.me(ck)
		if status != http.StatusOK {
			t.Fatalf("%s: /api/me %d", base, status)
		}
		if me.User.ID != 7 || me.User.Name != "signed-7" || me.User.Avatar != "av" || !me.User.Admin ||
			me.CSRFToken != dashboard.CSRFToken(ck) || me.CSRFToken == "" || strings.Contains(me.CSRFToken, ck.Value) {
			t.Errorf("%s: me %+v", base, me)
		}
		if len(me.Sections) != 1 || me.Sections[0] != (dashboard.Section{Name: "things", Title: "Things", Cap: string(dashboard.CapUse)}) {
			t.Errorf("%s: sections %+v", base, me.Sections)
		}
		if got := sessionsOf(health(h)); got != "1" {
			t.Errorf("%s: Sessions field %q", base, got)
		}
	}
}

// TestSessionExpiry: 24 h without a person behind a request ends a session; those requests keep it
// alive, writing seen_at at most once per 5 minutes; 7 days after sign-in it ends regardless.
func TestSessionExpiry(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "")
	idle := h.signIn(1, false)
	active := h.signIn(2, false)
	signedIn := h.clock.Now()

	h.clock.Advance(4 * time.Minute)
	if _, status := h.meActive(active); status != http.StatusOK {
		t.Fatalf("active at 4 min: %d", status)
	}
	if got := h.seenAt(active); !got.Equal(signedIn) {
		t.Errorf("seen_at written within 5 minutes: %v", got)
	}
	h.clock.Advance(2 * time.Minute)
	if _, status := h.meActive(active); status != http.StatusOK {
		t.Fatalf("active at 6 min: %d", status)
	}
	if got := h.seenAt(active); !got.Equal(h.clock.Now()) {
		t.Errorf("seen_at %v after 6 minutes, want %v", got, h.clock.Now())
	}

	h.clock.Advance(24*time.Hour - 6*time.Minute)
	rec := h.do(req{method: "GET", path: dashboard.PathMe, ck: idle})
	expect(t, "idle 24 h", rec, http.StatusUnauthorized, "unauthenticated")
	if set := rec.Header().Get("Set-Cookie"); !strings.Contains(set, "kei_session=;") || !strings.Contains(set, "Max-Age=0") {
		t.Errorf("idle: cookie not cleared: %q", set)
	}
	if _, status := h.meActive(active); status != http.StatusOK {
		t.Fatalf("active at 24 h: %d", status)
	}
	// A request every 23 h, up to the 7 days.
	end := signedIn.Add(7 * 24 * time.Hour)
	for h.clock.Now().Add(23 * time.Hour).Before(end) {
		h.clock.Advance(23 * time.Hour)
		if _, status := h.meActive(active); status != http.StatusOK {
			t.Fatalf("active at %v: %d", h.clock.Now().Sub(signedIn), status)
		}
	}
	h.clock.Advance(end.Sub(h.clock.Now()) - time.Second)
	if _, status := h.meActive(active); status != http.StatusOK {
		t.Fatalf("active a second before 7 days: %d", status)
	}
	h.clock.Advance(time.Second)
	if _, status := h.meActive(active); status != http.StatusUnauthorized {
		t.Errorf("active at 7 days: %d", status)
	}
}

// TestIdleUnderPolling: a tab nobody uses polls on, moves no seen_at and is signed out after 24 h.
// A change keeps the session without the header, a query or another header value doesn't.
func TestIdleUnderPolling(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "", limited())
	ck := h.signIn(3, false)
	signedIn := h.clock.Now()
	for range 23 {
		h.clock.Advance(time.Hour)
		if _, status := h.me(ck); status != http.StatusOK {
			t.Fatalf("poll at %v: %d", h.clock.Now().Sub(signedIn), status)
		}
	}
	expect(t, "query", h.do(req{method: "POST", path: "/api/m/lim/query", ck: ck}), http.StatusOK, "")
	expect(t, "X-Active: 0", h.do(req{
		method: "GET", path: "/api/m/lim/read", ck: ck, header: map[string]string{dashboard.ActiveHeader: "0"},
	}), http.StatusOK, "")
	if got := h.seenAt(ck); !got.Equal(signedIn) {
		t.Errorf("seen_at moved to %v by polling", got)
	}
	expect(t, "change", h.do(req{method: "POST", path: "/api/m/lim/change", ck: ck}), http.StatusOK, "")
	changed := h.clock.Now()
	if got := h.seenAt(ck); !got.Equal(changed) {
		t.Errorf("seen_at %v after a change, want %v", got, changed)
	}
	h.clock.Advance(24*time.Hour - time.Second)
	if _, status := h.me(ck); status != http.StatusOK {
		t.Fatalf("a second before 24 h: %d", status)
	}
	h.clock.Advance(time.Second)
	if _, status := h.me(ck); status != http.StatusUnauthorized {
		t.Errorf("24 h after the last use: %d", status)
	}
}

// TestAppVersion: /api/me names the built app, the same until index.html changes, "" without one.
func TestAppVersion(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "")
	ck := h.signIn(4, false)
	version := func() string {
		me, status := h.me(ck)
		if status != http.StatusOK {
			t.Fatalf("/api/me: %d", status)
		}
		return me.App
	}
	first := version()
	if first == "" || version() != first {
		t.Fatalf("app %q, then %q", first, version())
	}
	index := filepath.Join(h.webDir, "index.html")
	if err := os.WriteFile(index, []byte(`<script type="module" src="/assets/app-77aa01.js"></script>`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := version(); got == "" || got == first {
		t.Errorf("app %q after a new build, was %q", got, first)
	}
	if err := os.Remove(index); err != nil {
		t.Fatal(err)
	}
	if got := version(); got != "" {
		t.Errorf("app %q without a build", got)
	}
}

// TestSessionRotation: every sign-in gets a new token; the session the browser still sent is
// deleted, another browser's isn't.
func TestSessionRotation(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "")
	first := h.signIn(3, false)
	other := h.signIn(3, false) // another browser
	second, err := dashboard.SignIn(t.Context(), h.d, first, 3, dashboard.Staff{Name: "n", RoleIDs: []snowflake.ID{testStaffRole}})
	if err != nil {
		t.Fatal(err)
	}
	if second.Value == first.Value || other.Value == first.Value {
		t.Fatal("token reused")
	}
	if _, status := h.me(first); status != http.StatusUnauthorized {
		t.Errorf("old session after sign-in: %d", status)
	}
	for name, ck := range map[string]*http.Cookie{"new": second, "other browser": other} {
		if _, status := h.me(ck); status != http.StatusOK {
			t.Errorf("%s session: %d", name, status)
		}
	}
	if n := h.sessions(3); n != 2 {
		t.Errorf("%d sessions, want 2", n)
	}
	// A forged or malformed cookie is no session.
	for _, v := range []string{"", "x", base64.RawURLEncoding.EncodeToString(make([]byte, 32)), second.Value + "A"} {
		if _, status := h.me(&http.Cookie{Name: "kei_session", Value: v}); status != http.StatusUnauthorized {
			t.Errorf("cookie %q: %d", v, status)
		}
	}
}

// TestSweep deletes sessions past their absolute end or idle for 24 h, and no others.
func TestSweep(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "")
	h.signIn(1, false) // reaches 7 days while in use
	h.clock.Advance(time.Hour)
	h.signIn(2, false) // never used again
	h.clock.Advance(6*24*time.Hour + 22*time.Hour)
	h.signIn(3, false)
	if _, err := h.pool.Exec(t.Context(), `UPDATE dashboard_sessions SET seen_at = $1 WHERE user_id = 1`, h.clock.Now()); err != nil {
		t.Fatal(err)
	}
	h.clock.Advance(time.Hour) // user 1 at 7 days
	if err := dashboard.Sweep(t.Context(), h.d); err != nil {
		t.Fatal(err)
	}
	for user, want := range map[snowflake.ID]int{1: 0, 2: 0, 3: 1} {
		if n := h.sessions(user); n != want {
			t.Errorf("user %d: %d sessions, want %d", user, n, want)
		}
	}
	if r := h.logs.Find("swept sessions"); len(r) != 1 || r[0].Attrs["rows"] != "2" {
		t.Errorf("sweep log %+v", r)
	}
	jobs := h.d.Jobs()
	if len(jobs) != 3 || jobs[1].Name != "sweep" || jobs[2].Name != "self" {
		t.Errorf("jobs %+v", jobs)
	}
}

// TestCSRF: unsafe requests need a same-origin fetch, a JSON content type and the session's
// token; GET needs none of them. Query routes are checked like changes.
func TestCSRF(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "", things())
	ck := h.signIn(5, false)
	otherSession := h.signIn(6, false)
	tests := []struct {
		name   string
		q      req
		status int
	}{
		{"post", req{method: "POST", path: "/api/m/things/things", ck: ck}, 200},
		{"query", req{method: "POST", path: "/api/m/things/things/search", ck: ck}, 200},
		{"get without token or origin", req{method: "GET", path: "/api/m/things/things/1", ck: ck}, 200},
		{"no token", req{method: "POST", path: "/api/m/things/things", ck: ck, header: map[string]string{dashboard.CSRFHeader: ""}}, 403},
		{"wrong token", req{method: "POST", path: "/api/m/things/things", ck: ck, header: map[string]string{dashboard.CSRFHeader: "x"}}, 403},
		{"another session's token", req{method: "POST", path: "/api/m/things/things", ck: ck, header: map[string]string{dashboard.CSRFHeader: dashboard.CSRFToken(otherSession)}}, 403},
		{"truncated token", req{method: "POST", path: "/api/m/things/things", ck: ck, header: map[string]string{dashboard.CSRFHeader: dashboard.CSRFToken(ck)[:42]}}, 403},
		{"token with a suffix", req{method: "POST", path: "/api/m/things/things", ck: ck, header: map[string]string{dashboard.CSRFHeader: dashboard.CSRFToken(ck) + "A"}}, 403},
		{"session token itself", req{method: "POST", path: "/api/m/things/things", ck: ck, header: map[string]string{dashboard.CSRFHeader: ck.Value}}, 403},
		{"query without token", req{method: "POST", path: "/api/m/things/things/search", ck: ck, header: map[string]string{dashboard.CSRFHeader: ""}}, 403},
		{"delete without token", req{method: "DELETE", path: "/api/m/things/things/1", ck: ck, header: map[string]string{dashboard.CSRFHeader: ""}}, 403},
		{"form content type", req{method: "POST", path: "/api/m/things/things", ck: ck, header: map[string]string{"Content-Type": "application/x-www-form-urlencoded"}}, 403},
		{"text content type", req{method: "POST", path: "/api/m/things/things", ck: ck, header: map[string]string{"Content-Type": "text/plain"}}, 403},
		{"no content type", req{method: "POST", path: "/api/m/things/things", ck: ck, header: map[string]string{"Content-Type": ""}}, 403},
		{"json with charset", req{method: "POST", path: "/api/m/things/things", ck: ck, header: map[string]string{"Content-Type": "application/json; charset=utf-8"}}, 200},
		{"cross-site fetch", req{method: "POST", path: "/api/m/things/things", ck: ck, header: map[string]string{"Sec-Fetch-Site": "cross-site"}}, 403},
		{"same-site fetch", req{method: "POST", path: "/api/m/things/things", ck: ck, header: map[string]string{"Sec-Fetch-Site": "same-site"}}, 403},
		{"foreign origin", req{method: "POST", path: "/api/m/things/things", ck: ck, header: map[string]string{"Sec-Fetch-Site": "", "Origin": "https://evil.example"}}, 403},
		{"own origin", req{method: "POST", path: "/api/m/things/things", ck: ck, header: map[string]string{"Sec-Fetch-Site": "", "Origin": "http://" + testHost}}, 200},
		{"logout without token", req{method: "POST", path: dashboard.PathLogout, ck: ck, header: map[string]string{dashboard.CSRFHeader: ""}}, 403},
	}
	for _, tt := range tests {
		rec := h.do(tt.q)
		code := ""
		if tt.status == 403 {
			code = "csrf"
		}
		expect(t, tt.name, rec, tt.status, code)
		h.clock.Advance(time.Minute) // a window each: a user's failures log once per window
	}
	if n := len(h.logs.Find("csrf check failed")); n != 15 {
		t.Errorf("%d csrf log records, want 15", n)
	}
	forged := req{method: "POST", path: "/api/m/things/things", ck: ck, header: map[string]string{dashboard.CSRFHeader: "x"}}
	for range 3 {
		expect(t, "forged in one window", h.do(forged), http.StatusForbidden, "csrf")
	}
	if n := len(h.logs.Find("csrf check failed")); n != 16 {
		t.Errorf("%d csrf log records after three in one window, want 16", n)
	}
	if _, status := h.me(ck); status != http.StatusOK {
		t.Errorf("session gone after refusals: %d", status)
	}
}

// TestCSRFMultipart: a route registered with RawOpts.Multipart takes a multipart/form-data body
// through the real session and CSRF checks, which still need the same-origin fetch and the
// token; every other route still refuses one (ADR 0006 §11).
func TestCSRFMultipart(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "", provider{name: "files", title: "Files", api: func(r *webapi.Router) {
		webapi.Raw(r, http.MethodPost, "/upload", func(w http.ResponseWriter, r *http.Request) error {
			f, _, err := r.FormFile("file")
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return nil
			}
			b, _ := io.ReadAll(f)
			_ = webapi.WriteJSON(w, http.StatusCreated, map[string]string{"name": r.FormValue("name"), "file": string(b)})
			return nil
		}, webapi.RawOpts{Multipart: true})
		webapi.Post(r, "/json", func(*http.Request, struct{}) (string, error) { return "ok", nil })
	}})
	ck := h.signIn(5, false)
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if err := mw.WriteField("name", "cat"); err != nil {
		t.Fatal(err)
	}
	fw, err := mw.CreateFormFile("file", "cat.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write([]byte("png bytes")); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	form := map[string]string{"Content-Type": mw.FormDataContentType()}
	with := func(extra map[string]string) map[string]string {
		out := maps.Clone(form)
		maps.Copy(out, extra)
		return out
	}
	upload := req{method: "POST", path: "/api/m/files/upload", ck: ck, body: body.String(), header: form}
	rec := h.do(upload)
	expect(t, "multipart upload", rec, http.StatusCreated, "")
	if got := rec.Body.String(); !strings.Contains(got, `"name":"cat"`) || !strings.Contains(got, `"file":"png bytes"`) {
		t.Errorf("upload answered %s", got)
	}
	for _, tt := range []struct {
		name string
		q    req
	}{
		{"multipart without token", req{method: "POST", path: upload.path, ck: ck, body: upload.body, header: with(map[string]string{dashboard.CSRFHeader: ""})}},
		{"multipart cross-site", req{method: "POST", path: upload.path, ck: ck, body: upload.body, header: with(map[string]string{"Sec-Fetch-Site": "cross-site"})}},
		{"form-urlencoded on the multipart route", req{method: "POST", path: upload.path, ck: ck, body: "name=cat", header: map[string]string{"Content-Type": "application/x-www-form-urlencoded"}}},
		{"multipart on a JSON route", req{method: "POST", path: "/api/m/files/json", ck: ck, body: upload.body, header: form}},
	} {
		expect(t, tt.name, h.do(tt.q), http.StatusForbidden, "csrf")
		h.clock.Advance(time.Minute)
	}
	if _, status := h.me(ck); status != http.StatusOK {
		t.Errorf("session gone after refusals: %d", status)
	}
}

// TestRecheckTiming: reads recheck access after 5 minutes, changes after 30 s, queries never
// force one; an allowed check updates the name and admin flag of every session of the user.
func TestRecheckTiming(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "", things())
	ck := h.signIn(8, false)
	second := h.signIn(8, false)
	step := func(name string, after time.Duration, q req, wantCalls int) {
		t.Helper()
		h.clock.Advance(after)
		q.ck = ck
		expect(t, name, h.do(q), http.StatusOK, "")
		if got := h.access.callCount(); got != wantCalls {
			t.Errorf("%s: %d checks, want %d", name, got, wantCalls)
		}
	}
	get := req{method: "GET", path: "/api/m/things/things/1"}
	query := req{method: "POST", path: "/api/m/things/things/search"}
	post := req{method: "POST", path: "/api/m/things/things"}
	step("read at 4 min", 4*time.Minute, get, 0)
	step("query at 4 min 50 s", 50*time.Second, query, 0)
	step("change at 4 min 50 s", 0, post, 1)
	step("change 30 s later", 30*time.Second, post, 1)
	step("change 31 s later", time.Second, post, 2)
	step("read 4 min later", 4*time.Minute, get, 2)
	step("query 5 min 1 s later", time.Minute+time.Second, query, 3)
	step("read right after", 0, get, 3)
	h.access.set(func(f *fakeAccess) { f.admin = map[snowflake.ID]bool{8: true} })
	step("change 31 s later", 31*time.Second, post, 4)
	me, _ := h.me(second)
	if me.User.Name != "staff-8" || !me.User.Admin || me.User.Avatar != "a1b2" {
		t.Errorf("other session after a recheck: %+v", me.User)
	}
	if h.access.callCount() != 4 {
		t.Errorf("the other session rechecked again: %d", h.access.callCount())
	}
}

// TestRecheckSingleflight: concurrent requests of one user share the check in flight.
func TestRecheckSingleflight(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "", things())
	ck := h.signIn(9, false)
	h.clock.Advance(time.Minute)
	release := make(chan struct{})
	started := make(chan struct{}, 16)
	h.access.set(func(f *fakeAccess) { f.hold, f.started = release, started })
	const n = 8
	var wg sync.WaitGroup
	codes := make([]int, n)
	for i := range n {
		wg.Go(func() { codes[i] = h.do(req{method: "POST", path: "/api/m/things/things", ck: ck}).Code })
	}
	<-started
	// Let the others reach the flight before it ends: they wait on it, never calling Check.
	time.Sleep(100 * time.Millisecond)
	close(release)
	wg.Wait()
	for i, c := range codes {
		if c != http.StatusOK {
			t.Errorf("request %d: %d", i, c)
		}
	}
	if got := h.access.callCount(); got < 1 || got > 2 {
		// Requests that read the session after the first check stored its result skip the
		// check; at most one straggler can start a second flight after the first returned.
		t.Errorf("%d checks for %d concurrent requests", got, n)
	}
}

// TestRecheckRefused: a refused recheck deletes every session of the user, answers 401
// revoked and clears the cookie; other users keep theirs.
func TestRecheckRefused(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "", things())
	ck := h.signIn(10, false)
	h.signIn(10, false)
	h.signIn(11, false)
	h.access.set(func(f *fakeAccess) { f.refuse = map[snowflake.ID]bool{10: true, 11: true} })
	h.clock.Advance(31 * time.Second)
	rec := h.do(req{method: "POST", path: "/api/m/things/things", ck: ck})
	expect(t, "refused", rec, http.StatusUnauthorized, "revoked")
	if !strings.Contains(rec.Header().Get("Set-Cookie"), "Max-Age=0") {
		t.Errorf("cookie not cleared: %q", rec.Header().Get("Set-Cookie"))
	}
	if n := h.sessions(10); n != 0 {
		t.Errorf("%d sessions left", n)
	}
	if n := h.sessions(11); n != 1 {
		t.Errorf("other user: %d sessions", n)
	}
	if r := h.logs.Find("access revoked"); len(r) != 1 || r[0].Attrs["sessions"] != "2" || r[0].Attrs["user_id"] != "10" {
		t.Errorf("log %+v", r)
	}
	if got := h.audit(); len(got) != 4 || got[3] != "10 POST /api/m/things/things things 401 Access revoked" {
		t.Errorf("audit %q", got)
	}
}

// TestRecheckDiscordDown: a recheck Discord fails is 503, keeps the session, degrades the
// health row for 5 minutes, and a later check that works lets the user back in. Reads don't
// recheck until theirs is due; sign-out never does.
func TestRecheckDiscordDown(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "", things())
	ck := h.signIn(12, false)
	h.access.set(func(f *fakeAccess) { f.err = errors.New("discord 502") })
	h.clock.Advance(time.Minute)
	expect(t, "change", h.do(req{method: "POST", path: "/api/m/things/things", ck: ck}),
		http.StatusServiceUnavailable, "discord_unavailable")
	expect(t, "read", h.do(req{method: "GET", path: "/api/m/things/things/1", ck: ck}), http.StatusOK, "")
	if n := h.sessions(12); n != 1 {
		t.Errorf("%d sessions", n)
	}
	if hl := health(h); hl.Worst() != core.StateDegraded || !strings.Contains(healthtest.Problems(&hl), "Discord didn't answer when checking a member's access") {
		t.Errorf("health %+v", hl)
	}
	h.clock.Advance(5 * time.Minute)
	expect(t, "read after 5 min", h.do(req{method: "GET", path: dashboard.PathMe, ck: ck}),
		http.StatusServiceUnavailable, "discord_unavailable")
	h.access.set(func(f *fakeAccess) { f.err = nil })
	h.clock.Advance(5 * time.Minute)
	if hl := health(h); strings.Contains(healthtest.Problems(&hl), "Discord") {
		t.Errorf("health after 5 minutes: %+v", hl)
	}
	expect(t, "change once Discord works", h.do(req{method: "POST", path: "/api/m/things/things", ck: ck}), http.StatusOK, "")
	h.access.set(func(f *fakeAccess) { f.err = errors.New("discord 502") })
	h.clock.Advance(10 * time.Minute)
	expect(t, "logout with Discord down", h.do(req{method: "POST", path: dashboard.PathLogout, ck: ck}), http.StatusOK, "")
	if n := h.sessions(12); n != 0 {
		t.Errorf("%d sessions after logout", n)
	}
}

// TestCapabilities: a route's capability and its section's are both enforced, 403
// missing_capability naming the capability; /api/me lists the viewer's capabilities and only
// the sections whose capability they hold. dashboard.setup has no default grant: the owner and
// Administrators only.
func TestCapabilities(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "", things(), provider{name: "rules", title: "Rules", cap: dashboard.CapSetup, api: func(r *webapi.Router) {
		webapi.Get(r, "/rules", func(*http.Request) ([]string, error) { return nil, nil })
	}})
	staff := h.signIn(20, false)
	admin := h.signIn(21, true)
	for _, tt := range []struct {
		name, method, path string
	}{{"route capability", "PATCH", "/api/m/things/things/1"}, {"section capability", "GET", "/api/m/rules/rules"}} {
		rec := h.do(req{method: tt.method, path: tt.path, ck: staff})
		expect(t, "staff "+tt.name, rec, http.StatusForbidden, "missing_capability")
		if !strings.Contains(rec.Body.String(), `"data":{"capability":"dashboard.setup"}`) {
			t.Errorf("staff %s: %s", tt.name, rec.Body)
		}
		expect(t, "admin "+tt.name, h.do(req{method: tt.method, path: tt.path, ck: admin}), http.StatusOK, "")
	}
	me, _ := h.me(staff)
	want := []dashboard.Section{{Name: "things", Title: "Things", Cap: string(dashboard.CapUse)}}
	if fmt.Sprint(me.Sections) != fmt.Sprint(want) || me.User.Admin ||
		!slices.Equal(me.Caps, []string{"dashboard.audit", "dashboard.health", "dashboard.use"}) {
		t.Errorf("staff me %+v", me)
	}
	me, _ = h.me(admin)
	if len(me.Sections) != 2 || !slices.Contains(me.Caps, string(dashboard.CapSetup)) || !me.User.Admin {
		t.Errorf("admin me %+v", me)
	}
}

// TestSessionMember: the session stores the member's roles, permissions and owner flag from each
// access check; a grant change applies at the next request, and a role change at the next
// recheck, both revoking the session once dashboard.use is gone.
func TestSessionMember(t *testing.T) {
	t.Parallel()
	const lostRole snowflake.ID = 99
	h := newHarness(t, "", things())
	h.access.set(func(f *fakeAccess) { f.admin = map[snowflake.ID]bool{31: true} })
	stored := func(user snowflake.ID) (roles []int64, perms int64, owner bool) {
		t.Helper()
		if err := h.pool.QueryRow(t.Context(), `SELECT role_ids, permissions, owner FROM dashboard_sessions WHERE user_id = $1`,
			int64(user)).Scan(&roles, &perms, &owner); err != nil {
			t.Fatal(err)
		}
		return roles, perms, owner
	}
	admin := h.signIn(31, true)
	if roles, perms, owner := stored(31); len(roles) != 0 || perms != int64(discord.PermissionAdministrator) || owner {
		t.Errorf("admin stored %v %d %v", roles, perms, owner)
	}

	// A role change in Discord applies at the next recheck, which stores it.
	ck := h.signIn(30, false)
	if roles, _, _ := stored(30); !slices.Equal(roles, []int64{int64(testStaffRole)}) {
		t.Errorf("stored roles %v", roles)
	}
	h.access.set(func(f *fakeAccess) { f.roles = map[snowflake.ID][]snowflake.ID{30: {lostRole}} })
	if _, status := h.me(ck); status != http.StatusOK {
		t.Errorf("before the recheck: %d", status)
	}
	h.clock.Advance(5*time.Minute + time.Second)
	expect(t, "after the recheck", h.do(req{method: "GET", path: dashboard.PathMe, ck: ck}), http.StatusUnauthorized, "revoked")

	// A session holding a role that is no longer Staff is refused at once.
	h.doc.Set(accesstest.Roles([]snowflake.ID{lostRole}, nil))
	ck = h.signIn(30, false)
	if _, status := h.me(ck); status != http.StatusUnauthorized {
		t.Errorf("signed in with testStaffRole, no longer Staff: %d", status)
	}
	h.doc.Set(accesstest.Roles([]snowflake.ID{testStaffRole}, nil))
	ck = h.signIn(30, false)
	if _, status := h.me(ck); status != http.StatusOK {
		t.Errorf("staff again: %d", status)
	}
	// A grant change applies at once, without a recheck.
	h.doc.Set(accesstest.Roles(nil, nil))
	expect(t, "grant removed", h.do(req{method: "GET", path: dashboard.PathMe, ck: ck}), http.StatusUnauthorized, "revoked")
	if _, status := h.me(admin); status != http.StatusOK {
		t.Errorf("admin after the grant change: %d", status)
	}
}

// TestAuditRows: every state-changing request after sign-in writes one row with its final
// status and summary (refusals and failures too); reads and queries write none; sign-in,
// refused sign-in and sign-out have their own.
func TestAuditRows(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "", provider{name: "things", title: "Things", api: func(r *webapi.Router) {
		webapi.Get(r, "/things/{id}", func(r *http.Request) (string, error) {
			webapi.SetAuditSummary(r, "read") // not audited: ignored
			return "", nil
		})
		webapi.Query(r, "/things/search", func(*http.Request, struct{}) (string, error) { return "", nil })
		webapi.Post(r, "/things", func(r *http.Request, _ struct{}) (string, error) {
			webapi.SetAuditSummary(r, "created thing\nwith a newline")
			return "", nil
		})
		webapi.Patch(r.Need(dashboard.CapSetup), "/things/{id}", func(*http.Request, struct{}) (string, error) { return "", nil })
		webapi.Delete(r, "/things/{id}", func(r *http.Request) (string, error) {
			webapi.SetAuditSummary(r, "delete "+r.PathValue("id"))
			return "", &webapi.Error{Status: 409, Code: webapi.CodeConflict}
		})
		webapi.Delete(r, "/broken/{id}", func(*http.Request) (string, error) { return "", errBroken })
		webapi.Raw(r, http.MethodPut, "/raw", func(w http.ResponseWriter, r *http.Request) error {
			webapi.SetAuditSummary(r, "raw put")
			w.WriteHeader(http.StatusAccepted)
			return nil
		}, webapi.RawOpts{})
		webapi.Raw(r, http.MethodPost, "/raw-query", func(http.ResponseWriter, *http.Request) error { return nil },
			webapi.RawOpts{Query: true})
		webapi.Post(r, "/panics", func(*http.Request, struct{}) (string, error) {
			panic("handler bug") //nolint:forbidigo // the panic under test
		})
	}})
	ck := h.signIn(30, false)
	dashboard.SignInRefused(t.Context(), h.d, 31)
	h.do(req{method: "GET", path: "/api/m/things/things/1", ck: ck})
	h.do(req{method: "POST", path: "/api/m/things/things/search", ck: ck})
	h.do(req{method: "POST", path: "/api/m/things/raw-query", ck: ck})
	h.do(req{method: "POST", path: "/api/m/things/things", ck: ck})
	h.do(req{method: "PATCH", path: "/api/m/things/things/4", ck: ck})
	h.do(req{method: "DELETE", path: "/api/m/things/things/5", ck: ck})
	h.do(req{method: "DELETE", path: "/api/m/things/broken/6", ck: ck})
	h.do(req{method: "PUT", path: "/api/m/things/raw", ck: ck})
	h.do(req{method: "POST", path: "/api/m/things/things", ck: ck, header: map[string]string{dashboard.CSRFHeader: "x"}}) // forged: no row
	h.do(req{method: "POST", path: "/api/m/things/things"})                                                               // signed out: nobody to name
	h.do(req{method: "POST", path: "/api/m/things/panics", ck: ck})
	h.do(req{method: "POST", path: dashboard.PathLogout, ck: ck})
	want := []string{
		"30 GET /auth/callback NULL 303 Signed in",
		"31 GET /auth/callback NULL 303 Sign-in refused",
		"30 POST /api/m/things/things things 200 created thing with a newline",
		"30 PATCH /api/m/things/things/{id} things 403 NULL",
		"30 DELETE /api/m/things/things/{id} things 409 delete 5",
		"30 DELETE /api/m/things/broken/{id} things 500 NULL",
		"30 PUT /api/m/things/raw things 202 raw put",
		"30 POST /api/m/things/panics things 500 NULL",
		"30 POST /api/logout NULL 200 Signed out",
	}
	if got := h.audit(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("audit rows:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	var other int
	if err := h.pool.QueryRow(t.Context(), `SELECT count(*) FROM dashboard_audit WHERE at <> $1`, h.clock.Now()).Scan(&other); err != nil || other != 0 {
		t.Errorf("%d rows not at the clock's time (%v)", other, err)
	}
	if hl := health(h); strings.Contains(healthtest.Problems(&hl), "audit") {
		t.Errorf("health %+v", hl)
	}
}

// TestAuditFailure: a failed audit write is logged at error and degrades the health row for 5
// minutes; the response already decided stands.
func TestAuditFailure(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "", things())
	ck := h.signIn(40, false)
	if _, err := h.pool.Exec(t.Context(), `DROP TABLE dashboard_audit`); err != nil {
		t.Fatal(err)
	}
	expect(t, "post", h.do(req{method: "POST", path: "/api/m/things/things", ck: ck}), http.StatusOK, "")
	r := h.logs.Find("audit write failed")
	if len(r) != 1 || r[0].Level != slog.LevelError || r[0].Attrs["route"] != "/api/m/things/things" ||
		r[0].Attrs["status"] != "200" || r[0].Attrs["user_id"] != "40" {
		t.Errorf("log %+v", r)
	}
	if hl := health(h); hl.Worst() != core.StateDegraded || !strings.Contains(healthtest.Problems(&hl), "Audit page") {
		t.Errorf("health %+v", hl)
	}
	h.clock.Advance(5 * time.Minute)
	if hl := health(h); strings.Contains(healthtest.Problems(&hl), "audit") {
		t.Errorf("health after 5 minutes %+v", hl)
	}
}

// TestLogout deletes the session and clears its cookie; the session then gets 401.
func TestLogout(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "https://dash.example", things())
	ck := h.signIn(50, false)
	keep := h.signIn(50, false)
	rec := h.do(req{method: "POST", path: dashboard.PathLogout, ck: ck})
	expect(t, "logout", rec, http.StatusOK, "")
	set := rec.Header().Get("Set-Cookie")
	if !strings.HasPrefix(set, "__Host-kei_session=;") || !strings.Contains(set, "Max-Age=0") || !strings.Contains(set, "Secure") {
		t.Errorf("Set-Cookie %q", set)
	}
	if _, status := h.me(ck); status != http.StatusUnauthorized {
		t.Errorf("after logout: %d", status)
	}
	if _, status := h.me(keep); status != http.StatusOK {
		t.Errorf("other session after logout: %d", status)
	}
	expect(t, "logout again", h.do(req{method: "POST", path: dashboard.PathLogout, ck: ck}), http.StatusUnauthorized, "unauthenticated")
	expect(t, "logout by GET", h.do(req{method: "GET", path: dashboard.PathLogout, ck: keep}), http.StatusMethodNotAllowed, "method_not_allowed")
}
