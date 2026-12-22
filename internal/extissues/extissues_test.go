package extissues_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/extmatch"
)

const (
	scans  = "example.scans"
	reader = "example.reader"
)

func at(minutes int) time.Time {
	return time.Unix(1_766_000_000, 0).Add(time.Duration(minutes) * time.Minute)
}

func catalog(ignore ...string) *extissues.Catalog {
	return extissues.NewCatalog([]extmatch.Extension{
		{Pkg: scans, Names: []string{"Example Scans", "Example Mirror"}},
		{Pkg: reader, Names: []string{"Other Reader"}},
	}, ignore)
}

func add(s *extissues.Snapshot, n int, title, form string, updated time.Time) bool {
	return s.Add(&extissues.Issue{Key: "example-org/app", Repo: "Example-Org/App", Number: n, Title: title, Updated: updated}, form)
}

// text is what s holds of pkg, as "name count: #n #n …", or "not held".
func text(s *extissues.Snapshot, pkg string) string {
	e, ok := s.Extension(pkg)
	if !ok {
		return "not held"
	}
	out := fmt.Sprintf("%s %d:", e.Name, e.Issues.Count)
	for _, i := range e.Issues.Top {
		out += fmt.Sprintf(" #%d", i.Number)
	}
	return out
}

// The top keeps the newest 3 of an extension's issues, a tie keeping the one met first; the count
// is every issue; an issue is listed once under each extension its title or form value names.
func TestSnapshotTop(t *testing.T) {
	t.Parallel()
	s := extissues.NewSnapshot(catalog(), true)
	for _, it := range []struct {
		n           int
		title, form string
		updated     time.Time
		named       bool
	}{
		{1, "Example Scans one", "", at(1), true},
		{2, "examplescan two", "Example Scans", at(5), true},
		{3, "Example Scans and Other Reader", "", at(3), true},
		{4, "Example Mirror", "", at(5), true},
		{5, "Nothing named", "Other Reader", at(9), true},
		{6, "Example Scans old", "", at(0), true},
		{7, "Nothing named", "nor here", at(10), false},
	} {
		if got := add(s, it.n, it.title, it.form, it.updated); got != it.named {
			t.Errorf("Add(#%d) = %v, want %v", it.n, got, it.named)
		}
	}
	for pkg, want := range map[string]string{
		scans: "Example Scans 5: #2 #4 #3", reader: "Other Reader 2: #5 #3", "example.unknown": "not held",
	} {
		if got := text(s, pkg); got != want {
			t.Errorf("%s = %q, want %q", pkg, got, want)
		}
	}
	e, _ := s.Extension(reader)
	want := extissues.Issue{
		Key: "example-org/app", Repo: "Example-Org/App", Number: 5, Title: "Nothing named",
		URL: "https://github.com/Example-Org/App/issues/5", Updated: at(9),
	}
	if e.Issues.Top[0] != want {
		t.Errorf("issue = %+v, want %+v", e.Issues.Top[0], want)
	}
}

// Titles and names are kept to one rune past what is shown, so the reader's cut still shows.
func TestSnapshotCuts(t *testing.T) {
	t.Parallel()
	long := "Example " + strings.Repeat("é", 200)
	s := extissues.NewSnapshot(extissues.NewCatalog([]extmatch.Extension{{Pkg: scans, Names: []string{long}}}, nil), true)
	add(s, 1, long, "", at(1))
	e, _ := s.Extension(scans)
	if want := string([]rune(long)[:extissues.MaxName+1]); e.Name != want {
		t.Errorf("name %q, want %q", e.Name, want)
	}
	if want := string([]rune(long)[:extissues.MaxTitle+1]); len(e.Issues.Top) != 1 || e.Issues.Top[0].Title != want {
		t.Errorf("issues %+v, want the title %q", e.Issues, want)
	}
}

// An ignored name finds nothing; its extension is still held, without issues.
func TestIgnored(t *testing.T) {
	t.Parallel()
	s := extissues.NewSnapshot(catalog("other reader"), true)
	if got := s.Find("Other Reader, example mirror"); !slices.Equal(got, []string{scans}) {
		t.Errorf("Find = %v", got)
	}
	if got := text(s, reader); got != "Other Reader 0:" {
		t.Errorf("ignored extension = %q", got)
	}
}

// The service is empty until something is published; without an issue index it has nothing to
// count, though the snapshot still names extensions.
func TestService(t *testing.T) {
	t.Parallel()
	svc := extissues.New()
	if s := svc.Current(); s.Len() != 0 || s.Indexed() || s.Find("Example Scans") != nil || text(s, scans) != "not held" {
		t.Errorf("before the first snapshot: %+v", s)
	}
	if is, ok := svc.OpenIssues(scans); ok {
		t.Errorf("before the first snapshot: %+v", is)
	}
	c := catalog()
	svc.Publish(extissues.NewSnapshot(c, false))
	if is, ok := svc.OpenIssues(scans); ok || svc.Current().Len() != 2 {
		t.Errorf("without an index: %+v, %d held", is, svc.Current().Len())
	}
	if got := svc.Current().Find("Example Scans"); !slices.Equal(got, []string{scans}) {
		t.Errorf("without an index: Find = %v", got)
	}
	s := extissues.NewSnapshot(c, true)
	add(s, 1, "Example Scans", "", at(1))
	svc.Publish(s)
	if is, ok := svc.OpenIssues(scans); !ok || is.Count != 1 {
		t.Errorf("published: %+v, %v", is, ok)
	}
	if is, ok := svc.OpenIssues(reader); !ok || is.Count != 0 {
		t.Errorf("no issue: %+v, %v", is, ok)
	}
	if _, ok := svc.OpenIssues("example.unknown"); ok {
		t.Error("a package the snapshot doesn't hold is ok")
	}
}
