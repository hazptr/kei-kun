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

// auditSite is one place the dashboard writes an audit row with a summary of its own: act
// reaches it on h for user, sending header with each request (nil: none).
type auditSite struct {
	site string
	act  func(h *harness, user snowflake.ID, header map[string]string)
}

// auditSites are the dashboard's own audit summaries, one row each place that writes one.
func auditSites() []auditSite {
	// revoke refuses user's access from now on and moves the clock by after.
	revoke := func(h *harness, user snowflake.ID, after time.Duration) {
		h.access.set(func(f *fakeAccess) { f.refuse = map[snowflake.ID]bool{user: true} })
		h.clock.advance(after)
	}
	deletion := func(moderation bool, err error) func(*harness, snowflake.ID, map[string]string) {
		return func(h *harness, user snowflake.ID, header map[string]string) {
			h.data.err = err
			h.do(req{
				method: "POST", path: "/api/members/1215000000000000061/delete-data", ck: h.signIn(user, true), header: header,
				body: fmt.Sprintf(`{"moderation":%v}`, moderation),
			})
		}
	}
	return []auditSite{
		{"sessions.go signIn: signed in", func(h *harness, user snowflake.ID, _ map[string]string) {
			h.signIn(user, false)
		}},
		{"sessions.go signInRefused: sign-in refused", func(h *harness, user snowflake.ID, _ map[string]string) {
			dashboard.SignInRefused(h.t.Context(), h.d, user)
		}},
		{"own.go logout: signed out", func(h *harness, user snowflake.ID, header map[string]string) {
			h.do(req{method: "POST", path: dashboard.PathLogout, ck: h.signIn(user, false), header: header})
		}},
		{"access.go recheck: revoked on a read, a row of its own", func(h *harness, user snowflake.ID, header map[string]string) {
			ck := h.signIn(user, false)
			revoke(h, user, 6*time.Minute)
			h.do(req{method: "GET", path: "/api/m/things/things/1", ck: ck, header: header})
		}},
		{"access.go recheck: revoked on a change, the change's row", func(h *harness, user snowflake.ID, header map[string]string) {
			ck := h.signIn(user, false)
			revoke(h, user, 31*time.Second)
			h.do(req{method: "POST", path: "/api/m/things/things", ck: ck, header: header})
		}},
		{"memberdata.go: a member's data", deletion(false, nil)},
		{"memberdata.go: the moderation history too", deletion(true, nil)},
		{"memberdata.go: files left", deletion(true, dashboard.ErrFilesLeft)},
	}
}

// siteRow reaches s on a new harness whose dependencies over changes (nil: none), as user
// 30 + i, and returns the last audit row written.
func siteRow(t *testing.T, s auditSite, i int, over func(*dashboard.Deps)) string {
	t.Helper()
	h := newHarnessWith(t, "", over, things())
	s.act(h, snowflake.ID(30+i), nil)
	rows := h.audit()
	if len(rows) == 0 {
		t.Fatal("no audit row")
	}
	return rows[len(rows)-1]
}

// summaryOf is an audit row's summary (auditRow.String's last part).
func summaryOf(row string) string {
	parts := strings.SplitN(row, " ", 6)
	return parts[len(parts)-1]
}

// TestAuditGolden: each audit row the dashboard writes with a summary of its own, in English,
// against testdata/audit.golden (GOLDEN_UPDATE=1 rewrites it).
func TestAuditGolden(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	for i, s := range auditSites() {
		fmt.Fprintf(&b, "%s\n  row: %q\n", s.site, siteRow(t, s, i, nil))
	}
	golden(t, filepath.Join("testdata", "audit.golden"), b.String())
}
