package extrepos

import (
	"cmp"
	"slices"
	"strings"

	"github.com/hazptr/kei-kun/internal/extmatch"
)

// Bounds of a package's search columns (/ext, ADR 0010's lookup amendment): a name's words take
// at most maxSearchName bytes of search, the source and pkg words fill it to maxSearch; a key
// over maxKey bytes (NFKC can lengthen a 100-rune name many times) isn't kept, so the GIN index
// over keys stays far under Postgres's entry limit.
const (
	maxSearchName = 1024
	maxSearch     = 2048
	maxKey        = 1024
)

// searchSep separates search's name words from its other words: never in a normalised word,
// which holds letters, digits and marks only.
const searchSep = " |"

// searchCols are a package's search columns.
type searchCols struct {
	NameKey string   `json:"name_key"`
	Keys    []string `json:"keys"`
	Search  string   `json:"search"`
}

// newSearchCols are the search columns of a package named name (cmp.Or(name, pkg) shown) with
// sources named sourceNames:
//   - NameKey: the shown name, normalised (extmatch.Normalize);
//   - Keys: the name and, for a v1 "App: Name", the part after the prefix (extmatch.Names),
//     normalised, a multi-word one also with its words joined (as extmatch matches it), and the
//     pkg lower-cased; each once;
//   - Search: " <word> <word> | <word> …": the words of the name forms and their joined forms,
//     then those of the pkg's last segment, and of the source names with their joined forms,
//     each once per side, bounded by maxSearchName and maxSearch (later source words left out).
func newSearchCols(name, pkg string, sourceNames []string) searchCols {
	shown := cmp.Or(name, pkg)
	key := extmatch.Normalize(shown)
	names := extmatch.Names(shown, nil)
	forms := make([]string, 0, 1+len(names))
	forms = append(forms, key)
	for _, n := range names {
		forms = append(forms, extmatch.Normalize(n))
	}
	return searchCols{NameKey: key, Keys: searchKeys(forms, pkg), Search: searchText(forms, pkg, sourceNames)}
}

// searchKeys are the keys of a package with the normalised name forms forms: each form, a
// multi-word one also joined, each once, none empty or over maxKey; then the pkg lower-cased.
func searchKeys(forms []string, pkg string) []string {
	keys := make([]string, 0, 2*len(forms)+1)
	add := func(k string) {
		if k != "" && len(k) <= maxKey && !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	for _, f := range forms {
		add(f)
		add(strings.ReplaceAll(f, " ", ""))
	}
	// The pkg always last, even when a name form is the same: autocomplete ranks the keys
	// before it as names.
	return append(keys, strings.ToLower(pkg))
}

// searchText is the search column of a package with the normalised name forms forms: the
// forms' words and joined forms within maxSearchName, searchSep, then the words of the pkg's last
// segment and the source names' words and joined forms within maxSearch.
func searchText(forms []string, pkg string, sourceNames []string) string {
	w := searchWriter{seen: map[string]bool{}}
	for _, f := range forms {
		if !w.form(f, maxSearchName) {
			break
		}
	}
	w.b.WriteString(searchSep)
	clear(w.seen)
	// The pkg's last segment first: it is short and always kept (the rest is a namespace every
	// package of a repository shares, matched as a prefix of the pkg instead); the source names
	// fill what is left, a name repeated as given (one per language, often) normalised once.
	if !w.words(strings.Fields(extmatch.Normalize(pkg[strings.LastIndexByte(pkg, '.')+1:])), maxSearch) {
		return w.b.String()
	}
	done := map[string]bool{}
	for _, n := range sourceNames {
		if done[n] {
			continue
		}
		done[n] = true
		if !w.form(extmatch.Normalize(n), maxSearch) {
			break
		}
	}
	return w.b.String()
}

// searchWriter writes search words, each once per side, while the text stays within a limit.
type searchWriter struct {
	b    strings.Builder
	seen map[string]bool
}

// word writes " "+word unless written; false when it would pass limit bytes.
func (w *searchWriter) word(word string, limit int) bool {
	if w.seen[word] {
		return true
	}
	if w.b.Len()+1+len(word) > limit {
		return false
	}
	w.seen[word] = true
	w.b.WriteByte(' ')
	w.b.WriteString(word)
	return true
}

// words writes each of ws; false at the first that doesn't fit.
func (w *searchWriter) words(ws []string, limit int) bool {
	for _, word := range ws {
		if !w.word(word, limit) {
			return false
		}
	}
	return true
}

// form writes a normalised name's words and, for several, the words joined.
func (w *searchWriter) form(f string, limit int) bool {
	ws := strings.Fields(f)
	return w.words(ws, limit) && (len(ws) < 2 || w.word(strings.Join(ws, ""), limit))
}

// searchWords are the words of a typed query as matched: extmatch's words, each once, in order,
// at most maxQueryWords.
func searchWords(typed string) []string {
	var out []string
	for _, w := range strings.Fields(extmatch.Normalize(typed)) {
		if !slices.Contains(out, w) {
			out = append(out, w)
		}
		if len(out) == maxQueryWords {
			break
		}
	}
	return out
}
