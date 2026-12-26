package dashboard_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/apicli"
	"github.com/hazptr/kei-kun/internal/clisock"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/logtest"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// acting is a section whose changes say who the viewer is, need a capability staff lack, or panic.
func acting() provider {
	return provider{name: "acting", title: "Acting", api: func(r *webapi.Router) {
		who := func(r *http.Request, _ thing) (webapi.Viewer, error) {
			webapi.SetAuditSummary(r, "who")
			return webapi.ViewerOf(r), nil
		}
		webapi.Post(r, "/who", who)
		webapi.Post(r.Need(dashboard.CapSetup), "/setup", who)
		webapi.Post(r, "/panics", func(*http.Request, thing) (thing, error) {
			panic("handler bug") //nolint:forbidigo // the panic under test
		})
		webapi.Get(r, "/read", func(*http.Request) (thing, error) { return thing{}, nil })
	}}
}

// localHarness is a harness whose dashboard also has the CLI's socket, running until the test ends.
type localHarness struct {
	*harness
	socket    string
	installed *[]string // the groups Install was asked for
}

func newLocalHarness(t *testing.T, over func(*dashboard.Deps)) localHarness {
	t.Helper()
	l := localHarness{socket: filepath.Join(t.TempDir(), "s", "cli.sock"), installed: &[]string{}}
	l.harness = newHarnessWith(t, "", func(deps *dashboard.Deps) {
		deps.Socket = l.socket
		deps.Install = func(_ context.Context, group string) (bool, error) {
			*l.installed = append(*l.installed, group)
			switch group {
			case "none":
				return false, dashboard.ErrNoGroup
			case "broken":
				return false, errBroken
			}
			return group == "modules", nil
		}
		if over != nil {
			over(deps)
		}
	}, things(), acting())
	runJob(t, l.d, "cli")
	if err := dashboard.WaitLocal(t.Context(), l.d); err != nil {
		t.Fatal(err)
	}
	return l
}

// job is d's job name.
func job(t *testing.T, d *dashboard.Dashboard, name string) core.Job {
	t.Helper()
	for _, j := range d.Jobs() {
		if j.Name == name {
			return j
		}
	}
	t.Fatalf("no job %s", name)
	return core.Job{}
}

// runJob runs d's job name until the test ends.
func runJob(t *testing.T, d *dashboard.Dashboard, name string) {
	t.Helper()
	j := job(t, d, name)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- j.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("job %s: %v", name, err)
		}
	})
}

// cli sends a request over the socket, as the member by unless it is "".
func (l localHarness) cli(method, path, by string) (status int, body string) {
	l.t.Helper()
	r, err := http.NewRequestWithContext(l.t.Context(), method, "http://kei-kun"+path, http.NoBody)
	if err != nil {
		l.t.Fatal(err)
	}
	if method != http.MethodGet {
		r.Body = io.NopCloser(strings.NewReader("{}"))
		r.Header.Set("Content-Type", "application/json")
	}
	if by != "" {
		r.Header.Set(dashboard.ByHeader, by)
	}
	return sendTo(l.t, clisock.Client(l.socket, 0), r)
}

func sendTo(t *testing.T, c *http.Client, r *http.Request) (status int, body string) {
	t.Helper()
	resp, err := c.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(b)
}

// vias are the audit rows' via, in order.
func (l localHarness) vias() []string {
	l.t.Helper()
	var out []string
	if err := l.pool.QueryRow(l.t.Context(), `SELECT coalesce(array_agg(via ORDER BY id), '{}') FROM dashboard_audit`).Scan(&out); err != nil {
		l.t.Fatal(err)
	}
	return out
}

// checkAudit fails t unless the audit holds want, all of it from the CLI.
func (l localHarness) checkAudit(want ...string) {
	l.t.Helper()
	if got := l.audit(); !slices.Equal(got, want) {
		l.t.Errorf("audit %q, want %q", got, want)
	}
	for _, via := range l.vias() {
		if via != dashboard.AuditCLI {
			l.t.Errorf("via %v, want cli", l.vias())
			return
		}
	}
}

