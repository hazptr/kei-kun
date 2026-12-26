package githubapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hazptr/kei-kun/internal/githubapi/ghhttp"
)

// The commits to a folder and the files that go with it. One GraphQL query, where REST takes one request
// for the list and one more for each commit's number of files.

// maxFileText is how much of a file a History has, in bytes.
const maxFileText = 64 << 10

var (
	// ErrNoRepo is a repository GitHub doesn't show, or one that is private.
	ErrNoRepo = errors.New("repository not found")
	// ErrRepoRefused is a repository whose owner doesn't let the token read it.
	ErrRepoRefused = errors.New("repository refused to the token")
)

// History is a path's history on a repository's default branch.
type History struct {
	// Repo is the repository's name on GitHub now, as owner/name in lower case (ghhttp.ValidRepo).
	Repo string
	// Files are the contents of the files asked for, in their order, each to its first 64 KiB; "" for
	// one that isn't there or isn't text.
	Files []string
	// Commits are the newest 100 commits to the path, newest first. A path that is gone keeps its own.
	Commits []Commit
}

// Commit is a commit of a History.
type Commit struct {
	Hash string // 40 hex digits
	At   time.Time
	// Title is the message's first line, whole: GitHub cuts its own headline.
	Title string
	// Files is how many files it changed; -1 when GitHub can't tell.
	Files int
}

const (
	historyHead = `query($owner:String!,$name:String!,$path:String!`
	historyRepo = `){repository(owner:$owner,name:$name){isPrivate nameWithOwner`
	historyTail = ` defaultBranchRef{target{...on Commit{history(first:100,path:$path){nodes{` +
		`oid committedDate message changedFilesIfAvailable}}}}}}}`
)

// History asks GitHub for the commits to path, a folder or file, in the repository repo (owner/name), and
// for files, paths in it, as they are now. ErrNoRepo when the repository is missing or private,
// ErrRepoRefused when the token may not read it. An Answer request on the graphql rate limit, with its reserve.
func (c *Client) History(ctx context.Context, repo, path string, files ...string) (History, error) {
	owner, name, _ := strings.Cut(repo, "/")
	if !ghhttp.ValidRepo(repo) {
		return History{}, ErrURL
	}
	vars := map[string]string{"owner": owner, "name": name, "path": path}
	var params, fields strings.Builder
	for i, f := range files {
		fmt.Fprintf(&params, ",$f%d:String!", i)
		fmt.Fprintf(&fields, " f%d:object(expression:$f%d){...on Blob{isBinary text}}", i, i)
		vars[fmt.Sprintf("f%d", i)] = "HEAD:" + f
	}
	body, err := json.Marshal(map[string]any{
		"query": historyHead + params.String() + historyRepo + fields.String() + historyTail, "variables": vars,
	})
	if err != nil {
		return History{}, fmt.Errorf("encode query: %w", err)
	}
	var out History
	if _, err = c.do(ctx, request{kind: Answer, url: c.url("/graphql", nil), query: body}, func(r io.Reader) error {
		var derr error
		out, derr = decodeHistory(r, len(files))
		return derr
	}); err != nil {
		return History{}, err
	}
	return out, nil
}

// wireHistory is the query's answer: repository's fields are wireRepository's and f0, f1...
type wireHistory struct {
	Data struct {
		Repository map[string]json.RawMessage `json:"repository"`
	} `json:"data"`
	queryErrors
}

// refusal is the error the answer itself reports, nil for none.
func (w *wireHistory) refusal() error {
	if w.limited() {
		return errQueryLimited
	}
	if len(w.Errors) == 0 {
		return nil
	}
	e := w.Errors[0]
	switch {
	case len(e.Path) == 1 && e.Type == "NOT_FOUND":
		return ErrNoRepo
	case len(e.Path) == 1 && e.Type == "FORBIDDEN":
		return ErrRepoRefused
	}
	return fmt.Errorf("%w: query error %q", ErrDecode, e.Type)
}

// wireBranch is the default branch; nil in a repository without commits.
type wireBranch struct {
	Target struct {
		History struct {
			Nodes []struct {
				Hash    string    `json:"oid"`
				At      time.Time `json:"committedDate"`
				Message firstLine `json:"message"`
				Files   *int      `json:"changedFilesIfAvailable"`
			} `json:"nodes"`
		} `json:"history"`
	} `json:"target"`
}

// firstLine is a string of which only the first line is kept.
type firstLine string

// UnmarshalJSON implements json.Unmarshaler.
func (l *firstLine) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("decode message: %w", err)
	}
	line, _, _ := strings.Cut(s, "\n")
	*l = firstLine(strings.Clone(strings.TrimSpace(line)))
	return nil
}

var hashPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

func decodeHistory(r io.Reader, files int) (History, error) {
	var w wireHistory
	if err := decodeOne(r, &w); err != nil {
		return History{}, err
	}
	if err := w.refusal(); err != nil {
		return History{}, err
	}
	private := true
	var repo string
	var branch *wireBranch
	if err := errors.Join(field(w.Data.Repository, "isPrivate", &private), field(w.Data.Repository, "nameWithOwner", &repo),
		field(w.Data.Repository, "defaultBranchRef", &branch)); err != nil {
		return History{}, err
	}
	if private {
		return History{}, ErrNoRepo
	}
	out := History{Repo: strings.ToLower(repo), Files: make([]string, files)}
	if !ghhttp.ValidRepo(out.Repo) {
		return History{}, fmt.Errorf("%w: repository name", ErrDecode)
	}
	for i := range out.Files {
		var f wireFile
		if err := field(w.Data.Repository, fmt.Sprintf("f%d", i), &f); err != nil {
			return History{}, err
		}
		if f.Binary != nil && !*f.Binary {
			out.Files[i] = head(f.Text)
		}
	}
	var err error
	if out.Commits, err = branch.commits(); err != nil {
		return History{}, err
	}
	return out, nil
}

// wireFile is a file; its fields are missing when the path isn't one.
type wireFile struct {
	Binary *bool  `json:"isBinary"`
	Text   string `json:"text"`
}

// commits are b's; none without a branch.
func (b *wireBranch) commits() ([]Commit, error) {
	if b == nil {
		return nil, nil
	}
	out := make([]Commit, 0, len(b.Target.History.Nodes))
	for _, n := range b.Target.History.Nodes {
		if !hashPattern.MatchString(n.Hash) {
			return nil, fmt.Errorf("%w: commit hash", ErrDecode)
		}
		c := Commit{Hash: n.Hash, At: n.At, Title: string(n.Message), Files: -1}
		if n.Files != nil {
			c.Files = *n.Files
		}
		out = append(out, c)
	}
	return out, nil
}

// field decodes the field called name of an answer's object into to; one left out is ErrDecode.
func field(from map[string]json.RawMessage, name string, to any) error {
	raw, ok := from[name]
	if !ok {
		return fmt.Errorf("%w: no %s", ErrDecode, name)
	}
	if err := json.Unmarshal(raw, to); err != nil {
		return fmt.Errorf("decode %s: %w", name, err)
	}
	return nil
}

// head is the first maxFileText bytes of s, in whole characters.
func head(s string) string {
	if len(s) <= maxFileText {
		return s
	}
	n := maxFileText
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return strings.Clone(s[:n])
}
