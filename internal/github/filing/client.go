package filing

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hazptr/kei-kun/internal/github/ghhttp"
	"github.com/hazptr/kei-kun/internal/httpbody"
	"github.com/hazptr/kei-kun/internal/secrets"
)

const (
	// requestTimeout covers one request once it is its turn: GitHub ends its own after 10 s.
	requestTimeout = 20 * time.Second
	// maxBody caps a decompressed response.
	maxBody = 4 << 20
	// maxETag drops longer validators: they are stored and sent back.
	maxETag = 1 << 10
	// drainBody is how much of a body that isn't read is drained, so the connection is reused.
	drainBody = 4 << 10
	// limitWait is the wait after a rate limit that names none; each next one in a row is twice as
	// long, up to maxLimitWait.
	limitWait    = time.Minute
	maxLimitWait = time.Hour
	// expiryHeader carries the token's end; absent on a token without one.
	expiryHeader = "Github-Authentication-Token-Expiration"
)

// The errors a request returns besides *statusError, *limitError and the caller's own context
// error. Their texts are fixed: they reach logs and health, and none holds the credential.
var (
	errConnect  = errors.New("connection failed")
	errTimeout  = errors.New("request timed out")
	errResponse = errors.New("bad response")
	// errRejected is a 401: GitHub refused the token, revoked or expired.
	errRejected = errors.New("token rejected")
)

// statusError is a status the caller didn't ask for.
type statusError struct{ code int }

func (e *statusError) Error() string { return "HTTP " + strconv.Itoa(e.code) }

// limitError is a request GitHub's rate limit refused, or that wasn't sent while a wait it asked
// for runs. until is when to try again.
type limitError struct{ until time.Time }

func (e *limitError) Error() string { return "rate limited" }

// isStatus reports whether err is a *statusError of one of codes.
func isStatus(err error, codes ...int) bool {
	se, ok := errors.AsType[*statusError](err)
	if !ok {
		return false
	}
	return slices.Contains(codes, se.code)
}

// httpDoer is the HTTP client requests go through: ghhttp.NewClient's in production.
type httpDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// Client is GitHub's REST API with the connected account's token (ADR 0026 §1): its own transport,
// one request at a time, its own limits, nothing shared with GITHUB_TOKEN's client. It keeps no
// credential: each call is given the one it sends, and nothing else reads its text.
type Client struct {
	http  httpDoer
	base  *url.URL
	agent string
	now   func() time.Time
	turn  chan struct{} // holds one token while a request runs

	mu      sync.Mutex
	blocked time.Time     // until when GitHub asked to wait
	guess   time.Duration // the last wait it named none for; 0 once a request went through
	ahead   time.Duration // how far GitHub's clock is ahead, by its last answer
}

// NewClient returns the client, sent as kei-kun/version.
func NewClient(version string, now func() time.Time) *Client {
	return newClient(ghhttp.NewClient(nil), &url.URL{Scheme: "https", Host: ghhttp.Host}, version, now)
}

// newClient is NewClient with its transport and base URL: tests pass a fake server's.
func newClient(h httpDoer, base *url.URL, version string, now func() time.Time) *Client {
	return &Client{http: h, base: base, agent: "kei-kun/" + version, now: now, turn: make(chan struct{}, 1)}
}

// request is one API request. A status in accept is a result, not an error.
type request struct {
	method string
	path   string // canonical: only segments ghhttp.ValidRepo, a number or a hash
	query  url.Values
	token  secrets.Value
	body   any
	etag   string
	accept []int
	// timeout and limit replace requestTimeout and maxBody when set.
	timeout time.Duration
	limit   int64
}

// response is a request's result; the body of a 200, or of an accepted 201, is decoded into do's out.
type response struct {
	status int
	header http.Header
}

// do sends req and decodes the JSON body of a 200 or an accepted 201 into out (nil: not read).
func (c *Client) do(ctx context.Context, req request, out any) (response, error) {
	if err := c.allowed(); err != nil {
		return response{}, err
	}
	select {
	case c.turn <- struct{}{}:
	case <-ctx.Done():
		return response{}, fmt.Errorf("github request: %w", ctx.Err())
	}
	defer func() { <-c.turn }()
	if err := c.allowed(); err != nil { // the request before may have hit the limit
		return response{}, err
	}
	rctx, cancel := context.WithTimeout(ctx, cmp.Or(req.timeout, requestTimeout))
	defer cancel()
	res, err := c.send(rctx, req, out)
	switch {
	case ctx.Err() != nil:
		return response{}, fmt.Errorf("github request: %w", ctx.Err())
	case rctx.Err() != nil:
		return response{}, errTimeout
	}
	return res, err
}

// allowed refuses a request while a wait GitHub asked for runs.
func (c *Client) allowed() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.now().Before(c.blocked) {
		return &limitError{until: c.blocked}
	}
	return nil
}

