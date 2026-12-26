package githubapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

// historyBody is an answer about a public repository with fields and commits as given.
func historyBody(fields, commits string) string {
	return `{"data":{"repository":{"isPrivate":false,"nameWithOwner":"Example-Org/App"` + fields +
		`,"defaultBranchRef":{"target":{"history":{"nodes":[` + commits + `]}}}}}}`
}

func commitJSON(hash, message, files string) string {
	return fmt.Sprintf(`{"oid":%q,"committedDate":"2026-12-01T10:00:00Z","message":%q,"changedFilesIfAvailable":%s}`, hash, message, files)
}

// TestHistory: the query, everything an admin set or an index names in variables, and what is read of the
// answer.
func TestHistory(t *testing.T) {
	t.Parallel()
	var got struct {
		Query     string
		Variables map[string]string
	}
	hash := strings.Repeat("ab", 20)
	long := strings.Repeat("a word ", 30) + "(#123)"
	f := newFake(t, func(_ *fake, w http.ResponseWriter, r *http.Request, _ string) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("body: %v", err)
		}
		_, _ = io.WriteString(w, historyBody(`,"f0":{"isBinary":false,"text":"theme = 1"},"f1":null,"f2":{},"f3":{"isBinary":true,"text":null}`,
			commitJSON(hash, long+"\n\nBody.", "3")+","+commitJSON(hash, "Second", "null")))
	})
	h, err := f.c.History(t.Context(), "example-org/app", "src/en/example", "a", "b", "c", "d")
	if err != nil {
		t.Fatal(err)
	}
	if h.Repo != "example-org/app" || !slices.Equal(h.Files, []string{"theme = 1", "", "", ""}) || len(h.Commits) != 2 {
		t.Fatalf("history = %+v", h)
	}
	if c := h.Commits[0]; c.Hash != hash || c.Title != long || c.Files != 3 || !c.At.Equal(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("commit = %+v", c)
	}
	if h.Commits[1].Files != -1 {
		t.Errorf("unknown files = %d", h.Commits[1].Files)
	}
	v := got.Variables
	if v["owner"] != "example-org" || v["name"] != "app" || v["path"] != "src/en/example" || v["f0"] != "HEAD:a" || v["f3"] != "HEAD:d" ||
		strings.Contains(got.Query, "example") || strings.Contains(got.Query, "mutation") {
		t.Errorf("sent %+v", got)
	}
}

// TestHistoryRefused: a repository that is missing or private is ErrNoRepo; any other answer that isn't
// whole is an error too.
func TestHistoryRefused(t *testing.T) {
	t.Parallel()
	hash := strings.Repeat("ab", 20)
	for name, c := range map[string]struct {
		body string
		want error
	}{
		"missing":        {`{"data":{"repository":null},"errors":[{"type":"NOT_FOUND","path":["repository"]}]}`, ErrNoRepo},
		"private":        {strings.Replace(historyBody("", commitJSON(hash, "x", "1")), "false", "true", 1), ErrNoRepo},
		"no word of it":  {strings.Replace(historyBody("", ""), `"isPrivate":false,`, "", 1), ErrDecode},
		"privacy null":   {strings.Replace(historyBody("", ""), `false`, "null", 1), ErrNoRepo},
		"refused":        {`{"data":{"repository":null},"errors":[{"type":"FORBIDDEN","path":["repository"]}]}`, ErrRepoRefused},
		"another error":  {`{"data":{"repository":null},"errors":[{"type":"INTERNAL","path":["repository"]}]}`, ErrDecode},
		"no data":        {`{"message":"Something went wrong"}`, ErrDecode},
		"a bad name":     {strings.Replace(historyBody("", ""), "Example-Org/App", "x](https://example.org)", 1), ErrDecode},
		"a bad hash":     {historyBody("", commitJSON("abc", "x", "1")), ErrDecode},
		"a file missing": {historyBody("", ""), ErrDecode},
	} {
		f := queryFake(t, func(*fake) (map[string]string, string) { return nil, c.body })
		files := []string{}
		if name == "a file missing" {
			files = append(files, "a")
		}
		_, err := f.c.History(t.Context(), "example-org/app", "src", files...)
		if !errors.Is(err, c.want) || err.Error() != c.want.Error() {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	f := queryFake(t, func(*fake) (map[string]string, string) { return nil, "" })
	if _, err := f.c.History(t.Context(), "Example-Org/app", "src"); !errors.Is(err, ErrURL) || f.sent("/graphql") != 0 {
		t.Errorf("a name that isn't one: %v", err)
	}
}

// TestHistoryEmpty: a repository without commits, and a file cut to its first 64 KiB in whole characters.
func TestHistoryEmpty(t *testing.T) {
	t.Parallel()
	f := queryFake(t, func(*fake) (map[string]string, string) {
		return nil, `{"data":{"repository":{"isPrivate":false,"nameWithOwner":"example-org/app","defaultBranchRef":null,` +
			`"f0":{"isBinary":false,"text":"x` + strings.Repeat("é", maxFileText) + `"}}}}`
	})
	h, err := f.c.History(t.Context(), "example-org/app", "src", "a")
	if err != nil || len(h.Commits) != 0 || h.Files[0] != "x"+strings.Repeat("é", maxFileText/2-1) {
		t.Errorf("history of %d bytes, %d commits: %v", len(h.Files[0]), len(h.Commits), err)
	}
}
