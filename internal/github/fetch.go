// Package github links the server to its public GitHub repositories (ADR 0011): an index of their
// issues and pull requests kept by polling, references to them in messages, a local issue search
// and support hints. fetch.go is its client for GitHub's REST API.
package github

import (
	"compress/flate"
	"compress/gzip"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hazptr/kei-kun/internal/httpbody"
)

const (
	// apiHost is the only host the client talks to (ADR 0011 §4).
	apiHost = "api.github.com"
	// apiVersion pins the REST API's version header.
	apiVersion = "2022-11-28"
	// maxBody caps a decompressed body (§4).
	maxBody = 16 << 20
	// syncTimeout covers a sync request: the wait for the request in flight, the headers and the
	// whole body.
	syncTimeout = 30 * time.Second
	// liveTimeout is syncTimeout for a live lookup (§5): a member is waiting on the reply.
	liveTimeout = 5 * time.Second
	// syncReserve and liveReserve are the remaining requests below which each kind stops until
	// the limit resets (§4).
	syncReserve = 500
	liveReserve = 100
	// maxWait caps a wait GitHub asks for, by retry-after or a reset.
	maxWait = time.Hour
	// maxValidator drops longer ETags: they are stored and sent back.
	maxValidator = 1 << 10
	// coreResource is the rate-limit resource of every endpoint the client calls.
	coreResource = "core"
	// minLimitWait floors the wait for a limit with no requests remaining: a reset already past
	// (clock skew, a stale header) must not turn into a request per sync run.
	minLimitWait = time.Minute
	// maxNext refuses longer rel="next" links: they are stored as the backfill cursor.
	maxNext = 2 << 10
	// liveBurst is how many live lookups in a row may go ahead of a waiting sync request.
	liveBurst = 5
	// drainBody is how much of a body that isn't read is drained, so the connection is reused.
	drainBody = 4 << 10
)

// Kind is what a request is for, which sets its time limit, its rate-limit reserve and its
// place in the queue for the one request at a time.
type Kind int

const (
	// Sync is a request of the sync job: 30 s, stops below 500 remaining and while GitHub asked
	// to wait.
	Sync Kind = iota
	// Live is a live lookup: 5 s including the wait for the request in flight, ahead of waiting
	// Sync requests; stops below 100 remaining and gives up at once while GitHub asked to wait.
	Live
	// probe is the token probe (GET /rate_limit, which costs nothing): no reserve, but held
	// while GitHub asked to wait.
	probe
)

// The errors a request returns besides *StatusError, *MovedError, *RateLimitError and the
// caller's own context error. Their texts are fixed: they reach last_error and health.
var (
	// ErrURL is a URL not on the API host over https, or with user info.
	ErrURL = errors.New("not an api.github.com URL")
	// ErrConnect is a failed connection, TLS handshake, or one lost before the body was read.
	ErrConnect = errors.New("connection failed")
	// ErrTimeout is a request that ran past its own time limit.
	ErrTimeout = errors.New("request timed out")
	// ErrQueued is a request whose time limit ran out while it waited for the request in
	// flight: it was never sent, so it says nothing about the repository.
	ErrQueued = errors.New("timed out waiting for the request in flight")
	// ErrTooLarge is a body over 16 MiB decompressed.
	ErrTooLarge = errors.New("body over 16 MiB")
	// ErrTruncated is a body cut short.
	ErrTruncated = errors.New("body cut short")
	// ErrEncoding is a Content-Encoding other than one gzip, or a corrupt gzip stream.
	ErrEncoding = errors.New("bad content encoding")
	// ErrDecode is a body that isn't the JSON the endpoint answers with.
	ErrDecode = errors.New("bad response body")
	// ErrNext is a rel="next" link the paging check refuses (§4).
	ErrNext = errors.New("next link refused")
	// ErrTokenRejected is a 401: GitHub refused the token (§3).
	ErrTokenRejected = errors.New("token rejected")
)

// fetchError has the fixed text of kind and keeps the cause for errors.As.
type fetchError struct {
	kind, cause error
}

func (e *fetchError) Error() string   { return e.kind.Error() }
func (e *fetchError) Unwrap() []error { return []error{e.kind, e.cause} }

