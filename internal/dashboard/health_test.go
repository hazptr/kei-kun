package dashboard_test

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/goldentest"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// TestHealth: the dashboard's own row in each state.
func TestHealth(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "", things())
	ck := h.signIn(40, false)
	well := health(h)
	h.access.set(func(f *fakeAccess) { f.err = errors.New("discord 502") })
	h.clock.Advance(time.Minute)
	h.do(req{method: http.MethodPost, path: "/api/m/things/things", ck: ck})
	discordDown := health(h)
	h.access.set(func(f *fakeAccess) { f.err = nil })
	h.clock.Advance(5 * time.Minute)
	if _, err := h.pool.Exec(t.Context(), `DROP TABLE dashboard_audit`); err != nil {
		t.Fatal(err)
	}
	h.do(req{method: http.MethodPost, path: "/api/m/things/things", ck: ck})
	auditFailed := health(h)
	proxies := newOAuthEnv(t, oauthOpts{baseURL: "https://" + testHost, shared: staffAccess()})
	header := newOAuthEnv(t, oauthOpts{baseURL: "https://" + testHost, shared: staffAccess(), proxies: "loopback", header: "CF-Connecting-IP"})
	header.verifiedFail("127.0.0.1", nil)
	missing, _ := newDashboard(t, options{webDir: "/nonexistent-web"})
	healthtest.Golden(t, []healthtest.Case{
		{Name: "one session", Health: well},
		{Name: "Discord down", Health: discordDown},
		{Name: "audit failed", Health: auditFailed},
		{Name: "no trusted proxies", Health: proxies.d.Health(t.Context())},
		{Name: "address header unusable", Health: header.d.Health(t.Context())},
		{Name: "no web files, no database", Health: missing.Health(t.Context())},
	})
}

// valueRows are a report with every kind of value, problem and fix, whose IDs are cached or not.
func valueRows() healthRows {
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	figure := func(label string, v core.Value) core.Figure { return core.Figure{Label: core.Literal(label), Value: v} }
	return healthRows{
		{
			Module: "levels", Label: core.Literal("Levels"), Group: "levels", Mode: core.ModeOn, State: core.StateDown,
			Health: core.Health{
				Problems: []core.Problem{
					{State: core.StateDown, Text: core.MsgHealthNoStatus()},
					{State: core.StateDegraded, Subject: core.ChannelID(5), Text: core.MsgHealthMissingPermissions(), Retry: at},
					{State: core.StateDegraded, Subject: core.RoleID(6), Text: core.Literal("x"), Fix: core.FixSetting("levels", "rewards"), Part: "levels.rewards"},
					{State: core.StateDegraded, Text: core.Literal("y"), Fix: &core.Fix{Invite: testInvite, Join: true}},
				},
				Silent: []string{"github.hints"},
				Groups: []core.Group{
					{Figures: []core.Figure{
						{Label: core.Literal("Count"), Value: core.Count(12345), Headline: true},
						figure("Ratio", core.Ratio{N: 0, Of: 1500}), figure("At", core.At(at)), figure("Never", core.At{}),
						figure("Word", core.Literal("Off")),
						figure("Link", core.Link{Text: core.Literal("Posted"), URL: "https://discord.com/channels/1/2"}),
						figure("Role", core.RoleID(66)), figure("Member", core.UserID(7)), figure("No member", core.UserID(77)),
						figure("List", core.NewList([]core.Value{core.ChannelID(55), core.UserID(7), core.Count(1)})),
					}},
					{Title: core.Literal("example-org/app"), State: core.StateDegraded, Figures: []core.Figure{figure("Items", core.Count(3))}},
				},
				Queues: []core.QueueHealth{
					{Label: core.Literal("Role changes"), Max: 1000},
					{
						Label: core.Literal("Posts"), Waiting: 2, Bytes: 2048, OldestAt: at,
						Dropped: 3, DroppedProtected: 1, Failed: 4, Expired: 5,
					},
				},
			},
			Host: core.HostStats{Handled: 3, QueuedBytes: 2048, DroppedProtected: 1},
		},
		{Module: "status", Label: core.Literal("Status")},
	}
}

func valueDashboard(t *testing.T, over func(*dashboard.Deps)) *dashboard.Dashboard {
	t.Helper()
	names := discordtest.Caches()
	names.AddRole(discord.Role{ID: 6, GuildID: testGuild, Name: "Regular"})
	names.AddMember(discord.Member{GuildID: testGuild, User: discord.User{ID: 7, Username: "ann"}})
	var rules discord.GuildTextChannel
	if err := json.Unmarshal([]byte(`{"id":"5","guild_id":"`+testGuild.String()+`","type":0,"name":"rules"}`), &rules); err != nil {
		t.Fatal(err)
	}
	names.AddChannel(rules)
	d, _ := newDashboard(t, options{over: func(deps *dashboard.Deps) {
		deps.Health, deps.Names = valueRows(), names
		if over != nil {
			over(deps)
		}
	}})
	dashboard.SetGate(d, allow(webapi.Viewer{UserID: 1, Name: "ann"}))
	return d
}

// TestStatusRoute: /api/status carries the host's report, the gateway and the version, every value
// rendered: testdata/status.golden.
func TestStatusRoute(t *testing.T) {
	t.Parallel()
	rec := do(t, valueDashboard(t, nil), http.MethodGet, dashboard.PathStatus, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	v := jsontext.Value(rec.Body.Bytes())
	if err := v.Indent(jsontext.WithIndent("  ")); err != nil {
		t.Fatal(err)
	}
	goldentest.Check(t, "status.golden", v.String()+"\n")
}

// TestStatusOrder: the feature modules come in the modules group's order, then the services in the
// report's.
func TestStatusOrder(t *testing.T) {
	t.Parallel()
	d, _ := newDashboard(t, options{over: func(deps *dashboard.Deps) {
		deps.Health = healthRows{
			{Module: "binding"},
			{Module: "levels", Mode: core.ModeOff},
			{Module: "access"},
			{Module: "github", Mode: core.ModeOn},
			{Module: "antispam", Mode: core.ModeShadow},
			{Module: "router"},
		}
		withModes(t, deps)
	}})
	dashboard.SetGate(d, allow(webapi.Viewer{UserID: 1, Name: "ann"}))
	var st dashboard.Status
	if err := json.Unmarshal(do(t, d, http.MethodGet, dashboard.PathStatus, nil).Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	got := make([]string, len(st.Modules))
	for i := range st.Modules {
		got[i] = st.Modules[i].Module
	}
	if want := []string{"antispam", "github", "levels", "binding", "access", "router"}; !slices.Equal(got, want) {
		t.Errorf("modules = %v, want %v", got, want)
	}
}

// TestStatusRoutePseudo: what the dashboard adds to a report comes from the catalog.
func TestStatusRoutePseudo(t *testing.T) {
	t.Parallel()
	d := valueDashboard(t, func(deps *dashboard.Deps) { deps.Locales = i18ntest.Fixed{Printer: i18ntest.Pseudo(t)} })
	var st dashboard.Status
	if err := json.Unmarshal(do(t, d, http.MethodGet, dashboard.PathStatus, nil).Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	for _, f := range st.Modules[0].Groups[0].Figures {
		switch f.Label {
		case "Never", "Role", "No member":
			i18ntest.NoEnglish(t, f.Value.Text)
		}
	}
}
