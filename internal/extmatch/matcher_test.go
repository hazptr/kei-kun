package extmatch

import (
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// fixture is a catalog of invented extensions covering each matching rule.
func fixture() []Extension {
	return []Extension{
		{Pkg: "a.examplescans", Names: Names("Exampleapp: Example Scans", nil)},
		{Pkg: "b.example", Names: []string{"Example"}},
		{Pkg: "c.samplereader", Names: []string{"Sample Comics Reader"}},
		{Pkg: "d.samplecomics", Names: []string{"Sample Comics"}},
		{Pkg: "e.readerplus", Names: []string{"Comics Reader Plus"}},
		{Pkg: "f.short", Names: []string{"Ex", "Abc", "A B C"}},
		{Pkg: "g.abcd", Names: []string{"AB CD"}},
		{Pkg: "h.shared1", Names: []string{"Shared Name"}},
		{Pkg: "h.shared2", Names: []string{"Shared Name"}},
		{Pkg: "h.shared3", Names: []string{"shared-name"}},
		{Pkg: "h.shared4", Names: []string{"SHARED NAME"}},
		{Pkg: "i.trio1", Names: []string{"Trio Name"}},
		{Pkg: "i.trio2", Names: []string{"Trio Name"}},
		{Pkg: "i.trio3", Names: []string{"Trio Name"}},
		{Pkg: "j.common", Names: []string{"Common Word", "Rare Sample"}},
		{Pkg: "k.cafe", Names: []string{"Café Noir"}},
		{Pkg: "l.moon", Names: []string{"Ｍｏｏｎ Ｌｉｇｈｔ"}},
		{Pkg: "m.joined", Names: []string{"Joinedname"}},
		{Pkg: "n.strasse", Names: []string{"Straße Comics"}},
		{Pkg: "o.oneword", Names: []string{"Oneword"}},
		{Pkg: "o.twoword", Names: []string{"One Word"}},
		{Pkg: "p.shared", Names: []string{"Shared"}},
		{Pkg: "q.common", Names: []string{"Common"}},
		{Pkg: "r.rarejoined", Names: []string{"Rare Joined"}},
	}
}

func TestFind(t *testing.T) {
	t.Parallel()
	m := New(fixture(), []string{"COMMON-word", "", "x", "Rarejoined"})
	tests := []struct {
		name, text string
		want       []string
	}{
		{"multi-word", "Example Scans is down", []string{"a.examplescans"}},
		{"one word", "example is down", []string{"b.example"}},
		{"joined form", "examplescans is down", []string{"a.examplescans"}},
		{"joined form, mixed case", "ExampleScans is down", []string{"a.examplescans"}},
		{"joined name doesn't split", "joined name is down", nil},
		{"joined name whole", "joinedname is down", []string{"m.joined"}},
		{"punctuation is a boundary", "re-example. down", []string{"b.example"}},
		{"name across a line break", "example\nscans", []string{"a.examplescans"}},
		{"no partial word", "examples unexampled exampleX", nil},
		{"digit is a word letter", "example2", nil},
		{"longest wins", "sample comics reader plus", []string{"c.samplereader"}},
		{"shorter inside longer", "Sample Comics Reader", []string{"c.samplereader"}},
		{"shorter alone", "sample comics", []string{"d.samplecomics"}},
		{"overlap, longer later", "comics reader plus", []string{"e.readerplus"}},
		{"order of appearance", "sample comics, then example scans", []string{"d.samplecomics", "a.examplescans"}},
		{"named twice once", "example and example", []string{"b.example"}},
		{"accent composed", "CAFÉ NOIR", []string{"k.cafe"}},
		{"accent decomposed", "cafe\u0301 noir", []string{"k.cafe"}},
		{"accent left out", "cafe noir", []string{"k.cafe"}},
		{"full-width text", "ｅｘａｍｐｌｅ　ｓｃａｎｓ", []string{"a.examplescans"}},
		{"full-width name", "moon light", []string{"l.moon"}},
		{"case folding", "STRASSE comics", []string{"n.strasse"}},
		{"short names dropped", "ex abc a b c", nil},
		{"four letters over words", "ab cd and abcd", []string{"g.abcd"}},
		{"ambiguous dropped", "shared name and sharedname", nil},
		{"three owners kept", "trio name", []string{"i.trio1", "i.trio2", "i.trio3"}},
		{"ignored", "common word, commonword", nil},
		{"ignored blocks a shorter name", "common word is down", nil},
		{"shorter name alone", "common is down", []string{"q.common"}},
		{"ambiguous blocks a shorter name", "shared name is down", nil},
		{"shorter name of ambiguous alone", "shared is down", []string{"p.shared"}},
		{"ignored joined form drops the name", "rare joined, rarejoined", nil},
		{"joiners inside a name", "exam\u200dple sc\u200cans", []string{"a.examplescans"}},
		{"other name of an ignored one", "rare sample", []string{"j.common"}},
		{"one word and joined form share", "oneword", []string{"o.oneword", "o.twoword"}},
		{"two words only the multi-word name", "one word", []string{"o.twoword"}},
		{"app prefix not a name", "exampleapp", nil},
		{"empty", "", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := m.Find(tt.text); !slices.Equal(got, tt.want) {
				t.Errorf("Find(%q) = %q, want %q", tt.text, got, tt.want)
			}
		})
	}
}

