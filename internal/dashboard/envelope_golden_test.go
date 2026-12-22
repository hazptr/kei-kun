package dashboard_test

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// refusals is a section whose endpoints fail the ways the dashboard answers for them: a
// timeout, Discord failing it, an internal error, a panic, a body to refuse, and a change to rate-limit.
func refusals() provider {
	return provider{name: "refusals", title: "Refusals", api: func(r *webapi.Router) {
		webapi.Get(r, "/slow", func(*http.Request) (string, error) {
			return "", fmt.Errorf("slow: %w", context.DeadlineExceeded)
		})
		webapi.Get(r, "/broken", func(*http.Request) (string, error) { return "", errors.New("broken") })
		webapi.Get(r, "/discord", func(*http.Request) (string, error) {
			return "", &webapi.Error{Status: http.StatusBadGateway, Code: "discord_failed", Msg: webapi.MsgDiscordUnavailable()}
		})
		webapi.Get(r, "/panics", func(*http.Request) (string, error) {
			panic("handler bug") //nolint:forbidigo // the panic under test
		})
		webapi.Post(r, "/change", func(*http.Request, struct{}) (string, error) { return "", nil })
	}}
}

// envelopeRow reaches one place the dashboard builds an *webapi.Error and returns the response
// that carries it; over changes the dashboard's dependencies (nil: none).
type envelopeRow struct {
	site  string
	reach func(t *testing.T, over func(*dashboard.Deps)) *httptest.ResponseRecorder
}

