package github

import (
	"cmp"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/githubapi"
	"github.com/hazptr/kei-kun/internal/githubapi/ghhttp"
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

// ghItem is an issue or pull request of the fake GitHub.
type ghItem struct {
	number  int
	title   string
	body    string
	state   string // "" open
	pr      bool
	updated time.Time
	labels  []string // nil: "bug"
	// reason is state_reason; closer what the closed event names: a merged pull request ("pr"), one
	// that isn't merged ("unmerged"), a commit ("commit") or nothing (""). eventAt is the event's
	// time, zero: updated.
	reason, closer string
	eventAt        time.Time
	// shown is what the closing query still has of the issue; nil: as it is. broken: it answers with an error.
	shown  *ghItem
	broken bool
}

// ghRepo is a repository of the fake GitHub.
type ghRepo struct {
	id        int64
	fullName  string
	private   bool
	issuesOff bool
	items     map[int]*ghItem
}

// ghFake is GitHub's REST API as the module uses it, over https: repositories by name and by
// ID, a renamed one's old name answering 301 to /repositories/{id}, issues lists with state,
// since, sort=updated, direction, per_page, rel="next" links by ID and ETags, single items, and
// GET /rate_limit.
type ghFake struct {
	mu     sync.Mutex
	repos  map[int64]*ghRepo
	byName map[string]int64 // lower-case full name → ID
	moved  map[string]int64 // lower-case old name → ID, answering 301
	fail   map[string]int   // path → status answered instead
	reqs   []*url.URL
	// unchanged counts the lists answered 304: asked for with the ETag they still have.
	unchanged int
	// queries counts the GraphQL queries, asked are the issues of each.
	queries int
	asked   [][]int
	// hook, when set, runs first for every request outside the lock; true: the request was
	// answered (or abandoned) by it.
	hook func(w http.ResponseWriter, r *http.Request) bool
	srv  *httptest.Server
}

func newGHFake(tb testing.TB) (*ghFake, *githubapi.Client, *clock) {
	tb.Helper()
	g := &ghFake{repos: map[int64]*ghRepo{}, byName: map[string]int64{}, moved: map[string]int64{}, fail: map[string]int{}}
	g.srv = httptest.NewTLSServer(http.HandlerFunc(g.serve))
	tb.Cleanup(g.srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(g.srv.Certificate())
	hc := ghhttp.NewClient(&tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12})
	tb.Cleanup(hc.CloseIdleConnections)
	base, err := url.Parse(g.srv.URL)
	if err != nil {
		tb.Fatal(err)
	}
	clk := newClock()
	return g, githubapi.NewClientAt(hc, base, "tok", "test", clk.now, slog.New(slog.DiscardHandler)), clk
}

// add creates a repository.
func (g *ghFake) add(id int64, fullName string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.repos[id] = &ghRepo{id: id, fullName: fullName, items: map[int]*ghItem{}}
	g.byName[strings.ToLower(fullName)] = id
}

// remove deletes a repository: its name and ID answer 404.
func (g *ghFake) remove(id int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if r := g.repos[id]; r != nil {
		delete(g.byName, strings.ToLower(r.fullName))
	}
	delete(g.repos, id)
}

// rename renames a repository; its old name answers 301 to its ID.
func (g *ghFake) rename(id int64, fullName string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	r := g.repos[id]
	delete(g.byName, strings.ToLower(r.fullName))
	g.moved[strings.ToLower(r.fullName)] = id
	r.fullName = fullName
	g.byName[strings.ToLower(fullName)] = id
}

// edit changes repository id under the lock.
func (g *ghFake) edit(id int64, fn func(r *ghRepo)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	fn(g.repos[id])
}

// put stores items in repository id.
func (g *ghFake) put(id int64, items ...ghItem) {
	g.edit(id, func(r *ghRepo) {
		for i := range items {
			it := items[i]
			r.items[it.number] = &it
		}
	})
}

func (g *ghFake) setFail(path string, status int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if status == 0 {
		delete(g.fail, path)
		return
	}
	g.fail[path] = status
}

// requests are the requests so far, in order.
func (g *ghFake) requests() []*url.URL {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.reqs)
}