func TestFindZero(t *testing.T) {
	t.Parallel()
	var nilMatcher *Matcher
	if got := nilMatcher.Find("example"); got != nil {
		t.Errorf("nil Matcher found %q", got)
	}
	if got := (&Matcher{}).Find("example"); got != nil {
		t.Errorf("zero Matcher found %q", got)
	}
	if got := New(nil, nil).Find("example"); got != nil {
		t.Errorf("empty Matcher found %q", got)
	}
}

func FuzzFind(f *testing.F) {
	for _, s := range []string{
		"", "example scans", "examplescans", "Sample Comics Reader Plus", "cafe\u0301 noir",
		"ｅｘａｍｐｌｅ", "STRAẞE comics", "\xff example \xfe", "example\u0301", "oneword one word",
	} {
		f.Add(s, "Exampleapp: Fuzz Name", "Common Word")
	}
	f.Add("fuzz name", "Fuzz Name", "fuzzname")
	f.Add("shared name", "Shared Name", "")
	f.Fuzz(func(t *testing.T, text, name, ignore string) {
		exts := append(fixture(), Extension{Pkg: "z.fuzz", Names: Names(name, []string{name})})
		ignores := []string{"Common Word", ignore}
		got := New(exts, ignores).Find(text)
		surviving := oracle(exts, ignores)
		padded := " " + Normalize(text) + " "
		for i, p := range got {
			if slices.Contains(got[:i], p) {
				t.Fatalf("Find(%q) = %q: %q twice", text, got, p)
			}
			if !slices.ContainsFunc(surviving[p], func(f string) bool {
				return strings.Contains(padded, " "+f+" ")
			}) {
				t.Fatalf("Find(%q) = %q: no form of %q in %q", text, got, p, padded)
			}
		}
	})
}

// oracle lists each package's forms that survive the rules, computed apart from New.
func oracle(exts []Extension, ignore []string) map[string][]string {
	long := func(joined string) bool {
		return utf8.RuneCountInString(strings.Map(func(r rune) rune {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				return r
			}
			return -1
		}, joined)) >= MinLetters
	}
	ignored := map[string]bool{}
	for _, s := range ignore {
		if j := strings.ReplaceAll(Normalize(s), " ", ""); long(j) {
			ignored[j] = true
		}
	}
	owners := map[string]map[string]bool{}
	byPkg := map[string][]string{}
	for _, e := range exts {
		for _, n := range e.Names {
			key := Normalize(n)
			joined := strings.ReplaceAll(key, " ", "")
			if !long(joined) || ignored[joined] {
				continue
			}
			for _, f := range []string{key, joined} {
				if owners[f] == nil {
					owners[f] = map[string]bool{}
				}
				owners[f][e.Pkg] = true
				byPkg[e.Pkg] = append(byPkg[e.Pkg], f)
			}
		}
	}
	out := map[string][]string{}
	for p, fs := range byPkg {
		for _, f := range fs {
			if len(owners[f]) <= MaxShared {
				out[p] = append(out[p], f)
			}
		}
	}
	return out
}
