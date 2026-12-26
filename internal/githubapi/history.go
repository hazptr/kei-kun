package githubapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hazptr/kei-kun/internal/githubapi/ghhttp"
)

// The commits to a folder's build file and what the file set after each. One GraphQL query, where REST takes
// one request for the list and one more for the file at each commit.

// maxHistory caps a history's body, ErrTruncated past it: 200 build files of 10 KiB.
const maxHistory = 2 << 20

var (
	// ErrNoRepo is a repository GitHub doesn't show, or one that is private.
	ErrNoRepo = errors.New("repository not found")
	// ErrRepoRefused is a repository whose owner doesn't let the token read it.
	ErrRepoRefused = errors.New("repository refused to the token")
)

// History is the history of a folder's build file, build.gradle.kts or build.gradle, on a repository's
// default branch.
type History struct {
	// Repo is the repository's name on GitHub now, as owner/name in lower case (ghhttp.ValidRepo).
	Repo string
	// Commits are those to the file, newest first: the newest 100 to each spelling, back to where one's
	// older commits are missing. A file that is gone keeps its own.
	Commits []Commit
	// Whole is whether Commits go back to the file's first.
	Whole bool
}

// Commit is a commit of a History.
type Commit struct {
	Hash string // 40 hex digits
	At   time.Time
	// Title is the message's first line, whole: GitHub cuts its own headline.
	Title string
	// Build is the file as the commit left it; nil when it removed the file.
	Build *Build
}

// Build is what a build file sets; "" for what it doesn't.
type Build struct {
	Version string // the extension's or theme's version code, at most 9 digits
	Theme   string // the theme the extension is of
	Pkg     string // the last two parts of its package
}

var (
	versionLine = regexp.MustCompile(`(?m)^\s*(?:versionCode|baseVersionCode|extVersionCode|overrideVersionCode)\s*=\s*(\d{1,9})\b`)
	themeLine   = regexp.MustCompile(`(?m)^\s*theme(?:Pkg)?\s*=\s*["']([a-z0-9_-]{1,50})["']`)
	pkgLine     = regexp.MustCompile(`(?m)^\s*pkgName\s*=\s*["']([A-Za-z0-9_.]{1,200})["']`)
)

// UnmarshalJSON implements json.Unmarshaler: the file's text, of which only Build's values are kept.
func (b *Build) UnmarshalJSON(raw []byte) error {
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return fmt.Errorf("decode build file: %w", err)
	}
	set := func(line *regexp.Regexp) string {
		if m := line.FindStringSubmatch(text); m != nil {
			return strings.Clone(m[1])
		}
		return ""
	}
	*b = Build{Version: set(versionLine), Theme: set(themeLine), Pkg: set(pkgLine)}
	return nil
}

const (
	historyQuery = `query($owner:String!,$name:String!,$kts:String!,$groovy:String!){repository(owner:$owner,name:$name){` +
		`isPrivate nameWithOwner defaultBranchRef{target{...on Commit{` +
		`kts:history(first:100,path:$kts)` + historyNodes + `file(path:$kts)` + historyFile +
		`groovy:history(first:100,path:$groovy)` + historyNodes + `file(path:$groovy)` + historyFile + `}}}}}`
	historyNodes = `{pageInfo{hasNextPage}nodes{oid committedDate message `
	historyFile  = `{object{...on Blob{text}}}}}`
)

// History asks GitHub for the history of the build file in folder, in the repository repo (owner/name).
// ErrNoRepo when the repository is missing or private, ErrRepoRefused when the token may not read it. An
// Answer request on the graphql rate limit, with its reserve.
func (c *Client) History(ctx context.Context, repo, folder string) (History, error) {
	owner, name, _ := strings.Cut(repo, "/")
	if !ghhttp.ValidRepo(repo) {
		return History{}, ErrURL
	}
	body, err := json.Marshal(map[string]any{"query": historyQuery, "variables": map[string]string{
		"owner": owner, "name": name, "kts": folder + "/build.gradle.kts", "groovy": folder + "/build.gradle",
	}})
	if err != nil {
		return History{}, fmt.Errorf("encode query: %w", err)
	}
	var out History
	if _, err = c.do(ctx, request{kind: Answer, url: c.url("/graphql", nil), query: body}, func(r io.Reader) error {
		var derr error
		out, derr = decodeHistory(io.LimitReader(r, maxHistory))
		return derr
	}); err != nil {
		return History{}, err
	}
	return out, nil
}

