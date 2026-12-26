package filing

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/settings"
)

// asks are the requests for forms among reqs, without the token.
func asks(reqs []string) []string {
	var out []string
	for _, r := range reqs {
		f := strings.Fields(r)
		if strings.Contains(f[1], "ISSUE_TEMPLATE") || strings.Contains(f[1], "/blobs/") {
			out = append(out, f[1])
		}
	}
	return out
}

func TestForms(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.connect(tokenA, "example/app", "example/docs")
	e.gh.requests()
	e.step()
	app, docs := "/repositories/11/contents/.github/ISSUE_TEMPLATE", "/repositories/12/contents/.github/ISSUE_TEMPLATE"
	owner := "/repos/example/.github/contents/.github/ISSUE_TEMPLATE"
	if got := asks(e.gh.requests()); !slices.Equal(got, []string{app, "/repositories/11/git/blobs/" + sha(simpleForm), docs, owner}) {
		t.Errorf("first read asked %q", got)
	}
	f, _ := call[Forms](e, "GET "+PathForms, nil)
	want := Form{
		Form: "example/app/bug.yml", Target: "Example/App", File: "bug.yml", Name: "Bug",
		URL: "https://github.com/Example/App/blob/HEAD/.github/ISSUE_TEMPLATE/bug.yml",
	}
	if len(f.Items) != 1 || f.Items[0] != want || f.ReadAt == nil {
		t.Errorf("forms %+v", f)
	}

	// Nothing changed: one conditional request for a target with a directory.
	e.clk.Advance(formsEvery)
	e.step()
	if got := asks(e.gh.requests()); !slices.Equal(got, []string{app, docs, owner}) {
		t.Errorf("unchanged, asked %q", got)
	}

	// The owner's defaults serve a repository without its own, and only changed files are read.
	e.gh.edit(func() {
		e.gh.repos = append(e.gh.repos, &ghRepo{id: 13, name: "example/.github", files: map[string]string{"ask.yaml": simpleForm}})
		e.gh.repos[0].files = map[string]string{
			"bug.yml": simpleForm, "big.yml": strings.Repeat("#", maxFile+1), "bad.yml": "name: [", "nul.yml": "name: a\x00b",
			"odd.yml": "name: Odd\nbody:\n  - type: slider\n    attributes: {label: x}\n",
		}
	})
	e.clk.Advance(formsEvery)
	e.step()
	reqs := asks(e.gh.requests())
	if len(reqs) != 7 || slices.Contains(reqs, "/repositories/11/git/blobs/"+sha(simpleForm)) ||
		!slices.Contains(reqs, "/repos/example/.github/git/blobs/"+sha(simpleForm)) {
		t.Errorf("changed, asked %q", reqs)
	}
	f, _ = call[Forms](e, "GET "+PathForms, nil)
	got := map[string]string{}
	for _, i := range f.Items {
		got[i.Form] = i.Problem
	}
	if fmt.Sprint(got) != fmt.Sprint(map[string]string{
		"example/app/bug.yml": "", "example/app/big.yml": "Over 64 KiB", "example/app/bad.yml": "Not a valid form",
		"example/app/nul.yml": "Not a valid form", "example/app/odd.yml": "Unknown field type: slider", "example/docs/ask.yaml": "",
	}) {
		t.Errorf("problems %q", got)
	}
	if u := f.Items[len(f.Items)-1].URL; u != "https://github.com/example/.github/blob/HEAD/.github/ISSUE_TEMPLATE/ask.yaml" {
		t.Errorf("url %s", u)
	}
	e.set.Forms = []FormRef{{Form: "example/app/bug.yml", ClosedWithin: 30 * duration.Day}, {Form: "example/app/odd.yml"}, {Form: "example/app/gone.yml"}}
	if got := e.problems(); !slices.Equal(got, []string{
		"example/app/odd.yml: Unknown field type: slider", "example/app/gone.yml: Form deleted. Switch it off",
	}) {
		t.Errorf("health problems %q", got)
	}

	// A failed read keeps the last copy and stops no other target.
	e.gh.edit(func() {
		e.gh.repos[0].files["bug.yml"] = simpleForm + "# changed\n"
		e.gh.status["/repositories/11/git/blobs/"+sha(simpleForm+"# changed\n")] = http.StatusBadGateway
	})
	e.clk.Advance(formsEvery)
	e.step()
	if got := asks(e.gh.requests()); !slices.Contains(got, docs) {
		t.Errorf("the next target wasn't read: %q", got)
	}
	if f, _ = call[Forms](e, "GET "+PathForms, nil); len(f.Items) != 6 {
		t.Errorf("forms after a failed read: %+v", f)
	}
	e.gh.edit(func() { clear(e.gh.status); e.gh.repos[0].files = map[string]string{"bug.yml": simpleForm} })
	f, summary := call[Forms](e, "POST "+PathRefresh, map[string]any{})
	if len(f.Items) != 2 || summary != "refresh issue forms" {
		t.Errorf("refreshed: %+v %q", f, summary)
	}
}

