package github

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// clock is a settable test clock.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *clock { return &clock{t: time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)} }

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// fake is an https test server standing in for the API, with a Client pointed at it.
type fake struct {
	srv   *httptest.Server
	c     *Client
	clk   *clock
	hits  atomic.Int32
	reqMu sync.Mutex
	reqs  []*http.Request
}

// fakeHandler answers one request; base is the fake's URL, read from the request so handlers
// never touch the fake's fields from the server's goroutines.
type fakeHandler func(f *fake, w http.ResponseWriter, r *http.Request, base string)

func newFake(tb testing.TB, h fakeHandler) *fake {
	tb.Helper()
	f := &fake{clk: newClock()}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.hits.Add(1)
		f.reqMu.Lock()
		f.reqs = append(f.reqs, r.Clone(context.WithoutCancel(r.Context())))
		f.reqMu.Unlock()
		h(f, w, r, "https://"+r.Host)
	}))
	tb.Cleanup(f.srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(f.srv.Certificate())
	hc := newHTTPClient(&tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12})
	tb.Cleanup(hc.CloseIdleConnections)
	base, err := url.Parse(f.srv.URL)
	if err != nil {
		tb.Fatal(err)
	}
	f.c = newClient(hc, base, "tok", "test", f.clk.now)
	return f
}

// url is the fake's URL for path (with its query).
func (f *fake) url(path string) string { return f.srv.URL + path }

func (f *fake) request(tb testing.TB, i int) *http.Request {
	tb.Helper()
	f.reqMu.Lock()
	defer f.reqMu.Unlock()
	if i >= len(f.reqs) {
		tb.Fatalf("request %d not sent (%d sent)", i, len(f.reqs))
	}
	return f.reqs[i]
}

// sent counts the requests for path.
func (f *fake) sent(path string) int {
	f.reqMu.Lock()
	defer f.reqMu.Unlock()
	n := 0
	for _, r := range f.reqs {
		if r.URL.Path == path {
			n++
		}
	}
	return n
}

func gzipped(tb testing.TB, r io.Reader) []byte {
	tb.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := io.Copy(zw, r); err != nil {
		tb.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		tb.Fatal(err)
	}
	return buf.Bytes()
}

func rateHeaders(w http.ResponseWriter, remaining int, reset time.Time) {
	w.Header().Set("X-RateLimit-Limit", "5000")
	w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(remaining))
	w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(reset.Unix(), 10))
	w.Header().Set("X-RateLimit-Resource", "core")
}

const itemsJSON = `[
 {"number": 7, "title": "Example Scans is down", "body": "### Extension name\n\nExample Scans", "state": "closed",
  "state_reason": "not_planned", "draft": false, "user": {"login": "someone"},
  "html_url": "https://github.com/example-org/extensions/issues/7", "labels": [{"name": "bug"}, {"name": "source"}],
  "comments": 3, "created_at": "2026-12-01T10:00:00Z", "updated_at": "2026-12-02T10:00:00Z", "closed_at": "2026-12-02T10:00:00Z"},
 {"number": 8, "title": "Add Example", "body": null, "state": "closed", "state_reason": null, "user": {"login": "dev"},
  "html_url": "https://github.com/example-org/extensions/pull/8", "labels": [], "comments": 0,
  "created_at": "2026-12-01T11:00:00Z", "updated_at": "2026-12-03T10:00:00Z", "closed_at": "2026-12-03T10:00:00Z",
  "pull_request": {"merged_at": "2026-12-03T10:00:00Z"}},
 {"number": 9, "title": "Draft", "state": "open", "draft": true, "user": null, "labels": [], "comments": 1,
  "created_at": "2026-12-04T11:00:00Z", "updated_at": "2026-12-04T12:00:00Z", "closed_at": null,
  "pull_request": {"merged_at": null}}
]`

