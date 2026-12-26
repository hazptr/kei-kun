package githubapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// historyBody is an answer about a public repository, with the commits to each spelling of the build file.
func historyBody(kts, groovy, end string) string {
	return `{"data":{"repository":{"isPrivate":false,"nameWithOwner":"Example-Org/App","defaultBranchRef":{"target":{` +
		`"kts":` + kts + `,"groovy":` + groovy + `}}}}` + end + `}`
}

func commitsJSON(more bool, nodes ...string) string {
	return fmt.Sprintf(`{"pageInfo":{"hasNextPage":%t},"nodes":[%s]}`, more, strings.Join(nodes, ","))
}

// commitJSON is the commit of a day of December, its hash made of it, that left the build file as text; "" is
// gone.
func commitJSON(day int, text string) string {
	file := "null"
	if text != "" {
		b, _ := json.Marshal(text) // a string always encodes
		file = `{"object":{"text":` + string(b) + `}}`
	}
	return fmt.Sprintf(`{"oid":"%040d","committedDate":"2026-12-%02dT10:00:00Z","message":"Day %d (#%d)\n\nBody.","file":%s}`, day, day, day, day, file)
}

// fileGone is GitHub's error for the build file at a commit that removed it.
const fileGone = `{"type":"NOT_FOUND","path":["repository","defaultBranchRef","target","groovy","nodes",0,"file"],"message":"Could not resolve file"}`

// shown is h as text: each commit's day and version, "-" for a file that is gone.
func shown(h *History) string {
	out := make([]string, len(h.Commits))
	for i, c := range h.Commits {
		out[i] = fmt.Sprint(c.At.Day(), ":-")
		if c.Build != nil {
			out[i] = fmt.Sprint(c.At.Day(), ":", c.Build.Version)
		}
	}
	return strings.Join(out, " ")
}

// TestHistory: the query, what an index names in variables, and the commits of both spellings as one list.
func TestHistory(t *testing.T) {
	t.Parallel()
	var got struct {
		Query     string
		Variables map[string]string
	}
	f := newFake(t, func(_ *fake, w http.ResponseWriter, r *http.Request, _ string) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("body: %v", err)
		}
		_, _ = io.WriteString(w, historyBody(
			commitsJSON(false, commitJSON(9, "versionCode = 5\ntheme = \"x\""), commitJSON(6, "versionCode = 4")),
			commitsJSON(false, commitJSON(6, ""), commitJSON(3, "extVersionCode = 3")), `,"errors":[`+fileGone+`]`))
	})
	h, err := f.c.History(t.Context(), "example-org/app", "src/en/example")
	if err != nil {
		t.Fatal(err)
	}
	if h.Repo != "example-org/app" || !h.Whole || shown(&h) != "9:5 6:4 3:3" {
		t.Errorf("history = %+v: %s", h, shown(&h))
	}
	if c := h.Commits[0]; c.Title != "Day 9 (#9)" || c.Hash != fmt.Sprintf("%040d", 9) || !c.At.Equal(time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)) || c.Build.Theme != "x" {
		t.Errorf("commit = %+v", c)
	}
	v := got.Variables
	if v["owner"] != "example-org" || v["name"] != "app" || v["kts"] != "src/en/example/build.gradle.kts" || v["groovy"] != "src/en/example/build.gradle" ||
		strings.Contains(got.Query, "example") || strings.Contains(got.Query, "mutation") {
		t.Errorf("sent %+v", got)
	}
}

// TestHistoryParts: files that are gone, came back or can't be read, and lists GitHub cut.
func TestHistoryParts(t *testing.T) {
	t.Parallel()
	const v1, v2 = "versionCode = 1", "versionCode = 2"
	none := commitsJSON(false)
	for name, c := range map[string]struct {
		kts, groovy, want string
		whole             bool
	}{
		"no such folder": {none, none, "", true},
		"removed":        {none, commitsJSON(false, commitJSON(9, ""), commitJSON(2, v1)), "9:- 2:1", true},
		"not a file":     {commitsJSON(false, strings.Replace(commitJSON(9, v1), `"text":"versionCode = 1"`, "", 1)), none, "9:", true},
		"binary":         {commitsJSON(false, strings.Replace(commitJSON(9, v1), `"versionCode = 1"`, "null", 1)), none, "9:", true},
		"cut":            {commitsJSON(true, commitJSON(9, v2), commitJSON(5, v1)), none, "9:2 5:1", false},
		"cut before the other's": {
			commitsJSON(true, commitJSON(9, v2), commitJSON(5, v1)), commitsJSON(false, commitJSON(7, ""), commitJSON(3, v1)), "9:2 7:- 5:1", false,
		},
		"both cut": {commitsJSON(true, commitJSON(9, v2), commitJSON(3, v1)), commitsJSON(true, commitJSON(8, v1), commitJSON(6, v1)), "9:2 8:1 6:1", false},
	} {
		f := queryFake(t, func(*fake) (map[string]string, string) { return nil, historyBody(c.kts, c.groovy, "") })
		h, err := f.c.History(t.Context(), "example-org/app", "src")
		if err != nil || shown(&h) != c.want || h.Whole != c.whole {
			t.Errorf("%s: %s, whole %t, %v; want %s", name, shown(&h), h.Whole, err, c.want)
		}
	}
	f := queryFake(t, func(*fake) (map[string]string, string) {
		return nil, `{"data":{"repository":{"isPrivate":false,"nameWithOwner":"example-org/app","defaultBranchRef":null}}}`
	})
	if h, err := f.c.History(t.Context(), "example-org/app", "src"); err != nil || len(h.Commits) != 0 {
		t.Errorf("no commits at all: %+v, %v", h, err)
	}
}