// TestFormsUnread: a repository whose forms can't be read says why, at once on the page and in
// health when it lasts.
func TestFormsUnread(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.connect(tokenA, "example/app", "example/docs")
	listing := "/repositories/11/contents/.github/ISSUE_TEMPLATE"
	e.gh.edit(func() { e.gh.status[listing] = http.StatusForbidden })
	e.step()
	f, _ := call[Forms](e, "GET "+PathForms, nil)
	if f.ReadAt != nil || !slices.Equal(f.Failed, []FormsFailure{{Target: "Example/App", Problem: "Access refused"}}) {
		t.Errorf("forms %+v", f)
	}
	if got := e.problems(); len(got) != 0 {
		t.Errorf("problems after one read %q", got)
	}
	for range failingAfter - 1 {
		e.clk.Advance(formsEvery)
		e.step()
	}
	if got := e.problems(); !slices.Equal(got, []string{"Example/App: Issue forms: Access refused"}) {
		t.Errorf("problems %q", got)
	}
	// A file in the folder's place is answered as an object.
	e.gh.edit(func() { e.gh.status[listing] = http.StatusOK })
	e.clk.Advance(formsEvery)
	e.step()
	f, _ = call[Forms](e, "GET "+PathForms, nil)
	if len(f.Failed) != 1 || f.Failed[0].Problem != "GitHub's answer can't be read. .github/ISSUE_TEMPLATE has to be a folder." {
		t.Errorf("a file for the folder: %+v", f.Failed)
	}
	e.gh.edit(func() { clear(e.gh.status) })
	if f, _ = call[Forms](e, "POST "+PathRefresh, map[string]any{}); len(f.Failed) != 0 || f.ReadAt == nil {
		t.Errorf("read again: %+v", f)
	}
	if got := e.problems(); len(got) != 0 {
		t.Errorf("problems once read %q", got)
	}
}

func TestFormLimit(t *testing.T) {
	t.Parallel()
	files := make([]file, 0, 63)
	for i := range 60 {
		files = append(files, file{Name: fmt.Sprintf("f%02d.yml", 59-i), Type: "file"})
	}
	files = append(files, file{Name: "a.yml", Type: "dir"}, file{Name: "CONFIG.yml", Type: "file"}, file{Name: ".yml", Type: "file"})
	if got := formFiles(files); len(got) != maxFiles || got[0].Name != "f00.yml" {
		t.Errorf("%d files from %s", len(got), got[0].Name)
	}
}

