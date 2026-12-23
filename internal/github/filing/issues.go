package filing

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hazptr/kei-kun/internal/github/issueform"
	"github.com/hazptr/kei-kun/internal/secrets"
)

const (
	// createTimeout is how long GitHub has to answer the request that creates an issue.
	createTimeout = 30 * time.Second
	// searchPage and searchPages bound looking for an issue: over four days of the most a server may
	// file. searchBody holds a page of issues at their longest.
	searchPage  = 30
	searchPages = 40
	searchBody  = 16 << 20
)

// newIssue is an issue as it is sent.
type newIssue struct {
	Title     string   `json:"title"`
	Body      string   `json:"body"`
	Labels    []string `json:"labels,omitempty"`
	Assignees []string `json:"assignees,omitempty"`
	Type      string   `json:"type,omitempty"`
}

// wireIssue is an issue as GitHub answers it.
type wireIssue struct {
	Number int64  `json:"number"`
	State  string `json:"state"`
	Body   string `json:"body"`
	User   struct {
		ID int64 `json:"id"`
	} `json:"user"`
	Labels []struct {
		Name string `json:"name"`
	} `json:"labels"`
	PullRequest *struct{} `json:"pull_request"`
	CreatedAt   time.Time `json:"created_at"`
}

func validIssue(n int64) bool { return n > 0 && n <= math.MaxInt32 }

// madeIssue is an issue of a filing: its number, and the labels asked for that it doesn't have.
type madeIssue struct {
	number  int
	dropped []string
}

func (w *wireIssue) made(labels []string) madeIssue {
	m := madeIssue{number: int(w.Number), dropped: []string{}}
	for _, l := range labels {
		if !slices.ContainsFunc(w.Labels, func(have struct {
			Name string `json:"name"`
		},
		) bool {
			return strings.EqualFold(have.Name, l)
		}) {
			m.dropped = append(m.dropped, l)
		}
	}
	return m
}

// create asks GitHub for the issue. Only an answer that names it is no error; whether another one left an
// issue behind is for the caller to tell (ADR 0026 §9).
func (c *Client) create(ctx context.Context, token secrets.Value, name string, in *newIssue) (madeIssue, error) {
	var w wireIssue
	_, err := c.do(ctx, request{
		method: http.MethodPost, path: "/repos/" + name + "/issues", token: token, body: in, accept: []int{http.StatusCreated},
		timeout: createTimeout,
	}, &w)
	if err != nil {
		return madeIssue{}, err
	}
	if !validIssue(w.Number) {
		return madeIssue{}, errResponse
	}
	return w.made(in.Labels), nil
}

// sought is an issue to look for: mark is its body's first line, by account, created since from.
type sought struct {
	repoID  int64
	account int64
	login   string // "" when the account isn't the connected one
	mark    issueform.Mark
	labels  []string
	from    time.Time
}

// candidates are the issues that carry w's mark: one, unless someone copied it. An error, among them
// a list that doesn't end, says nothing about the issue.
func (c *Client) candidates(ctx context.Context, token secrets.Value, w *sought) ([]madeIssue, error) {
	q := url.Values{
		"state": {"all"}, "sort": {"created"}, "direction": {"desc"}, "per_page": {strconv.Itoa(searchPage)},
		"since": {w.from.UTC().Format(time.RFC3339)},
	}
	if w.login != "" {
		q.Set("creator", w.login)
	}
	var out []madeIssue
	for page := 1; page <= searchPages; page++ {
		q.Set("page", strconv.Itoa(page))
		var got []wireIssue
		_, err := c.do(ctx, request{method: http.MethodGet, path: idPath(w.repoID) + "/issues", query: q, token: token, limit: searchBody}, &got)
		if err != nil {
			return nil, err
		}
		if got == nil { // null, which no list is
			return nil, errResponse
		}
		for i := range got {
			if got[i].is(w) {
				out = append(out, got[i].made(w.labels))
			}
		}
		if len(got) < searchPage || got[len(got)-1].CreatedAt.Before(w.from) {
			return out, nil
		}
	}
	return nil, fmt.Errorf("list of issues too long: %w", errResponse)
}

// is reports whether w is the issue looked for: by the account, its first line the mark.
func (w *wireIssue) is(want *sought) bool {
	first, _, _ := strings.Cut(w.Body, "\n")
	return validIssue(w.Number) && w.PullRequest == nil && w.User.ID == want.account && strings.TrimSuffix(first, "\r") == want.mark.Line()
}

// issuePath is an issue's path in the API.
func issuePath(name string, number int) string {
	return "/repos/" + name + "/issues/" + strconv.Itoa(number)
}

// issue requests issue number of repository name.
func (c *Client) issue(ctx context.Context, token secrets.Value, name string, number int) (wireIssue, error) {
	var w wireIssue
	_, err := c.do(ctx, request{method: http.MethodGet, path: issuePath(name, number), token: token}, &w)
	return w, err
}

// The values of an issueEdit, which are also those of a wireIssue.
const (
	issueClosed     = "closed"
	issueNotPlanned = "not_planned"
)

// issueEdit changes an issue; an empty field stays as it is.
type issueEdit struct {
	Title  string `json:"title,omitempty"`
	Body   string `json:"body,omitempty"`
	State  string `json:"state,omitempty"`
	Reason string `json:"state_reason,omitempty"`
}

func (c *Client) edit(ctx context.Context, token secrets.Value, name string, number int, in *issueEdit) error {
	_, err := c.do(ctx, request{method: http.MethodPatch, path: issuePath(name, number), token: token, body: in}, nil)
	return err
}

// comment posts body under an issue. Whether an error left one behind is for the caller to tell.
func (c *Client) comment(ctx context.Context, token secrets.Value, name string, number int, body string) error {
	_, err := c.do(ctx, request{
		method: http.MethodPost, path: issuePath(name, number) + "/comments", token: token, body: map[string]string{"body": body},
		accept: []int{http.StatusCreated}, timeout: createTimeout,
	}, nil)
	return err
}

// issueURL is an issue's page.
func issueURL(repo string, number int) string {
	return "https://github.com/" + repo + "/issues/" + strconv.Itoa(number)
}
