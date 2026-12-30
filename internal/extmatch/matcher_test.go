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

// The two spellings a name is found by though no one typed it so: its last word's final s, and a
// version glued to it.
func TestFindSpellings(t *testing.T) {
	t.Parallel()
	exts := []Extension{
		{Pkg: "scans", Names: []string{"Example Scans"}},
		{Pkg: "scan", Names: []string{"Sample Scan"}},
		{Pkg: "both1", Names: []string{"Twin Toon"}},
		{Pkg: "both2", Names: []string{"Twin Toons"}},
		{Pkg: "one", Names: []string{"Nightmanga"}},
		{Pkg: "manhwa", Names: []string{"Blue Manhwas"}},
		{Pkg: "manhua", Names: []string{"Red Manhua"}},
		{Pkg: "comic", Names: []string{"Green Comics"}},
		{Pkg: "longer", Names: []string{"Example Scans Reader"}},
		{Pkg: "middle", Names: []string{"Scans of Night"}},
		{Pkg: "other", Names: []string{"Quiet Reader"}},
		{Pkg: "many1", Names: []string{"Many Scans"}},
		{Pkg: "many2", Names: []string{"Many Scans"}},
		{Pkg: "many3", Names: []string{"Many Scans"}},
		{Pkg: "many4", Names: []string{"Many Scans"}},
		{Pkg: "many5", Names: []string{"Many"}},
		{Pkg: "ign1", Names: []string{"Hidden Scans"}},
		{Pkg: "ign2", Names: []string{"Hidden"}},
		{Pkg: "ign3", Names: []string{"Secret Toon"}},
		{Pkg: "digits", Names: []string{"Reader2.0"}},
		{Pkg: "number", Names: []string{"Night 24"}},
		{Pkg: "words", Names: []string{"Lone Manga"}},
		{Pkg: "word", Names: []string{"LoneMangas"}},
		{Pkg: "mute", Names: []string{"Mute Scan"}},
		{Pkg: "loud", Names: []string{"Mute Scans"}},
		{Pkg: "pair", Names: []string{"Pair Toon", "Pair Toons"}},
	}
	m := New(exts, []string{"hidden scan", "Secret Toons", "Mute Scan", "Pair Toons"})
	for _, tt := range []struct {
		text string
		want []string
	}{
		{"example scan is down", []string{"scans"}},
		{"ExampleScan is down", []string{"scans"}},
		{"sample scans, samplescans", []string{"scan"}},
		{"twin toon", []string{"both1"}},
		{"twintoons", []string{"both2"}},
		{"nightmangas", []string{"one"}},
		{"blue manhwa", []string{"manhwa"}},
		{"red manhuas", []string{"manhua"}},
		{"green comic", []string{"comic"}},
		{"example scans reader", []string{"longer"}},
		{"example scan reader", []string{"scans"}}, // the last word only
		{"scan of night", nil},
		{"quiet readers", nil},
		{"example scanss", nil},
		{"many scan", nil}, // four extensions: ambiguous in both spellings, and "Many" isn't meant
		{"many", []string{"many5"}},
		{"hidden scan, hidden scans, hiddenscan, hiddenscans", nil},
		{"secret toon, secret toons", nil},
		{"Examplescans1.4.24", []string{"scans"}},
		{"example scan1.6", []string{"scans"}},
		{"quiet reader1.6.3 fails", []string{"other"}},
		{"quiet reader16", nil}, // no dot: not a version
		{"reader2.0", []string{"digits"}},
		{"Reader 2.0", []string{"digits"}},
		{"night24", []string{"number"}},
		{"lone manga", []string{"words"}},
		{"lone mangas", []string{"word"}}, // spelled so by one extension: the other isn't meant
		{"mute scan, mutescan", nil},
		{"mute scans", []string{"loud"}}, // ignoring one name leaves another extension's
		{"mutescans", []string{"loud"}},
		{"pair toon, pair toons", nil}, // one extension's two names
	} {
		if got := m.Find(tt.text); !slices.Equal(got, tt.want) {
			t.Errorf("Find(%q) = %q, want %q", tt.text, got, tt.want)
		}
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
	f.Add("the Fuzz Name", "Fuzzname", "")
	f.Add("ᾳ Fuzz\nfuzz-name source", "Fuzzname", "")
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
				return strings.Contains(padded, " "+f+" ") || containsSplit(padded, f)
			}) {
				t.Fatalf("Find(%q) = %q: no form of %q in %q", text, got, p, padded)
			}
		}
	})
}