// TestLocalAsBot: a request without a member acts as the bot, an administrator with its own roles,
// asking Discord nothing (it fails here), and is audited as the CLI's; a read isn't, and a
// handler's panic is a 500 with its row.
func TestLocalAsBot(t *testing.T) {
	t.Parallel()
	caches := discordtest.Caches()
	caches.SetSelfUser(discord.OAuth2User{User: discord.User{ID: 77, Username: "bot"}})
	nick := "Helper"
	caches.AddMember(discord.Member{User: discord.User{ID: 77, Username: "bot"}, Nick: &nick, GuildID: testGuild, RoleIDs: []snowflake.ID{5}})
	l := newLocalHarness(t, func(deps *dashboard.Deps) { deps.SelfCache, deps.Names = caches, caches })
	l.access.set(func(f *fakeAccess) { f.err = errors.New("discord 502") })
	status, body := l.cli("POST", "/api/m/acting/setup", "")
	for _, want := range []string{`"77"`, `"Helper"`, `"bot"`, `"5"`, `"Admin":true`} {
		if status != http.StatusOK || !strings.Contains(body, want) {
			t.Errorf("as the bot: %d %s, want %s", status, body, want)
		}
	}
	if status, body = l.cli("GET", "/api/m/acting/read", ""); status != http.StatusOK {
		t.Errorf("read: %d %s", status, body)
	}
	if status, body = l.cli("POST", "/api/m/acting/panics", ""); status != http.StatusInternalServerError || !strings.Contains(body, `"requestId":"`) {
		t.Errorf("panic: %d %s", status, body)
	}
	if n := l.access.callCount(); n != 0 {
		t.Errorf("%d access checks", n)
	}
	l.checkAudit("77 POST /api/m/acting/setup acting 200 who", "77 POST /api/m/acting/panics acting 500 NULL")
}

// TestLocalBeforeReady: before the gateway gave the bot's user, it acts under the application's ID.
func TestLocalBeforeReady(t *testing.T) {
	t.Parallel()
	l := newLocalHarness(t, nil)
	if status, body := l.cli("POST", "/api/m/acting/who", ""); status != http.StatusOK {
		t.Errorf("%d %s", status, body)
	}
	l.checkAudit(testClientID.String() + " POST /api/m/acting/who acting 200 who")
}

