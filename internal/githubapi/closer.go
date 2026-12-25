package githubapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/hazptr/kei-kun/internal/githubapi/ghhttp"
)

// What closed an issue (ADR 0027 §1). GitHub's REST API doesn't say it for a pull request, so this
// is the client's one GraphQL query, read-only.

// MaxClosings is how many issues one query asks about.
const MaxClosings = 20

// Closing is how an issue was closed, as GitHub's last closed event has it.
type Closing struct {
	// Missing: GitHub has no such issue.
	Missing bool
	// Completed: the issue's reason is completed.
	Completed bool
	// Change: a merged pull request or a commit closed it.
	Change bool
	// At is when it was closed; zero without a closed event.
	At time.Time
}

// errQueryLimited is a query refused for the rate limit in a 200's body.
var errQueryLimited = errors.New("query rate limited")

const (
	closingsHead = `query($owner:String!,$name:String!){repository(owner:$owner,name:$name){databaseId`
	closingsTail = `}}fragment c on Issue{stateReason timelineItems(last:1,itemTypes:[CLOSED_EVENT]){nodes{` +
		`...on ClosedEvent{createdAt closer{__typename ...on PullRequest{merged}}}}}}`
)

// Closings asks GitHub what closed each of numbers, at most MaxClosings, of the repository repo
// (owner/name) with GitHub ID repoID: an answer about another repository is ErrDecode. A Sync
// request on the graphql rate limit, with its reserve.
func (c *Client) Closings(ctx context.Context, repo string, repoID int64, numbers []int) (map[int]Closing, error) {
	owner, name, ok := strings.Cut(repo, "/")
	if !ok || repoID <= 0 || len(numbers) > MaxClosings {
		return nil, ErrURL
	}
	var q strings.Builder
	q.WriteString(closingsHead)
	for _, n := range numbers {
		fmt.Fprintf(&q, " i%d:issue(number:%d){...c}", n, n)
	}
	q.WriteString(closingsTail)
	body, err := json.Marshal(map[string]any{"query": q.String(), "variables": map[string]string{"owner": owner, "name": name}})
	if err != nil {
		return nil, fmt.Errorf("encode query: %w", err)
	}
	var out map[int]Closing
	if _, err = c.do(ctx, request{kind: Sync, url: c.url("/graphql", nil), query: body}, func(r io.Reader) error {
		var derr error
		out, derr = decodeClosings(r, repoID, numbers)
		return derr
	}); err != nil {
		return nil, err
	}
	return out, nil
}

// wireClosings is the query's answer; an error is about the issue its path ends with, or the whole
// query.
type wireClosings struct {
	Data struct {
		Repository map[string]json.RawMessage `json:"repository"`
	} `json:"data"`
	queryErrors
}

// queryErrors is what any query's answer says went wrong: the errors, or the message alone.
type queryErrors struct {
	Message string `json:"message"`
	Errors  []struct {
		Type    string `json:"type"`
		Message string `json:"message"`
		Path    []any  `json:"path"`
	} `json:"errors"`
}

// limited reports whether the query was refused for a rate limit: a secondary one may be named only in
// the message.
func (e *queryErrors) limited() bool {
	if ghhttp.NamesLimit(e.Message) {
		return true
	}
	for _, q := range e.Errors {
		if q.Type == "RATE_LIMITED" || q.Type == "RATE_LIMIT" || ghhttp.NamesLimit(q.Message) {
			return true
		}
	}
	return false
}

// wireClosing is one issue of it.
type wireClosing struct {
	StateReason string `json:"stateReason"`
	Timeline    struct {
		Nodes []struct {
			CreatedAt time.Time `json:"createdAt"`
			Closer    *struct {
				Type   string `json:"__typename"`
				Merged bool   `json:"merged"`
			} `json:"closer"`
		} `json:"nodes"`
	} `json:"timelineItems"`
}

func decodeClosings(r io.Reader, repoID int64, numbers []int) (map[int]Closing, error) {
	var w wireClosings
	if err := decodeOne(r, &w); err != nil {
		return nil, err
	}
	if w.limited() {
		return nil, errQueryLimited
	}
	for _, e := range w.Errors {
		if e.Type != "NOT_FOUND" || len(e.Path) != 2 {
			return nil, fmt.Errorf("%w: query error %q", ErrDecode, e.Type)
		}
	}
	var id int64
	if raw := w.Data.Repository["databaseId"]; raw == nil || json.Unmarshal(raw, &id) != nil || id != repoID {
		return nil, fmt.Errorf("%w: another repository", ErrDecode)
	}
	out := make(map[int]Closing, len(numbers))
	for _, n := range numbers {
		raw, ok := w.Data.Repository["i"+strconv.Itoa(n)]
		if !ok {
			return nil, fmt.Errorf("%w: no answer for an issue", ErrDecode)
		}
		var is *wireClosing
		if err := json.Unmarshal(raw, &is); err != nil {
			return nil, fmt.Errorf("decode issue: %w", err)
		}
		out[n] = is.closing()
	}
	return out, nil
}

// closing is w; nil is an issue GitHub doesn't have.
func (w *wireClosing) closing() Closing {
	if w == nil {
		return Closing{Missing: true}
	}
	out := Closing{Completed: w.StateReason == "COMPLETED"}
	if len(w.Timeline.Nodes) == 0 {
		return out
	}
	ev := w.Timeline.Nodes[0]
	out.At = ev.CreatedAt
	out.Change = ev.Closer != nil && (ev.Closer.Type == "Commit" || ev.Closer.Type == "PullRequest" && ev.Closer.Merged)
	return out
}

// queryLimited is the wait after a query refused for the rate limit in a 200: as after a 403.
func (c *Client) queryLimited(h http.Header) error {
	if until, ok := c.limited(h, graphResource); ok {
		return &RateLimitError{Until: until}
	}
	return c.guess(graphResource, http.StatusOK)
}