func TestHeadersAndDecode(t *testing.T) {
	t.Parallel()
	f := newFake(t, func(_ *fake, w http.ResponseWriter, _ *http.Request, _ string) {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("ETag", `W/"abc"`)
		_, _ = w.Write(gzipped(t, strings.NewReader(itemsJSON)))
	})
	u, err := f.c.IssuesURL("example-org/extensions", url.Values{"state": {"all"}, "per_page": {"100"}})
	if err != nil {
		t.Fatal(err)
	}
	p, err := f.c.Issues(t.Context(), u, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	r := f.request(t, 0)
	want := map[string]string{
		"Authorization":        "Bearer tok",
		"Accept":               "application/vnd.github+json",
		"X-Github-Api-Version": "2022-11-28",
		"User-Agent":           "kei-kun/test",
		"Accept-Encoding":      "gzip",
		"If-None-Match":        "",
	}
	for k, v := range want {
		if got := r.Header.Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	if r.URL.Path != "/repos/example-org/extensions/issues" || r.URL.RawQuery != "per_page=100&state=all" {
		t.Errorf("requested %s", r.URL)
	}
	if p.ETag != `W/"abc"` || p.NotModified || p.Next != "" || len(p.Items) != 3 {
		t.Fatalf("page = %+v", p)
	}
	issue, pr, draft := p.Items[0], p.Items[1], p.Items[2]
	if issue.IsPR || issue.State != "closed" || issue.StateReason != "not_planned" || issue.Author != "someone" ||
		strings.Join(issue.Labels, ",") != "bug,source" || issue.Comments != 3 || issue.Closed.IsZero() ||
		!strings.HasPrefix(issue.Body, "### Extension name") {
		t.Errorf("issue = %+v", issue)
	}
	if !pr.IsPR || !pr.Merged || pr.Body != "" || pr.StateReason != "" {
		t.Errorf("merged pull request = %+v", pr)
	}
	if !draft.IsPR || draft.Merged || !draft.Draft || draft.Author != "" || !draft.Closed.IsZero() {
		t.Errorf("draft = %+v", draft)
	}
}

func TestConditional(t *testing.T) {
	t.Parallel()
	f := newFake(t, func(_ *fake, w http.ResponseWriter, r *http.Request, _ string) {
		if r.Header.Get("If-None-Match") == `"v1"` || r.URL.Query().Get("bad") != "" {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		_, _ = io.WriteString(w, "[]")
	})
	p, err := f.c.Issues(t.Context(), f.url("/repos/o/n/issues"), "", 0)
	if err != nil || p.NotModified || p.ETag != `"v1"` || len(p.Items) != 0 {
		t.Fatalf("first = %+v, %v", p, err)
	}
	p, err = f.c.Issues(t.Context(), f.url("/repos/o/n/issues"), p.ETag, 0)
	if err != nil || !p.NotModified || p.ETag != `"v1"` {
		t.Fatalf("conditional = %+v, %v", p, err)
	}
	if got := f.request(t, 1).Header.Get("If-None-Match"); got != `"v1"` {
		t.Errorf("If-None-Match = %q", got)
	}
	_, err = f.c.Issues(t.Context(), f.url("/repos/o/n/issues?bad=1"), "", 0)
	var se *StatusError
	if !errors.As(err, &se) || se.Code != http.StatusNotModified {
		t.Errorf("304 to an unconditional request: %v", err)
	}
}

func TestRedirects(t *testing.T) {
	t.Parallel()
	const want = "/repositories/42/issues?state=all"
	tests := []struct {
		name      string
		location  func(srv string) string
		status    int
		repoID    int64
		second    bool // the target answers 301 again
		wantHits  int32
		wantMoved int64 // RepoID of the MovedError; -1 for none
		wantCode  int   // StatusError code; 0 for none
	}{
		{"to the stored id", func(s string) string { return s + want }, 301, 42, false, 2, -1, 0},
		{"relative to the stored id", func(string) string { return want }, 301, 42, false, 2, -1, 0},
		{"before an id is stored", func(s string) string { return s + want }, 301, 0, false, 1, 42, 0},
		{"to another id", func(s string) string { return s + "/repositories/43/issues?state=all" }, 301, 42, false, 1, 43, 0},
		{"to another host", func(string) string { return "https://example.com" + want }, 301, 42, false, 1, 0, 0},
		{"to another port", func(s string) string { return otherPort(s) + want }, 301, 42, false, 1, 0, 0},
		{"to another path", func(s string) string { return s + "/repos/x/y/issues?state=all" }, 301, 42, false, 1, 0, 0},
		{"to another rest", func(s string) string { return s + "/repositories/42/pulls?state=all" }, 301, 42, false, 1, 42, 0},
		{"to another query", func(s string) string { return s + "/repositories/42/issues?state=open" }, 301, 42, false, 1, 42, 0},
		{"without the query", func(s string) string { return s + "/repositories/42/issues" }, 301, 42, false, 1, 42, 0},
		{"to an escaped slash", func(s string) string { return s + "/repositories/42%2Fissues?state=all" }, 301, 42, false, 1, 0, 0},
		{"to an escaped letter", func(s string) string { return s + "/repositories/42/%69ssues?state=all" }, 301, 42, false, 1, 0, 0},
		{"with a fragment", func(s string) string { return s + want + "#frag" }, 301, 42, false, 1, 0, 0},
		{"to a leading-zero id", func(s string) string { return s + "/repositories/042/issues?state=all" }, 301, 42, false, 1, 0, 0},
		{"a second 301", func(s string) string { return s + want }, 301, 42, true, 2, 42, 0},
		{"302 not followed", func(s string) string { return s + want }, 302, 42, false, 1, -1, 302},
		{"307 not followed", func(s string) string { return s + want }, 307, 42, false, 1, -1, 307},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFake(t, func(_ *fake, w http.ResponseWriter, r *http.Request, base string) {
				switch {
				case strings.HasPrefix(r.URL.Path, "/repos/"):
					w.Header().Set("Location", tt.location(base))
					w.WriteHeader(tt.status)
				case tt.second:
					w.Header().Set("Location", base+want)
					w.WriteHeader(http.StatusMovedPermanently)
				case r.Header.Get("If-None-Match") == `"v1"`:
					w.WriteHeader(http.StatusNotModified)
				default:
					_, _ = io.WriteString(w, "[]")
				}
			})
			_, err := f.c.Issues(t.Context(), f.url("/repos/o/n/issues?state=all"), "", tt.repoID)
			if got := f.hits.Load(); got != tt.wantHits {
				t.Errorf("hits = %d, want %d", got, tt.wantHits)
			}
			var me *MovedError
			var se *StatusError
			switch {
			case tt.wantMoved >= 0:
				if !errors.As(err, &me) || me.RepoID != tt.wantMoved {
					t.Errorf("err = %v (%+v), want moved to %d", err, me, tt.wantMoved)
				}
			case tt.wantCode != 0:
				if !errors.As(err, &se) || se.Code != tt.wantCode {
					t.Errorf("err = %v, want HTTP %d", err, tt.wantCode)
				}
			default:
				if err != nil {
					t.Fatal(err)
				}
				r := f.request(t, 1)
				if got := r.Header.Get("Authorization"); got != "Bearer tok" {
					t.Errorf("followed request's Authorization = %q", got)
				}
				if r.URL.String() != want {
					t.Errorf("followed to %s", r.URL)
				}
				// The ETag goes along: the target is the same resource.
				p, err := f.c.Issues(t.Context(), f.url("/repos/o/n/issues?state=all"), `"v1"`, tt.repoID)
				if err != nil || !p.NotModified || f.request(t, 3).Header.Get("If-None-Match") != `"v1"` {
					t.Errorf("conditional through the redirect: %+v, %v", p, err)
				}
			}
		})
	}
}

// otherPort is base with another port.
func otherPort(base string) string {
	i := strings.LastIndexByte(base, ':')
	port, _ := strconv.Atoi(base[i+1:]) // an httptest URL always has one
	return base[:i+1] + strconv.Itoa(port%60000+1)
}

func TestNextLink(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		path    string // requested
		link    func(srv string) string
		repoID  int64
		want    bool // followed
		wantErr bool
	}{
		{"none", "/repos/o/n/issues", func(string) string { return "" }, 42, false, false},
		{"own path", "/repos/o/n/issues", func(s string) string { return "<" + s + `/repos/o/n/issues?page=2>; rel="next"` }, 42, true, false},
		{"stored id path", "/repos/o/n/issues", func(s string) string {
			return "<" + s + `/repositories/42/issues?after=Y3Vy%3D&page=2>; rel="next", <` + s + `/repositories/42/issues?page=1>; rel="prev"`
		}, 42, true, false},
		{"prev first", "/repos/o/n/issues", func(s string) string {
			return "<" + s + `/x>; rel="prev", <` + s + `/repositories/42/issues?page=3>; rel="next"`
		}, 42, true, false},
		{"rel list", "/repos/o/n/issues", func(s string) string { return "<" + s + `/repos/o/n/issues?page=2>; rel="last next"` }, 42, true, false},
		{"cursor on the id path", "/repositories/42/issues", func(s string) string { return "<" + s + `/repositories/42/issues?page=3>; rel="next"` }, 42, true, false},
		{"another id", "/repos/o/n/issues", func(s string) string { return "<" + s + `/repositories/43/issues?page=2>; rel="next"` }, 42, false, true},
		{"id path without a stored id", "/repos/o/n/issues", func(s string) string { return "<" + s + `/repositories/42/issues?page=2>; rel="next"` }, 0, false, true},
		{"id path, another rest", "/repos/o/n/issues", func(s string) string { return "<" + s + `/repositories/42/pulls?page=2>; rel="next"` }, 42, false, true},
		{"another path", "/repos/o/n/issues", func(s string) string { return "<" + s + `/repos/o/other/issues?page=2>; rel="next"` }, 42, false, true},
		{"another host", "/repos/o/n/issues", func(string) string { return `<https://example.com/repos/o/n/issues?page=2>; rel="next"` }, 42, false, true},
		{"plain http", "/repos/o/n/issues", func(s string) string {
			return "<" + strings.Replace(s, "https:", "http:", 1) + `/repos/o/n/issues?page=2>; rel="next"`
		}, 42, false, true},
		{"another port", "/repos/o/n/issues", func(s string) string { return "<" + otherPort(s) + `/repos/o/n/issues?page=2>; rel="next"` }, 42, false, true},
		{"escaped slash in the name", "/repos/o/n/issues", func(s string) string { return "<" + s + `/repos/o%2Fn/issues?page=2>; rel="next"` }, 42, false, true},
		{"escaped slash after the id", "/repos/o/n/issues", func(s string) string { return "<" + s + `/repositories/42%2Fissues?page=2>; rel="next"` }, 42, false, true},
		{"escaped letter", "/repos/o/n/issues", func(s string) string { return "<" + s + `/repos/o/n/%69ssues?page=2>; rel="next"` }, 42, false, true},
		{"fragment", "/repos/o/n/issues", func(s string) string { return "<" + s + `/repos/o/n/issues?page=2#frag>; rel="next"` }, 42, false, true},
		{"too long", "/repos/o/n/issues", func(s string) string {
			return "<" + s + `/repos/o/n/issues?after=` + strings.Repeat("a", maxNext) + `>; rel="next"`
		}, 42, false, true},
		{"user info", "/repos/o/n/issues", func(s string) string {
			return "<" + strings.Replace(s, "https://", "https://u:p@", 1) + `/repos/o/n/issues?page=2>; rel="next"`
		}, 42, false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFake(t, func(_ *fake, w http.ResponseWriter, _ *http.Request, base string) {
				if link := tt.link(base); link != "" {
					w.Header().Set("Link", link)
				}
				_, _ = io.WriteString(w, "[]")
			})
			link := tt.link(f.srv.URL)
			p, err := f.c.Issues(t.Context(), f.url(tt.path), "", tt.repoID)
			if tt.wantErr {
				if !errors.Is(err, ErrNext) {
					t.Errorf("err = %v, want ErrNext", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := p.Next != ""; got != tt.want {
				t.Errorf("Next = %q, want followed %v", p.Next, tt.want)
			}
			if tt.want && !strings.Contains(link, "<"+p.Next+">") {
				t.Errorf("Next = %q, not as given in %q", p.Next, link)
			}
		})
	}
}

func TestRateLimitedResponses(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		status    int
		header    func(w http.ResponseWriter, now time.Time)
		wantWait  time.Duration // 0: a plain StatusError
		wantBlock bool
		// stillLow: the stored limit stays under the reserve past the window (a reset over an
		// hour away), so no request goes after it.
		stillLow bool
	}{
		{"429 retry-after", 429, func(w http.ResponseWriter, _ time.Time) { w.Header().Set("Retry-After", "120") }, 2 * time.Minute, true, false},
		{"403 retry-after", 403, func(w http.ResponseWriter, _ time.Time) { w.Header().Set("Retry-After", "60") }, time.Minute, true, false},
		{"retry-after capped", 429, func(w http.ResponseWriter, _ time.Time) { w.Header().Set("Retry-After", "7200") }, time.Hour, true, false},
		{"403 none remaining", 403, func(w http.ResponseWriter, now time.Time) { rateHeaders(w, 0, now.Add(30*time.Minute)) }, 30 * time.Minute, true, false},
		{"reset already past", 403, func(w http.ResponseWriter, now time.Time) { rateHeaders(w, 0, now.Add(-10*time.Minute)) }, time.Minute, true, false},
		{"reset capped", 403, func(w http.ResponseWriter, now time.Time) { rateHeaders(w, 0, now.Add(3*time.Hour)) }, time.Hour, true, true},
		{"403 with requests remaining", 403, func(w http.ResponseWriter, now time.Time) { rateHeaders(w, 4000, now.Add(time.Hour)) }, 0, false, false},
		{"plain 403", 403, func(http.ResponseWriter, time.Time) {}, 0, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFake(t, func(f *fake, w http.ResponseWriter, r *http.Request, _ string) {
				if r.URL.Query().Get("ok") != "" {
					_, _ = io.WriteString(w, "[]")
					return
				}
				tt.header(w, f.clk.now())
				w.WriteHeader(tt.status)
			})
			now := f.clk.now()
			_, err := f.c.Issues(t.Context(), f.url("/repos/o/n/issues"), "", 0)
			var rl *RateLimitError
			var se *StatusError
			if tt.wantWait == 0 {
				if !errors.As(err, &se) || se.Code != tt.status {
					t.Fatalf("err = %v, want HTTP %d", err, tt.status)
				}
			} else if !errors.As(err, &rl) || !rl.Until.Equal(now.Add(tt.wantWait)) {
				t.Fatalf("err = %v (%+v), want a wait until %v", err, rl, now.Add(tt.wantWait))
			}
			// The window holds every following request, sync or live, without sending it.
			hits := f.hits.Load()
			_, serr := f.c.Issues(t.Context(), f.url("/repos/o/n/issues?ok=1"), "", 0)
			_, lerr := f.c.Issue(t.Context(), Live, "o/n", 1, 0)
			perr := f.c.RateLimit(t.Context())
			if tt.wantBlock {
				if !errors.As(serr, &rl) || !errors.As(lerr, &rl) || !errors.As(perr, &rl) || f.hits.Load() != hits {
					t.Errorf("in the window: sync %v, live %v, probe %v, sent %d", serr, lerr, perr, f.hits.Load()-hits)
				}
				f.clk.add(tt.wantWait)
				_, err := f.c.Issues(t.Context(), f.url("/repos/o/n/issues?ok=1"), "", 0)
				if tt.stillLow != errors.As(err, &rl) {
					t.Errorf("after the window: %v", err)
				}
			} else if serr != nil {
				t.Errorf("after a plain failure: %v", serr)
			}
		})
	}
}