// StatusError is a response the client doesn't otherwise name: 404, 410, a 304 to an
// unconditional request, a 302 or 307 (never followed), a 403 without rate-limit headers, 5xx.
type StatusError struct {
	Code int
}

func (e *StatusError) Error() string { return "HTTP " + strconv.Itoa(e.Code) }

// MovedError is a 301 that isn't followed (§4): no stored repo_id, a target other than the
// stored /repositories/{id}, or a second 301. RepoID is the target's repository ID when it is
// an API /repositories/{id} URL, else zero.
type MovedError struct {
	RepoID int64
}

func (e *MovedError) Error() string { return "moved" }

// RateLimitError is a request refused for the rate limit: by GitHub (403 or 429 with
// retry-after or no requests remaining) or before sending, while a wait GitHub asked for runs
// or the remaining requests are below the kind's reserve. Until is when to try again, at most
// an hour away.
type RateLimitError struct {
	Until time.Time
}

func (e *RateLimitError) Error() string { return "rate limited" }

// Rate is one resource's rate limit as GitHub last reported it.
type Rate struct {
	Limit     int
	Remaining int
	Reset     time.Time
}

// Repo is GET /repos/{owner}/{name}.
type Repo struct {
	ID       int64
	FullName string
	Private  bool
}

// wireRepo is a Repo as GitHub encodes it; private is a pointer so a body without it fails
// rather than reading as public.
type wireRepo struct {
	ID       int64  `json:"id"`
	FullName string `json:"full_name"`
	Private  *bool  `json:"private"`
}

// Item is an issue or a pull request as the issues endpoints list it.
type Item struct {
	Number      int
	Title       string
	Body        string
	State       string // open, closed
	StateReason string // completed, not_planned, reopened, duplicate; "" when none
	IsPR        bool
	Merged      bool
	Draft       bool
	Author      string
	URL         string
	Labels      []string
	Comments    int
	Created     time.Time
	Updated     time.Time
	Closed      time.Time // zero while open
}

