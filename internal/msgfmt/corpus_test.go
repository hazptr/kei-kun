package msgfmt

import (
	"encoding/json"
	"errors"
	"os"
	"sort"
	"testing"

	"golang.org/x/text/language"
)

// corpusEntry is one pattern of testdata/formatjs/corpus.json, which FormatJS either rejects
// (Err) or renders (R).
type corpusEntry struct {
	P   string `json:"p"`
	Err bool   `json:"err"`
	R   []struct {
		L string         `json:"l"`
		A map[string]any `json:"a"`
		W string         `json:"w"`
	} `json:"r"`
}

// TestFormatJSCorpus checks msgfmt against FormatJS (intl-messageformat with ignoreTag, generated
// by testdata/formatjs/gen.mjs): a pattern FormatJS rejects doesn't parse; one it accepts parses
// and renders the same, or is rejected as Unsupported.
func TestFormatJSCorpus(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile("testdata/formatjs/corpus.json")
	if err != nil {
		t.Fatal(err)
	}
	var corpus []corpusEntry
	if err := json.Unmarshal(data, &corpus); err != nil {
		t.Fatal(err)
	}
	if len(corpus) < 1000 {
		t.Fatalf("corpus has %d patterns", len(corpus))
	}
	locales := map[string]*Locale{}
	var accepted, unsupported, rejected int
	for _, e := range corpus {
		m, err := Parse(e.P)
		var perr *Error
		switch {
		case e.Err && err == nil:
			t.Errorf("Parse(%q) succeeded; FormatJS rejects it", e.P)
			continue
		case e.Err:
			rejected++
			continue
		case errors.As(err, &perr) && perr.Unsupported:
			unsupported++
			continue
		case err != nil:
			t.Errorf("Parse(%q): %v; FormatJS accepts it", e.P, err)
			continue
		}
		accepted++
		for _, r := range e.R {
			l := locales[r.L]
			if l == nil {
				l = NewLocale(language.MustParse(r.L))
				locales[r.L] = l
			}
			if got := l.Format(m, corpusArgs(r.A)); got != r.W {
				t.Errorf("%s %q with %v = %q, FormatJS %q", r.L, e.P, r.A, got, r.W)
			}
		}
	}
	t.Logf("%d accepted, %d unsupported, %d rejected", accepted, unsupported, rejected)
}

func corpusArgs(values map[string]any) []Arg {
	args := make([]Arg, 0, len(values))
	for name, v := range values {
		args = append(args, Arg{Name: name, Value: v})
	}
	sort.Slice(args, func(i, j int) bool { return args[i].Name < args[j].Name })
	return args
}
