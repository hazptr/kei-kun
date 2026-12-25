package extindex

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/testdb"
)

const testGuild = 42

// liveSettings is a settings source a test changes between runs.
type liveSettings struct{ v atomic.Pointer[Settings] }

func (l *liveSettings) Current() Settings { return *l.v.Load() }
func (l *liveSettings) set(s Settings)    { l.v.Store(&s) }

// clock is a test's clock, moved by hand.
type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

// fakeServer serves one body per URL as a server with ETags would: 304 to a matching
// If-None-Match, 200 otherwise. err, when set, is returned instead; ignoreETag serves 200 to
// every request.
type fakeServer struct {
	bodies     map[string][]byte
	err        map[string]error
	ignoreETag bool
	block      map[string]bool // fetches of these URLs wait for their context to end
	onBlock    func()          // called when a blocked fetch starts waiting
	tooLarge   map[string]bool // these URLs serve a body over the limit
	etag       map[string]string
	calls      []Validators
	fetched    []string
}

func etagOf(body []byte) string {
	h := sha256.Sum256(body)
	return `W/"` + hex.EncodeToString(h[:4]) + `"`
}

func (s *fakeServer) Fetch(ctx context.Context, rawURL string, v Validators) (Fetched, error) {
	s.calls = append(s.calls, v)
	s.fetched = append(s.fetched, rawURL)
	if s.block[rawURL] {
		if s.onBlock != nil {
			s.onBlock()
		}
		<-ctx.Done()
	}
	if err := ctx.Err(); err != nil {
		return Fetched{}, fmt.Errorf("fetch: %w", err)
	}
	if err := s.err[rawURL]; err != nil {
		return Fetched{}, err
	}
	body, ok := s.bodies[rawURL]
	if !ok {
		return Fetched{}, &StatusError{Code: 404}
	}
	etag := etagOf(body)
	if !s.ignoreETag && v.ETag == etag {
		return Fetched{NotModified: true, Validators: Validators{ETag: etag}}, nil
	}
	if s.ignoreETag {
		etag = fmt.Sprintf(`W/"n%d"`, len(s.calls))
	}
	if e, ok := s.etag[rawURL]; ok {
		etag = e
	}
	if s.tooLarge[rawURL] {
		return Fetched{TooLarge: true, Hash: sha256.Sum256(body), Validators: Validators{ETag: etag}}, nil
	}
	return Fetched{Body: body, Hash: sha256.Sum256(body), Validators: Validators{ETag: etag}}, nil
}

// harness is the service on a test database with a fake server and a hand-moved clock.
type harness struct {
	t     *testing.T
	m     *Service
	srv   *fakeServer
	clock *clock
	set   *liveSettings
	ctx   context.Context //nolint:containedctx // the test's, for the helpers
}

const testURL = "https://repo.example.org/index.json"

func newHarness(t *testing.T) *harness {
	t.Helper()
	pool := testdb.Pool(t)
	h := &harness{
		t: t,
		srv: &fakeServer{
			bodies: map[string][]byte{}, err: map[string]error{}, block: map[string]bool{}, tooLarge: map[string]bool{},
			etag: map[string]string{},
		},
		clock: &clock{t: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)},
		set:   &liveSettings{},
		ctx:   t.Context(),
	}
	s := DefaultSettings()
	s.Repositories = []Repository{{URL: testURL, Link: LinkAPK}}
	h.set.set(s)
	h.m = New(h.set, nil, pool, testGuild, h.srv, h.clock.now, slog.New(slog.DiscardHandler))
	return h
}

// restart builds a new service on the same database, as a restart of the bot does.
func (h *harness) restart() {
	h.m = New(h.set, nil, h.m.pool, testGuild, h.srv, h.clock.now, slog.New(slog.DiscardHandler))
}

// invalid builds the service as main does while the stored group is invalid: no settings, its
// problems.
func (h *harness) invalid() {
	h.m = New(nil, []core.Problem{{
		State: core.StateDown, Text: core.MsgHealthNoStatus(), Fix: core.FixSetting(Name, "interval"),
	}}, h.m.pool, testGuild, h.srv, h.clock.now,
		slog.New(slog.DiscardHandler))
}