// wireItem is an Item as GitHub encodes it.
type wireItem struct {
	Number      int    `json:"number"`
	Title       string `json:"title"`
	Body        string `json:"body"`
	State       string `json:"state"`
	StateReason string `json:"state_reason"`
	Draft       bool   `json:"draft"`
	User        struct {
		Login string `json:"login"`
	} `json:"user"`
	HTMLURL string `json:"html_url"`
	Labels  []struct {
		Name string `json:"name"`
	} `json:"labels"`
	Comments    int        `json:"comments"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	ClosedAt    *time.Time `json:"closed_at"`
	PullRequest *struct {
		MergedAt *time.Time `json:"merged_at"`
	} `json:"pull_request"`
}

func (w *wireItem) item() Item {
	it := Item{
		Number: w.Number, Title: w.Title, Body: w.Body, State: w.State, StateReason: w.StateReason,
		IsPR: w.PullRequest != nil, Draft: w.Draft, Author: w.User.Login, URL: w.HTMLURL,
		Labels: make([]string, 0, len(w.Labels)), Comments: w.Comments, Created: w.CreatedAt,
		Updated: w.UpdatedAt,
	}
	it.Merged = it.IsPR && w.PullRequest.MergedAt != nil
	if w.ClosedAt != nil {
		it.Closed = *w.ClosedAt
	}
	for _, l := range w.Labels {
		it.Labels = append(it.Labels, l.Name)
	}
	return it
}

// Page is one page of an issues list.
type Page struct {
	// NotModified is a 304 to the conditional request: Items and Next are empty.
	NotModified bool
	Items       []Item
	// ETag is the response's, or the one sent when a 304 carries none; "" when over 1 KiB.
	ETag string
	// Next is the checked rel="next" URL, an opaque cursor; "" on the last page.
	Next string
}

// httpDoer is the HTTP client requests go through: newHTTPClient's in production.
type httpDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// Client is GitHub's REST API for the module: one request at a time, rate limits tracked from
// every response, conditional requests, the stored-ID redirect and the paging check (§4).
type Client struct {
	client    httpDoer
	base      *url.URL
	token     string
	userAgent string
	now       func() time.Time
	gate      gate
	// syncTimeout and liveTimeout are the constants of the same names; tests shorten them.
	syncTimeout, liveTimeout time.Duration

	mu      sync.Mutex
	rates   map[string]Rate
	blocked time.Time // until when GitHub asked to wait
}

// NewClient returns a Client sending token as kei-kun/version; now reads resets and
// retry-after.
func NewClient(token, version string, now func() time.Time) *Client {
	return newClient(newHTTPClient(nil), &url.URL{Scheme: "https", Host: apiHost}, token, version, now)
}

// newClient is NewClient with its HTTP client and base URL: tests pass an httptest server's.
func newClient(client httpDoer, base *url.URL, token, version string, now func() time.Time) *Client {
	return &Client{
		client: client, base: base, token: token, userAgent: "kei-kun/" + version, now: now,
		rates: map[string]Rate{}, syncTimeout: syncTimeout, liveTimeout: liveTimeout,
	}
}

// newHTTPClient returns the transport for a fixed host: no address filter (there is nothing
// staff-chosen to check), no proxy, no cookies, no redirects followed (the client decides on a
// 301 itself) and its own gzip handling, so the cap counts decompressed bytes. tlsConf is nil
// for the system roots.
func newHTTPClient(tlsConf *tls.Config) *http.Client {
	if tlsConf == nil {
		tlsConf = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	return &http.Client{
		Transport: &http.Transport{
			Proxy:               nil,
			TLSClientConfig:     tlsConf,
			ForceAttemptHTTP2:   true,
			DisableCompression:  true,
			TLSHandshakeTimeout: 10 * time.Second,
			MaxIdleConns:        2,
			IdleConnTimeout:     90 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// Rate returns resource's rate limit as last reported; false before any response named it.
func (c *Client) Rate(resource string) (Rate, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r, ok := c.rates[resource]
	return r, ok
}

// Repo requests GET /repos/{repo} for the sync job's check; repoID is the stored ID, zero when
// none.
func (c *Client) Repo(ctx context.Context, repo string, repoID int64) (Repo, error) {
	u, err := c.repoURL(repo, "", nil)
	if err != nil {
		return Repo{}, err
	}
	var w wireRepo
	_, err = c.do(ctx, request{kind: Sync, url: u, repoID: repoID}, func(r io.Reader) error {
		if derr := decodeOne(r, &w); derr != nil {
			return derr
		}
		if w.ID <= 0 || w.Private == nil {
			return fmt.Errorf("%w: repository without id or private", ErrDecode)
		}
		return nil
	})
	if err != nil {
		return Repo{}, err
	}
	return Repo{ID: w.ID, FullName: w.FullName, Private: *w.Private}, nil
}

// IssuesURL is the URL of repo's issues list with q as its query: the first page of a backfill,
// an incremental poll or an open resync.
func (c *Client) IssuesURL(repo string, q url.Values) (string, error) {
	return c.repoURL(repo, "/issues", q)
}

// IDIssuesURL is the URL of the issues list of the repository with GitHub ID repoID, with q as
// its query: the sync job's first pages once the check stored the ID, so a name taken over by
// another repository between checks can't feed it another repository's items (§4).
func (c *Client) IDIssuesURL(repoID int64, q url.Values) (string, error) {
	return c.idURL(repoID, "/issues", q)
}

// idURL is the API URL of path under /repositories/{repoID}, with q as its query.
func (c *Client) idURL(repoID int64, path string, q url.Values) (string, error) {
	if repoID <= 0 {
		return "", ErrURL
	}
	u := *c.base
	u.Path = "/repositories/" + strconv.FormatInt(repoID, 10) + path
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// Issues requests one page of an issues list: rawURL is IssuesURL's or a stored Next. etag,
// when set, makes it conditional. repoID is the repository's stored ID, zero when none: it
// decides the 301 and the paging check.
func (c *Client) Issues(ctx context.Context, rawURL, etag string, repoID int64) (Page, error) {
	var items []Item
	resp, err := c.do(ctx, request{kind: Sync, url: rawURL, etag: etag, repoID: repoID}, func(r io.Reader) error {
		var err error
		items, err = decodeItems(r)
		return err
	})
	if err != nil {
		return Page{}, err
	}
	return Page{NotModified: resp.notModified, Items: items, ETag: resp.etag, Next: resp.next}, nil
}

// Issue requests one item: a live lookup (Live) or an open resync's confirmation (Sync). Once
// the repository's ID is stored (repoID above zero) it is GET /repositories/{id}/issues/{number},
// like the sync job's lists (§4), so a repository that took the name can't answer for it; before,
// GET /repos/{repo}/issues/{number}. A transferred item's 301 is never followed: its target is
// another repository's item.
func (c *Client) Issue(ctx context.Context, kind Kind, repo string, number int, repoID int64) (Item, error) {
	path := "/issues/" + strconv.Itoa(number)
	var u string
	var err error
	if repoID > 0 {
		u, err = c.idURL(repoID, path, nil)
	} else {
		u, err = c.repoURL(repo, path, nil)
	}
	if err != nil {
		return Item{}, err
	}
	var w wireItem
	if _, err := c.do(ctx, request{kind: kind, url: u, repoID: repoID}, func(r io.Reader) error {
		if err := decodeOne(r, &w); err != nil {
			return err
		}
		if w.Number != number {
			return fmt.Errorf("%w: asked for #%d, got #%d", ErrDecode, number, w.Number)
		}
		return nil
	}); err != nil {
		return Item{}, err
	}
	return w.item(), nil
}

// RateLimit requests GET /rate_limit, the token probe (§3): free, so it ignores the reserves,
// but it waits out a wait GitHub asked for like any request. nil is a 200; ErrTokenRejected a
// 401.
func (c *Client) RateLimit(ctx context.Context) error {
	u := c.base.JoinPath("/rate_limit").String()
	_, err := c.do(ctx, request{kind: probe, url: u}, func(io.Reader) error { return nil })
	return err
}

// repoURL is the API URL of path under /repos/{repo}, with q as its query. repo is owner/name;
// anything else is ErrURL.
func (c *Client) repoURL(repo, path string, q url.Values) (string, error) {
	owner, name, ok := strings.Cut(repo, "/")
	if !ok || !repoPart(owner, "-") || !repoPart(name, "._-") || name == "." || name == ".." {
		return "", ErrURL
	}
	u := *c.base
	u.Path = "/repos/" + owner + "/" + name + path
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// repoPart reports whether s is 1 to 100 ASCII letters, digits and the bytes of extra: an owner
// or a repository name as the settings allow them (§2), so it needs no escaping in a path.
func repoPart(s, extra string) bool {
	if s == "" || len(s) > 100 {
		return false
	}
	return !strings.ContainsFunc(s, func(r rune) bool {
		alnum := 'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9'
		return !alnum && !strings.ContainsRune(extra, r)
	})
}

// request is one API request.
type request struct {
	kind   Kind
	url    string
	etag   string
	repoID int64
}

// response is what a request returns besides its decoded body.
type response struct {
	notModified bool
	etag        string
	next        string
}

// do sends req under its kind's time limit and decodes a 200's body with decode. When ctx
// itself ends first, the error wraps ctx's: the caller's budget ran out, not GitHub.
func (c *Client) do(ctx context.Context, req request, decode func(io.Reader) error) (response, error) {
	timeout := c.syncTimeout
	if req.kind == Live {
		timeout = c.liveTimeout
	}
	rctx, cancel := context.WithTimeoutCause(ctx, timeout, ErrTimeout)
	defer cancel()
	out, err := c.send(rctx, req, decode)
	// The contexts are checked before a nil error: when the limit closes the connection, the
	// server can still finish a chunked body in the gap, so a cut body reads as a clean EOF.
	switch {
	case ctx.Err() != nil:
		return response{}, fmt.Errorf("github request: %w", ctx.Err())
	case errors.Is(context.Cause(rctx), ErrTimeout) && errors.Is(err, ErrQueued):
		return response{}, ErrQueued
	case errors.Is(context.Cause(rctx), ErrTimeout):
		return response{}, ErrTimeout
	case err != nil:
		return response{}, err
	}
	return out, nil
}

func (c *Client) send(ctx context.Context, req request, decode func(io.Reader) error) (response, error) {
	u, perr := url.Parse(req.url)
	if perr != nil || !c.plain(u) {
		return response{}, ErrURL
	}
	// Checked before queueing and again once it is this request's turn: the request in flight
	// may have changed the limits.
	if err := c.allowed(req.kind); err != nil {
		return response{}, err
	}
	if err := c.gate.acquire(ctx, req.kind == Live); err != nil {
		return response{}, fmt.Errorf("%w: %w", ErrQueued, err)
	}
	defer c.gate.release()
	if err := c.allowed(req.kind); err != nil {
		return response{}, err
	}
	resp, err := c.roundTrip(ctx, u, req.etag)
	if err != nil {
		return response{}, err
	}
	if resp.StatusCode == http.StatusMovedPermanently {
		target, merr := c.redirect(resp, u, req.repoID)
		drain(resp.Body)
		_ = resp.Body.Close() // read-only
		if merr != nil {
			return response{}, merr
		}
		// The first response may have changed the limits too.
		if aerr := c.allowed(req.kind); aerr != nil {
			return response{}, aerr
		}
		if resp, err = c.roundTrip(ctx, target, req.etag); err != nil {
			return response{}, err
		}
	}
	defer func() {
		drain(resp.Body)
		_ = resp.Body.Close() // read-only
	}()
	return c.read(resp, u, req, decode)
}

// drain reads what is left of a short body, so the connection can be reused.
func drain(body io.Reader) {
	_, _ = io.Copy(io.Discard, io.LimitReader(body, drainBody)) // best effort: only for reuse
}

// roundTrip sends one GET with the API's headers and records the response's rate limit.
func (c *Client) roundTrip(ctx context.Context, u *url.URL, etag string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), http.NoBody)
	if err != nil {
		return nil, ErrURL
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("Accept-Encoding", "gzip")
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, &fetchError{kind: ErrConnect, cause: err}
	}
	c.record(resp.Header)
	return resp, nil
}

// read turns a response other than a followed 301 into the request's outcome.
func (c *Client) read(resp *http.Response, u *url.URL, req request, decode func(io.Reader) error) (response, error) {
	etag := validator(resp.Header.Get("ETag"))
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotModified:
		if req.etag == "" {
			// Nothing to match: a 304 to an unconditional request can't be trusted.
			return response{}, &StatusError{Code: resp.StatusCode}
		}
		if etag == "" {
			etag = req.etag
		}
		return response{notModified: true, etag: etag}, nil
	case http.StatusMovedPermanently:
		// A second 301, after the one followed: at most one is followed (§4).
		return response{}, &MovedError{RepoID: c.locationID(resp)}
	case http.StatusUnauthorized:
		return response{}, ErrTokenRejected
	case http.StatusForbidden, http.StatusTooManyRequests:
		if until, ok := c.limited(resp.Header); ok {
			return response{}, &RateLimitError{Until: until}
		}
		return response{}, &StatusError{Code: resp.StatusCode}
	default:
		return response{}, &StatusError{Code: resp.StatusCode}
	}
	next, err := c.next(resp.Header, u, req.repoID)
	if err != nil {
		return response{}, err
	}
	if err := readBody(resp, decode); err != nil {
		return response{}, err
	}
	return response{etag: etag, next: next}, nil
}

// readBody decodes resp's body with decode, decompressed and capped at maxBody.
func readBody(resp *http.Response, decode func(io.Reader) error) error {
	r, err := httpbody.Open(resp.Header, resp.Body, maxBody)
	if errors.Is(err, httpbody.ErrEncoding) {
		return ErrEncoding
	} else if err != nil {
		return classifyBody(err)
	}
	defer func() { _ = r.Close() }() // read-only; Close only reports a read error already seen
	err = decode(r)
	if err == nil {
		// Read to the end (r stops past the cap): a gzip stream's checksum is checked only there.
		_, err = io.Copy(io.Discard, r)
	}
	// Over the cap first: the decoder then fails on a body cut at maxBody+1 bytes.
	if r.TooLarge() {
		return ErrTooLarge
	}
	if err != nil {
		return classifyBody(err)
	}
	return nil
}

// classifyBody turns a body read or decode error into one with a fixed text.
func classifyBody(err error) error {
	kind := ErrConnect
	var syntax *json.SyntaxError
	var typ *json.UnmarshalTypeError
	var corrupt flate.CorruptInputError
	switch {
	case errors.Is(err, ErrDecode), errors.Is(err, io.EOF), errors.As(err, &syntax), errors.As(err, &typ):
		kind = ErrDecode
	case errors.Is(err, io.ErrUnexpectedEOF):
		kind = ErrTruncated
	case errors.Is(err, gzip.ErrHeader), errors.Is(err, gzip.ErrChecksum), errors.As(err, &corrupt):
		kind = ErrEncoding
	}
	return &fetchError{kind: kind, cause: err}
}

// decodeOne decodes one JSON value into v, with nothing but whitespace after it.
func decodeOne(r io.Reader, v any) error {
	d := json.NewDecoder(r)
	if err := d.Decode(v); err != nil {
		return fmt.Errorf("decode: %w", err)
	}
	return atEnd(d)
}

// atEnd checks that d has nothing but whitespace left.
func atEnd(d *json.Decoder) error {
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		if err != nil {
			return fmt.Errorf("decode: %w", err)
		}
		return fmt.Errorf("%w: data after the value", ErrDecode)
	}
	return nil
}

// decodeItems decodes a JSON array of items one at a time, so the raw body is never held whole.
func decodeItems(r io.Reader) ([]Item, error) {
	d := json.NewDecoder(r)
	tok, err := d.Token()
	if err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	if tok != json.Delim('[') {
		return nil, fmt.Errorf("%w: not an array", ErrDecode)
	}
	var items []Item
	for d.More() {
		var w wireItem
		if err := d.Decode(&w); err != nil {
			return nil, fmt.Errorf("decode item: %w", err)
		}
		items = append(items, w.item())
	}
	if _, err := d.Token(); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	if err := atEnd(d); err != nil {
		return nil, err
	}
	return items, nil
}

// onHost reports whether u is on the API host (port included) over https, without user info.
func (c *Client) onHost(u *url.URL) bool {
	return u.Scheme == c.base.Scheme && u.Host == c.base.Host && u.User == nil
}

// plain reports whether u is on the API host with a path in its one canonical encoding and no
// fragment: an escaped slash or letter (`o%2Fn`, `%69ssues`) would make the path checks compare
// a path GitHub reads differently.
func (c *Client) plain(u *url.URL) bool {
	return c.onHost(u) && u.RawPath == "" && u.Fragment == "" && u.RawFragment == ""
}

// idPath is req's path with /repos/{owner}/{name} replaced by /repositories/{repoID}; false
// when req isn't under /repos/{owner}/{name} or no ID is stored.
func idPath(req *url.URL, repoID int64) (string, bool) {
	rest, ok := reposRest(req.Path)
	if !ok || repoID <= 0 {
		return "", false
	}
	return "/repositories/" + strconv.FormatInt(repoID, 10) + rest, true
}

// redirect returns the target of a 301 when it may be followed (§4): the request's own path and
// query with /repos/{owner}/{name} replaced by the API's /repositories/{repoID}, repoID the
// stored ID. Anything else is a *MovedError.
func (c *Client) redirect(resp *http.Response, req *url.URL, repoID int64) (*url.URL, error) {
	loc, err := resp.Location()
	if err != nil {
		return nil, &MovedError{}
	}
	want, ok := idPath(req, repoID)
	if !ok || !c.plain(loc) || loc.Path != want || loc.RawQuery != req.RawQuery {
		return nil, &MovedError{RepoID: c.repositoryID(loc)}
	}
	return loc, nil
}

// locationID is the repository ID a 301's Location names, zero when it names none.
func (c *Client) locationID(resp *http.Response) int64 {
	loc, err := resp.Location()
	if err != nil {
		return 0
	}
	return c.repositoryID(loc)
}

// repositoryID is the {id} of a plain API URL /repositories/{id} or /repositories/{id}/…; zero
// for any other URL.
func (c *Client) repositoryID(u *url.URL) int64 {
	if !c.plain(u) {
		return 0
	}
	rest, ok := strings.CutPrefix(u.Path, "/repositories/")
	if !ok {
		return 0
	}
	digits, _, _ := strings.Cut(rest, "/")
	if digits == "" || strings.Trim(digits, "0123456789") != "" || digits[0] == '0' {
		return 0
	}
	id, err := strconv.ParseInt(digits, 10, 64)
	if err != nil {
		return 0
	}
	return id
}

// next returns h's rel="next" URL when the paging check passes (§4): on the API host, at most
// maxNext bytes, no fragment, its path in its canonical encoding and either the request's own or
// /repositories/{repoID} followed by the rest of the request's path after /repos/{owner}/{name}.
// "" when there is none; ErrNext when refused.
func (c *Client) next(h http.Header, req *url.URL, repoID int64) (string, error) {
	raw := linkNext(h)
	if raw == "" {
		return "", nil
	}
	if len(raw) > maxNext {
		return "", ErrNext
	}
	n, err := url.Parse(raw)
	if err != nil || !c.plain(n) {
		return "", ErrNext
	}
	if n.Path == req.Path {
		return raw, nil
	}
	if want, ok := idPath(req, repoID); ok && n.Path == want {
		return raw, nil
	}
	return "", ErrNext
}

// reposRest is what follows /repos/{owner}/{name} in path ("" or starting with a slash); false
// when path isn't under /repos/{owner}/{name}.
func reposRest(path string) (string, bool) {
	rest, ok := strings.CutPrefix(path, "/repos/")
	if !ok {
		return "", false
	}
	owner, rest, ok := strings.Cut(rest, "/")
	if !ok || owner == "" {
		return "", false
	}
	name, rest, found := strings.Cut(rest, "/")
	if name == "" {
		return "", false
	}
	if found {
		rest = "/" + rest
	}
	return rest, true
}

// linkNext is the target of the first link with rel "next" in h's Link lines; "" when none.
func linkNext(h http.Header) string {
	for _, line := range h.Values("Link") {
		rest := line
		for {
			start := strings.IndexByte(rest, '<')
			if start < 0 {
				break
			}
			end := strings.IndexByte(rest[start:], '>')
			if end < 0 {
				break
			}
			target := rest[start+1 : start+end]
			rest = rest[start+end+1:]
			params := rest
			if i := strings.IndexByte(rest, '<'); i >= 0 {
				params = rest[:i]
			}
			if relNext(params) {
				return target
			}
		}
	}
	return ""
}

// relNext reports whether a link's parameters (`; rel="next", `) carry rel next.
func relNext(params string) bool {
	for p := range strings.SplitSeq(params, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(strings.TrimRight(strings.TrimSpace(p), ",")), "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(k), "rel") {
			continue
		}
		for rel := range strings.FieldsSeq(strings.Trim(strings.TrimSpace(v), `"`)) {
			if strings.EqualFold(rel, "next") {
				return true
			}
		}
	}
	return false
}

