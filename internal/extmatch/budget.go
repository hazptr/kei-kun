package extmatch

import (
	"strings"
	"unicode"
)

// The bounds of a catalog a Matcher is built from (ADR 0011 §8, amended in the slice 7 review):
// they bound the matcher's memory, so a catalog applies them while it reads, never after.
const (
	// MaxCatalog is the most extensions: ADR 0010's cap on one index.
	MaxCatalog = 20_000
	// MaxCatalogWords is the most words of the names' forms, a multi-word name's joined form
	// counting as one.
	MaxCatalogWords = 100_000
	// MaxCatalogBytes is the most bytes of the names as given and their forms, as Normalize
	// gives them: a catalog keeps the one, a Matcher the other.
	MaxCatalogBytes = 4 << 20
)

// Budget counts what names cost a Matcher against MaxCatalogWords and MaxCatalogBytes, for a
// catalog reading names one at a time. Not safe for concurrent use.
type Budget struct {
	n            *Normalizer
	buf          []byte
	words, bytes int
}

// NewBudget returns an empty Budget.
func NewBudget() *Budget { return &Budget{n: NewNormalizer()} }

// Cost is name normalised (two names are the same name when their keys are equal) and what it
// would cost: its forms' words, and the bytes of the name and its forms. A name too short to
// match (fewer than MinLetters letters and digits) costs nothing: New drops it, so a catalog
// leaves it out.
func (b *Budget) Cost(name string) (key string, words, bytes int) {
	b.buf = b.n.Append(b.buf[:0], name)
	key = string(b.buf)
	letters := 0
	for _, r := range key {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			letters++
		}
	}
	if letters < MinLetters {
		return key, 0, 0
	}
	spaces := strings.Count(key, " ")
	if spaces == 0 {
		return key, 1, len(name) + len(key)
	}
	// The forms split a glued version off its word: a space more than key.
	split := len(gluedVersion.FindAllIndex(b.n.nfc, -1))
	spaces += split
	return key, spaces + 2, len(name) + 2*(len(key)+split) - spaces
}

// Charge adds a Cost; false, adding nothing, when it would pass MaxCatalogWords or
// MaxCatalogBytes.
func (b *Budget) Charge(words, bytes int) bool {
	if b.words+words > MaxCatalogWords || b.bytes+bytes > MaxCatalogBytes {
		return false
	}
	b.words += words
	b.bytes += bytes
	return true
}
