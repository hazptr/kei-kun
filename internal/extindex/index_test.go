package extindex

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

const indexURL = "https://repo.example.org/ext/index.min.json?ref=main"

func parseFile(tb testing.TB, name string) Index {
	tb.Helper()
	f, err := os.Open(filepath.Join("testdata", name))
	if err != nil {
		tb.Fatal(err)
	}
	defer f.Close() //nolint:errcheck // read-only
	idx, err := Parse(f, indexURL)
	if err != nil {
		tb.Fatalf("Parse(%s): %v", name, err)
	}
	return idx
}

func TestParse(t *testing.T) {
	t.Parallel()
	gamma := "Ext: Gamma" + strings.Repeat(" gamma", 16)
	cases := []struct {
		file string
		want Index
	}{
		{"v1.json", Index{
			Format:  1,
			Entries: 11,
			Packages: []Package{
				{
					Pkg: "org.example.ext.all.beta", Name: "Ext: Beta", Code: 3, Version: "1.4.3",
					Icon: "https://repo.example.org/ext/icon/org.example.ext.all.beta.png", Lib: "1.4",
					Langs: []string{"all", "es", "pt-br"}, Content: ContentNSFW,
					Sources: []Source{
						{ID: 2001, Name: "Beta", Lang: "es", URL: "https://beta.example"},
						{ID: 2002, Name: "Beta", Lang: "pt-br", URL: "https://beta.example/pt"},
					},
				},
				{
					Pkg: "org.example.ext.en.alpha", Name: "Ext: Alpha", Code: 10, Version: "1.4.10",
					Icon: "https://repo.example.org/ext/icon/org.example.ext.en.alpha.png", Lib: "1.4",
					Langs: []string{"en"}, Content: ContentSafe,
					APK:     "https://repo.example.org/ext/apk/ext-en.alpha-v1.4.10.apk",
					Sources: []Source{{ID: 1001, Name: "Alpha", Lang: "en", URL: "https://alpha.example"}},
				},
				{
					Pkg: "org.example.ext.en.epsilon", Name: "Ext: Epsilon", Code: 2, Version: "1.2",
					Icon: "https://repo.example.org/ext/icon/org.example.ext.en.epsilon.png", Lib: "1",
					Langs: []string{"en"}, Content: ContentSafe, APK: "https://repo.example.org/ext/apk/epsilon.apk",
				},
				{
					Pkg: "org.example.ext.en.zeta", Name: "Ext: Zeta", Code: 4, Version: "1.4",
					Icon: "https://repo.example.org/ext/icon/org.example.ext.en.zeta.png", Lib: "1",
					Langs: []string{"en"}, Content: ContentSafe, APK: "https://repo.example.org/ext/apk/zeta+x.apk",
					Sources: []Source{{ID: -6001, Name: "Zeta", Lang: "en", URL: "https://zeta.example"}},
				},
				{
					Pkg: "org.example.ext.fr.gamma", Name: string([]rune(gamma)[:99]) + "…", Code: 7, Version: "2.0",
					Icon: "https://repo.example.org/ext/icon/org.example.ext.fr.gamma.png", Lib: "2",
					Langs: []string{"fr"}, Content: ContentSafe, APK: "https://repo.example.org/ext/apk/ext-fr.gamma-v2.0.apk",
					Sources: []Source{{ID: 3003, Name: "Gamma"}},
				},
			},
			Unparsed: []string{"org.example.ext.en.delta"},
			Bad:      BadEntries{Pkg: 3, Code: 2, Duplicate: 1, Source: 2},
		}},
		{"v2.json", Index{
			Format:  2,
			Name:    "Example Repo",
			Entries: 5,
			Packages: []Package{
				{
					Pkg: "org.example.ext.all.two", Name: "Two", Code: 5, Version: "1.6.5",
					Langs: []string{"en", "ja"}, Content: ContentMixed,
					Sources: []Source{
						{ID: 9002, Name: "Two", Lang: "en", URL: "https://two.example"},
						{ID: 9003, Name: "Two JP", Lang: "ja", URL: "https://two.example/ja"},
					},
				},
				{Pkg: "org.example.ext.en.four", Name: "Four", Code: 8, Version: "1.6.8", Content: ContentNSFW},
				{Pkg: "org.example.ext.en.three", Name: "Three", Code: 7, Version: "1.6.7", Content: ContentNSFW},
				{
					Pkg: "org.example.ext.es.one", Name: "One", Code: 106001, Version: "1.6.1",
					Langs: []string{"es"}, Content: ContentSafe,
					APK:  "https://repo.example.org/apk/ext-es.one-v1.6.1.apk",
					Icon: "https://repo.example.org/icon/one.png", Lib: "1.6",
					Sources: []Source{{ID: 9001, Name: "One", Lang: "es", URL: "https://one.example"}},
				},
			},
			Unparsed: []string{"org.example.ext.en.five"},
			Bad:      BadEntries{Code: 1, Content: 1},
		}},
		{"v1-stub.json", Index{
			Format:  1,
			Entries: 2,
			Packages: []Package{
				{
					Pkg: "org.example.notice.moved", Name: "Repository moved", Code: 1, Version: "1.0",
					Icon: "https://repo.example.org/ext/icon/org.example.notice.moved.png", Lib: "1",
					Langs: []string{"all"}, Content: ContentSafe, APK: "https://repo.example.org/ext/apk/notice-moved-v1.0.apk",
				},
				{
					Pkg: "org.example.notice.update", Name: "Update the app", Code: 1, Version: "1.0",
					Icon: "https://repo.example.org/ext/icon/org.example.notice.update.png", Lib: "1",
					Langs: []string{"all"}, Content: ContentSafe, APK: "https://repo.example.org/ext/apk/notice-update-v1.0.apk",
				},
			},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			t.Parallel()
			got := parseFile(t, tc.file)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Parse(%s)\n got %+v\nwant %+v", tc.file, got, tc.want)
			}
		})
	}
}