func TestReserves(t *testing.T) {
	t.Parallel()
	var remaining atomic.Int32
	f := newFake(t, func(f *fake, w http.ResponseWriter, r *http.Request, _ string) {
		rateHeaders(w, int(remaining.Load()), f.clk.now().Add(20*time.Minute))
		if strings.Contains(r.URL.Path, "/issues/") {
			_, _ = io.WriteString(w, `{"number": 1}`)
			return
		}
		_, _ = io.WriteString(w, "[]")
	})
	issues := f.url("/repos/o/n/issues")
	syncReq := func() error { _, err := f.c.Issues(t.Context(), issues, "", 0); return err }
	liveReq := func() error { _, err := f.c.Issue(t.Context(), Live, "o/n", 1, 0); return err }

	remaining.Store(500)
	if err := syncReq(); err != nil {
		t.Fatal(err)
	}
	if r, ok := f.c.Rate("core"); !ok || r.Remaining != 500 || r.Limit != 5000 {
		t.Errorf("Rate = %+v, %v", r, ok)
	}
	if err := syncReq(); err != nil {
		t.Errorf("at 500 remaining: %v", err)
	}

	remaining.Store(499)
	_ = syncReq() // reports 499
	reset := f.clk.now().Add(20 * time.Minute).Truncate(time.Second)
	hits := f.hits.Load()
	var rl *RateLimitError
	if err := syncReq(); !errors.As(err, &rl) || !rl.Until.Equal(reset) || f.hits.Load() != hits {
		t.Errorf("sync below 500 = %v, sent %d", err, f.hits.Load()-hits)
	}
	if err := liveReq(); err != nil {
		t.Errorf("live at 499: %v", err)
	}

	remaining.Store(99)
	_ = liveReq() // reports 99
	hits = f.hits.Load()
	if err := liveReq(); !errors.As(err, &rl) || f.hits.Load() != hits {
		t.Errorf("live below 100 = %v", err)
	}
	if err := f.c.RateLimit(t.Context()); err != nil {
		t.Errorf("probe below the reserves: %v", err)
	}

	f.clk.add(21 * time.Minute)
	remaining.Store(5000)
	if err := syncReq(); err != nil {
		t.Errorf("after the reset: %v", err)
	}
}