// wireHistory is the query's answer.
type wireHistory struct {
	Data struct {
		Repository *struct {
			Private *bool  `json:"isPrivate"`
			Name    string `json:"nameWithOwner"`
			// Branch is the default branch; nil in a repository without commits.
			Branch *struct {
				Target struct {
					Kts    wireCommits `json:"kts"`
					Groovy wireCommits `json:"groovy"`
				} `json:"target"`
			} `json:"defaultBranchRef"`
		} `json:"repository"`
	} `json:"data"`
	queryErrors
}

// wireCommits are the commits to one spelling of the build file.
type wireCommits struct {
	Page struct {
		More bool `json:"hasNextPage"`
	} `json:"pageInfo"`
	Nodes []struct {
		Hash    string    `json:"oid"`
		At      time.Time `json:"committedDate"`
		Message firstLine `json:"message"`
		File    *struct {
			Object struct {
				Text Build `json:"text"`
			} `json:"object"`
		} `json:"file"`
	} `json:"nodes"`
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

// refusal is the error the answer itself reports, nil for none. A commit that removed the file has a
// NOT_FOUND for it beside the good data: that is none.
func (w *wireHistory) refusal() error {
	if w.limited() {
		return errQueryLimited
	}
	for _, e := range w.Errors {
		switch {
		case e.Type == "NOT_FOUND" && len(e.Path) == 7 && e.Path[6] == "file":
		case e.Type == "NOT_FOUND" && len(e.Path) == 1:
			return ErrNoRepo
		case e.Type == "FORBIDDEN" && len(e.Path) == 1:
			return ErrRepoRefused
		default:
			return fmt.Errorf("%w: query error %q", ErrDecode, e.Type)
		}
	}
	return nil
}

var hashPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

func decodeHistory(r io.Reader) (History, error) {
	var w wireHistory
	if err := decodeOne(r, &w); err != nil {
		return History{}, err
	}
	if err := w.refusal(); err != nil {
		return History{}, err
	}
	repo := w.Data.Repository
	switch {
	case repo == nil || repo.Private == nil:
		return History{}, fmt.Errorf("%w: no repository", ErrDecode)
	case *repo.Private:
		return History{}, ErrNoRepo
	}
	out := History{Repo: strings.ToLower(repo.Name), Whole: true}
	if !ghhttp.ValidRepo(out.Repo) {
		return History{}, fmt.Errorf("%w: repository name", ErrDecode)
	}
	if repo.Branch == nil {
		return out, nil
	}
	if err := out.merge(&repo.Branch.Target.Kts, &repo.Branch.Target.Groovy); err != nil {
		return History{}, err
	}
	return out, nil
}

// merge fills h from the commits to each spelling of the file. One to both, as a rename is, is one commit,
// after which the file is gone only when both are.
func (h *History) merge(lists ...*wireCommits) error {
	var from time.Time // some older commits are missing
	at := map[string]int{}
	for _, list := range lists {
		for i := range list.Nodes {
			n := &list.Nodes[i]
			if !hashPattern.MatchString(n.Hash) {
				return fmt.Errorf("%w: commit hash", ErrDecode)
			}
			j, both := at[n.Hash]
			if !both {
				j = len(h.Commits)
				at[n.Hash] = j
				h.Commits = append(h.Commits, Commit{Hash: n.Hash, At: n.At, Title: string(n.Message)})
			}
			if n.File != nil && h.Commits[j].Build == nil {
				h.Commits[j].Build = &n.File.Object.Text
			}
		}
		if n := len(list.Nodes); n > 0 && list.Page.More {
			h.Whole = false
			if oldest := list.Nodes[n-1].At; oldest.After(from) {
				from = oldest
			}
		}
	}
	h.Commits = slices.DeleteFunc(h.Commits, func(c Commit) bool { return c.At.Before(from) })
	slices.SortStableFunc(h.Commits, func(a, b Commit) int { return b.At.Compare(a.At) })
	return nil
}