// validator is an ETag as stored and sent back: "" when longer than maxValidator or not all
// printable ASCII.
func validator(s string) string {
	if len(s) > maxValidator || strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r > 0x7e }) {
		return ""
	}
	return s
}

// record keeps h's rate limit for its resource ("core" when it names none). A response without
// a whole set of headers changes nothing.
func (c *Client) record(h http.Header) {
	limit, err1 := strconv.Atoi(h.Get("X-RateLimit-Limit"))
	remaining, err2 := strconv.Atoi(h.Get("X-RateLimit-Remaining"))
	reset, err3 := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64)
	if err1 != nil || err2 != nil || err3 != nil {
		return
	}
	resource := h.Get("X-RateLimit-Resource")
	if resource == "" {
		resource = coreResource
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rates[resource] = Rate{Limit: limit, Remaining: remaining, Reset: time.Unix(reset, 0)}
}

// limited reads a 403 or 429: GitHub's rate limit when it carries retry-after, or no requests
// remaining with a reset (at least minLimitWait away); until is when to try again, capped at
// maxWait, and every request waits for it. false is any other 403 or 429: a plain failure (§4).
func (c *Client) limited(h http.Header) (time.Time, bool) {
	now := c.now()
	var until time.Time
	if wait := retryAfter(h.Get("Retry-After"), now); wait > 0 {
		until = now.Add(min(wait, maxWait))
	} else if h.Get("X-RateLimit-Remaining") == "0" {
		reset, err := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64)
		if err != nil {
			return time.Time{}, false
		}
		until = clamp(time.Unix(reset, 0), now.Add(minLimitWait), now.Add(maxWait))
	} else {
		return time.Time{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// A shorter wait never cuts a longer one short.
	if until.After(c.blocked) {
		c.blocked = until
	}
	return c.blocked, true
}

// allowed refuses a request, before it is sent, while a wait GitHub asked for runs or the core
// limit's remaining requests are below kind's reserve until its reset (§4). The probe has no
// reserve.
func (c *Client) allowed(kind Kind) error {
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if now.Before(c.blocked) {
		return &RateLimitError{Until: c.blocked}
	}
	if kind == probe {
		return nil
	}
	reserve := syncReserve
	if kind == Live {
		reserve = liveReserve
	}
	if r, ok := c.rates[coreResource]; ok && r.Remaining < reserve && now.Before(r.Reset) {
		return &RateLimitError{Until: clamp(r.Reset, now, now.Add(maxWait))}
	}
	return nil
}

// clamp is t within [lo, hi].
func clamp(t, lo, hi time.Time) time.Time {
	switch {
	case t.Before(lo):
		return lo
	case t.After(hi):
		return hi
	}
	return t
}

// retryAfter reads a Retry-After value, seconds or an HTTP date, as a wait from now; a missing,
// invalid or past value is zero, seconds too large to parse mean maxWait.
func retryAfter(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if strings.Trim(v, "0123456789") == "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n > int64(maxWait/time.Second) {
			return maxWait
		}
		return time.Duration(n) * time.Second
	}
	t, err := http.ParseTime(v)
	if err != nil {
		return 0
	}
	return max(t.Sub(now), 0)
}