func TestParseInvalid(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, body string
		want       error // nil: any error that isn't a sentinel
	}{
		{"empty", "", ErrUnsupportedFormat},
		{"protobuf", "\x0a\x07Example\x12\x00", ErrUnsupportedFormat},
		{"string", `"index"`, ErrUnsupportedFormat},
		{"number", `12`, ErrUnsupportedFormat},
		{"bare object", `{}`, ErrUnsupportedFormat},
		{"error object", `{"message": "Not Found"}`, ErrUnsupportedFormat},
		{"empty extensionList without name", `{"extensionList": {}}`, ErrUnsupportedFormat},
		{"name not a string", `{"name": 1}`, ErrUnsupportedFormat},
		{"extensions not an array", `{"extensionList": {"extensions": {}}}`, ErrUnsupportedFormat},
		{"extensions null", `{"extensionList": {"extensions": null}}`, ErrUnsupportedFormat},
		{"extensionList not an object", `{"extensionList": []}`, ErrUnsupportedFormat},
		{"truncated array", `[{"pkg": "a.b", "code": 1}`, nil},
		{"truncated object", `{"extensionList": {"extensions": [`, nil},
		{"trailing data", `[] []`, nil},
		{"malformed entry", `[{"pkg": }]`, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := Parse(strings.NewReader(tc.body), indexURL)
			switch {
			case err == nil:
				t.Fatalf("Parse(%q) = nil error", tc.body)
			case tc.want != nil && !errors.Is(err, tc.want):
				t.Errorf("Parse(%q) = %v, want %v", tc.body, err, tc.want)
			case tc.want == nil && (errors.Is(err, ErrUnsupportedFormat) || errors.Is(err, ErrTooLarge)):
				t.Errorf("Parse(%q) = %v, want invalid json", tc.body, err)
			}
		})
	}
}

// entries is a v1 body of n bad entries, each an empty object.
func entries(n int) io.Reader {
	return io.MultiReader(strings.NewReader("[{}"), strings.NewReader(strings.Repeat(",{}", n-1)), strings.NewReader("]"))
}

// spaces is a v1 body of exactly size bytes: an empty array padded with whitespace.
func spaces(size int) io.Reader {
	return io.MultiReader(strings.NewReader("["), io.LimitReader(repeat(' '), int64(size-2)), strings.NewReader("]"))
}

