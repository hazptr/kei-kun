package extrepos

import (
	"bytes"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// FuzzParse checks every rule of ADR 0010 §3 on whatever Parse accepts, with checks written
// apart from the parser's own; that parsing and diffing are deterministic; and the invariants of
// a diff against a stored index.
func FuzzParse(f *testing.F) {
	for _, name := range []string{"v1.json", "v2.json", "v1-stub.json"} {
		b, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b)
	}
	for _, s := range []string{
		"", "[]", "{}", "\xEF\xBB\xBF[]", `[{"pkg":"a","code":"1","sources":[{"id":"9223372036854775808"}]}]`,
		`{"extensionList":{"extensions":[{"packageName":"a","versionCode":1,"name":"\u0000x\u2028y\u202e"}]}}`,
		`[{"pkg":"a","code":1,"apk":"a.apk"},{"pkg":"a","code":2,"apk":"b(.apk"}]`,
		`[{"pkg":"a","code":1,"sources":[{"id":1,"baseUrl":"https://u@x\u200b.example"}]}]`,
	} {
		f.Add([]byte(s))
	}
	fixture := parseFile(f, "v1.json")
	stored := listed(fixture.Packages...)
	f.Fuzz(func(t *testing.T, body []byte) {
		idx, err := Parse(bytes.NewReader(body), indexURL)
		if err != nil {
			return
		}
		checkIndex(t, idx)
		again, err := Parse(bytes.NewReader(body), indexURL)
		if err != nil || !reflect.DeepEqual(idx, again) {
			t.Fatalf("Parse is not deterministic: %+v, then %+v, %v", idx, again, err)
		}
		for _, from := range [][]Stored{stored, listed(idx.Packages...)} {
			d := Compare(from, idx)
			if !reflect.DeepEqual(d, Compare(from, idx)) {
				t.Fatalf("Compare is not deterministic")
			}
			checkDiff(t, d)
		}
		checkDiff(t, Compare(listed(idx.Packages...), fixture))
	})
}

func checkIndex(t *testing.T, idx Index) {
	t.Helper()
	pkgRule := regexp.MustCompile(`^[A-Za-z0-9_.]{1,200}$`)
	langRule := regexp.MustCompile(`^[a-z0-9-]{1,20}$`)
	libRule := regexp.MustCompile(`^\d{1,3}(\.\d{1,3}){0,2}$`)
	checkText(t, "repository name", idx.Name)
	for i := range idx.Packages {
		p := &idx.Packages[i]
		if !pkgRule.MatchString(p.Pkg) {
			t.Errorf("pkg %q fails its rule", p.Pkg)
		}
		if p.APK != "" {
			checkLink(t, p.APK)
		}
		if p.Icon != "" {
			checkLink(t, p.Icon)
		}
		if p.Lib != "" && !libRule.MatchString(p.Lib) {
			t.Errorf("%s: lib %q fails its rule", p.Pkg, p.Lib)
		}
		if len(p.Sources) > maxSources {
			t.Errorf("%s: %d sources", p.Pkg, len(p.Sources))
		}
		// Source.ID is an int64, so the ID rule holds by type.
		for _, s := range p.Sources {
			checkText(t, "source name", s.Name)
			if s.Lang != "" && !langRule.MatchString(s.Lang) {
				t.Errorf("%s: source language %q", p.Pkg, s.Lang)
			}
			if s.URL != "" && (len(s.URL) > maxLink || !utf8.ValidString(s.URL) || strings.ContainsFunc(s.URL, hidden)) {
				t.Errorf("%s: source URL %q", p.Pkg, s.URL)
			}
		}
		for _, l := range p.Langs {
			if !langRule.MatchString(l) {
				t.Errorf("%s: language %q", p.Pkg, l)
			}
		}
		checkText(t, "name", p.Name)
		checkText(t, "version", p.Version)
	}
	for _, pkg := range idx.Unparsed {
		if !pkgRule.MatchString(pkg) {
			t.Errorf("unparsed pkg %q fails its rule", pkg)
		}
	}
}

// checkDiff: Store and Remove are disjoint, every package a change adds or updates is stored,
// and every package a change removes is marked removed.
func checkDiff(t *testing.T, d Diff) {
	t.Helper()
	store := map[string]bool{}
	for i := range d.Store {
		store[d.Store[i].Pkg] = true
	}
	remove := map[string]bool{}
	for _, pkg := range d.Remove {
		remove[pkg] = true
		if store[pkg] {
			t.Errorf("%s both stored and removed", pkg)
		}
	}
	for i := range d.Changes {
		c := &d.Changes[i]
		if c.Kind != Removed && !store[c.New.Pkg] {
			t.Errorf("%s %s not stored", c.Kind, c.New.Pkg)
		}
		if (c.Kind == Removed || c.Kind == Renamed) && !remove[c.Old.Pkg] {
			t.Errorf("%s %s not removed", c.Kind, c.Old.Pkg)
		}
		if c.Downgrade && !d.Wait {
			t.Errorf("downgrade %s without Wait", c.New.Pkg)
		}
	}
}

// hidden is what no text or link may hold after parsing: whitespace other than a plain space,
// control (Cc), format (Cf, but for the zero-width joiner and non-joiner) and line and
// paragraph separators.
func hidden(r rune) bool {
	if r == '‌' || r == '‍' || r == ' ' {
		return false
	}
	return unicode.IsSpace(r) || unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r) ||
		unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r)
}

func checkText(t *testing.T, what, s string) {
	t.Helper()
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > maxText || strings.ContainsFunc(s, hidden) ||
		strings.Contains(s, "  ") || strings.TrimSpace(s) != s {
		t.Errorf("%s %q breaks the text rule", what, s)
	}
}

func checkLink(t *testing.T, s string) {
	t.Helper()
	u, err := url.Parse(s)
	if len(s) > maxLink || err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		strings.ContainsAny(s, "()<> ") || strings.ContainsFunc(s, hidden) || !utf8.ValidString(s) {
		t.Errorf("link %q breaks the apk rule", s)
	}
}
