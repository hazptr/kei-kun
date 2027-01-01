package filing

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/clocktest"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/logpost"
	"github.com/hazptr/kei-kun/internal/logtest"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/secrets"
	"github.com/hazptr/kei-kun/internal/settings/settingstest"
	"github.com/hazptr/kei-kun/internal/testdb"
	"github.com/hazptr/kei-kun/internal/webapi"
)

const (
	testGuild  snowflake.ID = 100
	adminID    snowflake.ID = 7
	modLog     snowflake.ID = 55
	botAccount int64        = 9001
	appRepo    int64        = 11
	docsRepo   int64        = 12
)

// The tokens, joined so the source holds nothing token-shaped.
const (
	pat    = "github" + "_pat_"
	tokenA = pat + "A1A1A1A1A1A1A1A1A1A1A1A1"
	tokenB = pat + "B2B2B2B2B2B2B2B2B2B2B2B2"
	tokenC = pat + "C3C3C3C3C3C3C3C3C3C3C3C3"
)

const simpleForm = `name: Bug
description: A bug
body:
  - type: input
    attributes: {label: What}
`

// ghAccount is a token's account at the fake GitHub.
type ghAccount struct {
	id      int64
	login   string
	kind    string // "" User
	expires string
	refuses bool // can't open issues: 403
}

// ghRepo is a repository at the fake GitHub. files are its issue templates.
type ghRepo struct {
	id                           int64
	name                         string
	private, archived, issuesOff bool
	role                         string // the highest of permissions; "" triage
	files                        map[string]string
}

// ghIssue is an issue at the fake GitHub.
type ghIssue struct {
	repo    int64
	number  int
	author  *ghAccount
	in      newIssue
	created time.Time
	pull    bool
	// closed is why, "" open; comments are those under it.
	closed   string
	comments []string
}

// ghFake is GitHub as filing uses it. Every request is recorded as "METHOD /path token".
type ghFake struct {
	mu      sync.Mutex
	tokens  map[string]*ghAccount
	revoked []string // asked to revoke
	keep    bool     // revoking takes no effect
	repos   []*ghRepo
	moved   map[string]string
	status  map[string]int // path → answered instead
	says    string         // the message of a status answered instead
	issues  int            // the status of a POST of an issue without a title; 0: 422
	// made are the issues, plan what the next requests for one do: "" creates it, "lost" creates it
	// and breaks the connection, "cut" breaks it without, "garbled" creates it and answers no issue,
	// "numberless" creates it and answers {}, "500" creates it and answers 500, "!<status>" creates nothing and answers that.
	made     []ghIssue
	plan     []string
	unlabels bool   // GitHub leaves the labels out
	lose     string // the end of a path whose change is made, but its answer lost
	// lag is how long a new issue isn't listed yet; null has the list answered as null.
	lag    time.Duration
	null   bool
	now    func() time.Time
	reqs   []string
	bodies []string
	// hold, when set, is run for each request outside the lock.
	hold func(r *http.Request)
	srv  *httptest.Server
}

func newFake(tb testing.TB, now func() time.Time) *ghFake {
	tb.Helper()
	g := &ghFake{
		tokens: map[string]*ghAccount{
			tokenA: {id: botAccount, login: "project-bot", expires: "2027-12-01 10:00:00 UTC"},
			tokenB: {id: botAccount, login: "project-bot", expires: "2028-01-01 10:00:00 UTC"},
			tokenC: {id: 9002, login: "someone-else"},
		},
		repos: []*ghRepo{
			{id: appRepo, name: "Example/App", files: map[string]string{"bug.yml": simpleForm, "config.yml": "x: 1", "old.md": "hi"}},
			{id: docsRepo, name: "example/docs"},
		},
		moved: map[string]string{}, status: map[string]int{}, now: now,
	}
	g.srv = httptest.NewServer(http.HandlerFunc(g.serve))
	tb.Cleanup(g.srv.Close)
	return g
}

func (g *ghFake) edit(fn func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	fn()
}

// requests are the requests so far, and forgets them.
func (g *ghFake) requests() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := g.reqs
	g.reqs = nil
	return out
}

func sha(s string) string {
	h := sha1.Sum([]byte(s))
	return hex.EncodeToString(h[:])
}

