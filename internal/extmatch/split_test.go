package extmatch

import (
	"slices"
	"testing"
)

// A one-word name written as several words is found only where the text shows that a name is meant.
func TestFindSplit(t *testing.T) {
	t.Parallel()
	exts := []Extension{
		{Pkg: "reader", Names: []string{"MangaExample"}},
		{Pkg: "scans", Names: []string{"SampleScans"}},
		{Pkg: "four", Names: []string{"QuietRiverStoneReader"}},
		{Pkg: "digits", Names: []string{"Sample42"}},
		{Pkg: "count", Names: []string{"90Manga"}},
		{Pkg: "all", Names: []string{"AllToons"}},
		{Pkg: "read", Names: []string{"ReadComics"}},
		{Pkg: "top", Names: []string{"TopWebtoon"}},
		{Pkg: "latest", Names: []string{"OnlineScans"}},
		{Pkg: "short", Names: []string{"QZScans"}},
		{Pkg: "article", Names: []string{"MyBanda"}},
		{Pkg: "sample", Names: []string{"Sample"}},
		{Pkg: "one", Names: []string{"NightReader"}},
		{Pkg: "two", Names: []string{"Night Reader"}},
		{Pkg: "ign1", Names: []string{"HiddenReader"}},
		{Pkg: "ign2", Names: []string{"SecretReader"}},
		{Pkg: "ign3", Names: []string{"Hidden"}},
		{Pkg: "many1", Names: []string{"ManyReader"}},
		{Pkg: "many2", Names: []string{"ManyReader"}},
		{Pkg: "many3", Names: []string{"ManyReader"}},
		{Pkg: "many4", Names: []string{"ManyReader"}},
		{Pkg: "cafe", Names: []string{"CaféLibre"}},
		{Pkg: "long", Names: []string{"MangaExample Plus"}},
	}
	m := New(exts, []string{"Hidden Reader", "secretreader"})
	for _, tt := range []struct {
		text string
		want []string
	}{
		// A capital on each word.
		{"I get this in Manga Example, help", []string{"reader"}},
		{"Manga-Example and Manga_Example", []string{"reader"}},
		{"Quiet River Stone Reader is down", []string{"four"}},
		{"Sample 42 is down", []string{"digits"}},
		{"is Café Libre down", []string{"cafe"}},
		{"is Ｃafe\u0301 Libre down", []string{"cafe"}},
		{"Manga Example", []string{"reader"}},
		{"Manga example is down", nil},
		{"manga example is down", nil},
		{"MANGA EXAMPLE IS DOWN", nil},
		{"HELP\nMANGA EXAMPLE\nis down", nil},
		{"HELP\nManga Example", []string{"reader"}},
		{"MANGA EXAMPLE IS GONE pls help", nil},
		{"MANGA EXAMPLE is down", []string{"reader"}},
		{"I read Manga. Example is down", nil},
		{"I read Manga\nExample is down", nil},
		{"Manga (Example)", nil},
		// "extension", "ext" or "source" beside them.
		{"the manga example extension is down", []string{"reader"}},
		{"extension manga example", []string{"reader"}},
		{"Source: manga example", []string{"reader"}},
		{"the \"manga example\" ext", []string{"reader"}},
		{"the manga example 1.4.2 extension", []string{"reader"}},
		{"the manga example (EN) extension", []string{"reader"}},
		{"the manga example v1.4.2 [pt-BR] source", []string{"reader"}},
		{"manga example (EN). Source is down", nil},
		{"manga example 12 sources", nil},
		{"for my band a source that works", nil},
		{"manga example. Extension is down", nil},
		{"which source, manga example", nil},
		{"no source\nmanga example", nil},
		{"the manga example extensions", nil},
		// A last word only a group's name ends in.
		{"sample scans is down", []string{"scans"}},
		{"sample scan is down", []string{"scans"}},
		{"qz scans is down", nil},
		{"QZ Scans is down", []string{"short"}},
		{"the online scans are blurry", nil},
		// Everyday words name nothing.
		{"All Toons are gone", nil},
		{"all toons gone", nil},
		{"a read comics extension", nil},
		{"top webtoon source", nil},
		{"I lost 90 Manga", nil},
		{"alltoons is down", []string{"all"}},
		// Precedence.
		{"Night Reader is down", []string{"two"}},
		{"nightreader is down", []string{"one", "two"}},
		{"Manga Example Plus is down", []string{"long"}},
		{"Hidden Reader, the secret reader extension", nil},
		{"hidden is down", []string{"ign3"}},
		{"Many Reader is down", nil},
		{"Quiet River Stone Rea Der is down", nil}, // five words
	} {
		if got := m.Find(tt.text); !slices.Equal(got, tt.want) {
			t.Errorf("Find(%q) = %q, want %q", tt.text, got, tt.want)
		}
	}
}