func (g *ghFake) serve(w http.ResponseWriter, r *http.Request) {
	if hook := g.hookFn(); hook != nil && hook(w, r) {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.reqs = append(g.reqs, r.URL)
	if len(g.reqs) > 1000 {
		http.Error(w, "runaway", http.StatusTeapot) // a sync that loops fails rather than hangs
		return
	}
	if st := g.fail[r.URL.Path]; st != 0 {
		w.WriteHeader(st)
		return
	}
	if r.URL.Path == "/rate_limit" {
		writeJSON(w, map[string]any{"resources": map[string]any{}})
		return
	}
	if r.URL.Path == "/graphql" {
		g.graphql(w, r)
		return
	}
	repo, rest, ok := g.resolve(w, r)
	if !ok {
		return
	}
	switch {
	case rest == "":
		writeJSON(w, map[string]any{"id": repo.id, "full_name": repo.fullName, "private": repo.private})
	case rest == "/issues":
		g.list(w, r, repo)
	case strings.HasPrefix(rest, "/issues/"):
		n, _ := strconv.Atoi(strings.TrimPrefix(rest, "/issues/"))
		if it := repo.items[n]; it != nil && !repo.private {
			writeJSON(w, wireOf(repo, it))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// askedIssue is an issue a query asks for.
var askedIssue = regexp.MustCompile(`i(\d+):issue\(number:(\d+)\)`)

// graphql answers the closing query, the one GraphQL query the module makes; queries counts them.
func (g *ghFake) graphql(w http.ResponseWriter, r *http.Request) {
	g.queries++
	var q struct {
		Query     string            `json:"query"`
		Variables map[string]string `json:"variables"`
	}
	if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&q) != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	repo := g.repos[g.byName[strings.ToLower(q.Variables["owner"]+"/"+q.Variables["name"])]]
	if repo == nil {
		writeJSON(w, map[string]any{
			"data":   map[string]any{"repository": nil},
			"errors": []any{map[string]any{"type": "NOT_FOUND", "path": []any{"repository"}}},
		})
		return
	}
	data := map[string]any{"databaseId": repo.id}
	var errs []any
	var asked []int
	for _, a := range askedIssue.FindAllStringSubmatch(q.Query, -1) {
		n, _ := strconv.Atoi(a[2])
		asked = append(asked, n)
		it := repo.items[n]
		if it == nil {
			data["i"+a[1]] = nil
			errs = append(errs, map[string]any{"type": "NOT_FOUND", "path": []any{"repository", "i" + a[1]}})
			continue
		}
		if it.broken {
			data["i"+a[1]] = nil
			errs = append(errs, map[string]any{"type": "INTERNAL", "path": []any{"repository", "i" + a[1]}})
			continue
		}
		data["i"+a[1]] = closedWire(cmp.Or(it.shown, it))
	}
	g.asked = append(g.asked, asked)
	out := map[string]any{"data": map[string]any{"repository": data}}
	if errs != nil {
		out["errors"] = errs
	}
	writeJSON(w, out)
}

// closedWire is it as the closing query sees it.
func closedWire(it *ghItem) map[string]any {
	nodes := []any{}
	if it.state == "closed" {
		at := it.eventAt
		if at.IsZero() {
			at = it.updated
		}
		var closer any
		switch it.closer {
		case "pr":
			closer = map[string]any{"__typename": "PullRequest", "merged": true}
		case "unmerged":
			closer = map[string]any{"__typename": "PullRequest", "merged": false}
		case "commit":
			closer = map[string]any{"__typename": "Commit"}
		}
		nodes = append(nodes, map[string]any{"createdAt": at, "closer": closer})
	}
	return map[string]any{"stateReason": strings.ToUpper(it.reason), "timelineItems": map[string]any{"nodes": nodes}}
}

// drop deletes items of repository id: GitHub answers 404 for them.
func (g *ghFake) drop(id int64, numbers ...int) {
	g.edit(id, func(r *ghRepo) {
		for _, n := range numbers {
			delete(r.items, n)
		}
	})
}

func (g *ghFake) hookFn() func(http.ResponseWriter, *http.Request) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.hook
}

// resolve finds the request's repository by /repos/{owner}/{name} or /repositories/{id},
// answering 301 for an old name and 404 for none.
func (g *ghFake) resolve(w http.ResponseWriter, r *http.Request) (*ghRepo, string, bool) {
	if rest, ok := strings.CutPrefix(r.URL.Path, "/repositories/"); ok {
		digits, tail, _ := strings.Cut(rest, "/")
		id, _ := strconv.ParseInt(digits, 10, 64)
		if repo := g.repos[id]; repo != nil {
			if tail != "" {
				tail = "/" + tail
			}
			return repo, tail, true
		}
		w.WriteHeader(http.StatusNotFound)
		return nil, "", false
	}
	seg := strings.SplitN(r.URL.Path, "/", 5) // "", repos, owner, name, the rest
	if len(seg) < 4 || seg[1] != "repos" {
		w.WriteHeader(http.StatusNotFound)
		return nil, "", false
	}
	name, rest := strings.ToLower(seg[2]+"/"+seg[3]), ""
	if len(seg) == 5 {
		rest = "/" + seg[4]
	}
	if id, ok := g.byName[name]; ok {
		return g.repos[id], rest, true
	}
	if id, ok := g.moved[name]; ok && g.repos[id] != nil {
		loc := "https://" + r.Host + "/repositories/" + strconv.FormatInt(id, 10) + rest
		if r.URL.RawQuery != "" {
			loc += "?" + r.URL.RawQuery
		}
		w.Header().Set("Location", loc)
		w.WriteHeader(http.StatusMovedPermanently)
		return nil, "", false
	}
	w.WriteHeader(http.StatusNotFound)
	return nil, "", false
}

// list answers an issues list: 404 for a private repository (the token reads public ones only),
// 410 with issues disabled; else the page asked for, with a rel="next" link by ID and an ETag.
func (g *ghFake) list(w http.ResponseWriter, r *http.Request, repo *ghRepo) {
	switch {
	case repo.private:
		w.WriteHeader(http.StatusNotFound)
		return
	case repo.issuesOff:
		w.WriteHeader(http.StatusGone)
		return
	}
	q := r.URL.Query()
	var since time.Time
	if s := q.Get("since"); s != "" {
		since, _ = time.Parse(time.RFC3339, s)
	}
	open := q.Get("state") == "open"
	items := make([]*ghItem, 0, len(repo.items))
	for _, it := range repo.items {
		if !it.updated.Before(since) && (!open || it.state == "" || it.state == "open") {
			items = append(items, it)
		}
	}
	slices.SortFunc(items, func(a, b *ghItem) int {
		if c := a.updated.Compare(b.updated); c != 0 {
			return c
		}
		return a.number - b.number
	})
	if q.Get("direction") == "desc" {
		slices.Reverse(items)
	}
	per, _ := strconv.Atoi(q.Get("per_page"))
	page, _ := strconv.Atoi(q.Get("page"))
	page = max(page, 1)
	lo := min((page-1)*per, len(items))
	hi := min(lo+per, len(items))
	if hi < len(items) {
		q.Set("page", strconv.Itoa(page+1))
		next := "https://" + r.Host + "/repositories/" + strconv.FormatInt(repo.id, 10) + "/issues?" + q.Encode()
		w.Header().Set("Link", "<"+next+`>; rel="next"`)
	}
	out := make([]map[string]any, 0, hi-lo)
	for _, it := range items[lo:hi] {
		out = append(out, wireOf(repo, it))
	}
	body, err := json.Marshal(out)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	sum := sha256.Sum256(append(body, w.Header().Get("Link")...))
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`
	w.Header().Set("ETag", etag)
	if r.Header.Get("If-None-Match") == etag {
		g.unchanged++
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body) // the client sees a short body
}

func wireOf(repo *ghRepo, it *ghItem) map[string]any {
	state := it.state
	if state == "" {
		state = "open"
	}
	labels := []map[string]any{}
	for _, l := range it.labels {
		labels = append(labels, map[string]any{"name": l})
	}
	if it.labels == nil {
		labels = append(labels, map[string]any{"name": "bug"})
	}
	kind := "/issues/"
	m := map[string]any{
		"number": it.number, "title": it.title, "body": it.body, "state": state, "user": map[string]any{"login": "someone"},
		"labels": labels, "comments": 1, "created_at": it.updated.Add(-time.Hour),
		"updated_at": it.updated,
	}
	if state == "closed" {
		m["closed_at"] = it.updated
		if it.reason != "" {
			m["state_reason"] = it.reason
		}
	}
	if it.pr {
		kind = "/pull/"
		m["pull_request"] = map[string]any{"merged_at": nil}
	}
	m["html_url"] = "https://github.com/" + repo.fullName + kind + strconv.Itoa(it.number)
	return m
}

func writeJSON(w http.ResponseWriter, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body) // the client sees a short body
}