func TestTokenRejected(t *testing.T) {
	t.Parallel()
	f := newFake(t, func(_ *fake, w http.ResponseWriter, _ *http.Request, _ string) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	if _, err := f.c.Issues(t.Context(), f.url("/repos/o/n/issues"), "", 0); !errors.Is(err, ErrTokenRejected) {
		t.Errorf("Issues: %v", err)
	}
	if _, err := f.c.Repo(t.Context(), "o/n", 0); !errors.Is(err, ErrTokenRejected) {
		t.Errorf("Repo: %v", err)
	}
	if err := f.c.RateLimit(t.Context()); !errors.Is(err, ErrTokenRejected) {
		t.Errorf("RateLimit: %v", err)
	}
	if got := f.request(t, 2).URL.Path; got != "/rate_limit" {
		t.Errorf("probe requested %s", got)
	}
}

func TestStatuses(t *testing.T) {
	t.Parallel()
	for _, code := range []int{404, 410, 500, 502} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			t.Parallel()
			f := newFake(t, func(_ *fake, w http.ResponseWriter, _ *http.Request, _ string) { w.WriteHeader(code) })
			_, err := f.c.Issue(t.Context(), Sync, "o/n", 1, 0)
			var se *StatusError
			if !errors.As(err, &se) || se.Code != code || err.Error() != "HTTP "+strconv.Itoa(code) {
				t.Errorf("err = %v", err)
			}
		})
	}
}