// TestHistoryRefused: a repository that is missing or private is ErrNoRepo; any other answer that isn't
// whole is an error too.
func TestHistoryRefused(t *testing.T) {
	t.Parallel()
	one := commitsJSON(false, commitJSON(1, "versionCode = 1"))
	good := historyBody(one, one, "")
	refused := func(typ, path string) string {
		return `{"data":{"repository":null},"errors":[{"type":"` + typ + `","path":[` + path + `]}]}`
	}
	for name, c := range map[string]struct {
		body string
		want error
	}{
		"missing":                 {refused("NOT_FOUND", `"repository"`), ErrNoRepo},
		"private":                 {strings.Replace(good, "false", "true", 1), ErrNoRepo},
		"no word of it":           {strings.Replace(good, `"isPrivate":false,`, "", 1), ErrDecode},
		"privacy null":            {strings.Replace(good, "false", "null", 1), ErrDecode},
		"refused":                 {refused("FORBIDDEN", `"repository"`), ErrRepoRefused},
		"another error":           {refused("INTERNAL", `"repository"`), ErrDecode},
		"a branch missing":        {refused("NOT_FOUND", `"repository","defaultBranchRef"`), ErrDecode},
		"a file and another":      {historyBody(one, one, `,"errors":[`+fileGone+`,{"type":"INTERNAL","path":[]}]`), ErrDecode},
		"a file for other reason": {historyBody(one, one, `,"errors":[`+strings.Replace(fileGone, "NOT_FOUND", "INTERNAL", 1)+`]`), ErrDecode},
		"no data":                 {`{"message":"Something went wrong"}`, ErrDecode},
		"a bad name":              {strings.Replace(good, "Example-Org/App", "x](https://example.org)", 1), ErrDecode},
		"a bad hash":              {strings.Replace(good, "0000", "zz", 1), ErrDecode},
		"too large":               {historyBody(commitsJSON(false, commitJSON(1, strings.Repeat("x", maxHistory))), one, ""), ErrTruncated},
	} {
		f := queryFake(t, func(*fake) (map[string]string, string) { return nil, c.body })
		if _, err := f.c.History(t.Context(), "example-org/app", "src"); !errors.Is(err, c.want) || err.Error() != c.want.Error() {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	f := queryFake(t, func(*fake) (map[string]string, string) { return nil, "" })
	if _, err := f.c.History(t.Context(), "Example-Org/app", "src"); !errors.Is(err, ErrURL) || f.sent("/graphql") != 0 {
		t.Errorf("a name that isn't one: %v", err)
	}
}

// TestBuild: what is read of a build file.
func TestBuild(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]Build{
		"keiyoushi {\n    name = \"X\"\n    versionCode = 73\n    theme = \"example-theme_2\"\n}":    {Version: "73", Theme: "example-theme_2"},
		"ext {\n    extName = 'X'\n    themePkg = 'exampletheme'\n    overrideVersionCode = 0\n}":    {Version: "0", Theme: "exampletheme"},
		"ext {\n    extVersionCode = 12 // was 11\n}":                                                {Version: "12"},
		"plugins {}\n\nbaseVersionCode = 4\n":                                                        {Version: "4"},
		"x {\n    pkgName = \"en.oldname\"\n    theme = \"exampletheme\"\n}":                         {Theme: "exampletheme", Pkg: "en.oldname"},
		"// theme = \"exampletheme\"\n// versionCode = 3\nmytheme = \"other\"\nmyVersionCode = 1":    {},
		"theme = \"../../secret\"\nversionCode = 1234567890\npkgName = \"en.x](https://a.b)\"":       {},
		"theme = \"" + strings.Repeat("a", 51) + "\"\nversionCode = base + 1\nbaseVersionCode\n = x": {},
		"theme = \"Upper\"\nversionCode = \"3\"":                                                     {},
	} {
		raw, err := json.Marshal(text)
		if err != nil {
			t.Fatal(err)
		}
		var got Build
		if err := json.Unmarshal(raw, &got); err != nil || got != want {
			t.Errorf("%q: %+v, %v; want %+v", text, got, err, want)
		}
	}
}
