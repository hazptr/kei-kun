package extannounce

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/disgoorg/disgo/cache"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extindex/extindextest"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/shadowlog/shadowlogtest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

const (
	testGuild = 42
	testURL   = "https://repo.example.org/index.json"
)

// live is a settings source a test changes between runs.
type live[T any] struct{ v atomic.Pointer[T] }

func (l *live[T]) Current() T { return *l.v.Load() }
func (l *live[T]) set(s T)    { l.v.Store(&s) }

// clock is a test's clock, moved by hand.
type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

// fakeServer serves one body per URL with an ETag, 304 to a matching If-None-Match; a URL in
// err fails with that error, one without a body is a 404.
type fakeServer struct {
	mu     sync.Mutex
	bodies map[string][]byte
	err    map[string]error
}

func (s *fakeServer) Fetch(ctx context.Context, rawURL string, v extindex.Validators) (extindex.Fetched, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return extindex.Fetched{}, fmt.Errorf("fetch: %w", err)
	}
	if err := s.err[rawURL]; err != nil {
		return extindex.Fetched{}, err
	}
	body, ok := s.bodies[rawURL]
	if !ok {
		return extindex.Fetched{}, &extindex.StatusError{Code: 404}
	}
	sum := sha256.Sum256(body)
	etag := `W/"` + hex.EncodeToString(sum[:4]) + `"`
	if v.ETag == etag {
		return extindex.Fetched{NotModified: true, Validators: extindex.Validators{ETag: etag}}, nil
	}
	return extindex.Fetched{Body: body, Hash: sum, Validators: extindex.Validators{ETag: etag}}, nil
}

// logRecorder keeps every record's level and message.
type logRecorder struct {
	mu   sync.Mutex
	recs []string // "LEVEL message"
}

func (*logRecorder) Enabled(context.Context, slog.Level) bool { return true }

func (l *logRecorder) Handle(_ context.Context, r slog.Record) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.recs = append(l.recs, r.Level.String()+" "+r.Message)
	return nil
}

func (l *logRecorder) WithAttrs([]slog.Attr) slog.Handler { return l }
func (l *logRecorder) WithGroup(string) slog.Handler      { return l }

// has reports whether rec ("LEVEL message") was logged.
func (l *logRecorder) has(rec string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Contains(l.recs, rec)
}

// warnings are the messages logged at warn or above.
func (l *logRecorder) warnings() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, r := range l.recs {
		if lvl, msg, ok := strings.Cut(r, " "); ok && (lvl == "WARN" || lvl == "ERROR") {
			out = append(out, msg)
		}
	}
	return out
}

// harness is the module and the real extension index on a test database, with a fake index
// server, a fake Discord, real caches and a hand-moved clock. Change log rows and seeds are
// stamped by the database's clock; next_at and sent_at by the hand-moved one.
type harness struct {
	t      *testing.T
	pool   *pgxpool.Pool
	idx    *extindex.Service
	m      *Module
	srv    *fakeServer
	dc     *fakeDiscord
	caches cache.Caches
	clock  *clock
	ix     *live[extindex.Settings]
	set    *live[Settings]
	logs   *logRecorder
	would  shadowlogtest.Log
	// locales picks the printer of an answer; English by default.
	locales answerLocales
	ctx     context.Context //nolint:containedctx // the test's, for the helpers
	change  int64           // the last change ID queue made up
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{
		t:       t,
		pool:    testdb.Pool(t),
		srv:     &fakeServer{bodies: map[string][]byte{}, err: map[string]error{}},
		clock:   &clock{t: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)},
		ix:      &live[extindex.Settings]{},
		set:     &live[Settings]{},
		caches:  discordtest.Caches(),
		logs:    &logRecorder{},
		locales: i18ntest.Fixed{Printer: i18ntest.Catalog(t).Printer()},
		ctx:     t.Context(),
	}
	h.dc = &fakeDiscord{clock: h.clock}
	s := extindex.DefaultSettings()
	s.Repositories = []extindex.Repository{{URL: testURL, Link: extindex.LinkAPK}}
	h.ix.set(s)
	h.set.set(Settings{Channel: 1})
	h.restart()
	return h
}