func (g *ghFake) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	w.Header().Set("Date", g.now().UTC().Format(http.TimeFormat))
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	g.mu.Lock()
	hold := g.hold
	g.reqs = append(g.reqs, r.Method+" "+r.URL.Path+" "+tok)
	g.bodies = append(g.bodies, string(body))
	g.mu.Unlock()
	if hold != nil {
		hold(r)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if s, ok := g.status[r.URL.Path]; ok {
		w.WriteHeader(s)
		_, _ = io.WriteString(w, `{"message":"`+g.says+`"}`)
		return
	}
	if r.URL.Path == "/credentials/revoke" {
		var in struct {
			Credentials []string `json:"credentials"`
		}
		_ = json.Unmarshal(body, &in)
		g.revoked = append(g.revoked, in.Credentials...)
		if !g.keep {
			for _, c := range in.Credentials {
				delete(g.tokens, c)
			}
		}
		w.WriteHeader(http.StatusAccepted)
		return
	}
	acc := g.tokens[tok]
	if acc == nil {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"message":"Bad credentials: `+tok+`"}`)
		return
	}
	if acc.expires != "" {
		w.Header().Set(expiryHeader, acc.expires)
	}
	if r.URL.Path == "/user" {
		kind := acc.kind
		if kind == "" {
			kind = "User"
		}
		answer(w, map[string]any{"id": acc.id, "login": acc.login, "type": kind, "avatar_url": "https://" + avatarHost + "/u/1?v=4"})
		return
	}
	g.serveRepo(w, r, acc, body)
}

func answer(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// serveRepo answers under /repos/{owner}/{name} and /repositories/{id}.
func (g *ghFake) serveRepo(w http.ResponseWriter, r *http.Request, acc *ghAccount, body []byte) {
	seg := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	var repo *ghRepo
	var rest string
	switch {
	case seg[0] == "repos" && len(seg) >= 3:
		name := strings.ToLower(seg[1] + "/" + seg[2])
		if to, ok := g.moved[name]; ok {
			w.Header().Set("Location", to)
			w.WriteHeader(http.StatusMovedPermanently)
			return
		}
		i := slices.IndexFunc(g.repos, func(r *ghRepo) bool { return strings.EqualFold(r.name, name) })
		if i >= 0 {
			repo = g.repos[i]
		}
		rest = strings.Join(seg[3:], "/")
	case seg[0] == "repositories" && len(seg) >= 2:
		i := slices.IndexFunc(g.repos, func(r *ghRepo) bool { return strconv.FormatInt(r.id, 10) == seg[1] })
		if i >= 0 {
			repo = g.repos[i]
		}
		rest = strings.Join(seg[2:], "/")
	}
	if repo == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	switch {
	case rest == "":
		answer(w, map[string]any{
			"id": repo.id, "full_name": repo.name, "private": repo.private, "archived": repo.archived,
			"has_issues": !repo.issuesOff, "permissions": permissions(repo.role),
		})
	case rest == "issues" && r.Method == http.MethodGet:
		g.serveIssues(w, r, repo)
	case rest == "issues" && strings.Contains(string(body), `"title"`):
		g.createIssue(w, repo, acc, body)
	case rest == "issues":
		status := http.StatusUnprocessableEntity
		if acc.refuses {
			status = http.StatusForbidden
		}
		if g.issues != 0 {
			status = g.issues
		}
		w.WriteHeader(status)
	case strings.HasPrefix(rest, "issues/"):
		g.serveIssue(w, r, repo, acc, strings.TrimPrefix(rest, "issues/"), body)
	case rest == "contents/.github/ISSUE_TEMPLATE":
		g.serveListing(w, r, repo)
	case strings.HasPrefix(rest, "git/blobs/"):
		for _, src := range repo.files {
			if sha(src) == strings.TrimPrefix(rest, "git/blobs/") {
				answer(w, map[string]any{"encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte(src))})
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// createIssue does what plan says.
func (g *ghFake) createIssue(w http.ResponseWriter, repo *ghRepo, acc *ghAccount, body []byte) {
	what := ""
	if len(g.plan) > 0 {
		what, g.plan = g.plan[0], g.plan[1:]
	}
	if status, ok := strings.CutPrefix(what, "!"); ok {
		n, _ := strconv.Atoi(status)
		w.WriteHeader(n)
		_, _ = io.WriteString(w, `{"message":"`+g.says+`"}`)
		return
	}
	if what == "cut" {
		panic(http.ErrAbortHandler) //nolint:forbidigo // how a handler breaks its connection
	}
	i := ghIssue{repo: repo.id, number: 100 + len(g.made), author: acc, created: g.now()}
	_ = json.Unmarshal(body, &i.in)
	if g.unlabels {
		i.in.Labels = nil
	}
	g.made = append(g.made, i)
	switch what {
	case "lost":
		panic(http.ErrAbortHandler) //nolint:forbidigo // how a handler breaks its connection
	case "garbled":
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"number":`)
	case "numberless":
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{}`)
	case "500":
		w.WriteHeader(http.StatusInternalServerError)
	default:
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(i.wire())
	}
}

// serveIssue reads, changes or comments on the issue rest names. As GitHub does it lets anyone comment, and
// only its author, or who may triage, change it.
func (g *ghFake) serveIssue(w http.ResponseWriter, r *http.Request, repo *ghRepo, acc *ghAccount, rest string, body []byte) {
	number, comment := strings.CutSuffix(rest, "/comments")
	i := slices.IndexFunc(g.made, func(i ghIssue) bool { return i.repo == repo.id && strconv.Itoa(i.number) == number })
	if i < 0 {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	issue := &g.made[i]
	if r.Method == http.MethodGet {
		answer(w, issue.wire())
		return
	}
	if acc.refuses {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if comment {
		var in struct {
			Body string `json:"body"`
		}
		_ = json.Unmarshal(body, &in)
		issue.comments = append(issue.comments, in.Body)
	} else {
		var in issueEdit
		_ = json.Unmarshal(body, &in)
		issue.in.Title, issue.in.Body = cmp.Or(in.Title, issue.in.Title), cmp.Or(in.Body, issue.in.Body)
		if in.State == issueClosed {
			issue.closed = in.Reason
		}
	}
	if g.lose != "" && strings.HasSuffix(r.URL.Path, g.lose) {
		panic(http.ErrAbortHandler) //nolint:forbidigo // how a handler breaks its connection
	}
	if comment {
		w.WriteHeader(http.StatusCreated)
	}
	_ = json.NewEncoder(w).Encode(issue.wire())
}

func (i *ghIssue) wire() map[string]any {
	labels := make([]map[string]any, 0, len(i.in.Labels))
	for _, l := range i.in.Labels {
		labels = append(labels, map[string]any{"name": l})
	}
	out := map[string]any{
		"number": i.number, "title": i.in.Title, "body": i.in.Body, "labels": labels, "created_at": i.created.UTC().Format(time.RFC3339),
		"user": map[string]any{"id": i.author.id, "login": i.author.login},
	}
	if i.pull {
		out["pull_request"] = map[string]any{}
	}
	out["state"] = "open"
	if i.closed != "" {
		out["state"], out["state_reason"] = issueClosed, i.closed
	}
	return out
}

// serveIssues lists as GitHub does what the request asks for, the newest first.
func (g *ghFake) serveIssues(w http.ResponseWriter, r *http.Request, repo *ghRepo) {
	q := r.URL.Query()
	since, _ := time.Parse(time.RFC3339, q.Get("since"))
	size, _ := strconv.Atoi(q.Get("per_page"))
	page, _ := strconv.Atoi(q.Get("page"))
	if g.null {
		answer(w, nil)
		return
	}
	all := []map[string]any{}
	for n := range slices.Backward(g.made) {
		i := &g.made[n]
		if i.repo == repo.id && !g.now().Before(i.created.Add(g.lag)) && !i.created.Before(since) && (q.Get("creator") == "" || q.Get("creator") == i.author.login) {
			all = append(all, i.wire())
		}
	}
	from := min((page-1)*size, len(all))
	answer(w, all[from:min(from+size, len(all))])
}

// titles are the issues made, by title.
func (g *ghFake) titles() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]string, 0, len(g.made))
	for i := range g.made {
		out = append(out, g.made[i].in.Title)
	}
	return out
}

func permissions(role string) map[string]bool {
	if role == "" {
		role = "triage"
	}
	out := map[string]bool{}
	order := []string{"pull", "triage", "push", "maintain", "admin"}
	for i, p := range order {
		out[p] = i <= slices.Index(order, role)
	}
	return out
}

func (g *ghFake) serveListing(w http.ResponseWriter, r *http.Request, repo *ghRepo) {
	if repo.files == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	names := make([]string, 0, len(repo.files))
	for n := range repo.files {
		names = append(names, n)
	}
	slices.Sort(names)
	all := ""
	out := []map[string]any{}
	for _, n := range names {
		all += n + sha(repo.files[n])
		out = append(out, map[string]any{"name": n, "type": "file", "sha": sha(repo.files[n]), "size": len(repo.files[n])})
	}
	tag := `"` + sha(all) + `"`
	if r.Header.Get("If-None-Match") == tag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("ETag", tag)
	answer(w, out)
}

// noAvatars is the avatar host, unreachable.
type noAvatars struct{}

func (noAvatars) Do(*http.Request) (*http.Response, error) { return nil, errors.New("no network") }

// png answers every avatar with a small picture.
type png struct{ got *http.Request }

func (p *png) Do(r *http.Request) (*http.Response, error) {
	p.got = r
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("\x89PNG\r\n\x1a\nxx"))}, nil
}

type posts struct {
	mu  sync.Mutex
	got []logpost.Post
}

func (p *posts) Enqueue(_ context.Context, _ snowflake.ID, post logpost.Post) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.got = append(p.got, post)
}

// texts are the posts' descriptions, and forgets them.
func (p *posts) texts() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]string, 0, len(p.got))
	for i := range p.got {
		out = append(out, p.got[i].Embeds[0].Description)
	}
	p.got = nil
	return out
}

// fakeIndex is the github module's index.
type fakeIndex struct {
	found    []Duplicate
	searched bool
	why      core.Msg
	asked    Look // the last
	// ext is the extension every report is about, "" none; named counts the calls for it.
	ext   string
	named int
	// half: of found only those with half of the title's words or more, as the real one.
	half bool
	// extFields and langFields are the labels of the extension's and the language's fields, known the open issues
	// of every extension, and picked the last look for those.
	extFields, langFields []string
	known                 []Duplicate
	picked                Look
}

func (f *fakeIndex) Similar(_ context.Context, _ db.DBTX, l *Look) ([]Duplicate, bool, error) {
	if l.Pkg != "" {
		f.picked = *l
		if !f.searched {
			return nil, false, nil
		}
		return slices.Clone(f.known), f.searched, nil
	}
	f.asked = *l
	found := slices.Clone(f.found)
	if f.half {
		words := strings.Fields(strings.ToLower(l.Title))
		found = slices.DeleteFunc(found, func(d Duplicate) bool {
			has, n := strings.Fields(strings.ToLower(d.Title)), 0
			for _, w := range words {
				if slices.Contains(has, w) {
					n++
				}
			}
			return 2*n < len(words)
		})
	}
	return found, f.searched, nil
}

func (f *fakeIndex) Extension(_ context.Context, _ db.DBTX, l *Look) (string, error) {
	f.named++
	if f.ext == "" || strings.Contains(l.Title, f.ext) {
		return "", nil
	}
	return f.ext, nil
}

func (f *fakeIndex) Fields(_ context.Context, _ db.DBTX, _ int64, headings []string) (extension, language int, err error) {
	at := func(labels []string) int {
		for _, l := range labels {
			if i := slices.IndexFunc(headings, func(h string) bool { return strings.EqualFold(h, l) }); i >= 0 {
				return i
			}
		}
		return -1
	}
	return at(f.extFields), at(f.langFields), nil
}

func (f *fakeIndex) Unsearched(context.Context, db.DBTX, int64) (core.Msg, error) { return f.why, nil }

// fakeAccess has the users of its scopes.
type fakeAccess struct{ trusted, only []snowflake.ID }

func (f *fakeAccess) In(m core.Member, s core.ScopeID) bool {
	if s == ScopeTrusted {
		return slices.Contains(f.trusted, m.UserID)
	}
	return slices.Contains(f.only, m.UserID)
}

// fakeDMs records the DMs, "user: text", which end in state, and their nonces.
type fakeDMs struct {
	mu      sync.Mutex
	state   cases.DM
	refused bool
	got     []string
	nonces  []string
}

func (f *fakeDMs) TryDM(_ context.Context, user snowflake.ID, _ cases.DMClass, embed discord.Embed, nonce string) (cases.DM, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nonces = append(f.nonces, nonce)
	f.got = append(f.got, user.String()+": "+embed.Description)
	return f.state, f.refused
}

// texts are the DMs, and forgets them.
func (f *fakeDMs) texts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.got
	f.got = nil
	return out
}

type noPeople struct{}

func (noPeople) Resolve(context.Context, []snowflake.ID, map[snowflake.ID]people.Person) map[snowflake.ID]people.Person {
	return map[snowflake.ID]people.Person{}
}

type env struct {
	t     *testing.T
	s     *Service
	pool  *pgxpool.Pool
	gh    *ghFake
	clk   *clocktest.Clock
	logs  *logtest.Buffer
	posts *posts
	set   Settings
	due   schedule
	index *fakeIndex
	// exts are the extension index's settings: no repositories to begin with.
	exts *settingstest.Live[extindex.Settings]
	acc  *fakeAccess
	dms  *fakeDMs
	rest *discordtest.Rest
	disc *bot.Client
	send sender
	// public: the bot's message an interaction comes from is one for everyone. admin: serve's viewer sees
	// every channel.
	public, admin bool
	// seen is every answer and audit summary of serve, for the canary.
	seen *logtest.Buffer
}

// newEnv is a service over a fresh database and a fake GitHub, at 2026-12-22.
func newEnv(t *testing.T) *env {
	t.Helper()
	clk := clocktest.New(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	e := &env{
		t: t, pool: testdb.Pool(t), gh: newFake(t, clk.Now), clk: clk,
		logs: &logtest.Buffer{}, posts: &posts{}, seen: &logtest.Buffer{}, index: &fakeIndex{searched: true}, exts: &settingstest.Live[extindex.Settings]{}, acc: &fakeAccess{},
		dms: &fakeDMs{state: cases.DMSent}, rest: &discordtest.Rest{}, send: sender{posted: map[time.Duration]time.Time{}},
	}
	e.rest.SetMember(member(alice))
	e.rest.SetMember(member(bob))
	e.disc = discordtest.Client(e.rest)
	e.disc.Caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: testGuild}})
	e.exts.Set(extindex.DefaultSettings())
	e.s = e.service("discord secret")
	return e
}

// health is what filing adds to the github module's health.
func (e *env) health() core.Health {
	e.t.Helper()
	var h core.Health
	e.s.Health(e.t.Context(), &h)
	return h
}

// problems is filing's health problems, "subject: text" each.
func (e *env) problems() []string {
	e.t.Helper()
	h := e.health()
	out := make([]string, 0, len(h.Problems))
	for i := range h.Problems {
		out = append(out, healthtest.Problems(&core.Health{Problems: h.Problems[i : i+1]}))
	}
	return out
}

func (e *env) service(discordToken string) *Service {
	e.t.Helper()
	store, err := secrets.New(testGuild, discordToken)
	if err != nil {
		e.t.Fatal(err)
	}
	base, err := url.Parse(e.gh.srv.URL)
	if err != nil {
		e.t.Fatal(err)
	}
	shared := core.Shared{}
	shared.Logs.Mod = modLog
	s := New(Deps{
		Pool: e.pool, GuildID: testGuild, Settings: settingsOf{e}, Shared: core.Fixed(shared), Secrets: store,
		Client:  newClient(noRedirects(), base, "test", e.clk.Now),
		Avatars: noAvatars{}, IndexToken: "github" + "_pat_index", Posts: e.posts,
		Locales: i18ntest.Fixed{Printer: i18ntest.Catalog(e.t).Printer()}, People: noPeople{}, Now: e.clk.Now,
		Access: e.acc, Caches: e.disc.Caches, DMs: e.dms, REST: e.rest, Index: e.index,
		Extensions: extindex.New(e.exts, nil, e.pool, testGuild, nil, e.clk.Now, slog.New(slog.DiscardHandler)),
		Log:        slog.New(slog.NewTextHandler(e.logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	// On a busy host presses take longer than the handlers' 2 seconds: the race detector, and the lock
	// they queue for.
	s.bound = context.WithCancel
	return s
}

func noRedirects() *http.Client {
	return &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

type settingsOf struct{ e *env }

func (s settingsOf) Current() Settings { return s.e.set }

type provider struct{ s *Service }

func (provider) Name() string              { return "github" }
func (provider) Title() core.Msg           { return core.Literal("GitHub") }
func (provider) Cap() core.CapID           { return webapi.CapUse }
func (p provider) API(r *webapi.Router)    { p.s.API(r) }
func (e *env) path(p string) (m, u string) { m, u, _ = strings.Cut(p, " "); return m, u }

// owner is the server's: serve's viewer while admin.
func (e *env) owner() snowflake.ID {
	if e.admin {
		return adminID
	}
	return 0
}

// serve answers "METHOD /path" as the dashboard does past its gate.
func (e *env) serve(route string, body any) (*httptest.ResponseRecorder, string) {
	e.t.Helper()
	return e.serveIn(e.t.Context(), route, body)
}

// serveIn is serve for a page that is closed when parent ends.
func (e *env) serveIn(parent context.Context, route string, body any) (*httptest.ResponseRecorder, string) {
	e.t.Helper()
	sec, err := webapi.Collect(provider{e.s})
	if err != nil {
		e.t.Fatal(err)
	}
	method, target := e.path(route)
	path, _, _ := strings.Cut(target, "?")
	mux, ep := http.NewServeMux(), -1
	for i := range sec.Endpoints {
		mux.HandleFunc(sec.Endpoints[i].Method+" "+sec.Endpoints[i].Path, func(http.ResponseWriter, *http.Request) { ep = i })
	}
	b, err := json.Marshal(body)
	if err != nil {
		e.t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(parent, method, target, bytes.NewReader(b))
	mux.ServeHTTP(httptest.NewRecorder(), r) // which sets the path's values
	if ep < 0 {
		e.t.Fatalf("no route %s", path)
	}
	ctx, summary := webapi.WithAuditSlot(webapi.WithViewer(r.Context(), webapi.Viewer{UserID: adminID, Name: "admin", Member: core.Member{UserID: adminID, GuildOwnerID: e.owner()}}))
	rec := httptest.NewRecorder()
	err = sec.Endpoints[ep].Serve(rec, r.WithContext(ctx)) //nolint:contextcheck // parent, with the viewer
	if err != nil && parent.Err() == nil {
		we, ok := errors.AsType[*webapi.Error](err)
		if !ok {
			e.t.Fatalf("%s: %v", route, err)
		}
		webapi.WriteError(rec, e.s.Locales.ForRequest(r), we, "") // as the dashboard does
	}
	_, _ = e.seen.Write([]byte(rec.Body.String() + "\n" + summary() + "\n"))
	return rec, summary()
}

func call[T any](e *env, route string, body any) (T, string) {
	e.t.Helper()
	rec, summary := e.serve(route, body)
	var v T
	if rec.Code != http.StatusOK {
		e.t.Fatalf("%s: %d %s", route, rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		e.t.Fatal(err)
	}
	return v, summary
}

// refused is route's refusal: its status, code, and message by field ("" the message itself).
func (e *env) refused(route string, body any) (status int, code string, texts map[string]string) {
	e.t.Helper()
	rec, summary := e.serve(route, body)
	var v webapi.Envelope
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil || v.Error.Code == "" {
		e.t.Fatalf("%s: not refused: %d %s", route, rec.Code, rec.Body)
	}
	if summary != "" {
		e.t.Errorf("%s: refused, yet summary %q", route, summary)
	}
	texts = map[string]string{"": v.Error.Message}
	for _, f := range v.Error.Fields {
		texts[f.Field] = f.Message
	}
	return rec.Code, v.Error.Code, texts
}

// body is a request with a token as text: secrets.Value would send its mask.
func tokenBody(token string, id int64, targets ...string) map[string]any {
	b := map[string]any{"token": token, "targets": targets}
	if id != 0 {
		b["accountId"] = id
	}
	return b
}

func (e *env) connect(token string, targets ...string) Account {
	e.t.Helper()
	a, _ := call[Account](e, "POST "+PathAccount, tokenBody(token, botAccount, targets...))
	return a
}

// step runs the job once.
func (e *env) step() time.Time {
	e.t.Helper()
	next, err := e.s.step(e.t.Context(), &e.due)
	if err != nil {
		e.t.Fatal(err)
	}
	return next
}

// stored is the secret of name, as text; "" none.
func (e *env) stored(name string) string {
	e.t.Helper()
	v, err := e.s.Secrets.Get(e.t.Context(), e.pool, name)
	if errors.Is(err, secrets.ErrNotFound) {
		return ""
	}
	if err != nil {
		e.t.Fatal(err)
	}
	for _, tok := range []string{tokenA, tokenB, tokenC} {
		if v.Equal(secrets.NewValue(tok)) {
			return tok
		}
	}
	return "unknown"
}
