package dashboard_test

import (
	"bufio"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/testdb"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// streams is a test section of Raw endpoints that stream, panic or stop half-way.
func streams(proceed <-chan struct{}) provider {
	return provider{name: "s", title: "S", api: func(r *webapi.Router) {
		webapi.Raw(r, http.MethodGet, "/abort", func(http.ResponseWriter, *http.Request) error {
			panic(http.ErrAbortHandler) //nolint:forbidigo // the abort under test
		}, webapi.RawOpts{})
		webapi.Raw(r, http.MethodGet, "/half", func(w http.ResponseWriter, _ *http.Request) error {
			_, _ = io.WriteString(w, "part")
			if err := http.NewResponseController(w).Flush(); err != nil {
				panic(err) //nolint:forbidigo // fails the request, which the test sees
			}
			panic("bug after a partial write") //nolint:forbidigo // the panic under test
		}, webapi.RawOpts{})
		webapi.Raw(r, http.MethodGet, "/stream", func(w http.ResponseWriter, r *http.Request) error {
			dl, _ := r.Context().Deadline()
			_, _ = fmt.Fprintf(w, "deadline in %s\n", time.Until(dl).Round(time.Minute))
			w.(http.Flusher).Flush() //nolint:forcetypeassert,errcheck // statusWriter is a Flusher; the test fails otherwise
			<-proceed
			_, _ = io.WriteString(w, "end\n")
			return nil
		}, webapi.RawOpts{Timeout: 10 * time.Minute})
		webapi.Raw(r, http.MethodPost, "/nothing", func(http.ResponseWriter, *http.Request) error { return nil },
			webapi.RawOpts{})
		webapi.Get(r, "/cancelled", func(r *http.Request) (string, error) {
			return "", fmt.Errorf("load: %w", r.Context().Err())
		})
		webapi.Get(r, "/slow-dependency", func(*http.Request) (string, error) {
			return "", fmt.Errorf("query: %w", context.DeadlineExceeded)
		})
	}}
}

// serveTest runs d's handler on a real test server, for what a recorder can't show
// (aborted connections, flushing).
func serveTest(tb testing.TB, d *dashboard.Dashboard) *httptest.Server {
	tb.Helper()
	srv := httptest.NewServer(dashboard.Handler(d))
	tb.Cleanup(srv.Close)
	return srv
}

// fetch sends one request to srv for the dashboard's host and reads the whole response.
func fetch(tb testing.TB, srv *httptest.Server, method, path string) (int, http.Header, []byte, error) {
	tb.Helper()
	req, err := http.NewRequestWithContext(tb.Context(), method, srv.URL+path, http.NoBody)
	if err != nil {
		return 0, nil, nil, err
	}
	req.Host = testHost
	resp, err := srv.Client().Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, b, err
}

// TestPanicsAbort: a deliberate abort is passed on unlogged, and a panic after a partial
// write is logged and drops the connection, so the client never reads a complete response.
func TestPanicsAbort(t *testing.T) {
	t.Parallel()
	d, logs := newDashboard(t, options{}, streams(nil))
	dashboard.SetGate(d, allow(webapi.Viewer{Name: "ann"}))
	srv := serveTest(t, d)

	if status, _, _, err := fetch(t, srv, "GET", "/api/m/s/abort"); err == nil {
		t.Errorf("abort: got a response %d", status)
	}
	_, _, body, err := fetch(t, srv, "GET", "/api/m/s/half")
	if err == nil || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("half: read %q, %v; want a truncated body", body, err)
	}
	recs := logs.Find("request panicked")
	if len(recs) != 1 || !strings.Contains(recs[0].Attrs["panic"], "partial write") {
		t.Errorf("logged %+v, want the one real panic", recs)
	}
}

// TestRawStreaming: a Raw route's own timeout sets its deadline, and it can flush through the
// dashboard's writer: the client reads the first chunk before the handler finishes.
func TestRawStreaming(t *testing.T) {
	t.Parallel()
	proceed := make(chan struct{})
	d, _ := newDashboard(t, options{}, streams(proceed))
	dashboard.SetGate(d, allow(webapi.Viewer{Name: "ann"}))
	srv := serveTest(t, d)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/api/m/s/stream", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = testHost
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	br := bufio.NewReader(resp.Body)
	first, err := br.ReadString('\n')
	if err != nil || first != "deadline in 10m0s\n" {
		t.Fatalf("first chunk %q, %v", first, err)
	}
	close(proceed)
	if rest, err := io.ReadAll(br); err != nil || string(rest) != "end\n" {
		t.Errorf("rest %q, %v", rest, err)
	}
}

