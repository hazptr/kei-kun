package dashboard_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/access/accesstest"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/permissions"
	"github.com/hazptr/kei-kun/internal/webapi"
)

const testGuild snowflake.ID = 100

// testSecret is the fake OAuth2 client secret of the tests, and testClientID the application.
const (
	testSecret                = "test-client-secret"
	testClientID snowflake.ID = 4242
)

// testStaffRole is the Staff role of the test access document, which fakeAccess gives every
// member it lets in who isn't an Admin.
const testStaffRole snowflake.ID = 21

// testCaps is the real access service over the dashboard's declarations (and extra's), with
// testStaffRole as Staff's role, the document replaceable through doc.
func testCaps(tb testing.TB, doc *accesstest.Doc, extra ...core.Module) *accesstest.Access {
	tb.Helper()
	mods := append([]core.Module{accesstest.Declaring("dashboard", dashboard.Capabilities(), nil)}, extra...)
	return accesstest.Live(tb, doc, mods...)
}

// staffDoc is the test access document: testStaffRole is Staff.
func staffDoc() *accesstest.Doc {
	return accesstest.NewDoc(accesstest.Roles([]snowflake.ID{testStaffRole}, nil))
}

// testDeps are the dependencies of a test dashboard on dbtx and access, with the real clock: its
// reads run in db.Read on a pool, else straight on dbtx; the binding log is empty; requests
// render in their Accept-Language over the shipped catalogs; capabilities come from the real
// access service over staffDoc.
func testDeps(tb testing.TB, log *slog.Logger, dbtx db.DBTX, access dashboard.Access) dashboard.Deps {
	tb.Helper()
	read := func(_ context.Context, fn func(q db.DBTX) error) error { return fn(dbtx) }
	if pool, ok := dbtx.(*pgxpool.Pool); ok {
		read = func(ctx context.Context, fn func(q db.DBTX) error) error { return db.Read(ctx, pool, fn) }
	}
	return dashboard.Deps{
		Log: log, Now: time.Now, DB: dbtx, Read: read, BindingLog: noBindingLog{}, GuildID: testGuild,
		ClientID: testClientID, Access: access, Caps: testCaps(tb, staffDoc()),
		Health: fakeHealth{}, Gateway: fakeGateway{}, Version: "test", Started: time.Unix(1_700_000_000, 0).UTC(),
		Permissions: fakePermissions{}, Silent: testSilent, Names: discordtest.Caches(), Titles: core.Literal,
		SelfCache: cache.NewSelfUserCache(), SelfREST: &fakeSelfREST{err: errNoDiscord},
		People: newPeople(log, memberCache{}, fakeUsers{}), Emoji: &discordtest.Rest{}, Locales: i18n.NewLocales(i18ntest.Catalog(tb), core.Fixed(core.Shared{})),
	}
}

// testSilent is main's names of silent switches: github.hints', and the key itself for the rest.
func testSilent(key string) (name, state core.Msg) {
	if key == "github.hints" {
		return core.Msg{ID: "github.settings.hints.label", Pattern: "Issue hints"},
			core.Msg{ID: "github.settings.hints.silent", Pattern: "Issue hints: Shadow"}
	}
	return core.Literal(key), core.Literal(key)
}

// noBindingLog is a binding log without rows.
type noBindingLog struct{}

func (noBindingLog) BindingLog(context.Context, snowflake.ID, int64, int) ([]dashboard.BindingEntry, error) {
	return nil, nil
}

// fakePermissions is a permissions report missing one permission.
type fakePermissions struct{}

func (fakePermissions) Report() permissions.Report {
	return permissions.Report{Checked: true, Missing: []string{"Kick Members"}, InviteURL: "https://discord.com/oauth2/authorize?x"}
}

var errNoDB = errors.New("no database in this test")

// noDB is the database of tests that never reach it: every call fails.
type noDB struct{}

func (noDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errNoDB
}
func (noDB) Query(context.Context, string, ...any) (pgx.Rows, error) { return nil, errNoDB }
func (noDB) QueryRow(context.Context, string, ...any) pgx.Row        { return errRow{} }

type errRow struct{}

