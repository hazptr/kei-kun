// Package githubapi is the client for GitHub's API with the deployment's GITHUB_TOKEN, shared by the
// features that read GitHub (ADR 0039). It knows no feature, no settings and no database. Sections
// without an ADR's number are ADR 0011's.
package githubapi

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hazptr/kei-kun/internal/githubapi/ghhttp"
	"github.com/hazptr/kei-kun/internal/httpbody"
)

const (
	// maxBody caps a decompressed body (§4).
	maxBody = 16 << 20
	// syncTimeout covers a sync request: the wait for the request in flight, the headers and the
	// whole body.
	syncTimeout = 30 * time.Second
	// LiveTimeout is syncTimeout for a live lookup (§5): a member is waiting on the reply.
	LiveTimeout = 5 * time.Second
	// answerTimeout is syncTimeout for an Answer: a query of a long history takes up to 5 s.
	answerTimeout = 10 * time.Second
	// syncReserve, liveReserve and answerReserve are what remains of the limit below which each kind
	// stops until it resets (§4, ADR 0039 §3).
	syncReserve   = 500
	liveReserve   = 100
	answerReserve = 1000
	// CoreResource is the rate-limit resource of every REST endpoint the client calls,
	// graphResource the queries' (closer.go, history.go).
	CoreResource  = "core"
	graphResource = "graphql"
	// everything stands for both where a wait is set (hold).
	everything = ""
	// maxNext refuses longer rel="next" links: they are stored as the backfill cursor.
	maxNext = 2 << 10
	// liveBurst is how many requests someone waits on may in a row go ahead of a waiting sync request.
	liveBurst = 5
)

// Kind is what a request is for, which sets its time limit, its rate-limit reserve and its
// place in the queue of its rate limit (ADR 0039 §3).
type Kind int