func TestRepo(t *testing.T) {
	t.Parallel()
	f := newFake(t, func(_ *fake, w http.ResponseWriter, _ *http.Request, _ string) {
		_, _ = io.WriteString(w, `{"id": 42, "full_name": "Example-Org/App", "private": true, "extra": 1}`)
	})
	r, err := f.c.Repo(t.Context(), "example-org/app", 0)
	if err != nil || r != (Repo{ID: 42, FullName: "Example-Org/App", Private: true}) {
		t.Errorf("Repo = %+v, %v", r, err)
	}
	if got := f.request(t, 0).URL.Path; got != "/repos/example-org/app" {
		t.Errorf("requested %s", got)
	}
}

func TestURLs(t *testing.T) {
	t.Parallel()
	f := newFake(t, func(_ *fake, w http.ResponseWriter, _ *http.Request, _ string) { _, _ = io.WriteString(w, "[]") })
	for _, repo := range []string{"", "o", "o/", "/n", "o/n/x", "o/..", "o/."} {
		if _, err := f.c.IssuesURL(repo, nil); !errors.Is(err, ErrURL) {
			t.Errorf("IssuesURL(%q) = %v, want ErrURL", repo, err)
		}
	}
	for _, raw := range []string{
		"https://example.com/repos/o/n/issues",
		strings.Replace(f.srv.URL, "https:", "http:", 1) + "/repos/o/n/issues",
		strings.Replace(f.srv.URL, "https://", "https://u@", 1) + "/repos/o/n/issues",
		"::bad",
		otherPort(f.srv.URL) + "/repos/o/n/issues",
		f.srv.URL + "/repos/o%2Fn/issues",
		f.srv.URL + "/repos/o/n/issues#frag",
	} {
		if _, err := f.c.Issues(t.Context(), raw, "", 0); !errors.Is(err, ErrURL) {
			t.Errorf("Issues(%q) = %v, want ErrURL", raw, err)
		}
	}
	if got := f.hits.Load(); got != 0 {
		t.Errorf("sent %d requests for refused URLs", got)
	}
}

func TestBodies(t *testing.T) {
	t.Parallel()
	atCap := "[" + strings.Repeat(" ", maxBody-2) + "]"
	corrupt := gzipped(t, strings.NewReader(itemsJSON))
	corrupt[len(corrupt)-5] ^= 0xff // the CRC
	gzAtCap := gzipped(t, strings.NewReader(atCap))
	bomb := gzipped(t, io.MultiReader(strings.NewReader("["), io.LimitReader(zeros{}, 64<<20)))
	tests := []struct {
		name     string
		encoding string
		body     []byte
		want     error
	}{
		{"at the cap", "", []byte(atCap), nil},
		{"gzip at the cap", "gzip", gzAtCap, nil},
		{"over the cap", "", []byte("[" + strings.Repeat(" ", maxBody) + "]"), ErrTooLarge},
		{"gzip bomb", "gzip", bomb, ErrTooLarge},
		{"another encoding", "br", []byte("[]"), ErrEncoding},
		{"corrupt gzip", "gzip", corrupt, ErrEncoding},
		{"not gzip", "gzip", []byte("[]" + strings.Repeat(" ", 30)), ErrEncoding},
		{"gzip cut short", "gzip", []byte{0x1f, 0x8b}, ErrTruncated},
		{"not an array", "", []byte(`{"message": "x"}`), ErrDecode},
		{"not JSON", "", []byte("<html>"), ErrDecode},
		{"empty", "", nil, ErrDecode},
		{"cut short", "", []byte(`[{"number": 1`), ErrTruncated},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			body := tt.body
			f := newFake(t, func(_ *fake, w http.ResponseWriter, _ *http.Request, _ string) {
				if tt.encoding != "" {
					w.Header().Set("Content-Encoding", tt.encoding)
				}
				_, _ = w.Write(body)
			})
			_, err := f.c.Issues(t.Context(), f.url("/repos/o/n/issues"), "", 0)
			if !errors.Is(err, tt.want) || (tt.want != nil && err.Error() != tt.want.Error()) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
		})
	}
}

// zeros reads as spaces: an endless, highly compressible JSON whitespace run.
type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = ' '
	}
	return len(p), nil
}

