package dashboard_test

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/permissions"
	"github.com/hazptr/kei-kun/internal/webapi"
)

const testInvite = "https://discord.com/oauth2/authorize?client_id=1&guild_id=2"

// report is a fixed permissions report.
type report permissions.Report

func (r report) Report() permissions.Report { return permissions.Report(r) }

// commands is a fixed command registration state.
type commands struct{ pending, refused bool }

func (c commands) CommandsState() (pending, refused bool) { return c.pending, c.refused }

// setupDashboard is a dashboard with over's permissions report and command state (nil: none),
// no session store, on the clock c (nil: time.Now).
func setupDashboard(t *testing.T, over dashboard.Deps, c *clock) *dashboard.Dashboard {
	t.Helper()
	cfg, err := dashboard.ParseConfig(dashboard.Vars{BaseURL: "http://" + testHost, Listen: "127.0.0.1:0", WebDir: fixture(t), ClientSecret: testSecret})
	if err != nil {
		t.Fatal(err)
	}
	deps := testDeps(t, slog.New(slog.DiscardHandler), noDB{}, &fakeAccess{})
	deps.Permissions = over.Permissions
	deps.Commands = over.Commands
	if over.Health != nil {
		deps.Health = over.Health
	}
	if c != nil {
		deps.Now = c.Now
	}
	d, err := dashboard.New(cfg, deps)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// getSetup sends GET /api/setup from addr, without a session.
func getSetup(t *testing.T, d *dashboard.Dashboard, addr string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, dashboard.PathSetup, nil)
	r.Host = testHost
	r.RemoteAddr = addr
	rec := httptest.NewRecorder()
	dashboard.Handler(d).ServeHTTP(rec, r)
	return rec
}

// healthRows is a fixed health report.
type healthRows []core.ModuleHealth

func (h healthRows) Health(context.Context) []core.ModuleHealth { return h }