const (
	// Sync is a request of the sync job: 30 s, stops below 500 remaining and while GitHub asked
	// to wait.
	Sync Kind = iota
	// Live is a live lookup: 5 s including the wait for the request in flight, ahead of waiting
	// Sync requests; stops below 100 remaining and gives up at once while GitHub asked to wait.
	Live
	// Answer is for a member waiting on a deferred answer: 10 s including the wait, ahead of waiting
	// Sync requests; stops below 1000 remaining, so what members press never uses up what the jobs
	// need, and gives up at once while GitHub asked to wait.
	Answer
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
// unconditional request, a 302 or 307 (never followed), a 403 that names no rate limit, 5xx.
type StatusError struct {
	Code int
}

func (e *StatusError) Error() string { return "HTTP " + strconv.Itoa(e.Code) }

// MovedError is a 301 that isn't followed (§4): all but a repository's own to its stored ID, once.
type MovedError struct{}

func (e *MovedError) Error() string { return "moved" }

// RateLimitError is a request refused for a rate limit: by GitHub (a 403, a 429 or an error in a query's
// 200), or before sending, while a wait runs or the remaining requests are below the kind's reserve. Until
// is when to try again, at most an hour away. Code is the status of a refusal by GitHub that named no time,
// else 0: it may be about what was asked for, so it counts as that failing, too.
type RateLimitError struct {
	Until time.Time
	Code  int
}

func (e *RateLimitError) Error() string {
	if e.Code >= http.StatusBadRequest {
		return (&StatusError{Code: e.Code}).Error()
	}
	return "rate limited"
}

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
	URL         string // the caller's to fill in; not GitHub's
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
	Labels []struct {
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
		IsPR: w.PullRequest != nil, Draft: w.Draft, Author: w.User.Login,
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

// Client is GitHub's API with one token: one request at a time for each of its two rate limits, the
// limits tracked from every response, the token's state, conditional requests, the stored-ID redirect
// and the paging check (§4). Features share one, so none asks on while GitHub told another to wait.
type Client struct {
	client    ghhttp.Doer
	base      *url.URL
	token     string
	userAgent string
	now       func() time.Time
	log       *slog.Logger
	// gate is the queue of REST requests, queryGate the one of GraphQL queries: a slow query holds up
	// no REST request.
	gate, queryGate gate
	// syncTimeout, liveTimeout and answerTimeout are the constants of these names; tests shorten them.
	syncTimeout, liveTimeout, answerTimeout time.Duration

	mu      sync.Mutex
	rates   map[string]Rate
	blocked time.Time // until when GitHub asked to wait
	// queueBlocked is until when the requests on one resource alone wait: queries whose own limit is used
	// up, or a refusal that named no time.
	queueBlocked map[string]time.Time
	// guessed is each resource's last wait after a refusal that named no time; none once a request on it
	// went through.
	guessed map[string]time.Duration
	// rejected is the token_rejected state (§3): set by any 401, cleared by the probe's first 200, due
	// at probeAt.
	rejected bool
	probeAt  time.Time
}

// NewClient returns a Client sending token as kei-kun/version; now reads resets and
// retry-after; log gets the changes of the token's state.
func NewClient(token, version string, now func() time.Time, log *slog.Logger) *Client {
	return NewClientAt(ghhttp.NewClient(nil), &url.URL{Scheme: "https", Host: ghhttp.Host}, token, version, now, log)
}

// NewClientAt is NewClient with its HTTP client and base URL: tests pass an httptest server's.
func NewClientAt(client ghhttp.Doer, base *url.URL, token, version string, now func() time.Time, log *slog.Logger) *Client {
	return &Client{
		client: client, base: base, token: token, userAgent: "kei-kun/" + version, now: now, log: log,
		rates: map[string]Rate{}, queueBlocked: map[string]time.Time{}, guessed: map[string]time.Duration{}, syncTimeout: syncTimeout, liveTimeout: LiveTimeout, answerTimeout: answerTimeout,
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
	if !ghhttp.ValidRepo(repo) {
		return Repo{}, ErrURL
	}
	req := request{kind: Sync, url: c.url("/repos/"+repo, nil)}
	if repoID > 0 {
		req.moved = c.url(idPath(repoID), nil)
	}
	var w wireRepo
	_, err := c.do(ctx, req, func(r io.Reader) error {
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

// IssuesURL is the URL of the issues list of the repository with GitHub ID repoID, with q as its
// query: the first page of a backfill, an incremental poll or an open resync. By ID, so a name
// taken over by another repository between checks can't feed it another repository's items (§4).
func (c *Client) IssuesURL(repoID int64, q url.Values) string {
	return c.url(idPath(repoID)+"/issues", q)
}

// idPath is the API's path of the repository with GitHub ID repoID.
func idPath(repoID int64) string { return "/repositories/" + strconv.FormatInt(repoID, 10) }

// url is the API's URL of path, which needs no escaping, with q as its query.
func (c *Client) url(path string, q url.Values) string {
	u := *c.base
	u.Path, u.RawQuery = path, q.Encode()
	return u.String()
}

// Issues requests one page of an issues list: rawURL is IssuesURL's or a stored Next. etag,
// when set, makes it conditional.
func (c *Client) Issues(ctx context.Context, rawURL, etag string) (Page, error) {
	var items []Item
	resp, err := c.do(ctx, request{kind: Sync, url: rawURL, etag: etag}, func(r io.Reader) error {
		var err error
		items, err = decodeItems(r)
		return err
	})
	if err != nil {
		return Page{}, err
	}
	return Page{NotModified: resp.notModified, Items: items, ETag: resp.etag, Next: resp.next}, nil
}

// Issue requests one item of the repository with GitHub ID repoID: a live lookup (Live) or an open
// resync's confirmation (Sync). A transferred item's 301 is never followed: its target is another
// repository's item.
func (c *Client) Issue(ctx context.Context, kind Kind, repoID int64, number int) (Item, error) {
	var w wireItem
	u := c.url(idPath(repoID)+"/issues/"+strconv.Itoa(number), nil)
	if _, err := c.do(ctx, request{kind: kind, url: u}, func(r io.Reader) error {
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

// rateLimit requests GET /rate_limit, the token probe (§3): free, so it ignores the reserves,
// but it waits out a wait GitHub asked for like any request. nil is a 200; ErrTokenRejected a
// 401.
func (c *Client) rateLimit(ctx context.Context) error {
	_, err := c.do(ctx, request{kind: probe, url: c.url("/rate_limit", nil)}, func(io.Reader) error { return nil })
	return err
}

// request is one API request.
type request struct {
	kind Kind
	url  string
	etag string
	// moved is the one URL a 301 is followed to; "" none.
	moved string
	// query, when set, is a GraphQL query's body: the request is a POST of it.
	query []byte
}

// resource is the rate-limit resource req counts against.
func (r *request) resource() string {
	if r.query != nil {
		return graphResource
	}
	return CoreResource
}

// response is what a request returns besides its decoded body.
type response struct {
	notModified bool
	etag        string
	next        string
}

// timeout is kind's time limit.
func (c *Client) timeout(kind Kind) time.Duration {
	switch kind {
	case Live:
		return c.liveTimeout
	case Answer:
		return c.answerTimeout
	case Sync, probe:
	}
	return c.syncTimeout
}

// queue is the gate req waits at: its rate limit's.
func (c *Client) queue(req *request) *gate {
	if req.query != nil {
		return &c.queryGate
	}
	return &c.gate
}

// do sends req under its kind's time limit and decodes a 200's body with decode. When ctx
// itself ends first, the error wraps ctx's: the caller's budget ran out, not GitHub.
func (c *Client) do(ctx context.Context, req request, decode func(io.Reader) error) (response, error) {
	rctx, cancel := context.WithTimeoutCause(ctx, c.timeout(req.kind), ErrTimeout)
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
	if err := c.allowed(req.kind, req.resource()); err != nil {
		return response{}, err
	}
	g := c.queue(&req)
	if err := g.acquire(ctx, req.kind == Live || req.kind == Answer); err != nil {
		return response{}, fmt.Errorf("%w: %w", ErrQueued, err)
	}
	defer g.release()
	if err := c.allowed(req.kind, req.resource()); err != nil {
		return response{}, err
	}
	resp, err := c.roundTrip(ctx, u, &req)
	if err != nil {
		return response{}, err
	}
	if resp.StatusCode == http.StatusMovedPermanently {
		target, lerr := resp.Location()
		ghhttp.Drain(resp.Body)
		_ = resp.Body.Close() // read-only
		if lerr != nil || target.String() != req.moved {
			return response{}, &MovedError{}
		}
		// The first response may have changed the limits too.
		if aerr := c.allowed(req.kind, req.resource()); aerr != nil {
			return response{}, aerr
		}
		if resp, err = c.roundTrip(ctx, target, &req); err != nil {
			return response{}, err
		}
	}
	defer func() {
		ghhttp.Drain(resp.Body)
		_ = resp.Body.Close() // read-only
	}()
	out, err := c.read(resp, u, req, decode)
	c.note(ctx, req.resource(), resp.StatusCode, err) // before the next in the queue has its turn
	return out, err
}

// note keeps what an answer, with status and read as err, says of more than its own request: a rejected
// token, a limit that names no time, logged once for each wait, or that resource's requests go through.
func (c *Client) note(ctx context.Context, resource string, status int, err error) {
	var rl *RateLimitError
	switch {
	case errors.Is(err, ErrTokenRejected):
		c.reject(ctx)
	case errors.As(err, &rl):
		if rl.Code != 0 {
			c.log.WarnContext(ctx, "github rate limit without a time", slog.String("resource", resource),
				slog.Int("status", rl.Code), slog.Time("until", rl.Until))
		}
	case status < http.StatusBadRequest:
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.guessed, resource)
	}
}

// roundTrip sends r to u, a GET or its query's POST, with the API's headers and records the
// response's rate limit.
func (c *Client) roundTrip(ctx context.Context, u *url.URL, r *request) (*http.Response, error) {
	method, body := http.MethodGet, io.Reader(http.NoBody)
	if r.query != nil {
		method, body = http.MethodPost, bytes.NewReader(r.query)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, ErrURL
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	ghhttp.SetHeaders(req.Header, c.userAgent)
	if r.query != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if r.etag != "" {
		req.Header.Set("If-None-Match", r.etag)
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
	etag := ghhttp.ETag(resp.Header)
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
		return response{}, &MovedError{}
	case http.StatusUnauthorized:
		return response{}, ErrTokenRejected
	case http.StatusForbidden, http.StatusTooManyRequests:
		if until, ok := c.limited(resp.Header, req.resource()); ok {
			return response{}, &RateLimitError{Until: until}
		}
		if resp.StatusCode == http.StatusTooManyRequests || saysLimited(resp) {
			return response{}, c.guess(req.resource(), resp.StatusCode)
		}
		return response{}, &StatusError{Code: resp.StatusCode}
	default:
		return response{}, &StatusError{Code: resp.StatusCode}
	}
	next, err := c.next(resp.Header, u)
	if err != nil {
		return response{}, err
	}
	if err := readBody(resp, decode); errors.Is(err, errQueryLimited) {
		return response{}, c.queryLimited(resp.Header)
	} else if err != nil {
		return response{}, err
	}
	return response{etag: etag, next: next}, nil
}

// saysLimited reports whether a 403 without a limit in its headers names one in its message: a secondary
// limit. Any other is a refusal of what was asked for, and its caller's failure.
func saysLimited(resp *http.Response) bool {
	var w struct {
		Message string `json:"message"`
	}
	err := readBody(resp, func(r io.Reader) error { return decodeOne(r, &w) })
	return err == nil && ghhttp.NamesLimit(w.Message)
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
	case errors.Is(err, errQueryLimited):
		kind = errQueryLimited
	case errors.Is(err, ErrNoRepo):
		kind = ErrNoRepo
	case errors.Is(err, ErrRepoRefused):
		kind = ErrRepoRefused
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

// plain reports whether u is on the API host (port included) over https, without user info or a
// fragment, its path in its one canonical encoding: an escaped slash or letter (`o%2Fn`, `%69ssues`)
// would make the path check compare a path GitHub reads differently.
func (c *Client) plain(u *url.URL) bool {
	return u.Scheme == c.base.Scheme && u.Host == c.base.Host && u.User == nil &&
		u.RawPath == "" && u.Fragment == "" && u.RawFragment == ""
}

// next returns h's rel="next" URL when the paging check passes (§4): on the API host, at most
// maxNext bytes, no fragment, its path the request's own in its canonical encoding. "" when there
// is none; ErrNext when refused.
func (c *Client) next(h http.Header, req *url.URL) (string, error) {
	raw := linkNext(h)
	if raw == "" {
		return "", nil
	}
	if len(raw) > maxNext {
		return "", ErrNext
	}
	n, err := url.Parse(raw)
	if err != nil || !c.plain(n) || n.Path != req.Path {
		return "", ErrNext
	}
	return raw, nil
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
		resource = CoreResource
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rates[resource] = Rate{Limit: limit, Remaining: remaining, Reset: time.Unix(reset, 0)}
}

// limited reads the headers of a request on resource that was refused (ghhttp.Limited): a rate limit,
// which every request then waits for, or only queries when it is theirs that is used up; until is when to
// try again. false is a refusal that names no limit (§4).
func (c *Client) limited(h http.Header, resource string) (time.Time, bool) {
	now := c.now()
	until, ok := ghhttp.Limited(h, now)
	if !ok {
		return time.Time{}, false
	}
	// With retry-after GitHub asks the token to wait, whatever remains.
	used := ghhttp.RetryAfter(h.Get("Retry-After"), now) == 0
	if used && resource == graphResource && h.Get("X-RateLimit-Resource") == graphResource {
		return c.hold(until, graphResource), true
	}
	return c.hold(until, everything), true
}

// hold makes the requests on resource, or everything, wait until then, and returns until when they do: a
// shorter wait never cuts a longer one short.
func (c *Client) hold(until time.Time, resource string) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	if resource == everything {
		c.blocked = later(c.blocked, until)
		return c.blocked
	}
	c.queueBlocked[resource] = later(c.queueBlocked[resource], until)
	return c.queueBlocked[resource]
}

// guess holds the requests on resource after one was refused, with status, for a limit that names no time:
// twice as long for each in a row (ghhttp.NextWait).
func (c *Client) guess(resource string, status int) error {
	c.mu.Lock()
	wait := ghhttp.NextWait(c.guessed[resource])
	c.guessed[resource] = wait
	c.mu.Unlock()
	return &RateLimitError{Until: c.hold(c.now().Add(wait), resource), Code: status}
}

// later is the later of a and b.
func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// Allowed returns the error a REST request of kind would now fail with before it is sent; nil: it
// would be sent.
func (c *Client) Allowed(kind Kind) error { return c.allowed(kind, CoreResource) }

// allowed refuses a request, before it is sent, while the token is rejected, a wait GitHub asked for
// runs or what remains of resource's limit is below kind's reserve until its reset (§4). The probe is
// only held by a wait.
func (c *Client) allowed(kind Kind, resource string) error {
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rejected && kind != probe {
		return ErrTokenRejected
	}
	blocked := later(c.blocked, c.queueBlocked[resource])
	if now.Before(blocked) {
		return &RateLimitError{Until: blocked}
	}
	var reserve int
	switch kind {
	case Sync:
		reserve = syncReserve
	case Live:
		reserve = liveReserve
	case Answer:
		reserve = answerReserve
	case probe:
		return nil
	}
	if r, ok := c.rates[resource]; ok && r.Remaining < reserve && now.Before(r.Reset) {
		return &RateLimitError{Until: clamp(r.Reset, now, now.Add(ghhttp.MaxWait))}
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

// gate lets one request through at a time: GitHub advises against concurrent requests, so there is one
// gate per rate limit and no more (ADR 0039 §3). A waiting live lookup, or an Answer, goes before
// waiting sync requests, so it waits behind the one request in flight; after liveBurst of them in a row
// with a sync request waiting, that sync request goes next, so they can't starve the jobs.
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