func TestTimeouts(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	entered := make(chan struct{}, 4)
	f := newFake(t, func(_ *fake, w http.ResponseWriter, r *http.Request, _ string) {
		// Only the sync request signals: a timed-out live lookup may or may not have reached
		// the server.
		if r.URL.Path == "/repos/o/n/issues" {
			entered <- struct{}{}
		}
		select {
		case <-release:
		case <-r.Context().Done():
		}
		_, _ = io.WriteString(w, "[]")
	})
	f.c.syncTimeout, f.c.liveTimeout = 10*time.Second, 50*time.Millisecond

	// A live lookup past its limit.
	if _, err := f.c.Issue(t.Context(), Live, "o/n", 1, 0); !errors.Is(err, ErrTimeout) {
		t.Errorf("live past its limit: %v, want ErrTimeout", err)
	}

	// A live lookup waiting behind a sync request: the limit includes the wait.
	{
		done := make(chan error, 1)
		go func() {
			_, err := f.c.Issues(t.Context(), f.url("/repos/o/n/issues"), "", 0)
			done <- err
		}()
		<-entered
		if _, err := f.c.Issue(t.Context(), Live, "o/n", 2, 0); !errors.Is(err, ErrQueued) || errors.Is(err, ErrTimeout) {
			t.Errorf("err = %v, want ErrQueued: the 5 s includes the wait", err)
		}
		if f.sent("/repos/o/n/issues/2") != 0 {
			t.Error("the timed-out live lookup was sent")
		}
		close(release)
		if err := <-done; err != nil {
			t.Errorf("sync request: %v", err)
		}
	}

	// The caller's own context ending is its error, not the request's limit.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := f.c.Issues(ctx, f.url("/repos/o/n/issues"), "", 0)
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrTimeout) {
		t.Errorf("cancelled caller: %v, want context.Canceled", err)
	}
}

func TestOneAtATime(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	entered := make(chan struct{}, 1)
	var mu sync.Mutex
	var inFlight, peak int
	var order []string
	f := newFake(t, func(_ *fake, w http.ResponseWriter, r *http.Request, _ string) {
		mu.Lock()
		inFlight++
		peak = max(peak, inFlight)
		order = append(order, r.URL.Path)
		mu.Unlock()
		defer func() {
			mu.Lock()
			inFlight--
			mu.Unlock()
		}()
		if r.URL.Path == "/repos/o/first/issues" {
			entered <- struct{}{}
			<-release
		}
		if strings.Contains(r.URL.Path, "/issues/") {
			_, _ = io.WriteString(w, `{"number": 1}`)
			return
		}
		_, _ = io.WriteString(w, "[]")
	})
	queued := make(chan struct{}, 2)
	f.c.gate.queued = func() { queued <- struct{}{} }

	var wg sync.WaitGroup
	errs := make(chan error, 3)
	wg.Go(func() {
		_, err := f.c.Issues(t.Context(), f.url("/repos/o/first/issues"), "", 0)
		errs <- err
	})
	<-entered
	wg.Go(func() {
		_, err := f.c.Issues(t.Context(), f.url("/repos/o/second/issues"), "", 0)
		errs <- err
	})
	<-queued
	wg.Go(func() {
		_, err := f.c.Issue(t.Context(), Live, "o/live", 1, 0)
		errs <- err
	})
	<-queued
	close(release)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if peak != 1 {
		t.Errorf("%d requests in flight at once", peak)
	}
	want := "/repos/o/first/issues /repos/o/live/issues/1 /repos/o/second/issues"
	if got := strings.Join(order, " "); got != want {
		t.Errorf("order = %s, want the live lookup ahead of the waiting sync request", got)
	}
}

func TestGateCancelledWaiter(t *testing.T) {
	t.Parallel()
	var g gate
	if err := g.acquire(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	queued := make(chan struct{}, 1)
	g.queued = func() { queued <- struct{}{} }
	done := make(chan error, 1)
	go func() { done <- g.acquire(ctx, true) }()
	<-queued
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled waiter: %v", err)
	}
	g.release()
	// The cancelled waiter left the queue, so the gate is free.
	if err := g.acquire(t.Context(), false); err != nil {
		t.Errorf("after release: %v", err)
	}
}

func TestRetryAfter(t *testing.T) {
	t.Parallel()
	now := newClock().now()
	tests := []struct {
		in   string
		want time.Duration
	}{
		{"", 0},
		{"30", 30 * time.Second},
		{"99999999999999999999", maxWait},
		{now.Add(time.Minute).Format(http.TimeFormat), time.Minute},
		{now.Add(-time.Minute).Format(http.TimeFormat), 0},
		{"soon", 0},
	}
	for _, tt := range tests {
		if got := retryAfter(tt.in, now); got != tt.want {
			t.Errorf("retryAfter(%q) = %v, want %v", tt.in, got, tt.want)
		}
	}
}

func TestSecondCheckAfterGate(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	entered := make(chan struct{}, 1)
	f := newFake(t, func(f *fake, w http.ResponseWriter, r *http.Request, _ string) {
		if r.URL.Path == "/repos/o/a/issues" {
			entered <- struct{}{}
			<-release
			rateHeaders(w, 499, f.clk.now().Add(time.Hour))
		}
		_, _ = io.WriteString(w, "[]")
	})
	queued := make(chan struct{}, 1)
	f.c.gate.queued = func() { queued <- struct{}{} }
	done := make(chan error, 1)
	go func() {
		_, err := f.c.Issues(t.Context(), f.url("/repos/o/a/issues"), "", 0)
		done <- err
	}()
	<-entered
	bdone := make(chan error, 1)
	go func() {
		_, err := f.c.Issues(t.Context(), f.url("/repos/o/b/issues"), "", 0)
		bdone <- err
	}()
	<-queued
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var rl *RateLimitError
	if err := <-bdone; !errors.As(err, &rl) || f.sent("/repos/o/b/issues") != 0 {
		t.Errorf("queued request after the limit dropped: %v, sent %d", err, f.sent("/repos/o/b/issues"))
	}
}