func (errRow) Scan(...any) error { return errNoDB }

// fakeHealth is a host's health report: a feature in each mode and a service with a problem.
type fakeHealth struct{}

func (fakeHealth) Health(context.Context) []core.ModuleHealth {
	return []core.ModuleHealth{
		{Module: "antispam", Mode: core.ModeShadow, Label: core.Literal("Anti-spam"), Group: "antispam", Host: core.HostStats{Handled: 3, QueuedBytes: 2048, DroppedProtected: 1}},
		{Module: "github", Label: core.Literal("GitHub"), Group: "github", Mode: core.ModeOn, Health: core.Health{Silent: []string{"github.hints"}}},
		{Module: "levels", Label: core.Literal("Levels"), Group: "levels", Mode: core.ModeOff},
		{Module: "dashboard", Label: core.Literal("Dashboard"), State: core.StateDegraded, Health: core.Health{
			Problems: []core.Problem{{State: core.StateDegraded, Text: core.Literal("Not reachable")}},
		}},
	}
}

// fakeGateway is a ready gateway with a 42 ms heartbeat.
type fakeGateway struct{}

func (fakeGateway) Latency() time.Duration { return 42 * time.Millisecond }
func (fakeGateway) Status() gateway.Status { return gateway.StatusReady }

const testHost = "localhost:8080"

// logs captures every record of a logger and its derived loggers.
type logs struct {
	mu  sync.Mutex
	all []record
}

type record struct {
	level slog.Level
	msg   string
	attrs map[string]string
}

func (l *logs) find(msg string) []record {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []record
	for _, r := range l.all {
		if r.msg == msg {
			out = append(out, r)
		}
	}
	return out
}

type logHandler struct {
	l     *logs
	attrs []slog.Attr
}

func (h logHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h logHandler) Handle(_ context.Context, r slog.Record) error {
	rec := record{level: r.Level, msg: r.Message, attrs: map[string]string{}}
	for _, a := range h.attrs {
		rec.attrs[a.Key] = a.Value.String()
	}
	r.Attrs(func(a slog.Attr) bool {
		rec.attrs[a.Key] = a.Value.String()
		return true
	})
	h.l.mu.Lock()
	h.l.all = append(h.l.all, rec)
	h.l.mu.Unlock()
	return nil
}

func (h logHandler) WithAttrs(as []slog.Attr) slog.Handler {
	return logHandler{l: h.l, attrs: append(append([]slog.Attr(nil), h.attrs...), as...)}
}

func (h logHandler) WithGroup(string) slog.Handler { return h }

// fixture writes a built SPA into a new temporary directory: an index, a hashed asset, a
// favicon, a dotfile, and a sub-directory.
func fixture(tb testing.TB) string {
	tb.Helper()
	dir := tb.TempDir()
	files := map[string]string{
		"index.html":            `<!doctype html><title>t</title><script type="module" src="/assets/app-3f9a1c.js"></script>` + "\n",
		"assets/app-3f9a1c.js":  "console.log(1)\n",
		"assets/app-3f9a1c.css": "body{}\n",
		"favicon.ico":           "ico",
		".env":                  "SECRET=1",
		".well-known/x":         "x",
		"docs/page.txt":         "page",
	}
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			tb.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			tb.Fatal(err)
		}
	}
	return dir
}

type options struct {
	baseURL string
	webDir  string
	listen  string
	over    func(*dashboard.Deps) // changes the dependencies; nil: none
}

// newDashboard builds a dashboard on a fixture (or opts.webDir), with its log.
func newDashboard(tb testing.TB, opts options, providers ...webapi.Provider) (*dashboard.Dashboard, *logs) {
	tb.Helper()
	if opts.baseURL == "" {
		opts.baseURL = "http://" + testHost
	}
	if opts.webDir == "" {
		opts.webDir = fixture(tb)
	}
	if opts.listen == "" {
		opts.listen = "127.0.0.1:0"
	}
	cfg, err := dashboard.ParseConfig(dashboard.Vars{BaseURL: opts.baseURL, Listen: opts.listen, WebDir: opts.webDir, ClientSecret: testSecret})
	if err != nil {
		tb.Fatal(err)
	}
	l := &logs{}
	deps := testDeps(tb, slog.New(logHandler{l: l}), noDB{}, &fakeAccess{})
	if opts.over != nil {
		opts.over(&deps)
	}
	d, err := dashboard.New(cfg, deps, providers...)
	if err != nil {
		tb.Fatal(err)
	}
	return d, l
}