func TestContextErrors(t *testing.T) {
	t.Parallel()
	d, logs := newDashboard(t, options{}, streams(nil))
	dashboard.SetGate(d, allow(webapi.Viewer{Name: "ann"}))

	// The client went away: nothing is written, a debug record says so.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r := httptest.NewRequestWithContext(ctx, "GET", "/api/m/s/cancelled", nil)
	r.Host = testHost
	rec := httptest.NewRecorder()
	dashboard.Handler(d).ServeHTTP(rec, r)
	if rec.Body.Len() != 0 {
		t.Errorf("cancelled: wrote %q", rec.Body)
	}
	if recs := logs.Find("api request cancelled"); len(recs) != 1 || recs[0].Level != slog.LevelDebug {
		t.Errorf("cancelled: logged %+v", recs)
	}

	// A deadline ran out: 503 timeout, at warn.
	rec = do(t, d, "GET", "/api/m/s/slow-dependency", nil)
	var env webapi.Envelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || rec.Code != http.StatusServiceUnavailable ||
		env.Error.Code != "timeout" || env.Error.Message != "Timed out." || env.Error.RequestID == "" {
		t.Errorf("deadline: %d %s (%v)", rec.Code, rec.Body, err)
	}
	if recs := logs.Find("api request timed out"); len(recs) != 1 || recs[0].Level != slog.LevelWarn {
		t.Errorf("deadline: logged %+v", recs)
	}
	if recs := logs.Find("api request failed"); len(recs) != 0 {
		t.Errorf("logged as failures: %+v", recs)
	}
}

// TestNothingWrittenLogged200: a handler that writes nothing is logged as the 200 the server
// sends.
func TestNothingWrittenLogged200(t *testing.T) {
	t.Parallel()
	d, logs := newDashboard(t, options{}, streams(nil))
	dashboard.SetGate(d, allow(webapi.Viewer{Name: "ann"}))
	if rec := do(t, d, "POST", "/api/m/s/nothing", strings.NewReader("{}")); rec.Code != http.StatusOK {
		t.Errorf("status %d", rec.Code)
	}
	if recs := logs.Find("request"); len(recs) != 1 || recs[0].Attrs["status"] != "200" {
		t.Errorf("logged %+v", recs)
	}
}

// TestIndexValidators: index.html and other non-asset files carry an ETag of size and mtime
// and no Last-Modified, so a rolled-back (older) index is never a 304; assets keep
// Last-Modified.
func TestIndexValidators(t *testing.T) {
	t.Parallel()
	dir := fixture(t)
	d, _ := newDashboard(t, options{webDir: dir})
	get := func(path string, h map[string]string) *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(t.Context(), "GET", path, nil)
		r.Host = testHost
		for k, v := range h {
			r.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		dashboard.Handler(d).ServeHTTP(rec, r)
		return rec
	}
	first := get("/m/settings", nil)
	etag := first.Header().Get("ETag")
	if etag == "" || first.Header().Get("Last-Modified") != "" {
		t.Fatalf("headers %v", first.Header())
	}
	if rec := get("/", map[string]string{"If-None-Match": etag}); rec.Code != http.StatusNotModified {
		t.Errorf("same index: %d", rec.Code)
	}
	future := time.Now().Add(time.Hour).UTC().Format(http.TimeFormat)
	if rec := get("/", map[string]string{"If-Modified-Since": future}); rec.Code != http.StatusOK {
		t.Errorf("If-Modified-Since decided: %d", rec.Code)
	}
	// Roll back: same size, an older modification time.
	old := time.Now().Add(-24 * time.Hour)
	if err := os.Chtimes(filepath.Join(dir, "index.html"), old, old); err != nil {
		t.Fatal(err)
	}
	if rec := get("/", map[string]string{"If-None-Match": etag}); rec.Code != http.StatusOK || rec.Header().Get("ETag") == etag {
		t.Errorf("rolled back: %d %q", rec.Code, rec.Header().Get("ETag"))
	}
	if rec := get("/assets/app-3f9a1c.js", nil); rec.Header().Get("Last-Modified") == "" || rec.Header().Get("ETag") != "" {
		t.Errorf("asset headers %v", rec.Header())
	}
}