func TestFollowedRedirectRechecksLimit(t *testing.T) {
	t.Parallel()
	f := newFake(t, func(f *fake, w http.ResponseWriter, _ *http.Request, base string) {
		rateHeaders(w, 499, f.clk.now().Add(time.Hour))
		w.Header().Set("Location", base+"/repositories/42/issues")
		w.WriteHeader(http.StatusMovedPermanently)
	})
	_, err := f.c.Issues(t.Context(), f.url("/repos/o/n/issues"), "", 42)
	var rl *RateLimitError
	if !errors.As(err, &rl) || f.hits.Load() != 1 {
		t.Errorf("err = %v, sent %d: the redirect must not be followed below the reserve", err, f.hits.Load())
	}
}

func TestGateGrantedAsContextEnds(t *testing.T) {
	t.Parallel()
	// The waiter sees its grant and its context's end at once; either way the gate must end
	// up free. Go picks a ready select case at random, so many rounds cover both.
	for range 200 {
		var g gate
		if err := g.acquire(t.Context(), false); err != nil {
			t.Fatal(err)
		}
		queued := make(chan struct{}, 1)
		g.queued = func() { queued <- struct{}{} }
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- g.acquire(ctx, true) }()
		<-queued
		cancel()
		g.release()
		if err := <-done; err == nil {
			g.release()
		}
		wctx, wcancel := context.WithTimeout(t.Context(), 5*time.Second)
		err := g.acquire(wctx, false)
		wcancel()
		if err != nil {
			t.Fatalf("gate left held: %v", err)
		}
	}
}

func TestGateFairness(t *testing.T) {
	t.Parallel()
	var g gate
	if err := g.acquire(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	queued := make(chan struct{}, 1)
	g.queued = func() { queued <- struct{}{} }
	var mu sync.Mutex
	var order []string
	var wg sync.WaitGroup
	wait := func(label string, live bool) {
		wg.Go(func() {
			if err := g.acquire(t.Context(), live); err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			order = append(order, label)
			mu.Unlock()
			g.release()
		})
		<-queued
	}
	wait("s1", false)
	wait("s2", false)
	for i := range liveBurst + 2 {
		wait("l"+strconv.Itoa(i), true)
	}
	g.release()
	wg.Wait()
	want := "l0 l1 l2 l3 l4 s1 l5 l6 s2"
	if got := strings.Join(order, " "); got != want {
		t.Errorf("order = %s, want %s", got, want)
	}
}

// lateBody answers only once its request's context ended, then cleanly: a server finishing a
// body in the gap after the time limit closed the connection.
type lateBody struct {
	ctx  context.Context //nolint:containedctx // the request's own context, which the body watches
	done bool
}

func (b *lateBody) Read(p []byte) (int, error) {
	if b.done {
		return 0, io.EOF
	}
	<-b.ctx.Done()
	b.done = true
	return copy(p, "[]"), nil
}

func (*lateBody) Close() error { return nil }

type lateDoer struct{}

func (lateDoer) Do(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: &lateBody{ctx: r.Context()}}, nil
}

func TestTimeoutBeforeNilError(t *testing.T) {
	t.Parallel()
	c := newClient(lateDoer{}, &url.URL{Scheme: "https", Host: apiHost}, "tok", "test", newClock().now)
	c.syncTimeout = 50 * time.Millisecond
	if _, err := c.Issues(t.Context(), "https://"+apiHost+"/repos/o/n/issues", "", 0); !errors.Is(err, ErrTimeout) {
		t.Errorf("err = %v, want ErrTimeout: a body finished after the limit doesn't count", err)
	}
}

func TestOtherResource(t *testing.T) {
	t.Parallel()
	f := newFake(t, func(f *fake, w http.ResponseWriter, _ *http.Request, _ string) {
		rateHeaders(w, 0, f.clk.now().Add(time.Hour))
		w.Header().Set("X-RateLimit-Resource", "search")
		_, _ = io.WriteString(w, "[]")
	})
	for range 2 {
		if _, err := f.c.Issues(t.Context(), f.url("/repos/o/n/issues"), "", 0); err != nil {
			t.Fatalf("a spent search limit held a core request: %v", err)
		}
	}
	if r, ok := f.c.Rate("search"); !ok || r.Remaining != 0 {
		t.Errorf("Rate(search) = %+v, %v", r, ok)
	}
	if _, ok := f.c.Rate("core"); ok {
		t.Error("Rate(core) set by a search response")
	}
}

func TestShorterWaitKeepsLonger(t *testing.T) {
	t.Parallel()
	clk := newClock()
	c := newClient(nil, &url.URL{Scheme: "https", Host: apiHost}, "tok", "test", clk.now)
	now := clk.now()
	if until, ok := c.limited(http.Header{"Retry-After": {"600"}}); !ok || !until.Equal(now.Add(10*time.Minute)) {
		t.Fatalf("first wait = %v, %v", until, ok)
	}
	if until, ok := c.limited(http.Header{"Retry-After": {"60"}}); !ok || !until.Equal(now.Add(10*time.Minute)) {
		t.Errorf("shorter wait = %v, %v; want the longer kept", until, ok)
	}
	clk.add(2 * time.Minute)
	var rl *RateLimitError
	if err := c.allowed(Sync); !errors.As(err, &rl) {
		t.Errorf("after the shorter wait: %v", err)
	}
}