// do sends one request through the dashboard's handler, middleware included.
func do(tb testing.TB, d *dashboard.Dashboard, method, target string, body io.Reader) *httptest.ResponseRecorder {
	tb.Helper()
	r := httptest.NewRequestWithContext(tb.Context(), method, target, body)
	r.Host = testHost
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	dashboard.Handler(d).ServeHTTP(rec, r)
	return rec
}

// provider is a test section: its routes need dashboard.use unless they Need another capability,
// and so does the section unless cap names another.
type provider struct {
	name, title string
	cap         core.CapID
	api         func(r *webapi.Router)
}

func (p provider) Name() string    { return p.name }
func (p provider) Title() core.Msg { return core.Literal(p.title) }
func (p provider) Cap() core.CapID {
	if p.cap == "" {
		return webapi.CapUse
	}
	return p.cap
}
func (p provider) API(r *webapi.Router) { p.api(r.Need(webapi.CapUse)) }

// allow is a gate letting every request through as v; a v without Caps holds Staff's default
// capabilities, and an Admin every dashboard capability.
func allow(v webapi.Viewer) func(*http.Request, webapi.Kind) (webapi.Viewer, *webapi.Error) {
	if v.Caps == nil {
		v.Caps = []core.CapID{dashboard.CapAudit, dashboard.CapHealth, dashboard.CapUse}
		if v.Admin {
			v.Caps = []core.CapID{dashboard.CapAudit, dashboard.CapFeatures, dashboard.CapHealth, dashboard.CapSetup, dashboard.CapUse}
		}
	}
	return func(*http.Request, webapi.Kind) (webapi.Viewer, *webapi.Error) { return v, nil }
}

// fakeAccess is the access check of the tests: it lets everyone in as a member with testStaffRole
// (Name "staff-<id>"), an Admin with Administrator and no role, or a member with roles of their
// own, unless told otherwise; it counts its calls, and can hold each call until released.
type fakeAccess struct {
	mu      sync.Mutex
	calls   int
	refuse  map[snowflake.ID]bool
	admin   map[snowflake.ID]bool
	roles   map[snowflake.ID][]snowflake.ID // instead of testStaffRole
	timeout map[snowflake.ID]time.Time      // when their timeout ends
	err     error                           // returned for everyone (Discord failing)
	hold    chan struct{}                   // when set, each call waits for it to close
	started chan struct{}                   // when set, each call sends on it first
}

func (f *fakeAccess) Check(ctx context.Context, id snowflake.ID) (dashboard.Staff, error) {
	f.mu.Lock()
	f.calls++
	refused, admin, err, hold, started := f.refuse[id], f.admin[id], f.err, f.hold, f.started
	roles, own := f.roles[id]
	timeout := f.timeout[id]
	f.mu.Unlock()
	if started != nil {
		started <- struct{}{}
	}
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return dashboard.Staff{}, ctx.Err()
		}
	}
	switch {
	case err != nil:
		return dashboard.Staff{}, err
	case refused:
		return dashboard.Staff{}, fmt.Errorf("member: %w", dashboard.ErrRefused)
	}
	st := dashboard.Staff{Name: "staff-" + id.String(), Avatar: "a1b2", Admin: admin, RoleIDs: []snowflake.ID{testStaffRole}}
	st.Username, st.TimeoutUntil = "user-"+id.String(), timeout
	switch {
	case admin:
		st.RoleIDs, st.Permissions = nil, discord.PermissionAdministrator
	case own:
		st.RoleIDs = roles
	}
	return st, nil
}

func (f *fakeAccess) set(fn func(f *fakeAccess)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

func (f *fakeAccess) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// clock is a settable clock.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *clock { return &clock{t: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)} }

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}
