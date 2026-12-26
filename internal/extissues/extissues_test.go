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
	return strings.TrimSuffix(fmt.Sprintf("%s %d: %s", e.Name, e.Issues.Count, numbers(e.Issues.Top)), " ")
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

// numbers are issues as "#n #n …".
func numbers(issues []extissues.Issue) string {
	out := make([]string, len(issues))
	for i := range issues {
		out[i] = fmt.Sprintf("#%d", issues[i].Number)
	}
	return strings.Join(out, " ")
}

// The newest 3 closed site problems are kept by closing, apart from the open and fixed issues; of packages
// that share a name none is listed unless all are about it.
func TestSnapshotSite(t *testing.T) {
	t.Parallel()
	const twin = "example.twin"
	s := extissues.NewSnapshot(extissues.NewCatalog([]extmatch.Extension{
		{Pkg: scans, Names: []string{"Example Scans"}},
		{Pkg: reader, Names: []string{"Other Reader"}},
		{Pkg: twin, Names: []string{"example scans"}},
	}, nil), true)
	for _, tt := range []struct {
		n      int
		closed time.Time
		pkgs   []string
		listed bool
	}{
		{1, at(1), []string{reader}, true},
		{2, at(4), []string{reader}, true},
		{3, at(2), []string{reader, scans}, true}, // its twin is not in it
		{4, at(3), []string{reader, scans, twin}, true},
		{5, at(9), []string{scans}, false},
		{6, at(9), nil, false},
	} {
		it := extissues.Issue{Key: "example-org/app", Repo: "Example-Org/App", Number: tt.n, Title: "T", Closed: tt.closed, Site: true}
		if got := s.AddSite(&it, tt.pkgs); got != tt.listed {
			t.Errorf("AddSite(#%d) = %v, want %v", tt.n, got, tt.listed)
		}
	}
	for pkg, want := range map[string]string{reader: "#2 #4 #3", scans: "#4", twin: "#4"} {
		e, _ := s.Extension(pkg)
		if got := numbers(e.Site); got != want || e.Issues.Count != 0 || len(e.Fixed) != 0 {
			t.Errorf("%s = %q, %d open, %d fixed; want %q alone", pkg, got, e.Issues.Count, len(e.Fixed), want)
		}
	}
	e, _ := s.Extension(scans)
	want := extissues.Issue{
		Key: "example-org/app", Repo: "Example-Org/App", Number: 4, Title: "T", Site: true,
		URL: "https://github.com/Example-Org/App/issues/4", Closed: at(3),
	}
	if e.Site[0] != want {
		t.Errorf("issue = %+v, want %+v", e.Site[0], want)
	}
}

// A removed extension is found by its own names alone: a name a listed one has, or that contains one, is
// left out, and the whole extension when it is its display name.
func TestSnapshotRemoved(t *testing.T) {
	t.Parallel()
	exts := make([]extmatch.Extension, 0, extmatch.MaxShared+3)
	exts = append(exts, extmatch.Extension{Pkg: scans, Names: []string{"Example Scans"}}, extmatch.Extension{Pkg: reader, Names: []string{"Other Reader"}})
	for i := range extmatch.MaxShared + 1 { // a name so many share finds nothing
		exts = append(exts, extmatch.Extension{Pkg: fmt.Sprintf("example.shared%d", i), Names: []string{"Shared Name"}})
	}
	s := extissues.NewSnapshot(extissues.NewCatalog(exts, nil), true)
	if s.Gone() != nil || s.Gone().Find("Gone Comics") != nil || s.Gone().Screen([]string{"Gone Comics"}) != nil {
		t.Error("removed extensions before SetRemoved")
	}
	pkgs, dates := map[string][]string{
		"example.gone":   {"Gone Comics", "Gone Mirror", "Example Scans"},
		"example.moved":  {"example scans", "Moved Source"},
		"example.inside": {"Example Scans Plus"},
		"example.shared": {"shared name", "Side Source"},
		"example.quiet":  {"Quiet Comics"},
		"example.none":   nil,
		reader:           {"Older Reader"},
	}, map[string]time.Time{}
	gone := make([]extmatch.Extension, 0, len(pkgs))
	for pkg, names := range pkgs {
		gone, dates[pkg] = append(gone, extmatch.Extension{Pkg: pkg, Names: names}), at(1)
	}
	s.SetRemoved(gone, dates, []string{"quiet comics"})
	for text, want := range map[string][]string{
		"Gone Comics": {"example.gone"}, "gone mirror": {"example.gone"}, "Example Scans": nil, "Moved Source": nil,
		"Example Scans Plus": nil, "Side Source": nil, "Quiet Comics": nil, "Older Reader": nil,
	} {
		if got := s.Gone().Find(text); !slices.Equal(got, want) {
			t.Errorf("Find(%q) = %v, want %v", text, got, want)
		}
	}
	for n := 1; n <= 4; n++ {
		s.AddRemoved(&extissues.Issue{Key: "example-org/app", Repo: "Example-Org/App", Number: n, Title: "T", Closed: at(n), Site: true}, []string{"example.gone"})
	}
	svc := extissues.New()
	if got := svc.RemovedWith("example.gone"); got != nil {
		t.Errorf("before the first snapshot: %v", got)
	}
	svc.Publish(s)
	if got := numbers(svc.RemovedWith("example.gone")); got != "#4 #3 #2" {
		t.Errorf("RemovedWith = %q", got)
	}
	if r, ok := s.Removed("example.gone"); !ok || r.Name != "Gone Comics" || !r.At.Equal(at(1)) {
		t.Errorf("Removed = %+v, %v", r, ok)
	}
	if _, ok := s.Removed(scans); ok || len(svc.RemovedWith("example.quiet")) != 0 {
		t.Errorf("a listed one %v, one without issues %v", ok, svc.RemovedWith("example.quiet"))
	}
}