func TestETagCap(t *testing.T) {
	t.Parallel()
	tests := []struct {
		etag string
		want string
	}{
		{`"` + strings.Repeat("a", maxValidator-2) + `"`, `"` + strings.Repeat("a", maxValidator-2) + `"`},
		{`"` + strings.Repeat("a", maxValidator-1) + `"`, ""},
		{"\"a\tb\"", ""},
		{"\"é\"", ""},
	}
	for _, tt := range tests {
		f := newFake(t, func(_ *fake, w http.ResponseWriter, _ *http.Request, _ string) {
			w.Header().Set("ETag", tt.etag)
			_, _ = io.WriteString(w, "[]")
		})
		p, err := f.c.Issues(t.Context(), f.url("/repos/o/n/issues"), "", 0)
		if err != nil || p.ETag != tt.want {
			t.Errorf("ETag of %d bytes = %d bytes, %v", len(tt.etag), len(p.ETag), err)
		}
	}
}

func TestDecodeFailsClosed(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		body string
		call func(c *Client, ctx context.Context) error
		want error
	}{
		{"repo", `{"id": 42, "full_name": "o/n", "private": false}`, repoCall, nil},
		{"repo without private", `{"id": 42, "full_name": "o/n"}`, repoCall, ErrDecode},
		{"repo with private null", `{"id": 42, "full_name": "o/n", "private": null}`, repoCall, ErrDecode},
		{"repo without id", `{"full_name": "o/n", "private": false}`, repoCall, ErrDecode},
		{"repo with data after", `{"id": 42, "private": false} {}`, repoCall, ErrDecode},
		{"issue", `{"number": 5}` + "\n \n", issueCall, nil},
		{"issue with another number", `{"number": 6}`, issueCall, ErrDecode},
		{"issue with data after", `{"number": 5} x`, issueCall, ErrDecode},
		{"list with data after", `[] []`, listCall, ErrDecode},
		{"list with a bracket after", `[]]`, listCall, ErrDecode},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFake(t, func(_ *fake, w http.ResponseWriter, _ *http.Request, _ string) {
				_, _ = io.WriteString(w, tt.body)
			})
			if err := tt.call(f.c, t.Context()); !errors.Is(err, tt.want) || (tt.want != nil && err.Error() != tt.want.Error()) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
		})
	}
}

func repoCall(c *Client, ctx context.Context) error { //nolint:revive // table hook: the client first reads better
	_, err := c.Repo(ctx, "o/n", 0)
	return err
}

func issueCall(c *Client, ctx context.Context) error { //nolint:revive // table hook: the client first reads better
	_, err := c.Issue(ctx, Sync, "o/n", 5, 0)
	return err
}

func listCall(c *Client, ctx context.Context) error { //nolint:revive // table hook: the client first reads better
	_, err := c.Issues(ctx, c.base.String()+"/repos/o/n/issues", "", 0)
	return err
}

func TestTokenNotInErrors(t *testing.T) {
	t.Parallel()
	const token = "s3cr3t-t0ken"
	closed := httptest.NewTLSServer(http.NotFoundHandler())
	closedURL := closed.URL
	closed.Close()
	statuses := []int{200, 301, 401, 403, 404, 429, 500}
	for _, code := range statuses {
		f := newFake(t, func(_ *fake, w http.ResponseWriter, r *http.Request, base string) {
			w.Header().Set("Location", base+"/elsewhere")
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(code)
			_, _ = io.WriteString(w, "not json "+r.Header.Get("Authorization"))
		})
		f.c.token = token
		_, err := f.c.Issues(t.Context(), f.url("/repos/o/n/issues"), "", 0)
		if err == nil || strings.Contains(fmt.Sprintf("%v %+v %#v", err, err, err), token) {
			t.Errorf("HTTP %d: err = %v", code, err)
		}
	}
	base, err := url.Parse(closedURL)
	if err != nil {
		t.Fatal(err)
	}
	c := newClient(newHTTPClient(nil), base, token, "test", newClock().now)
	_, err = c.Issues(t.Context(), closedURL+"/repos/o/n/issues", "", 0)
	if !errors.Is(err, ErrConnect) || strings.Contains(fmt.Sprintf("%v %+v %#v", err, err, err), token) {
		t.Errorf("connection refused: err = %v", err)
	}
}

func TestIDIssuesURL(t *testing.T) {
	t.Parallel()
	f := newFake(t, func(_ *fake, w http.ResponseWriter, r *http.Request, base string) {
		if r.URL.Query().Get("after") == "" {
			w.Header().Set("Link", "<"+base+`/repositories/5/issues?after=x>; rel="next"`)
		}
		_, _ = io.WriteString(w, "[]")
	})
	if _, err := f.c.IDIssuesURL(0, nil); !errors.Is(err, ErrURL) {
		t.Errorf("IDIssuesURL(0) = %v, want ErrURL", err)
	}
	u, err := f.c.IDIssuesURL(5, url.Values{"per_page": {"100"}})
	if err != nil || u != f.url("/repositories/5/issues?per_page=100") {
		t.Fatalf("IDIssuesURL = %q, %v", u, err)
	}
	page, err := f.c.Issues(t.Context(), u, "", 5)
	if err != nil || page.Next != f.url("/repositories/5/issues?after=x") {
		t.Errorf("Issues = %+v, %v", page, err)
	}
}