// envelopeRows are the dashboard's sites (ADR 0007, the i18n-settings amendment's inventory),
// one row each, less the 499 storeFailed never writes.
func envelopeRows() []envelopeRow {
	staff := webapi.Viewer{UserID: 9, Name: "staff"}
	audit := func(query string) func(t *testing.T, over func(*dashboard.Deps)) *httptest.ResponseRecorder {
		return func(t *testing.T, over func(*dashboard.Deps)) *httptest.ResponseRecorder {
			t.Helper()
			d, _ := listDashboard(t, nil, staff, over)
			return do(t, d, http.MethodGet, dashboard.PathAudit+"?"+query, nil)
		}
	}
	// open serves method path on a dashboard whose gate lets staff through.
	open := func(method, path, body string) func(t *testing.T, over func(*dashboard.Deps)) *httptest.ResponseRecorder {
		return func(t *testing.T, over func(*dashboard.Deps)) *httptest.ResponseRecorder {
			t.Helper()
			d, _ := newDashboard(t, options{over: over}, refusals())
			dashboard.SetGate(d, allow(staff))
			r := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
			r.Host = testHost
			r.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			dashboard.Handler(d).ServeHTTP(rec, r)
			return rec
		}
	}
	// signedOut serves GET path with cookie (nil: none) through the real gate.
	signedOut := func(path string, cookie *http.Cookie) func(t *testing.T, over func(*dashboard.Deps)) *httptest.ResponseRecorder {
		return func(t *testing.T, over func(*dashboard.Deps)) *httptest.ResponseRecorder {
			t.Helper()
			d, _ := newDashboard(t, options{over: over}, refusals())
			r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
			r.Host = testHost
			if cookie != nil {
				r.AddCookie(cookie)
			}
			rec := httptest.NewRecorder()
			dashboard.Handler(d).ServeHTTP(rec, r)
			return rec
		}
	}
	return []envelopeRow{
		{"lists.go parseRange: from after to", audit("from=2026-12-03T00:00:00Z&to=2026-12-02T00:00:00Z")},
		{"lists.go params: query unparsable", audit("%zz")},
		{"lists.go params: unknown parameter", audit("q=x")},
		{"lists.go badParam", audit("user=abc")},
		{"members.go members: no search", func(t *testing.T, over func(*dashboard.Deps)) *httptest.ResponseRecorder {
			t.Helper()
			d, _ := listDashboard(t, nil, staff, over)
			return do(t, d, http.MethodGet, dashboard.PathMembers, nil)
		}},
		{"mount.go endpoint: missing capability", func(t *testing.T, over func(*dashboard.Deps)) *httptest.ResponseRecorder {
			t.Helper()
			d, _ := listDashboard(t, nil, staff, over)
			return do(t, d, http.MethodGet, dashboard.PathBinding, nil)
		}},
		{"mount.go endpoint: body too large", open(http.MethodPost, "/api/m/refusals/change", `{"x":"`+strings.Repeat("x", 70<<10)+`"}`)},
		{"mount.go answer: timed out", open(http.MethodGet, "/api/m/refusals/slow", "")},
		{"mount.go answer: Discord failed a section", open(http.MethodGet, "/api/m/refusals/discord", "")},
		{"mount.go answer: internal error", open(http.MethodGet, "/api/m/refusals/broken", "")},
		{"ratelimit.go rateLimited", func(t *testing.T, over func(*dashboard.Deps)) *httptest.ResponseRecorder {
			t.Helper()
			d, _ := newDashboard(t, options{over: over})
			for i := range 60 {
				if rec := do(t, d, http.MethodGet, dashboard.PathBrand, nil); rec.Code != http.StatusOK {
					t.Fatalf("brand %d: %d %s", i, rec.Code, rec.Body)
				}
			}
			return do(t, d, http.MethodGet, dashboard.PathBrand, nil)
		}},
		{"ratelimit.go errRateLimited", func(t *testing.T, over func(*dashboard.Deps)) *httptest.ResponseRecorder {
			t.Helper()
			h := newHarnessWith(t, "", over, refusals())
			ck := h.signIn(40, false)
			change := req{method: http.MethodPost, path: "/api/m/refusals/change", ck: ck}
			for i := range 30 {
				if rec := h.do(change); rec.Code != http.StatusOK {
					t.Fatalf("change %d: %d %s", i, rec.Code, rec.Body)
				}
			}
			return h.do(change)
		}},
		{"own.go logout: no session", func(t *testing.T, over func(*dashboard.Deps)) *httptest.ResponseRecorder {
			t.Helper()
			d, _ := listDashboard(t, nil, staff, over)
			return do(t, d, http.MethodPost, dashboard.PathLogout, strings.NewReader("{}"))
		}},
		{"csrf.go errCSRF", func(t *testing.T, over func(*dashboard.Deps)) *httptest.ResponseRecorder {
			t.Helper()
			h := newHarnessWith(t, "", over, refusals())
			ck := h.signIn(41, false)
			return h.do(req{method: http.MethodPost, path: "/api/m/refusals/change", ck: ck, header: map[string]string{dashboard.CSRFHeader: ""}})
		}},
		{"access.go admit: revoked", func(t *testing.T, over func(*dashboard.Deps)) *httptest.ResponseRecorder {
			t.Helper()
			h := newHarnessWith(t, "", over, refusals())
			ck := h.signIn(42, false)
			h.access.set(func(f *fakeAccess) { f.refuse = map[snowflake.ID]bool{42: true} })
			h.clock.advance(6 * time.Minute)
			return h.do(req{method: http.MethodPost, path: "/api/m/refusals/change", ck: ck})
		}},
		{"access.go discordUnavailable", func(t *testing.T, over func(*dashboard.Deps)) *httptest.ResponseRecorder {
			t.Helper()
			h := newHarnessWith(t, "", over, refusals())
			ck := h.signIn(43, false)
			h.access.set(func(f *fakeAccess) { f.err = errors.New("discord 502") })
			h.clock.advance(31 * time.Second)
			return h.do(req{method: http.MethodPost, path: "/api/m/refusals/change", ck: ck})
		}},
		{"access.go signedIn: timed out", func(t *testing.T, over func(*dashboard.Deps)) *httptest.ResponseRecorder {
			t.Helper()
			h := newHarnessWith(t, "", over, refusals())
			ck := h.signIn(44, false)
			h.access.set(func(f *fakeAccess) { f.timeout = map[snowflake.ID]time.Time{44: h.clock.Now().Add(time.Hour)} })
			h.clock.advance(31 * time.Second)
			return h.do(req{method: http.MethodPost, path: "/api/m/refusals/change", ck: ck})
		}},
		{"sessions.go notSignedIn", signedOut(dashboard.PathMe, nil)},
		{"sessions.go storeFailed", signedOut(dashboard.PathMe, &http.Cookie{
			Name: "kei_session", Value: base64.RawURLEncoding.EncodeToString(make([]byte, 32)),
		})},
		{"middleware.go internalError: panic", open(http.MethodGet, "/api/m/refusals/panics", "")},
		{"mux.go noAPIRedirects", open(http.MethodGet, "/api", "")},
		{"mux.go notFound", open(http.MethodGet, "/api/nope", "")},
		{"mux.go pathRoutes: method not allowed", open(http.MethodDelete, dashboard.PathMe, "")},
	}
}

// requestID is the random request ID of an internal error's envelope.
var requestID = regexp.MustCompile(`"requestId":"[^"]*"`)

// TestEnvelopesGolden: every place the dashboard builds an *webapi.Error that it writes, one
// row each, reached through the server's handler, with the status and the envelope in English
// (the request ID masked), against testdata/envelopes.golden (GOLDEN_UPDATE=1 rewrites it).
// Most are written where they are built, never returned, so the row has no Error().
func TestEnvelopesGolden(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	for _, row := range envelopeRows() {
		rec := row.reach(t, nil)
		body := requestID.ReplaceAllString(rec.Body.String(), `"requestId":"…"`)
		fmt.Fprintf(&b, "%s\n  envelope: %d %s\n", row.site, rec.Code, body)
	}
	golden(t, filepath.Join("testdata", "envelopes.golden"), b.String())
}

// golden compares got with the file at p, or writes it with GOLDEN_UPDATE=1.
func golden(t *testing.T, p, got string) {
	t.Helper()
	if os.Getenv("GOLDEN_UPDATE") == "1" {
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(got), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("%s differs:\n%s", p, got)
	}
}