func (c *Client) send(ctx context.Context, req request, out any) (response, error) {
	u := *c.base
	u.Path, u.RawQuery = req.path, req.query.Encode()
	var body io.Reader = http.NoBody
	if req.body != nil {
		b, err := json.Marshal(req.body)
		if err != nil {
			return response{}, fmt.Errorf("encode request: %w", err)
		}
		body = bytes.NewReader(b)
	}
	hr, err := http.NewRequestWithContext(ctx, req.method, u.String(), body)
	if err != nil {
		return response{}, errConnect
	}
	ghhttp.SetHeaders(hr.Header, c.agent)
	if !req.token.Empty() {
		hr.Header.Set("Authorization", "Bearer "+req.token.Reveal())
	}
	if req.body != nil {
		hr.Header.Set("Content-Type", "application/json")
	}
	if req.etag != "" {
		hr.Header.Set("If-None-Match", req.etag)
	}
	resp, err := c.http.Do(hr)
	if err != nil {
		return response{}, errConnect // the cause may quote what was sent
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, drainBody)) // best effort: only for reuse
		_ = resp.Body.Close()                                            // read-only
	}()
	return c.read(resp, req, out)
}

// read turns a response into the request's outcome.
func (c *Client) read(resp *http.Response, req request, out any) (response, error) {
	res := response{status: resp.StatusCode, header: resp.Header}
	c.answered(resp)
	switch resp.StatusCode {
	case http.StatusOK:
		if out == nil {
			return res, nil
		}
		return res, decode(resp, out, cmp.Or(req.limit, maxBody))
	case http.StatusForbidden, http.StatusTooManyRequests:
		if until, ok := ghhttp.Limited(resp.Header, c.now()); ok {
			return response{}, c.block(until)
		}
		if saysLimited(resp) {
			return response{}, c.block(time.Time{})
		}
	}
	if slices.Contains(req.accept, resp.StatusCode) {
		if resp.StatusCode == http.StatusCreated && out != nil {
			return res, decode(resp, out, maxBody)
		}
		return res, nil
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return response{}, errRejected
	}
	return response{}, &statusError{code: resp.StatusCode}
}

// answered notes GitHub's clock, and that a request it took ends the guessed waits in a row.
func (c *Client) answered(resp *http.Response) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if t, err := http.ParseTime(resp.Header.Get("Date")); err == nil {
		c.ahead = t.Sub(c.now())
	}
	if resp.StatusCode < http.StatusBadRequest {
		c.guess = 0
	}
}

// clock is now by GitHub's clock.
func (c *Client) clock() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now().Add(c.ahead)
}

// block refuses requests until then; the zero time: GitHub named no time.
func (c *Client) block(until time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if until.IsZero() {
		c.guess = min(max(limitWait, 2*c.guess), maxLimitWait)
		until = c.now().Add(c.guess)
	}
	if until.After(c.blocked) { // a shorter wait never cuts a longer one short
		c.blocked = until
	}
	return &limitError{until: c.blocked}
}

// saysLimited reports whether a 403 or 429 without a limit's headers is one all the same: GitHub's
// secondary limits may name the wait only in the message. Read as a refusal it would mark a
// repository as one the token can't use.
func saysLimited(resp *http.Response) bool {
	if resp.StatusCode == http.StatusTooManyRequests {
		return true
	}
	var w struct {
		Message string `json:"message"`
	}
	return decode(resp, &w, maxBody) == nil && strings.Contains(strings.ToLower(w.Message), "rate limit")
}

// decode reads resp's JSON body into out, decompressed and capped.
func decode(resp *http.Response, out any, limit int64) error {
	r, err := httpbody.Open(resp.Header, resp.Body, limit)
	if err != nil {
		return errResponse
	}
	defer func() { _ = r.Close() }() // read-only
	if err := json.NewDecoder(r).Decode(out); err != nil || r.TooLarge() {
		return errResponse
	}
	return nil
}

// user is the account a token belongs to.
type user struct {
	ID     int64
	Login  string
	Type   string
	Avatar string
	// Expires is the token's end; zero when GitHub reports none.
	Expires time.Time
}

// user requests GET /user.
func (c *Client) user(ctx context.Context, token secrets.Value) (user, error) {
	var w struct {
		ID     int64  `json:"id"`
		Login  string `json:"login"`
		Type   string `json:"type"`
		Avatar string `json:"avatar_url"`
	}
	res, err := c.do(ctx, request{method: http.MethodGet, path: "/user", token: token}, &w)
	if err != nil {
		return user{}, err
	}
	if w.ID <= 0 || w.Login == "" {
		return user{}, errResponse
	}
	return user{
		ID: w.ID, Login: w.Login, Type: w.Type, Avatar: w.Avatar, Expires: parseExpiry(res.header.Get(expiryHeader)),
	}, nil
}