// TestCanary: the token is in no answer, audit row, log line, health text, error or table but its
// own encrypted one.
func TestCanary(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	bad := "github" + "_pat_" + strings.Repeat("Z9", 20)
	_, _ = e.serve("POST "+PathCheck, tokenBody(bad, 0, "example/app"))
	_, _ = e.serve("POST "+PathCheck, map[string]any{"token": map[string]any{"x": bad}, "targets": []string{"example/app"}})
	_, _ = e.serve("POST "+PathAccount, tokenBody(tokenA+"-", botAccount, "example/app"))
	_, _ = e.serve("POST "+PathCheck, tokenBody(tokenA, 0, "example/app"))
	e.connect(tokenA, "example/app", "example/docs")
	e.step()
	e.connect(tokenB, "example/app")
	e.step()
	_, _ = e.serve("GET "+PathAccount, nil)
	_, _ = e.serve("GET "+PathForms, nil)
	_, _ = e.serve("POST "+PathTest, map[string]any{})
	e.set = DefaultSettings()
	e.set.Mode, e.set.Forms = ModeOn, []FormRef{{Form: "example/app/bug.yml"}}
	filed, lost, refused := e.filed("Filed"), e.filed("Lost"), e.failed("Failed")
	_, _ = e.serve("POST "+at(PathClose, filed), CloseFiling{Comment: "No."})
	_, _ = e.serve("POST "+at(PathRemove, filed), map[string]any{})
	_, _ = e.serve("POST "+PathBlocks, NewBlock{UserID: alice, Reason: "x"})
	_, _ = e.serve("GET "+PathFilings, nil)
	_, _ = e.serve("GET "+PathBlocks, nil)
	health := fmt.Sprintf("%+v", e.health())
	e.gh.srv.CloseClientConnections()
	e.gh.srv.Close()
	_, _ = e.serve("POST "+PathTest, map[string]any{})
	_, _ = e.serve("POST "+at(PathClose, lost), CloseFiling{Comment: "No."})
	_, _ = e.serve("POST "+at(PathRetry, refused), map[string]any{})
	_, _ = e.serve("GET "+at(PathFiling, lost), nil)
	_, _ = e.serve("POST "+PathCheck, tokenBody(tokenC, 0, "example/app"))
	_, _ = e.serve("POST "+PathDisconnect, Disconnect{Revoke: true})
	e.step()
	health += fmt.Sprintf("%+v %+v %#v", e.health(), e.posts.texts(), e.s.indexToken)

	var tables strings.Builder
	for _, table := range []string{
		"secrets", "github_filing_account", "github_filing_targets", "github_forms", "github_filing_revocation",
		"github_filings", "github_filing_blocks", "github_drafts",
	} {
		rows, err := e.pool.Query(t.Context(), "SELECT t::text FROM "+table+" t")
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			tables.WriteString(s + "\n")
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
	}
	if !strings.Contains(tables.String(), `\\x`) {
		t.Error("no sealed row to look at")
	}
	for where, text := range map[string]string{
		"answers and audit": e.seen.String(), "logs": e.logs.String(), "health and posts": health, "tables": tables.String(),
	} {
		for _, tok := range []string{tokenA, tokenB, tokenC, bad} {
			secret := strings.TrimPrefix(tok, "github"+"_pat_")
			if strings.Contains(text, secret) || strings.Contains(text, fmt.Sprintf("%x", tok)) {
				t.Errorf("a token is in %s", where)
			}
		}
	}
}

// TestRevealCallers: only the GitHub client reads a secret's text (ADR 0026 §3).
func TestRevealCallers(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..", "..")
	fset := token.NewFileSet()
	var got []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "node_modules" || d.Name() == ".git" || filepath.Base(path) == "secrets" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if s, ok := n.(*ast.SelectorExpr); ok && s.Sel.Name == "Reveal" {
				rel, _ := filepath.Rel(root, path)
				got = append(got, filepath.ToSlash(rel))
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"internal/github/filing/client.go"}; !slices.Equal(slices.Compact(got), want) {
		t.Errorf("Reveal is called in %q, want %q", got, want)
	}
}

func pick[T any](first bool, a, b T) T {
	if first {
		return a
	}
	return b
}