// restart builds a new index and module on the same database, as a restart of the bot does.
func (h *harness) restart() {
	log := slog.New(h.logs)
	h.idx = extindex.New(h.ix, nil, h.pool, testGuild, h.srv, h.clock.now, log)
	h.m = New(Deps{
		Settings: h.set, Pool: h.pool, GuildID: testGuild, Index: h.idx, REST: h.dc, Caches: h.caches, Locales: h.locales,
		Would: &h.would, Now: h.clock.now, Log: log,
	})
}

// invalidIndex builds the index as main does while the extensions group is invalid.
func (h *harness) invalidIndex() {
	log := slog.New(h.logs)
	h.idx = extindex.New(nil, []core.Problem{core.NoStatus()}, h.pool, testGuild, h.srv, h.clock.now, log)
	h.m = New(Deps{
		Settings: h.set, Pool: h.pool, GuildID: testGuild, Index: h.idx, REST: h.dc, Caches: h.caches, Locales: h.locales,
		Would: &h.would, Now: h.clock.now, Log: log,
	})
}

// step moves the clock by d, then runs the index's poll and the module's run once each, as
// their jobs do.
func (h *harness) step(ctx context.Context, d time.Duration) error {
	h.clock.t = h.clock.t.Add(d)
	if err := h.idx.Poll(ctx); err != nil {
		return err
	}
	return h.m.run(ctx)
}

// poll is step, failing the test on an error.
func (h *harness) poll(d time.Duration) {
	h.t.Helper()
	if err := h.step(h.ctx, d); err != nil {
		h.t.Fatal(err)
	}
}

// due steps past every repository's next fetch.
func (h *harness) due() {
	h.t.Helper()
	h.poll(h.untilDue())
}

// untilDue is how far the clock must move for every repository to be due.
func (h *harness) untilDue() time.Duration {
	h.t.Helper()
	next := extindextest.NextFetch(h.t, h.pool, testGuild)
	if next == nil || !next.After(h.clock.t) {
		return time.Second
	}
	return next.Sub(h.clock.t) + time.Second
}

func (h *harness) serve(url string, body []byte) {
	h.srv.mu.Lock()
	defer h.srv.mu.Unlock()
	h.srv.bodies[url] = body
}

func (h *harness) count(sql string, args ...any) int {
	h.t.Helper()
	var n int
	if err := h.pool.QueryRow(h.ctx, sql, args...).Scan(&n); err != nil {
		h.t.Fatal(err)
	}
	return n
}

func (h *harness) exec(sql string, args ...any) {
	h.t.Helper()
	if _, err := h.pool.Exec(h.ctx, sql, args...); err != nil {
		h.t.Fatal(err)
	}
}

// cursor is the module's cursor; 0 before any.
func (h *harness) cursor() int64 {
	h.t.Helper()
	return int64(h.count(`SELECT coalesce((SELECT last_change FROM extannounce_cursor WHERE guild_id = $1), 0)`, testGuild))
}

// tpkg is a package of a test index.
type tpkg struct {
	id, name string
	code     int64
}

func pkgAlpha5() tpkg { return tpkg{id: "alpha", name: "Alpha", code: 5} }

// v2Body is a v2 index named name listing pkgs.
func v2Body(name string, pkgs ...tpkg) []byte {
	exts := make([]map[string]any, len(pkgs))
	for i, p := range pkgs {
		exts[i] = map[string]any{
			"name": p.name, "packageName": "org.example." + p.id, "versionCode": fmt.Sprint(p.code),
			"versionName": fmt.Sprintf("1.6.%d", p.code), "contentWarning": "CONTENT_WARNING_SAFE", "extensionLib": "1.6",
			"resources": map[string]any{"apkUrl": "https://repo.example.org/apk/" + p.id + ".apk"},
			"sources":   []map[string]any{{"id": fmt.Sprint(int64(len(p.name)*1000 + int(p.name[0]))), "name": p.name, "language": "en"}},
		}
	}
	b, err := json.Marshal(map[string]any{"name": name, "extensionList": map[string]any{"extensions": exts}})
	if err != nil {
		return []byte(err.Error())
	}
	return b
}
