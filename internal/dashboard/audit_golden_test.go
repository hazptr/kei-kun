package dashboard_test

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/dashboard"
)

// auditSite reaches one audit row the dashboard writes with a summary of its own, on a
// harness whose dependencies over changes (nil: none), and returns that row.
type auditSite struct {
	site  string
	reach func(t *testing.T, over func(*dashboard.Deps)) string
}

// auditSites are the dashboard's own audit summaries, one row each place that writes one.
func auditSites() []auditSite {
	// last runs act on a new harness and returns the last audit row it wrote.
	last := func(act func(h *harness)) func(t *testing.T, over func(*dashboard.Deps)) string {
		return func(t *testing.T, over func(*dashboard.Deps)) string {
			t.Helper()
			h := newHarnessWith(t, "", over, things())
			act(h)
			rows := h.audit()
			if len(rows) == 0 {
				t.Fatal("no audit row")
			}
			return rows[len(rows)-1]
		}
	}
	// revoke refuses user's access from now on and moves the clock by after.
	revoke := func(h *harness, user snowflake.ID, after time.Duration) {
		h.access.set(func(f *fakeAccess) { f.refuse = map[snowflake.ID]bool{user: true} })
		h.clock.advance(after)
	}
	return []auditSite{
		{"sessions.go signIn: signed in", last(func(h *harness) { h.signIn(30, false) })},
		{"sessions.go signInRefused: sign-in refused", last(func(h *harness) {
			dashboard.SignInRefused(h.t.Context(), h.d, 31)
		})},
		{"own.go logout: signed out", last(func(h *harness) {
			h.do(req{method: "POST", path: dashboard.PathLogout, ck: h.signIn(32, false)})
		})},
		{"access.go recheck: revoked on a read, a row of its own", last(func(h *harness) {
			ck := h.signIn(33, false)
			revoke(h, 33, 6*time.Minute)
			h.do(req{method: "GET", path: "/api/m/things/things/1", ck: ck})
		})},
		{"access.go recheck: revoked on a change, the change's row", last(func(h *harness) {
			ck := h.signIn(34, false)
			revoke(h, 34, 31*time.Second)
			h.do(req{method: "POST", path: "/api/m/things/things", ck: ck})
		})},
	}
}

// TestAuditGolden: each audit row the dashboard writes with a summary of its own, in English,
// against testdata/audit.golden (GOLDEN_UPDATE=1 rewrites it).
func TestAuditGolden(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	for _, s := range auditSites() {
		fmt.Fprintf(&b, "%s\n  row: %q\n", s.site, s.reach(t, nil))
	}
	golden(t, filepath.Join("testdata", "audit.golden"), b.String())
}
