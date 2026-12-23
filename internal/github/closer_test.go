package github

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// answerQuery answers every GraphQL query with body and headers.
func (g *ghFake) answerQuery(headers map[string]string, body string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.hook = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/graphql" {
			return false
		}
		for k, v := range headers {
			w.Header().Set(k, v)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body) // the client sees a short body
		return true
	}
}

// TestClosingsRequest: the query is a POST of JSON with the token, for the issues asked about alone.
func TestClosingsRequest(t *testing.T) {
	t.Parallel()
	g, c, _ := newGHFake(t)
	g.add(5, "example-org/app")
	g.put(5, ghItem{number: 3, state: "closed", reason: "completed", closer: "pr", updated: at(3)})
	var got struct {
		Query     string
		Variables map[string]string
	}
	var method, auth string
	g.mu.Lock()
	g.hook = func(_ http.ResponseWriter, r *http.Request) bool {
		method, auth = r.Method, r.Header.Get("Authorization")
		body, err := io.ReadAll(r.Body)
		if err != nil || json.Unmarshal(body, &got) != nil {
			t.Errorf("body = %q, %v", body, err)
		}
		r.Body = io.NopCloser(strings.NewReader(string(body)))
		return false
	}
	g.mu.Unlock()
	out, err := c.Closings(t.Context(), "example-org/app", 5, []int{3})
	if err != nil {
		t.Fatal(err)
	}
	if cl := out[3]; !cl.Completed || !cl.Change || cl.Missing || !cl.At.Equal(at(3)) {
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
		g, c, _ := newGHFake(t)
		g.answerQuery(nil, body)
		if out, err := c.Closings(t.Context(), "example-org/app", 5, []int{3}); err == nil {
			t.Errorf("%s: %+v, no error", name, out)
		}
	}
}

// TestClosingsRateLimited: the rate limit GitHub answers in a 200 holds the next query until its reset,
// and with nothing left of the graphql limit no other request; a refusal without that holds them all.
func TestClosingsRateLimited(t *testing.T) {
	t.Parallel()
	const body = `{"errors":[{"type":"RATE_LIMITED","message":"API rate limit exceeded"}]}`
	g, c, clk := newGHFake(t)
	g.add(5, "example-org/app")
	reset := clk.now().Add(20 * time.Minute)
	g.answerQuery(map[string]string{
		"X-RateLimit-Resource": "graphql", "X-RateLimit-Limit": "5000", "X-RateLimit-Remaining": "0", "X-RateLimit-Reset": itoa(reset.Unix()),
	}, body)
	var rl *RateLimitError
	if _, err := c.Closings(t.Context(), "example-org/app", 5, []int{3}); !errors.As(err, &rl) || !rl.Until.Equal(reset) {
		t.Fatalf("err = %v, want a wait until %v", err, reset)
	}
	g.answerQuery(nil, `{"data":{"repository":{"databaseId":5,"i3":null}},"errors":[{"type":"NOT_FOUND","path":["repository","i3"]}]}`)
	if _, err := c.Closings(t.Context(), "example-org/app", 5, []int{3}); !errors.As(err, &rl) {
		t.Errorf("a query before the reset: %v", err)
	}
	if _, err := c.Repo(t.Context(), "example-org/app", 5); err != nil {
		t.Errorf("a REST request before the reset: %v", err)
	}
	clk.add(20*time.Minute + time.Second)
	if out, err := c.Closings(t.Context(), "example-org/app", 5, []int{3}); err != nil || !out[3].Missing {
		t.Errorf("after the reset: %+v, %v", out, err)
	}

	g, c, _ = newGHFake(t)
	g.add(5, "example-org/app")
	g.answerQuery(nil, body)
	if _, err := c.Closings(t.Context(), "example-org/app", 5, []int{3}); !errors.As(err, &rl) {
		t.Fatalf("err = %v", err)
	}
	if _, err := c.Repo(t.Context(), "example-org/app", 5); !errors.As(err, &rl) {
		t.Errorf("a request during a secondary limit: %v", err)
	}
}