// TestSetupRoute: GET /api/setup on the bound dashboard needs no session; it says bound, never
// public, whether the bot is in the server (not known before READY), carries the invite link
// only while it isn't, and isn't cached.
func TestSetupRoute(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		perms dashboard.Deps
		want  string
	}{
		{
			"not in the server",
			dashboard.Deps{Permissions: report{Server: permissions.MembershipOut, InviteURL: testInvite}},
			`{"known":true,"bound":true,"publicBot":false,"inServer":false,"inviteUrl":"` + testInvite + `"}`,
		},
		{
			"in the server",
			dashboard.Deps{Permissions: report{
				Server: permissions.MembershipIn, Checked: true, Missing: []string{"Ban Members"}, InviteURL: testInvite,
			}},
			`{"known":true,"bound":true,"publicBot":false,"inServer":true}`,
		},
		{
			"before READY",
			dashboard.Deps{Permissions: report{Server: permissions.MembershipUnknown, InviteURL: testInvite}},
			`{"known":false,"bound":true,"publicBot":false,"inServer":false}`,
		},
		{"no report", dashboard.Deps{}, `{"known":true,"bound":true,"publicBot":false,"inServer":true}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			d := setupDashboard(t, tt.perms, nil)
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
		})
	}
}

// doHead sends HEAD /api/setup from its own address.
func doHead(t *testing.T, d *dashboard.Dashboard) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodHead, dashboard.PathSetup, nil)
	r.Host = testHost
	r.RemoteAddr = "192.0.2.200:1"
	rec := httptest.NewRecorder()
	dashboard.Handler(d).ServeHTTP(rec, r)
	return rec
}

// TestSetupRouteOtherMethods: only GET and HEAD.
func TestSetupRouteOtherMethods(t *testing.T) {
	t.Parallel()
	d := setupDashboard(t, dashboard.Deps{Permissions: report{InviteURL: testInvite}}, nil)
	rec := do(t, d, http.MethodPost, dashboard.PathSetup, strings.NewReader(`{}`))
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, HEAD" {
		t.Errorf("%d %v %s", rec.Code, rec.Header(), rec.Body)
	}
}

// TestSetupRouteRateLimit: 60 a minute from one address, then 429 rate_limited with
// Retry-After until the window ends; another address keeps its own count, and there is no
// overall cap.
func TestSetupRouteRateLimit(t *testing.T) {
	t.Parallel()
	c := newClock()
	d := setupDashboard(t, dashboard.Deps{Permissions: report{Server: permissions.MembershipIn}}, c)
	const limited = `{"error":{"code":"rate_limited","message":"Rate limited.","fields":[]}}`
	for i := range 60 {
		if rec := getSetup(t, d, "192.0.2.1:1234"); rec.Code != http.StatusOK {
			t.Fatalf("request %d: %d %s", i+1, rec.Code, rec.Body)
		}
	}
	c.advance(20 * time.Second)
	rec := getSetup(t, d, "192.0.2.1:5678")
	if rec.Code != http.StatusTooManyRequests || rec.Body.String() != limited || rec.Header().Get("Retry-After") != "40" {
		t.Errorf("61st: %d %v %s", rec.Code, rec.Header(), rec.Body)
	}
	if rec := getSetup(t, d, "192.0.2.2:1234"); rec.Code != http.StatusOK {
		t.Errorf("other address: %d %s", rec.Code, rec.Body)
	}
	c.advance(40 * time.Second)
	if rec := getSetup(t, d, "192.0.2.1:1234"); rec.Code != http.StatusOK {
		t.Errorf("next window: %d %s", rec.Code, rec.Body)
	}

	// No overall cap: 2000 requests from 40 addresses in one window all pass.
	c.advance(time.Minute)
	for i := range 2000 {
		addr := fmt.Sprintf("198.51.100.%d:1", i/50)
		if rec := getSetup(t, d, addr); rec.Code != http.StatusOK {
			t.Fatalf("request %d: %d %s", i+1, rec.Code, rec.Body)
		}
	}
}

// TestSetupRouteRateLimitIPv6: the addresses of one IPv6 /64 share a count; another /64 has its
// own.
func TestSetupRouteRateLimitIPv6(t *testing.T) {
	t.Parallel()
	d := setupDashboard(t, dashboard.Deps{Permissions: report{Server: permissions.MembershipIn}}, newClock())
	for i := range 60 {
		addr := fmt.Sprintf("[2001:db8:1:2::%x]:443", i+1)
		if rec := getSetup(t, d, addr); rec.Code != http.StatusOK {
			t.Fatalf("request %d: %d %s", i+1, rec.Code, rec.Body)
		}
	}
	if rec := getSetup(t, d, "[2001:db8:1:2:ffff:ffff:ffff:ffff]:443"); rec.Code != http.StatusTooManyRequests {
		t.Errorf("same /64: %d %s", rec.Code, rec.Body)
	}
	if rec := getSetup(t, d, "[2001:db8:1:3::1]:443"); rec.Code != http.StatusOK {
		t.Errorf("other /64: %d %s", rec.Code, rec.Body)
	}
}

// TestStatusRouteDropsInvite: /api/status sends the invite link as permissions.inviteUrl only,
// never as a row's field; the permissions row's other fields stay.
func TestStatusRouteDropsInvite(t *testing.T) {
	t.Parallel()
	rows := healthRows{
		{Module: "permissions", Health: core.Health{State: core.StateDegraded, Detail: "Not in the server", Fields: []core.Field{
			{Name: "Invite", Value: testInvite},
		}}},
		{Module: "cmdsync", Health: core.Health{State: core.StateDegraded, Detail: "Commands not registered", Fields: []core.Field{
			{Name: "Mode", Value: "x"}, {Name: "Invite", Value: testInvite},
		}}},
	}
	d := setupDashboard(t, dashboard.Deps{
		Permissions: report{Server: permissions.MembershipOut, InviteURL: testInvite}, Health: rows,
	}, nil)
	dashboard.SetGate(d, allow(webapi.Viewer{UserID: 1, Name: "ann", Admin: true}))
	rec := do(t, d, http.MethodGet, dashboard.PathStatus, nil)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || strings.Count(body, testInvite) != 1 || strings.Contains(body, `"name":"Invite"`) ||
		!strings.Contains(body, `"name":"Mode"`) || !strings.Contains(body, `"permissions":{"inServer":false,`) {
		t.Errorf("%d %s", rec.Code, body)
	}
}

// TestStatusRouteCommandsPending: /api/status carries the command registration.
func TestStatusRouteCommandsPending(t *testing.T) {
	t.Parallel()
	d := setupDashboard(t, dashboard.Deps{Permissions: fakePermissions{}, Commands: commands{pending: true, refused: true}}, nil)
	dashboard.SetGate(d, allow(webapi.Viewer{UserID: 1, Name: "ann", Admin: true}))
	rec := do(t, d, http.MethodGet, dashboard.PathStatus, nil)
	if rec.Code != http.StatusOK || !strings.HasSuffix(rec.Body.String(), `"commands":{"pending":true,"refused":true}}`) {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}
