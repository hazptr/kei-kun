package search

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestSearchCols(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, pkgName, pkg string
		sources            []string
		key                string
		keys               []string
		search             string
	}{
		{
			"plain", "Example Scans", "eu.example.en.examplescans",
			[]string{"Example Scans", "Example Scans"},
			"example scans",
			[]string{"example scans", "examplescans", "eu.example.en.examplescans"},
			" example scans examplescans | examplescans example scans",
		},
		{
			"app prefix and accents", "Aniyomi: Café Mangá", "eu.example.all.cafe",
			[]string{"Café FR", "Mirror"},
			"aniyomi cafe manga",
			[]string{"aniyomi cafe manga", "aniyomicafemanga", "cafe manga", "cafemanga", "eu.example.all.cafe"},
			" aniyomi cafe manga aniyomicafemanga cafemanga | cafe fr cafefr mirror",
		},
		{
			"no name", "", "eu.example.x", nil,
			"eu example x",
			[]string{"eu example x", "euexamplex", "eu.example.x"},
			" eu example x euexamplex | x",
		},
		{
			"full width and case", "ＥＸＡＭＰＬＥ", "eu.Example.EN.e",
			[]string{"ex-ample"},
			"example",
			[]string{"example", "eu.example.en.e"},
			" example | e ex ample example",
		},
	}
	for _, c := range cases {
		got := NewCols(c.pkgName, c.pkg, c.sources)
		if got.NameKey != c.key || !slices.Equal(got.Keys, c.keys) || got.Search != c.search {
			t.Errorf("%s: NewCols = %+v, want %q %q %q", c.name, got, c.key, c.keys, c.search)
		}
	}
}

func TestSearchColsBounds(t *testing.T) {
	t.Parallel()
	sources := make([]string, 0, 500)
	for i := range 500 {
		sources = append(sources, fmt.Sprintf("Example Source Number %d Translations", i))
	}
	// ﷺ (U+FDFA) is 18 letters after NFKC: a 100-rune name of it normalises past MaxKey.
	long := strings.Repeat("ﷺ", 100)
	got := NewCols(long, "eu.example.long", sources)
	if len(got.Search) > MaxSearch {
		t.Errorf("search %d bytes, want at most %d", len(got.Search), MaxSearch)
	}
	for _, k := range got.Keys {
		if len(k) > MaxKey {
			t.Errorf("key of %d bytes kept", len(k))
		}
	}
	if !slices.Contains(got.Keys, "eu.example.long") || !strings.Contains(got.Search, Sep+" long") {
		t.Errorf("pkg left out: %q %q", got.Keys, got.Search[:min(len(got.Search), 80)])
	}
	small := NewCols("Example", "eu.example.e", sources)
	if len(small.Search) > MaxSearch || !strings.Contains(small.Search, " translations") || strings.Contains(small.Search, " 499 ") {
		t.Errorf("sources not bounded: %d bytes", len(small.Search))
	}
}

func TestSearchWords(t *testing.T) {
	t.Parallel()
	if got := Words("  Café-scans  CAFE x "); !slices.Equal(got, []string{"cafe", "scans", "x"}) {
		t.Errorf("Words = %q", got)
	}
	if got := Words(strings.Repeat("a b c d e f g h i j k l m n o p q r s t u v w x y z ", 2)); len(got) != MaxQueryWords {
		t.Errorf("Words kept %d words, want %d", len(got), MaxQueryWords)
	}
	if got := Words("?? !!"); len(got) != 0 {
		t.Errorf("Words = %q, want none", got)
	}
}