// parseExpiry reads the expiry header ("2026-12-31 10:00:00 UTC", or with a numeric offset); zero
// when it is missing or in another form.
func parseExpiry(v string) time.Time {
	for _, layout := range []string{"2006-01-02 15:04:05 UTC", "2006-01-02 15:04:05 -0700", time.RFC3339} {
		if t, err := time.Parse(layout, v); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

// repo is a repository as the account sees it.
type repo struct {
	ID       int64
	FullName string
	Private  bool
	Archived bool
	Issues   bool // issues are enabled
	Role     Role
}

// repo requests GET /repos/{name}.
func (c *Client) repo(ctx context.Context, token secrets.Value, name string) (repo, error) {
	var w struct {
		ID          int64           `json:"id"`
		FullName    string          `json:"full_name"`
		Private     *bool           `json:"private"`
		Archived    bool            `json:"archived"`
		HasIssues   bool            `json:"has_issues"`
		Permissions map[string]bool `json:"permissions"`
	}
	if _, err := c.do(ctx, request{method: http.MethodGet, path: "/repos/" + name, token: token}, &w); err != nil {
		return repo{}, err
	}
	if w.ID <= 0 || !ghhttp.ValidRepo(strings.ToLower(w.FullName)) || w.Private == nil {
		return repo{}, errResponse
	}
	r := repo{
		ID: w.ID, FullName: w.FullName, Private: *w.Private, Archived: w.Archived, Issues: w.HasIssues, Role: RoleNone,
	}
	for _, p := range []struct {
		key  string
		role Role
	}{
		{"admin", RoleAdmin}, {"maintain", RoleMaintain}, {"push", RoleWrite}, {"triage", RoleTriage}, {"pull", RoleRead},
	} {
		if w.Permissions[p.key] {
			r.Role = p.role
			break
		}
	}
	return r, nil
}

// opens asks whether the token may open issues in name with a request that can't create one: it
// has no title (ADR 0026 §2). GitHub answers 422 to who may, 403 or 404 to who may not; any other
// status tells nothing.
func (c *Client) opens(ctx context.Context, token secrets.Value, name string) (Opens, error) {
	res, err := c.do(ctx, request{
		method: http.MethodPost, path: "/repos/" + name + "/issues", token: token, body: struct{}{},
		accept: []int{http.StatusUnprocessableEntity, http.StatusForbidden, http.StatusNotFound},
	}, nil)
	switch {
	case err == nil && res.status == http.StatusUnprocessableEntity:
		return OpensYes, nil
	case err == nil && res.status != http.StatusOK:
		return OpensNo, nil
	case err == nil, isUnexpected(err):
		return OpensUnknown, nil
	}
	return "", err
}

// isUnexpected reports whether err is a *statusError.
func isUnexpected(err error) bool {
	_, ok := errors.AsType[*statusError](err)
	return ok
}

// file is a file of a directory listing.
type file struct {
	Name string `json:"name"`
	Type string `json:"type"`
	SHA  string `json:"sha"`
	Size int    `json:"size"`
}

// templateDir is where a repository keeps its issue forms.
const templateDir = "/contents/.github/ISSUE_TEMPLATE"

// templates lists the issue template directory under root (idPath's, or a repository's path). etag,
// when set, makes it conditional: fresh is false for a 304. A 404 is a *statusError.
func (c *Client) templates(ctx context.Context, token secrets.Value, root, etag string) (files []file, newTag string, fresh bool, err error) {
	res, err := c.do(ctx, request{
		method: http.MethodGet, path: root + templateDir, token: token, etag: etag, accept: []int{http.StatusNotModified},
	}, &files)
	if err != nil {
		return nil, "", false, err
	}
	if res.status == http.StatusNotModified {
		if etag == "" {
			return nil, "", false, errResponse
		}
		return nil, etag, false, nil
	}
	newTag = res.header.Get("ETag")
	if len(newTag) > maxETag || strings.ContainsFunc(newTag, func(r rune) bool { return r < 0x20 || r > 0x7e }) {
		newTag = ""
	}
	return files, newTag, true, nil
}

// blob requests a file's content by its hash.
func (c *Client) blob(ctx context.Context, token secrets.Value, root, sha string) (string, error) {
	if sha == "" || strings.Trim(sha, "0123456789abcdef") != "" {
		return "", errResponse
	}
	var w struct {
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
	}
	if _, err := c.do(ctx, request{method: http.MethodGet, path: root + "/git/blobs/" + sha, token: token}, &w); err != nil {
		return "", err
	}
	if w.Encoding != "base64" {
		return "", errResponse
	}
	b, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(w.Content, "\n", ""))
	if err != nil {
		return "", errResponse
	}
	return string(b), nil
}

// revoke asks GitHub to revoke token; nil once it took the request (202), which doesn't mean
// it is revoked yet. The endpoint takes no credential of its own.
func (c *Client) revoke(ctx context.Context, token secrets.Value) error {
	_, err := c.do(ctx, request{
		method: http.MethodPost, path: "/credentials/revoke",
		body:   map[string][]string{"credentials": {token.Reveal()}},
		accept: []int{http.StatusAccepted},
	}, nil)
	return err
}

// idPath is a repository's path by its ID, so a repository that took the name can't answer for it.
func idPath(id int64) string { return "/repositories/" + strconv.FormatInt(id, 10) }