func TestSettings(t *testing.T) {
	t.Parallel()
	if err := settings.CheckSpec(SettingsSpec(), i18ntest.English(t)); err != nil {
		t.Error(err)
	}
	with := func(forms ...FormRef) Settings {
		s := DefaultSettings()
		s.Forms = forms
		return s
	}
	for form, ok := range map[string]bool{
		"example/app/bug.yml": true, "example/.github/Bug report.yaml": true,
		"Example/app/bug.yml": false, "example/bug.yml": false, "bug.yml": false, "example/app/bug.md": false,
		"example/app/config.yml": false, "example/app/a/bug.yml": false, "": false,
	} {
		if err := with(FormRef{Form: form}).Validate(); (err == nil) != ok {
			t.Errorf("%q: %v", form, err)
		}
	}
	if err := with(FormRef{Form: "example/app/bug.yml"}, FormRef{Form: "example/app/bug.yml", ClosedWithin: duration.Day}).Validate(); err == nil {
		t.Error("the same form twice passes")
	}
	for within, ok := range map[time.Duration]bool{0: true, 365 * duration.Day: true, -1: false, 365*duration.Day + 1: false} {
		if err := with(FormRef{Form: "example/app/bug.yml", ClosedWithin: within}).Validate(); (err == nil) != ok {
			t.Errorf("%v: %v", within, err)
		}
	}
	for name, change := range map[string]func(s *Settings, high bool){
		keyMemberDaily:  func(s *Settings, high bool) { s.MemberDaily = pick(high, 21, 0) },
		keyServerHourly: func(s *Settings, high bool) { s.ServerHourly = pick(high, 61, 0) },
		keyServerDaily:  func(s *Settings, high bool) { s.ServerDaily = pick(high, 301, 0) },
		keyAccountAge:   func(s *Settings, high bool) { s.AccountAge = pick(high, 366*duration.Day, -1) },
		keyMemberAge:    func(s *Settings, high bool) { s.MemberAge = pick(high, 366*duration.Day, -1) },
	} {
		for _, high := range []bool{false, true} {
			s := with()
			change(&s, high)
			if err := s.Validate(); err == nil || !strings.Contains(err.Error(), name) {
				t.Errorf("%s out of range (high %t): %v", name, high, err)
			}
		}
	}
	if m := modes(); len(m) != 3 || DefaultSettings().Mode != ModeOff {
		t.Errorf("modes %v, default %s", m, DefaultSettings().Mode)
	}
}

func TestParseExpiry(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"2026-12-31 10:00:00 UTC": "2026-12-31T10:00:00Z", "2026-12-31 10:00:00 +0200": "2026-12-31T08:00:00Z",
		"2026-12-31T10:00:00Z": "2026-12-31T10:00:00Z", "": "0001-01-01T00:00:00Z", "soon": "0001-01-01T00:00:00Z",
	} {
		if got := parseExpiry(in).Format("2006-01-02T15:04:05Z07:00"); got != want {
			t.Errorf("%q: %s, want %s", in, got, want)
		}
	}
}

// TestPseudo: every text the setup's answers show comes from the catalog.
func TestPseudo(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.connect(tokenA, "example/app", "example/docs")
	e.gh.edit(func() { e.gh.repos[1].archived = true; e.gh.repos[0].files["x.yml"] = "name: [" })
	call[Checked](e, "POST "+PathTest, map[string]any{})
	e.s.Locales = testLocales{i18ntest.Fixed{Printer: i18ntest.Pseudo(t)}}
	a, summary := call[Account](e, "POST "+PathTargets, map[string]any{"targets": []string{"example/app"}, "accountId": botAccount})
	i18ntest.NoEnglish(t, strings.NewReplacer("project-bot", "", "Example/App", "").Replace(summary))
	if len(a.Targets) != 1 {
		t.Errorf("%+v", a)
	}
	e.step()
	f, _ := call[Forms](e, "GET "+PathForms, nil)
	i18ntest.NoEnglish(t, f.Items[1].Problem)
	c, _ := call[Checked](e, "POST "+PathCheck, map[string]any{"targets": []string{"example/docs"}})
	i18ntest.NoEnglish(t, c.Targets[0].Problem)
	_, _, texts := e.refused("POST "+PathCheck, map[string]any{"token": "x", "targets": []string{"example/app"}})
	i18ntest.NoEnglish(t, texts["token"])
}
