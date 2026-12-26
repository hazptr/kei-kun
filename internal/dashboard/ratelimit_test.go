package dashboard_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// limited is a section with a read, a query, a change, an Admin-only change and a file route.
func limited() provider {
	return provider{name: "lim", title: "Limited", api: func(r *webapi.Router) {
		webapi.Get(r, "/read", func(*http.Request) (string, error) { return "", nil })
		webapi.Query(r, "/query", func(*http.Request, struct{}) (string, error) { return "", nil })
		webapi.Post(r, "/change", func(r *http.Request, _ struct{}) (string, error) {
			webapi.SetAuditSummary(r, "changed")
			return "", nil
		})
		webapi.Post(r.Need(dashboard.CapSetup), "/admin", func(*http.Request, struct{}) (string, error) { return "", nil })
		webapi.Raw(r, http.MethodGet, "/file", func(http.ResponseWriter, *http.Request) error { return nil },
			webapi.RawOpts{Files: true})
	}}
}

// TestUserRateLimit: through the gate, reads (GET, HEAD and queries) and changes each have
// their cap per signed-in user, files (GET and HEAD) their own; past one, 429 rate_limited with
// Retry-After, logged once per user, bucket and window; other users and the next window are
// unaffected.
func TestUserRateLimit(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "", limited())
	ann, bob := h.signIn(40, false), h.signIn(41, false)
	h.clock.Advance(time.Second) // seen_at moves no more within touchEvery
	read := req{method: "GET", path: "/api/m/lim/read", ck: ann}
	for i := range 80 {
		for _, q := range []req{read, {method: "HEAD", path: "/api/m/lim/read", ck: ann}, {method: "POST", path: "/api/m/lim/query", ck: ann}} {
			if rec := h.do(q); rec.Code != http.StatusOK {
				t.Fatalf("read %d (%s): status %d (%s)", i, q.method, rec.Code, rec.Body)
			}
		}
	}
	h.clock.Advance(15 * time.Second)
	rec := h.do(read)
	expect(t, "241st read", rec, http.StatusTooManyRequests, webapi.CodeRateLimited)
	if got := rec.Header().Get("Retry-After"); got != "45" {
		t.Errorf("Retry-After %q, want 45", got)
	}
	expect(t, "/api/me", h.do(req{method: "GET", path: dashboard.PathMe, ck: ann}), http.StatusTooManyRequests, webapi.CodeRateLimited)
	expect(t, "another user", h.do(req{method: "GET", path: "/api/m/lim/read", ck: bob}), http.StatusOK, "")
	for i := range 30 {
		expect(t, "change", h.do(req{method: "POST", path: "/api/m/lim/change", ck: ann}), http.StatusOK, "")
		if t.Failed() {
			t.Fatalf("change %d", i)
		}
	}
	rec = h.do(req{method: "POST", path: "/api/m/lim/change", ck: ann})
	expect(t, "31st change", rec, http.StatusTooManyRequests, webapi.CodeRateLimited)
	if got := rec.Header().Get("Retry-After"); got != "45" {
		t.Errorf("change Retry-After %q, want 45", got)
	}
	for i := range 300 {
		for _, method := range []string{"GET", "HEAD"} {
			if got := h.do(req{method: method, path: "/api/m/lim/file", ck: ann}); got.Code != http.StatusOK {
				t.Fatalf("file %d (%s): status %d (%s)", i, method, got.Code, got.Body)
			}
		}
	}
	rec = h.do(req{method: "HEAD", path: "/api/m/lim/file", ck: ann})
	expect(t, "601st file", rec, http.StatusTooManyRequests, webapi.CodeRateLimited)
	if got := rec.Header().Get("Retry-After"); got != "45" {
		t.Errorf("file Retry-After %q, want 45", got)
	}
	expect(t, "file GET after HEADs", h.do(req{method: "GET", path: "/api/m/lim/file", ck: ann}), http.StatusTooManyRequests, webapi.CodeRateLimited)
	records := h.logs.find("api request rate limited")
	logged := make([]string, 0, len(records))
	for _, r := range records {
		logged = append(logged, r.attrs["user_id"]+" "+r.attrs["bucket"]+" "+r.attrs["route"])
	}
	wantLogged := "40 read /api/m/lim/read\n40 change /api/m/lim/change\n40 file /api/m/lim/file"
	if got := strings.Join(logged, "\n"); got != wantLogged {
		t.Errorf("rate limit logs:\n%s\nwant:\n%s", got, wantLogged)
	}
	expect(t, "sign-out", h.do(req{method: "POST", path: dashboard.PathLogout, ck: bob}), http.StatusOK, "")

	h.clock.Advance(time.Minute)
	expect(t, "next window read", h.do(read), http.StatusOK, "")
	expect(t, "next window change", h.do(req{method: "POST", path: "/api/m/lim/change", ck: ann}), http.StatusOK, "")

	audit := h.audit()
	if n := strings.Count(strings.Join(audit, "\n"), "POST /api/m/lim/change lim 200 changed"); n != 31 {
		t.Errorf("%d audit rows for allowed changes, want 31", n)
	}
	for _, row := range audit {
		if strings.Contains(row, " 429 ") {
			t.Errorf("audit row for a refused change: %s", row)
		}
	}
}

// TestRateLimitAfterCSRF: a forged change isn't counted, and a refused request neither touches
// the session nor rechecks access, though both are due.
func TestRateLimitAfterCSRF(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "", limited())
	ck := h.signIn(42, false)
	signedIn := h.clock.Now()
	h.clock.Advance(4*time.Minute + 30*time.Second) // inside touchEvery (5 min)
	forged := req{method: "POST", path: "/api/m/lim/change", ck: ck, header: map[string]string{dashboard.CSRFHeader: "x"}}
	for range 40 {
		expect(t, "forged", h.do(forged), http.StatusForbidden, webapi.CodeCSRF)
	}
	for i := range 30 {
		if rec := h.do(req{method: "POST", path: "/api/m/lim/change", ck: ck}); rec.Code != http.StatusOK {
			t.Fatalf("change %d after forged ones: status %d (%s)", i, rec.Code, rec.Body)
		}
	}
	checks := accessCalls(h.access)
	h.clock.Advance(40 * time.Second) // seen_at and the change recheck due, the window still open
	expect(t, "31st change", h.do(req{method: "POST", path: "/api/m/lim/change", ck: ck}), http.StatusTooManyRequests, webapi.CodeRateLimited)
	if got := h.seenAt(ck); !got.Equal(signedIn) {
		t.Errorf("seen_at moved to %v by a refused request", got)
	}
	if got := accessCalls(h.access); got != checks {
		t.Errorf("access checked %d times by a refused request", got-checks)
	}
}

// accessCalls is how many checks f answered.
func accessCalls(f *fakeAccess) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// TestRateLimitCountsLaterRefusals: a request the limit let through counts though a later
// check refuses it (403 missing_capability here).
func TestRateLimitCountsLaterRefusals(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "", limited())
	ck := h.signIn(43, false)
	admin := req{method: "POST", path: "/api/m/lim/admin", ck: ck}
	for i := range 30 {
		if rec := h.do(admin); rec.Code != http.StatusForbidden {
			t.Fatalf("change %d: status %d (%s)", i, rec.Code, rec.Body)
		}
	}
	expect(t, "31st change", h.do(admin), http.StatusTooManyRequests, webapi.CodeRateLimited)
	expect(t, "allowed change", h.do(req{method: "POST", path: "/api/m/lim/change", ck: ck}), http.StatusTooManyRequests, webapi.CodeRateLimited)
}