// poll moves the clock by d, then runs the job once.
func (h *harness) poll(d time.Duration) {
	h.t.Helper()
	h.clock.t = h.clock.t.Add(d)
	if err := h.m.poll(h.ctx); err != nil {
		h.t.Fatal(err)
	}
}

// due polls once the repository is due: past its next_at, whatever the backoff.
func (h *harness) due() {
	h.t.Helper()
	f := h.feed(testURL)
	d := time.Second
	if f.NextAt != nil {
		d = f.NextAt.Sub(h.clock.t) + time.Second
	}
	h.poll(d)
}

func (h *harness) serve(url string, body []byte) { h.srv.bodies[url] = body }

func (h *harness) feed(url string) feed {
	h.t.Helper()
	feeds, err := listFeeds(h.ctx, h.m.pool, testGuild)
	if err != nil {
		h.t.Fatal(err)
	}
	for i := range feeds {
		if feeds[i].URL == url {
			return feeds[i]
		}
	}
	h.t.Fatalf("no feed %s", url)
	return feed{}
}

func (h *harness) feedCount() int { return h.count(`SELECT count(*) FROM extindex_feeds`) }

func (h *harness) packages(url string) map[string]Stored {
	h.t.Helper()
	list, err := listPackages(h.ctx, h.m.pool, testGuild, url)
	if err != nil {
		h.t.Fatal(err)
	}
	out := make(map[string]Stored, len(list))
	for i := range list {
		out[list[i].Pkg] = list[i]
	}
	return out
}

func (h *harness) count(sql string, args ...any) int {
	h.t.Helper()
	var n int
	if err := h.m.pool.QueryRow(h.ctx, sql, args...).Scan(&n); err != nil {
		h.t.Fatal(err)
	}
	return n
}

// posts are the change log rows' changes, oldest first.
func (h *harness) posts() [][]Change {
	h.t.Helper()
	rows, err := h.m.pool.Query(h.ctx, `SELECT diff FROM extindex_changes ORDER BY id`)
	if err != nil {
		h.t.Fatal(err)
	}
	defer rows.Close()
	var out [][]Change
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			h.t.Fatal(err)
		}
		d, err := DecodeChanges(raw)
		if err != nil {
			h.t.Fatal(err)
		}
		out = append(out, d.Changes)
	}
	if err := rows.Err(); err != nil {
		h.t.Fatal(err)
	}
	return out
}

// pkg is a package of a test index.
type tpkg struct {
	id, name string
	code     int64
	nsfw     bool
	source   int64 // its one source's ID; 0: derived from the name
}

// v2Body is a v2 index named name listing pkgs.
func v2Body(name string, pkgs ...tpkg) []byte {
	exts := make([]map[string]any, len(pkgs))
	for i, p := range pkgs {
		cw := "CONTENT_WARNING_SAFE"
		if p.nsfw {
			cw = "CONTENT_WARNING_NSFW"
		}
		src := p.source
		if src == 0 {
			src = int64(len(p.name)*1000 + int(p.name[0]))
		}
		exts[i] = map[string]any{
			"name": p.name, "packageName": "org.example." + p.id, "versionCode": fmt.Sprint(p.code),
			"versionName": fmt.Sprintf("1.6.%d", p.code), "contentWarning": cw, "extensionLib": "1.6",
			"resources": map[string]any{
				"apkUrl": "https://repo.example.org/apk/" + p.id + ".apk", "iconUrl": "https://repo.example.org/icon/" + p.id + ".png",
			},
			"sources": []map[string]any{{"id": fmt.Sprint(src), "name": p.name, "language": "en"}},
		}
	}
	b, err := json.Marshal(map[string]any{"name": name, "extensionList": map[string]any{"extensions": exts}})
	if err != nil {
		return []byte(err.Error()) // an invalid index: the test fails on it
	}
	return b
}

func kinds(cs []Change) string {
	out := make([]string, len(cs))
	for i := range cs {
		p := cs[i].New.Pkg
		if cs[i].Kind == Removed {
			p = cs[i].Old.Pkg
		}
		out[i] = string(cs[i].Kind) + " " + strings.TrimPrefix(p, "org.example.")
		if cs[i].Downgrade {
			out[i] += " downgrade"
		}
	}
	return strings.Join(out, ", ")
}
