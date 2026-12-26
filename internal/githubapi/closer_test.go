package githubapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// missingIssue is the answer about an issue GitHub doesn't have.
const missingIssue = `{"data":{"repository":{"databaseId":5,"i3":null}},"errors":[{"type":"NOT_FOUND","path":["repository","i3"]}]}`

// queryFake answers GraphQL queries with the body and headers answer returns, and anything else as
// repository 5.
func queryFake(tb testing.TB, answer func(f *fake) (headers map[string]string, body string)) *fake {
	tb.Helper()
	return newFake(tb, func(f *fake, w http.ResponseWriter, r *http.Request, _ string) {
		if r.URL.Path != "/graphql" {
			_, _ = io.WriteString(w, `{"id": 5, "full_name": "example-org/app", "private": false}`)
			return
		}
		headers, body := answer(f)
		for k, v := range headers {
			w.Header().Set(k, v)
		}
		_, _ = io.WriteString(w, body) // the client sees a short body
	})
}

// TestClosingsRequest: the query is a POST of JSON with the token, for the issues asked about alone.
func TestClosingsRequest(t *testing.T) {
	t.Parallel()
	var got struct {
		Query     string
		Variables map[string]string
	}
	var method, auth string
	closed := time.Date(2026, 11, 1, 0, 3, 0, 0, time.UTC)
	f := newFake(t, func(_ *fake, w http.ResponseWriter, r *http.Request, _ string) {
		method, auth = r.Method, r.Header.Get("Authorization")
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("body: %v", err)
		}
		_, _ = io.WriteString(w, `{"data":{"repository":{"databaseId":5,"i3":{"stateReason":"COMPLETED","timelineItems":{"nodes":[`+
			`{"createdAt":"2026-11-01T00:03:00Z","closer":{"__typename":"PullRequest","merged":true}}]}}}}}`)
	})
	out, err := f.c.Closings(t.Context(), "example-org/app", 5, []int{3})
	if err != nil {
		t.Fatal(err)
	}
	if cl := out[3]; !cl.Completed || !cl.Change || cl.Missing || !cl.At.Equal(closed) {
		t.Errorf("closing = %+v", cl)
	}
	if method != http.MethodPost || auth != "Bearer tok" || strings.Contains(got.Query, "mutation") ||
		!strings.Contains(got.Query, "i3:issue(number:3)") || got.Variables["owner"] != "example-org" || got.Variables["name"] != "app" {
		t.Errorf("%s with %q: %+v", method, auth, got)
	}
}

// TestClosingsRefused: an answer about another repository, a query error and a short answer are errors.
func TestClosingsRefused(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{
		"another repository": `{"data":{"repository":{"databaseId":6,"i3":null}},"errors":[{"type":"NOT_FOUND","path":["repository","i3"]}]}`,
		"no repository":      `{"data":{"repository":null},"errors":[{"type":"NOT_FOUND","path":["repository"]}]}`,
		"a query error":      `{"errors":[{"type":"INTERNAL"}]}`,
		"refused access":     `{"data":{"repository":{"databaseId":5,"i3":null}},"errors":[{"type":"FORBIDDEN","path":["repository","i3"]}]}`,
		"an issue left out":  `{"data":{"repository":{"databaseId":5}}}`,
		"not JSON":           `<html>`,
	} {
		f := queryFake(t, func(*fake) (map[string]string, string) { return nil, body })
		if out, err := f.c.Closings(t.Context(), "example-org/app", 5, []int{3}); err == nil {
			t.Errorf("%s: %+v, no error", name, out)
		}
	}
}

// TestClosingsRateLimited: the rate limit GitHub answers in a 200 holds the next query until its reset,
// or for a minute when it names no time, and no other request.
func TestClosingsRateLimited(t *testing.T) {
	t.Parallel()
	const body = `{"errors":[{"type":"RATE_LIMITED","message":"API rate limit exceeded"}]}`
	var answered atomic.Bool
	f := queryFake(t, func(f *fake) (map[string]string, string) {
		if answered.Swap(true) {
			return nil, missingIssue
		}
		return map[string]string{
			"X-RateLimit-Resource": "graphql", "X-RateLimit-Limit": "5000", "X-RateLimit-Remaining": "0",
			"X-RateLimit-Reset": strconv.FormatInt(f.clk.Now().Add(20*time.Minute).Unix(), 10),
		}, body
	})
	reset := f.clk.Now().Add(20 * time.Minute)
	var rl *RateLimitError
	if _, err := f.c.Closings(t.Context(), "example-org/app", 5, []int{3}); !errors.As(err, &rl) || !rl.Until.Equal(reset) {
		t.Fatalf("err = %v, want a wait until %v", err, reset)
	}
	if _, err := f.c.Closings(t.Context(), "example-org/app", 5, []int{3}); !errors.As(err, &rl) {
		t.Errorf("a query before the reset: %v", err)
	}
	if _, err := f.c.Repo(t.Context(), "example-org/app", 5); err != nil {
		t.Errorf("a REST request before the reset: %v", err)
	}
	f.clk.Advance(20*time.Minute + time.Second)
	if out, err := f.c.Closings(t.Context(), "example-org/app", 5, []int{3}); err != nil || !out[3].Missing {
		t.Errorf("after the reset: %+v, %v", out, err)
	}

	f = queryFake(t, func(*fake) (map[string]string, string) { return nil, body })
	if _, err := f.c.Closings(t.Context(), "example-org/app", 5, []int{3}); !errors.As(err, &rl) || !rl.Until.Equal(f.clk.Now().Add(time.Minute)) {
		t.Fatalf("err = %v, want a wait of a minute", err)
	}
	if _, err := f.c.Repo(t.Context(), "example-org/app", 5); err != nil {
		t.Errorf("a REST request during it: %v", err)
	}
}