func TestHeadOnGet(t *testing.T) {
	t.Parallel()
	d, _ := newDashboard(t, options{}, things())
	dashboard.SetGate(d, allow(webapi.Viewer{Name: "ann"}))
	status, header, b, err := fetch(t, serveTest(t, d), "HEAD", "/api/m/things/things/1")
	if err != nil {
		t.Fatal(err)
	}
	if status != http.StatusOK || len(b) != 0 || header.Get("Content-Type") != "application/json" {
		t.Errorf("HEAD: %d %q %v", status, b, header)
	}
}

// TestAPINeverRedirects: a path the mux would redirect is a 404 envelope under /api.
func TestAPINeverRedirects(t *testing.T) {
	t.Parallel()
	d, _ := newDashboard(t, options{}, things())
	dashboard.SetGate(d, allow(webapi.Viewer{Name: "ann"}))
	for _, p := range []string{"/api/m/things//things/1", "/api/m/things/./things/1", "/api/m/x/../things/things/1"} {
		rec := do(t, d, "GET", p, nil)
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `"code":"not_found"`) || rec.Header().Get("Location") != "" {
			t.Errorf("%s: %d %s", p, rec.Code, rec.Body)
		}
	}
}

func TestNewDeps(t *testing.T) {
	t.Parallel()
	cfg, err := dashboard.ParseConfig(dashboard.Vars{BaseURL: "http://localhost:8080", ClientSecret: testSecret})
	if err != nil {
		t.Fatal(err)
	}
	full := testDeps(t, slog.New(slog.DiscardHandler), noDB{}, &fakeAccess{})
	for _, tt := range []struct {
		want string
		drop func(d *dashboard.Deps)
	}{
		{"no logger", func(d *dashboard.Deps) { d.Log = nil }},
		{"no database", func(d *dashboard.Deps) { d.DB = nil }},
		{"no database", func(d *dashboard.Deps) { d.Read = nil }},
		{"no binding log", func(d *dashboard.Deps) { d.BindingLog = nil }},
		{"no guild ID", func(d *dashboard.Deps) { d.GuildID = 0 }},
		{"no application ID", func(d *dashboard.Deps) { d.ClientID = 0 }},
		{"no access check", func(d *dashboard.Deps) { d.Access = nil }},
		{"no health report", func(d *dashboard.Deps) { d.Health = nil }},
		{"no names", func(d *dashboard.Deps) { d.Names = nil }},
		{"no names", func(d *dashboard.Deps) { d.Titles = nil }},
		{"no gateway", func(d *dashboard.Deps) { d.Gateway = nil }},
		{"no locales", func(d *dashboard.Deps) { d.Locales = nil }},
	} {
		deps := full
		tt.drop(&deps)
		if _, newErr := dashboard.New(cfg, deps); newErr == nil || !strings.Contains(newErr.Error(), tt.want) {
			t.Errorf("%s: %v", tt.want, newErr)
		}
	}
	full.Now = nil
	d, err := dashboard.New(cfg, full)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	r.Host = "localhost:8080"
	dashboard.Handler(d).ServeHTTP(httptest.NewRecorder(), r) // logs a duration from the default clock
}

// TestServerLimits pins the http.Server of ADR 0006 §11, and that request contexts keep the
// job context's values but outlive its cancellation.
func TestServerLimits(t *testing.T) {
	t.Parallel()
	d, _ := newDashboard(t, options{})
	type key struct{}
	ctx, cancel := context.WithCancel(context.WithValue(t.Context(), key{}, "job"))
	srv := dashboard.Server(ctx, d)
	if srv.ReadHeaderTimeout != 5*time.Second || srv.ReadTimeout != 15*time.Second ||
		srv.WriteTimeout != 30*time.Second || srv.IdleTimeout != 60*time.Second || srv.MaxHeaderBytes != 16<<10 ||
		srv.ErrorLog == nil || srv.Handler == nil {
		t.Errorf("server %+v", srv)
	}
	cancel()
	base := srv.BaseContext(nil)
	if base.Err() != nil || base.Value(key{}) != "job" {
		t.Errorf("base context: err %v, value %v", base.Err(), base.Value(key{}))
	}
}