type repeat byte

func (r repeat) Read(b []byte) (int, error) {
	for i := range b {
		b[i] = byte(r)
	}
	return len(b), nil
}

func TestParseLimits(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		body io.Reader
		want error
	}{
		{"20000 entries", entries(maxPackages), nil},
		{"20001 entries", entries(maxPackages + 1), ErrTooManyPackages},
		{"32 MiB", spaces(maxBody), nil},
		{"one byte over 32 MiB", spaces(maxBody + 1), ErrTooLarge},
		{"endless", io.MultiReader(strings.NewReader("["), repeat(' ')), ErrTooLarge},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := Parse(tc.body, indexURL)
			if !errors.Is(err, tc.want) || (tc.want == nil) != (err == nil) {
				t.Errorf("Parse = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestSourcesCapped(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	b.WriteString(`[{"pkg": "org.example.ext.all.many", "code": 1, "sources": [`)
	for i := range maxSources + 3 {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`{"id": "1", "lang": "en"}`)
	}
	b.WriteString(`]}]`)
	idx, err := Parse(strings.NewReader(b.String()), indexURL)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(idx.Packages[0].Sources); n != maxSources {
		t.Errorf("kept %d sources, want %d", n, maxSources)
	}
	if idx.Bad.Sources != 3 {
		t.Errorf("Bad.Sources = %d, want 3", idx.Bad.Sources)
	}
}

func TestLink(t *testing.T) {
	t.Parallel()
	long := "https://repo.example.org/" + strings.Repeat("a", maxLink-len("https://repo.example.org/"))
	cases := []struct {
		in   string
		want bool
	}{
		{"https://repo.example.org/apk/x.apk", true},
		{long, true},
		{long + "a", false},
		{"http://repo.example.org/apk/x.apk", false},
		{"https:///apk/x.apk", false},
		{"/apk/x.apk", false},
		{"https://repo.example.org/apk/x y.apk", false},
		{"https://repo.example.org/apk/x\ty.apk", false},
		{"https://repo.example.org/apk/x y.apk", false},
		{"https://repo.example.org/apk/x(1).apk", false},
		{"https://repo.example.org/apk/x).apk", false},
		{"https://repo.example.org/apk/<x>.apk", false},
		{"https://repo.example.org/apk/x\x00.apk", false},
		{"https://repo.example.org:bad/x.apk", false},
		{"https://user@repo.example.org/x.apk", false},
		{"https://user:pass@repo.example.org/x.apk", false},
		{"https://:443/x.apk", false},
		{"https://repo.example.org/x\u200b.apk", false},
		{"https://repo.example.org/x\u202e.apk", false},
		{"https://repo.example.org/x\u2028.apk", false},
		{"https://repo.example.org/x\u00ad.apk", false},
		{"https://repo.example.org/x\xff.apk", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := link(tc.in) != ""; got != tc.want {
			t.Errorf("link(%q) kept = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestV1Link(t *testing.T) {
	t.Parallel()
	cases := []struct {
		index, name, want string
	}{
		{"https://repo.example.org/ext/index.min.json", "a-v1.0.apk", "https://repo.example.org/ext/apk/a-v1.0.apk"},
		{"https://repo.example.org/index.min.json", "a_b+c.apk", "https://repo.example.org/apk/a_b+c.apk"},
		{"https://repo.example.org/ext/index.min.json#x", "a.apk", "https://repo.example.org/ext/apk/a.apk"},
		{"https://repo.example.org/ext/index.min.json", "../a.apk", ""},
		{"https://repo.example.org/ext/index.min.json", "a/b.apk", ""},
		{"https://repo.example.org/ext/index.min.json", ".apk", ""},
		{"https://repo.example.org/ext/index.min.json", "a.zip", ""},
		{"https://repo.example.org/ext/index.min.json", "https://elsewhere.example/a.apk", ""},
		{"http://repo.example.org/ext/index.min.json", "a.apk", ""},
		{"index.min.json", "a.apk", ""},
	}
	for _, tc := range cases {
		p := &parser{base: indexDir(tc.index)}
		if got := p.v1Link(tc.name); got != tc.want {
			t.Errorf("v1Link(%q, %q) = %q, want %q", tc.index, tc.name, got, tc.want)
		}
	}
}

func TestV1Icon(t *testing.T) {
	t.Parallel()
	p := &parser{base: indexDir("https://repo.example.org/ext/index.min.json")}
	if got, want := p.v1Icon("org.example.a"), "https://repo.example.org/ext/icon/org.example.a.png"; got != want {
		t.Errorf("v1Icon = %q, want %q", got, want)
	}
	for _, pkg := range []string{"", "../a", "a/b"} {
		if got := p.v1Icon(pkg); got != "" {
			t.Errorf("v1Icon(%q) = %q, want none", pkg, got)
		}
	}
	if got := (&parser{}).v1Icon("org.example.a"); got != "" {
		t.Errorf("v1Icon without an https index = %q, want none", got)
	}
}

func TestLib(t *testing.T) {
	t.Parallel()
	cases := []struct {
		v1, want string
	}{
		{"1.4.33", "1.4"},
		{"14.33", "14"},
		{"1.6.1", "1.6"},
		{"1.2.3.4", "1.2.3"},
		{"1", ""},
		{"", ""},
		{"1.4.x", "1.4"},
		{"a.1", ""},
		{"1000.1", ""},
		{"1..2", ""},
		{"1.2.3.4.5", ""},
		{"+1.2", ""},
	}
	for _, tc := range cases {
		if got := v1Lib(tc.v1); got != tc.want {
			t.Errorf("v1Lib(%q) = %q, want %q", tc.v1, got, tc.want)
		}
	}
	for _, s := range []string{"1.6", "16", "1.6.0", "999.999.999"} {
		if lib(s) != s {
			t.Errorf("lib(%q) refused", s)
		}
	}
	for _, s := range []string{"", "1.6.0.0", "1.", ".6", "1,6", "1.6 ", "1000", "v1.6"} {
		if lib(s) != "" {
			t.Errorf("lib(%q) kept", s)
		}
	}
}

func TestCleanText(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in, want string
	}{
		{"  Name  ", "Name"},
		{"Na\x00me\u0085\x7f", "Name"},
		{"\tName\n", "Name"},
		{"a\xffb", "a\ufffdb"},
		{"a\tb\nc  d\r\ne", "a b c d e"},
		{"a\u2028b\u2029c\u00a0d", "a b c d"},
		{"a\u202eb\u200bc\u00add\ufeff", "abcd"},
		{"\U0001F469\u200d\U0001F4BB", "\U0001F469\u200d\U0001F4BB"},
		{"\u200b\u200e", ""},
		{strings.Repeat("a", maxText-2) + " bcd", strings.Repeat("a", maxText-2) + "…"},
		{strings.Repeat("é", maxText), strings.Repeat("é", maxText)},
		{strings.Repeat("é", maxText+1), strings.Repeat("é", maxText-1) + "…"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := cleanText(tc.in); got != tc.want {
			t.Errorf("cleanText(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestLangRule(t *testing.T) {
	t.Parallel()
	given := []string{"EN", "pt-BR", "", "en_US", "zh-Hant", strings.Repeat("a", 21), strings.Repeat("a", 20), "fr ", "PT-br"}
	sources := make([]Source, 0, len(given))
	for _, l := range given {
		sources = append(sources, Source{Lang: l})
	}
	got := langs("en", sources)
	want := []string{"en", "pt-br", "zh-hant", strings.Repeat("a", 20)}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("langs = %q, want %q", got, want)
	}
}

func TestPkgRule(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in   string
		want bool
	}{
		{"org.example.ext.en.a_b", true},
		{strings.Repeat("a", 200), true},
		{strings.Repeat("a", 201), false},
		{"", false},
		{"a-b", false},
		{"a/b", false},
		{"a b", false},
		{"é", false},
	}
	for _, tc := range cases {
		if got := validPkg(tc.in); got != tc.want {
			t.Errorf("validPkg(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestDuplicatePkg(t *testing.T) {
	t.Parallel()
	body := `[{"pkg": "a.b", "code": 2, "version": "2"}, {"pkg": "a.b", "code": 5, "version": "5"},
		{"pkg": "a.b", "code": "x"}, {"pkg": "a.b", "code": 3, "version": "3"}]`
	idx, err := Parse(strings.NewReader(body), indexURL)
	if err != nil {
		t.Fatal(err)
	}
	if len(idx.Packages) != 1 || idx.Packages[0].Version != "5" || len(idx.Unparsed) != 0 {
		t.Errorf("Parse = %+v, want a.b at code 5 only", idx)
	}
	if want := (BadEntries{Duplicate: 2, Code: 1}); idx.Bad != want {
		t.Errorf("Bad = %+v, want %+v", idx.Bad, want)
	}
}

func TestParseV2Empty(t *testing.T) {
	t.Parallel()
	for _, body := range []string{
		`{"name": "Empty"}`, `{"name": "Empty", "extensionList": {}}`, "\xEF\xBB\xBF" + `{"name": "Empty"}`,
		`{"extensionList": {"extensions": []}, "name": "Empty"}`,
	} {
		idx, err := Parse(strings.NewReader(body), indexURL)
		if err != nil {
			t.Fatalf("Parse(%q): %v", body, err)
		}
		if want := (Index{Format: 2, Name: "Empty"}); !reflect.DeepEqual(idx, want) {
			t.Errorf("Parse(%q) = %+v, want %+v", body, idx, want)
		}
	}
}

func TestParseBOM(t *testing.T) {
	t.Parallel()
	idx, err := Parse(strings.NewReader("\xEF\xBB\xBF"+`[{"pkg": "a.b", "code": 1}]`), indexURL)
	if err != nil || len(idx.Packages) != 1 {
		t.Errorf("Parse with a BOM = %+v, %v", idx, err)
	}
}

func TestBadSourcesBounded(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	b.WriteString(`[{"pkg": "a.b", "code": 1, "sources": [`)
	for i := range maxBadSources + 10 {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`{"id": "x"}`)
	}
	b.WriteString(`, {"id": "1"}]}]`)
	idx, err := Parse(strings.NewReader(b.String()), indexURL)
	if err != nil {
		t.Fatal(err)
	}
	if want := (BadEntries{Source: maxBadSources, Sources: 11}); idx.Bad != want || len(idx.Packages[0].Sources) != 0 {
		t.Errorf("Bad = %+v, sources %d; want %+v, 0", idx.Bad, len(idx.Packages[0].Sources), want)
	}
}

// TestParseHugeSources: one entry with millions of sources is walked, not materialised. It
// measures the process's allocations, so it doesn't run in parallel.
//
//nolint:paralleltest // reads the process-wide allocation counters
func TestParseHugeSources(t *testing.T) {
	const n = 2_000_000
	body := `[{"pkg": "a.b", "code": 1, "sources": [{}` + strings.Repeat(",{}", n-1) + `]}]`
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	idx, err := Parse(strings.NewReader(body), indexURL)
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatal(err)
	}
	if want := (BadEntries{Source: maxBadSources, Sources: n - maxBadSources}); idx.Bad != want {
		t.Errorf("Bad = %+v, want %+v", idx.Bad, want)
	}
	mallocs, bytes := after.Mallocs-before.Mallocs, after.TotalAlloc-before.TotalAlloc
	t.Logf("%d bytes of body: %d allocations, %d bytes", len(body), mallocs, bytes)
	if mallocs > 20_000 || bytes > 8*uint64(len(body)) {
		t.Errorf("%d allocations, %d bytes for a %d-byte body", mallocs, bytes, len(body))
	}
}

func TestParseV2UnnamedList(t *testing.T) {
	t.Parallel()
	idx, err := Parse(strings.NewReader(`{"extensionList": {"extensions": []}}`), indexURL)
	if err != nil || !reflect.DeepEqual(idx, Index{Format: 2}) {
		t.Errorf("Parse = %+v, %v; want an empty v2 index", idx, err)
	}
}