// TestLocalBy: a request naming a member has that member's rights now, and one refused, held by a
// timeout or not checked because Discord fails changes neither their sessions nor what the web does.
func TestLocalBy(t *testing.T) {
	t.Parallel()
	l := newLocalHarness(t, nil)
	sessions := map[snowflake.ID]*http.Cookie{}
	for _, id := range []snowflake.ID{40, 41, 42} {
		sessions[id] = l.signIn(id, false)
	}
	if _, err := l.pool.Exec(t.Context(), `TRUNCATE dashboard_audit`); err != nil { // the sign-ins
		t.Fatal(err)
	}
	stored := func() (out string) {
		t.Helper()
		if err := l.pool.QueryRow(t.Context(), `SELECT string_agg(s::text, ';' ORDER BY user_id) FROM dashboard_sessions s`).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	before := stored()
	l.access.set(func(f *fakeAccess) {
		f.refuse = map[snowflake.ID]bool{41: true}
		f.roles = map[snowflake.ID][]snowflake.ID{43: {}}
		f.timeout = map[snowflake.ID]time.Time{42: l.clock.Now().Add(time.Hour)}
	})
	for _, tt := range []struct {
		name, method, path, by string
		status                 int
		code                   string
	}{
		{"staff", "POST", "/who", "40", 200, `"staff-40"`},
		{"a capability staff lack", "POST", "/setup", "40", 403, webapi.CodeMissingCapability},
		{"not a member", "POST", "/who", "41", 403, webapi.CodeForbidden},
		{"no dashboard.use", "POST", "/who", "43", 403, webapi.CodeForbidden},
		{"timed out", "POST", "/who", "42", 403, webapi.CodeTimedOut},
		{"timed out, reading", "GET", "/read", "42", 200, ""},
		{"no ID", "POST", "/who", "ann", 400, webapi.CodeBadRequest},
		{"zero", "POST", "/who", "0", 400, webapi.CodeBadRequest},
	} {
		if status, body := l.cli(tt.method, "/api/m/acting"+tt.path, tt.by); status != tt.status || !strings.Contains(body, tt.code) {
			t.Errorf("%s: %d %s, want %d %s", tt.name, status, body, tt.status, tt.code)
		}
	}
	for _, by := range [][]string{{""}, {" "}, {"40", "40"}} { // named, but nobody or not one: never the bot
		r, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://kei-kun/api/m/acting/setup", strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		r.Header = http.Header{"Content-Type": {"application/json"}, dashboard.ByHeader: by}
		if status, body := sendTo(t, clisock.Client(l.socket, 0), r); status != http.StatusBadRequest || !strings.Contains(body, webapi.CodeBadRequest) {
			t.Errorf("by %q: %d %s", by, status, body)
		}
	}
	l.access.set(func(f *fakeAccess) { f.err = errors.New("discord 502") })
	if status, body := l.cli("POST", "/api/m/acting/who", "40"); status != http.StatusServiceUnavailable || !strings.Contains(body, webapi.CodeDiscordUnavailable) {
		t.Errorf("Discord failing: %d %s", status, body)
	}
	l.access.set(func(f *fakeAccess) { f.err = nil })
	if after := stored(); after != before {
		t.Errorf("sessions %s, before %s", after, before)
	}
	l.checkAudit(
		"40 POST /api/m/acting/who acting 200 who", "40 POST /api/m/acting/setup acting 403 NULL",
		"41 POST /api/m/acting/who acting 403 NULL", "43 POST /api/m/acting/who acting 403 NULL",
		"42 POST /api/m/acting/who acting 403 NULL", "40 POST /api/m/acting/who acting 503 NULL",
	)
	// No back-off either: the web asks Discord about 40 again at once.
	l.clock.Advance(time.Minute)
	calls := l.access.callCount()
	expect(t, "40 on the web", l.do(req{method: "POST", path: "/api/m/acting/who", ck: sessions[40]}), http.StatusOK, "")
	if l.access.callCount() != calls+1 {
		t.Error("the web didn't check 40 again")
	}
	if hl := health(l.harness); strings.Contains(healthtest.Problems(&hl), "Discord didn't answer") {
		t.Errorf("health %+v", hl)
	}
}

// TestLocalInstall: the socket's settings route asks for the group, answers whether it needs a restart
// and leaves no audit row.
func TestLocalInstall(t *testing.T) {
	t.Parallel()
	l := newLocalHarness(t, nil)
	for group, want := range map[string]struct {
		status int
		body   string
	}{
		"tags": {200, `{"restart":false}`}, "modules": {200, `{"restart":true}`},
		"none": {404, `"not_found"`}, "broken": {500, `"internal"`},
	} {
		status, body := l.cli("POST", "/api/cli/settings/"+group, "")
		if status != want.status || !strings.Contains(body, want.body) {
			t.Errorf("%s: %d %s", group, status, body)
		}
	}
	if len(*l.installed) != 4 {
		t.Errorf("installed %v", *l.installed)
	}
	l.checkAudit()
}

// TestWebNeverLocal: over the web server's own listener, no path, method, header or host reaches the
// local API: every one of its routes wants a session, the settings route isn't there, and a signed-in
// member stays who they are. The same requests over the socket do get through.
func TestWebNeverLocal(t *testing.T) {
	t.Parallel()
	l := newLocalHarness(t, func(deps *dashboard.Deps) { deps.Now = time.Now }) // connection deadlines
	l.access.set(func(f *fakeAccess) { f.admin = map[snowflake.ID]bool{7: true} })
	runJob(t, l.d, "serve")
	addr, err := dashboard.WaitServing(t.Context(), l.d)
	if err != nil {
		t.Fatal(err)
	}
	web := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	headers := []map[string]string{
		{},
		{dashboard.ByHeader: "7"},
		{dashboard.ByHeader: ""},
		{dashboard.ByHeader: "7", "X-Forwarded-For": "127.0.0.1", "X-Real-Ip": "127.0.0.1", "Forwarded": "for=unix:;proto=http"},
		{dashboard.ByHeader: "7", "X-Forwarded-Host": "kei-kun", "X-Original-Url": "/api/cli/settings/tags", "X-Rewrite-Url": "/api/cli/settings/tags"},
		{dashboard.ByHeader: "7", "X-Http-Method-Override": "POST", "Origin": "http://" + testHost, "Sec-Fetch-Site": "same-origin", "X-Csrf-Token": "x"},
	}
	ask := func(method, host, path string, header map[string]string, ck *http.Cookie) (int, string) {
		t.Helper()
		r, reqErr := http.NewRequestWithContext(t.Context(), method, "http://"+addr.String()+"/", strings.NewReader("{}"))
		if reqErr != nil {
			t.Fatal(reqErr)
		}
		r.URL = &url.URL{Scheme: "http", Host: addr.String(), Opaque: path} // the path as written, unclean ones too
		r.Host = host
		r.Header.Set("Content-Type", "application/json")
		for k, v := range header {
			r.Header.Set(k, v)
		}
		if ck != nil {
			r.AddCookie(ck)
		}
		return sendTo(t, web, r)
	}
	routes := 0
	for _, g := range l.d.Routes() {
		if g.Cap == webapi.Public || !strings.HasPrefix(g.Path, "/api/") {
			continue
		}
		routes++
		path := strings.NewReplacer("{id}", "1", "{user}", "1").Replace(g.Path)
		for _, h := range headers {
			if status, body := ask(g.Method, testHost, path, h, nil); status != http.StatusUnauthorized {
				t.Errorf("%s %s with %v: %d %s", g.Method, path, h, status, body)
			}
		}
	}
	if routes < 10 {
		t.Errorf("%d routes tried", routes)
	}
	ck := l.signIn(40, false)
	for _, path := range []string{
		"/api/cli/settings/tags", "/api/cli", "/api/cli/", "/api//cli/settings/tags", "/api/m/../cli/settings/tags", "/api/%63li/settings/tags",
		"/cli/settings/tags", "//api/cli/settings/tags", "http://kei-kun/api/cli/settings/tags",
	} {
		for _, h := range headers {
			for _, c := range []*http.Cookie{nil, ck} {
				if status, body := ask("POST", testHost, path, h, c); status < 300 || strings.Contains(body, `"restart"`) {
					t.Errorf("POST %s with %v: %d %s", path, h, status, body)
				}
				if status, body := ask("POST", "kei-kun", path, h, c); status < 300 || strings.Contains(body, `"restart"`) {
					t.Errorf("POST %s for host kei-kun with %v: %d %s", path, h, status, body)
				}
			}
		}
	}
	for _, c := range []*http.Cookie{nil, ck} {
		if status, body := ask("GET", testHost, apicli.PathCommands, headers[1], c); status < 300 || strings.Contains(body, `"commands"`) {
			t.Errorf("GET %s: %d %s", apicli.PathCommands, status, body)
		}
	}
	if len(*l.installed) != 0 {
		t.Errorf("installed %v", *l.installed)
	}
	if got := l.audit(); len(got) != 1 { // 40's sign-in
		t.Errorf("audit %q", got)
	}
	// 40 naming an administrator is still 40, on the dashboard.
	named := map[string]string{dashboard.ByHeader: "7"}
	expect(t, "40 as 7", l.do(req{method: "POST", path: "/api/m/acting/setup", ck: ck, header: named}), http.StatusForbidden, webapi.CodeMissingCapability)
	if got, vias := l.audit(), l.vias(); len(got) != 2 || !strings.HasPrefix(got[1], "40 ") || slices.Contains(vias, dashboard.AuditCLI) {
		t.Errorf("audit %q via %v", got, vias)
	}
	// What was refused is what the socket has.
	if status, body := l.cli("POST", "/api/cli/settings/tags", ""); status != http.StatusOK || len(*l.installed) != 1 {
		t.Errorf("over the socket: %d %s", status, body)
	}
	if status, body := l.cli("POST", "/api/m/acting/setup", "7"); status != http.StatusOK {
		t.Errorf("over the socket as 7: %d %s", status, body)
	}
}

// TestLocalOnly: without a base URL the socket is all there is: no web job, no handler, a healthy row,
// and of the API everything but what belongs to a browser.
func TestLocalOnly(t *testing.T) {
	t.Parallel()
	logs := &logtest.Log{}
	deps := testDeps(t, slog.New(logs), noDB{}, &fakeAccess{})
	deps.Socket, deps.Install = filepath.Join(t.TempDir(), "s", "cli.sock"), func(context.Context, string) (bool, error) { return false, nil }
	d, err := dashboard.New(dashboard.Config{}, deps, things())
	if err != nil {
		t.Fatal(err)
	}
	if hl := d.Health(t.Context()); !strings.Contains(healthtest.Problems(&hl), "The command line can't reach the bot") {
		t.Errorf("before serving: %+v", hl)
	}
	if jobs := d.Jobs(); len(jobs) != 1 || jobs[0].Name != "cli" || dashboard.Handler(d) != nil {
		t.Errorf("jobs %+v, web handler %v", jobs, dashboard.Handler(d))
	}
	runJob(t, d, "cli")
	if err := dashboard.WaitLocal(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	if hl := d.Health(t.Context()); len(hl.Problems)+len(hl.Groups) != 0 {
		t.Errorf("health %+v", hl)
	}
	l := localHarness{harness: &harness{t: t, d: d}, socket: deps.Socket}
	for path, want := range map[string]int{
		"/api/m/things/things/1": 200, dashboard.PathStatus: 200,
		apicli.PathCommands: 500, // there, but things has a raw route, of which no command can be made
		dashboard.PathMe:    404, dashboard.PathLogout: 404, dashboard.PathSetup: 404, dashboard.PathBrand: 404,
		"/": 404, "/auth/login": 404, "/auth/callback": 404, "/privacy": 404, "/api/m/things/nothing": 404, "/api": 404,
	} {
		if status, body := l.cli("GET", path, ""); status != want {
			t.Errorf("GET %s: %d %s, want %d", path, status, body, want)
		}
	}
	if recs := logs.Find("sign-in backoff off"); len(recs) != 0 {
		t.Errorf("logged %+v", recs)
	}
	deps.Install = nil
	if _, err := dashboard.New(dashboard.Config{}, deps); err == nil {
		t.Error("a socket without Install: no error")
	}
}

// TestLocalInUse: a second bot on the socket serves none and says so, and the first still answers.
func TestLocalInUse(t *testing.T) {
	t.Parallel()
	l := newLocalHarness(t, nil)
	deps := testDeps(t, slog.New(slog.DiscardHandler), noDB{}, &fakeAccess{})
	deps.Socket, deps.Install = l.socket, func(context.Context, string) (bool, error) { return false, nil }
	second, err := dashboard.New(dashboard.Config{}, deps)
	if err != nil {
		t.Fatal(err)
	}
	if err := job(t, second, "cli").Run(t.Context()); !errors.Is(err, clisock.ErrInUse) {
		t.Errorf("the second: %v", err)
	}
	if hl := second.Health(t.Context()); len(hl.Problems) != 1 || hl.Problems[0].State != core.StateDegraded {
		t.Errorf("its health %+v", hl)
	}
	if status, _ := l.cli("GET", "/api/m/acting/read", ""); status != http.StatusOK {
		t.Errorf("the first: %d", status)
	}
	var none net.Addr
	if dashboard.Addr(second) != none {
		t.Error("the second listens on the network")
	}
}

// TestLocalMember: the CLI learns who a member is from the member cache alone, and whether that is complete.
func TestLocalMember(t *testing.T) {
	t.Parallel()
	var listed atomic.Bool
	l := newLocalHarness(t, func(deps *dashboard.Deps) {
		deps.People = newPeople(slog.New(slog.DiscardHandler), memberCache{{User: discord.User{ID: 1215000000000000061, Username: "ann"}}}, fakeUsers{})
		deps.Listed = listed.Load
	})
	for _, tt := range []struct {
		id     string
		listed bool
		status int
		want   string
	}{
		{"1215000000000000061", false, 200, `{"name":"ann","left":false,"loading":true}`},
		{"1215000000000000062", false, 200, `{"name":"","left":true,"loading":true}`},
		{"1215000000000000062", true, 200, `{"name":"","left":true,"loading":false}`},
		{"ann", true, 404, "not_found"},
	} {
		listed.Store(tt.listed)
		if status, body := l.cli(http.MethodGet, "/api/cli/members/"+tt.id, ""); status != tt.status || !strings.Contains(body, tt.want) {
			t.Errorf("%s = %d, %s", tt.id, status, body)
		}
	}
}
