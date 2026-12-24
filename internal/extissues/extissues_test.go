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
	// Every open issue counts, not only the top, by repository.
	s.Add(&extissues.Issue{Key: "example-org/more", Number: 8, Title: "Example Scans", Updated: at(-1)}, "")
	for key, want := range map[string][]int32{"example-org/app": {1, 2, 3, 4, 6}, "example-org/more": {8}, "example-org/none": nil} {
		if got := s.Open(scans, key); !slices.Equal(got, want) {
			t.Errorf("Open(%s) = %v, want %v", key, got, want)
		}
	}
	if got := s.Open("example.unknown", "example-org/app"); got != nil {
		t.Errorf("Open of one not held = %v", got)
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

// The newest 3 fixed issues are kept by closing beside the open ones, under the packages that have a
// version alone. Of packages that share a name none is listed unless all have the same version.
func TestSnapshotFixed(t *testing.T) {
	t.Parallel()
	const twin, side, side2 = "example.twin", "example.side", "example.side2"
	s := extissues.NewSnapshot(extissues.NewCatalog([]extmatch.Extension{
		{Pkg: scans, Names: []string{"Example Scans"}},
		{Pkg: reader, Names: []string{"Other Reader"}},
		{Pkg: twin, Names: []string{"example scans"}},
		{Pkg: side, Names: []string{"Shared Name", "Side Source"}},
		{Pkg: side2, Names: []string{"shared name"}},
	}, nil), true)
	fixed := func(n int, title string, closed time.Time, versions map[string]string) bool {
		return s.AddFixed(&extissues.Issue{Key: "example-org/app", Repo: "Example-Org/App", Number: n, Title: title, Closed: closed}, versions)
	}
	add(s, 1, "Other Reader open", "", at(1))
	one := map[string]string{reader: "1.6.9"}
	both := map[string]string{reader: "1.6.9", scans: "1.6.2", twin: "1.6.2"}
	for _, tt := range []struct {
		n        int
		title    string
		closed   time.Time
		versions map[string]string
		listed   bool
	}{
		{2, "Other Reader", at(5), one, true},
		{3, "Other Reader, Example Scans", at(2), both, true},
		{4, "Other Reader", at(9), one, true},
		{5, "Other Reader", at(3), one, true},
		{6, "Other Reader, Example Scans", at(4), map[string]string{scans: "1.6.2"}, false}, // its twin has no new version
		{7, "Example Scans", at(9), map[string]string{scans: "1.6.2", twin: "1.6.3"}, false},
		{8, "Nothing named", at(9), nil, false},
		{9, "Side Source", at(9), map[string]string{side: "1.6.33"}, false}, // "Shared Name" 1.6.33 would mislead side2's users
		{10, "Shared Name", at(9), map[string]string{side: "1.6.33", side2: "1.6.33"}, true},
	} {
		if got := fixed(tt.n, tt.title, tt.closed, tt.versions); got != tt.listed {
			t.Errorf("AddFixed(#%d) = %v, want %v", tt.n, got, tt.listed)
		}
	}
	for pkg, want := range map[string]string{reader: "1.6.9 #4 #2 #5", scans: "1.6.2 #3", twin: "1.6.2 #3", side: "1.6.33 #10", side2: "1.6.33 #10"} {
		e, _ := s.Extension(pkg)
		got := e.Version
		for _, i := range e.Fixed {
			got += fmt.Sprintf(" #%d", i.Number)
		}
		if got != want {
			t.Errorf("%s = %q, want %q", pkg, got, want)
		}
	}
	e, _ := s.Extension(reader)
	want := extissues.Issue{
		Key: "example-org/app", Repo: "Example-Org/App", Number: 4, Title: "Other Reader",
		URL: "https://github.com/Example-Org/App/issues/4", Closed: at(9),
	}
	if e.Fixed[0] != want || text(s, reader) != "Other Reader 1: #1" {
		t.Errorf("fixed = %+v, open %q; want %+v and only #1 open", e.Fixed[0], text(s, reader), want)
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