// gate lets one request through at a time (GitHub's guidance against concurrent requests per
// token, §4). A waiting live lookup goes before waiting sync requests, so it waits behind the
// one request in flight; after liveBurst live lookups in a row with a sync request waiting, that
// sync request goes next, so live lookups can't starve the sync job.
type gate struct {
	mu   sync.Mutex
	busy bool
	live []chan struct{}
	sync []chan struct{}
	// liveRun counts live lookups let through since the last sync request.
	liveRun int
	// queued, when set, is called after a request joins the queue; tests use it to order
	// requests without sleeping.
	queued func()
}

// acquire waits for the gate; live puts the caller ahead of sync waiters. On a nil error the
// caller must release.
func (g *gate) acquire(ctx context.Context, live bool) error {
	g.mu.Lock()
	if !g.busy {
		g.busy = true
		g.granted(live)
		g.mu.Unlock()
		return nil
	}
	ch := make(chan struct{})
	if live {
		g.live = append(g.live, ch)
	} else {
		g.sync = append(g.sync, ch)
	}
	queued := g.queued
	g.mu.Unlock()
	if queued != nil {
		queued()
	}
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		g.mu.Lock()
		removed := remove(&g.live, ch) || remove(&g.sync, ch)
		g.mu.Unlock()
		if !removed {
			// Granted as the context ended: pass it on.
			g.release()
		}
		return fmt.Errorf("gate: %w", ctx.Err())
	}
}

// release hands the gate to the first live waiter, else the first sync waiter, else frees it;
// a sync waiter goes first once liveBurst live lookups went in a row.
func (g *gate) release() {
	g.mu.Lock()
	defer g.mu.Unlock()
	live := len(g.live) > 0 && (len(g.sync) == 0 || g.liveRun < liveBurst)
	q := &g.sync
	if live {
		q = &g.live
	}
	if len(*q) == 0 {
		g.busy = false
		return
	}
	ch := (*q)[0]
	*q = (*q)[1:]
	g.granted(live)
	close(ch)
}

// granted counts a grant for the fairness bound; g.mu is held.
func (g *gate) granted(live bool) {
	if live {
		g.liveRun++
	} else {
		g.liveRun = 0
	}
}

// remove drops ch from q and reports whether it was there.
func remove(q *[]chan struct{}, ch chan struct{}) bool {
	for i, c := range *q {
		if c == ch {
			*q = append((*q)[:i], (*q)[i+1:]...)
			return true
		}
	}
	return false
}