// containsSplit reports whether the words of padded, one space around each, hold f written as 2 to
// maxSplit words.
func containsSplit(padded, f string) bool {
	ws := strings.Fields(padded)
	for i := range ws {
		for j := i + 2; j <= min(i+maxSplit, len(ws)); j++ {
			if strings.Join(ws[i:j], "") == f {
				return true
			}
		}
	}
	return false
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

// TestScreen: a part of a screen's line names an extension only as a whole, a language or version
// at its end aside; the words of a longer line don't.
func TestScreen(t *testing.T) {
	t.Parallel()
	m := New([]Extension{
		{Pkg: "a", Names: []string{"Example Scans"}},
		{Pkg: "b", Names: []string{"Other Toon", "abc"}},
		{Pkg: "c", Names: []string{"Shared"}},
		{Pkg: "d", Names: []string{"Shared"}},
		{Pkg: "e", Names: []string{"Common"}},
		{Pkg: "f", Names: []string{"LOUD TOON"}},
		{Pkg: "g", Names: []string{"Twice"}},
		{Pkg: "h", Names: []string{"TWICE"}},
		{Pkg: "i", Names: []string{"例えば漫画"}},
	}, []string{"Common"})
	for _, tt := range []struct {
		lines []string
		want  []string
	}{
		{[]string{"Ongoing • Example Scans (EN)"}, []string{"a"}},
		{[]string{"Ongoing·EXAMPLE-SCANS [pt-BR] "}, []string{"a"}},
		{[]string{"ExampleScans"}, []string{"a"}},
		{[]string{"Éxample scan"}, []string{"a"}},
		{[]string{"Examplescans1.4.24"}, []string{"a"}},
		{[]string{"Example Scans v1.4.24 (EN)"}, []string{"a"}},
		{[]string{"x", "Other Toons", "Example Scans", "Example Scans"}, []string{"b", "a"}},
		{[]string{"Shared"}, []string{"c", "d"}},
		{[]string{"Read at Example Scans", "Example Scans 12", "Example", "abc", "Common", "• ·", ""}, nil},
		{[]string{"Example", "Scans"}, nil},
		// Capitals on a line of their own are lettering, unless the name is written so.
		{[]string{"EXAMPLE SCANS", "EXAMPLESCANS", "ÉXAMPLE SCAN", "ＥＸＡＭＰＬＥ ＳＣＡＮＳ"}, nil},
		{[]string{"EXAMPLE SCANS (en)", "EXAMPLE SCANS v1.4.24"}, nil},
		{[]string{"EXAMPLE SCANs"}, []string{"a"}},
		{[]string{"ONGOING • EXAMPLE SCANS"}, []string{"a"}},
		{[]string{"• EXAMPLE SCANS"}, []string{"a"}},
		{[]string{"EXAMPLE SCANS", "Other Toon"}, []string{"b"}},
		{[]string{"LOUD TOON"}, []string{"f"}},
		{[]string{"LOUDTOONS (EN)"}, []string{"f"}},
		{[]string{"Loud Toon"}, []string{"f"}},
		{[]string{"TWICE"}, []string{"g", "h"}}, // shared: which one isn't guessed
		{[]string{"例えば漫画"}, []string{"i"}},
	} {
		if got := m.Screen(tt.lines); !slices.Equal(got, tt.want) {
			t.Errorf("Screen(%q) = %q, want %q", tt.lines, got, tt.want)
		}
	}
	if got := (*Matcher)(nil).Screen([]string{"x"}); got != nil {
		t.Errorf("nil matcher %q", got)
	}
}

// TestOutside: a name counts unless the text has it as, or within, one of the other matcher's.
func TestOutside(t *testing.T) {
	t.Parallel()
	m := New([]Extension{{Pkg: "one", Names: []string{"Example"}}, {Pkg: "two", Names: []string{"Example Scans Extra"}}}, nil)
	other := New([]Extension{{Pkg: "x", Names: []string{"Example Scans"}}}, []string{"Sample"})
	for text, want := range map[string]string{
		"Example is down":             "one",
		"Example Scans is down":       "",
		"example scan, and Example":   "one",
		"Example Scans Extra is down": "two",
	} {
		if got := strings.Join(m.FindOutside(text, other), " "); got != want {
			t.Errorf("FindOutside(%q) = %q, want %q", text, got, want)
		}
	}
	ignored := New([]Extension{{Pkg: "s", Names: []string{"Sample"}}}, nil)
	if got := ignored.FindOutside("Sample", other); len(got) != 0 {
		t.Errorf("an ignored name: %v", got)
	}
	if got := ignored.ScreenOutside([]string{"Sample (EN)"}, other); len(got) != 0 {
		t.Errorf("an ignored name on a screen: %v", got)
	}
	if got := strings.Join(m.ScreenOutside([]string{"Example (EN)", "Example Scans"}, other), " "); got != "one" {
		t.Errorf("ScreenOutside = %q", got)
	}
	if got := strings.Join(m.ScreenOutside([]string{"Example"}, nil), " "); got != "one" {
		t.Errorf("without another: %q", got)
	}
}