// TestTooBroad: a statement timeout inside db.Read reaches the viewer as 422 too_broad, logged at
// info, apart from the request deadline's 503 timeout.
func TestTooBroad(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	d, logs := newDashboard(t, options{}, provider{name: "h", title: "H", api: func(r *webapi.Router) {
		webapi.Get(r, "/history", func(r *http.Request) (webapi.Page[int64], error) {
			ctx := r.Context()
			err := db.Read(ctx, pool, func(q db.DBTX) error {
				// Lowered from db.ReadTimeout so the test doesn't wait for it.
				if _, err := q.Exec(ctx, `SET LOCAL statement_timeout = 1`); err != nil {
					return err
				}
				_, err := q.Exec(ctx, `SELECT pg_sleep(30)`)
				return err
			})
			return webapi.Page[int64]{}, fmt.Errorf("history: %w", err)
		})
	}})
	dashboard.SetGate(d, allow(webapi.Viewer{Name: "ann"}))
	rec := do(t, d, "GET", "/api/m/h/history", nil)
	var env webapi.Envelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || rec.Code != http.StatusUnprocessableEntity ||
		env.Error.Code != "too_broad" || env.Error.Message != "Too broad. Narrow the search." {
		t.Errorf("%d %s (%v)", rec.Code, rec.Body, err)
	}
	if recs := logs.Find("api request too broad"); len(recs) != 1 || recs[0].Level != slog.LevelInfo {
		t.Errorf("logged %+v", recs)
	}
	if recs := logs.Find("api request failed"); len(recs) != 0 {
		t.Errorf("logged as a failure: %+v", recs)
	}
}

// TestRawErrors: a Raw route's error is answered and logged as a typed route's: a refusal as it is
// and unlogged, a section's own 503 too, a failure 500 with the request ID, work the shutdown ended
// 503 timeout; a client that went away gets nothing, also when the answer was half written, and no
// error is logged.
func TestRawErrors(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		err    error
		writes bool // before it fails
		left   bool // the client went away
		status int  // 0: nothing written
		code   string
		log    string
		level  slog.Level
	}{
		{name: "refusal", err: webapi.BadParam("x"), status: 400, code: webapi.CodeBadRequest},
		{name: "busy", err: &webapi.Error{Status: 503, Code: "busy", Msg: core.Literal("Busy.")}, status: 503, code: "busy"},
		{name: "Discord failed", err: &webapi.Error{Status: 503, Code: webapi.CodeDiscordUnavailable}, status: 503, code: webapi.CodeDiscordUnavailable, log: "api request failed on Discord", level: slog.LevelWarn},
		{name: "failure", err: errors.New("broken"), status: 500, code: webapi.CodeInternal, log: "api request failed", level: slog.LevelError},
		{name: "shutdown", err: fmt.Errorf("import: %w", context.Canceled), status: 503, code: webapi.CodeTimeout, log: "api request timed out", level: slog.LevelWarn},
		{name: "client left", err: fmt.Errorf("import: %w", context.Canceled), left: true, log: "api request cancelled", level: slog.LevelDebug},
		{name: "client left half-way", err: errors.New("broken pipe"), writes: true, left: true, log: "api request cancelled", level: slog.LevelDebug},
		{name: "answer failed", err: errors.New("broken pipe"), writes: true, log: "api response failed", level: slog.LevelWarn},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			d, logs := newDashboard(t, options{}, provider{name: "s", title: "S", api: func(r *webapi.Router) {
				webapi.Raw(r, http.MethodGet, "/raw", func(w http.ResponseWriter, _ *http.Request) error {
					if tt.writes {
						_, _ = io.WriteString(w, "part")
					}
					if tt.left {
						cancel()
					}
					return tt.err
				}, webapi.RawOpts{})
			}})
			dashboard.SetGate(d, allow(webapi.Viewer{Name: "ann"}))
			r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/m/s/raw", nil)
			r.Host = testHost
			rec := httptest.NewRecorder()
			dashboard.Handler(d).ServeHTTP(rec, r)
			switch {
			case tt.writes:
				if rec.Body.String() != "part" {
					t.Errorf("body %q", rec.Body)
				}
			case tt.status == 0:
				if rec.Body.Len() != 0 {
					t.Errorf("wrote %q", rec.Body)
				}
			default:
				var env webapi.Envelope
				err := json.Unmarshal(rec.Body.Bytes(), &env)
				if err != nil || rec.Code != tt.status || env.Error.Code != tt.code {
					t.Errorf("%d %s (%v)", rec.Code, rec.Body, err)
				}
				if failed := tt.level == slog.LevelError || tt.code == webapi.CodeTimeout; (env.Error.RequestID != "") != failed {
					t.Errorf("request ID %q", env.Error.RequestID)
				}
			}
			for _, msg := range []string{"api request cancelled", "api response failed", "api request timed out", "api request failed on Discord", "api request failed"} {
				recs := logs.Find(msg)
				if msg != tt.log && len(recs) != 0 || msg == tt.log && (len(recs) != 1 || recs[0].Level != tt.level) {
					t.Errorf("%s: logged %+v", msg, recs)
				}
			}
		})
	}
}
