package autoresp

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/imagetext"
)

// The matcher for the text read in an image or a log (ADR 0028 §5). A reader loses spaces, accents and
// punctuation and breaks a phrase over two lines, so word and contains compare letters and digits
// only; no wrong letter is forgiven.

const (
	// minImagePattern is how many letters and digits a word or contains pattern needs to be looked
	// for in images and logs: a short one is on every screen.
	minImagePattern = 8
	// maxImageCapture is how many characters of a capture an answer to a file repeats.
	maxImageCapture = 100
)

// imageMatcher is a pattern as looked for in images and logs. Safe for concurrent use.
type imageMatcher struct {
	kind    Match
	literal string         // word, contains: reduced
	re      *regexp.Regexp // regex, ignoring case
}

// compileImage makes the image matcher of a pattern that compiled, or the refusal: a match type for
// whole messages (a screen always holds other text) or a pattern too short.
func compileImage(kind Match, pattern string) (imageMatcher, core.Msg) {
	switch kind {
	case MatchRegex:
		m, msg := compileRegex(pattern, true)
		return imageMatcher{kind: kind, re: m.re}, msg
	case MatchWord, MatchContains:
	case MatchExact, MatchStartsWith:
		return imageMatcher{}, msgImagesType()
	default:
		return imageMatcher{}, msgTypeInvalid()
	}
	lit := reduce(norm.NFC.String(pattern)).text
	if utf8.RuneCountInString(lit) < minImagePattern {
		return imageMatcher{}, msgImagesPatternShort(minImagePattern)
	}
	return imageMatcher{kind: kind, literal: lit}, core.Msg{}
}

// imageSubject is an image's or a log's text as image matchers compare it.
type imageSubject struct {
	text    string // the lines joined, in NFC
	head    string // what a regex reads, as a message's
	reduced reduced
}

func newImageSubject(lines []imagetext.Line) imageSubject {
	texts := make([]string, len(lines))
	for i, l := range lines {
		texts[i] = l.Text
	}
	text := norm.NFC.String(strings.Join(texts, "\n"))
	return imageSubject{text: text, head: firstChars(text, MaxSample), reduced: reduce(text)}
}

// reduced is a text's letters and digits: compatibility forms and accents taken apart, marks
// dropped, in upper case.
type reduced struct {
	text string
	// from and to are, for each byte of text, where the character it comes from starts and ends in
	// the text reduced, the dropped marks after it included.
	from, to []int
}

func reduce(s string) reduced {
	var b strings.Builder
	b.Grow(len(s))
	out := reduced{from: make([]int, 0, len(s)), to: make([]int, 0, len(s))}
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		end := i + size
		if unicode.IsMark(r) { // part of the character before it
			for j := len(out.to) - 1; j >= 0 && out.to[j] == i; j-- {
				out.to[j] = end
			}
		}
		parts := s[i:end]
		if r >= utf8.RuneSelf {
			parts = norm.NFKD.String(parts)
		}
		for _, p := range parts {
			if !unicode.IsLetter(p) && !unicode.IsDigit(p) {
				continue
			}
			n, _ := b.WriteRune(unicode.ToUpper(p)) // a strings.Builder never fails
			for range n {
				out.from, out.to = append(out.from, i), append(out.to, end)
			}
		}
		i = end
	}
	out.text = b.String()
	return out
}

// match reports whether s matches.
func (m *imageMatcher) match(s *imageSubject) bool {
	if m.kind == MatchRegex {
		return m.re.MatchString(s.head)
	}
	for at := 0; ; {
		i := strings.Index(s.reduced.text[at:], m.literal)
		if i < 0 {
			return false
		}
		start := at + i
		if m.stands(s, start, start+len(m.literal)) {
			return true
		}
		_, size := utf8.DecodeRuneInString(s.reduced.text[start:])
		at = start + size
	}
}

// stands reports whether the literal found at [start, end) of the reduced text ends where it does in
// the text read too: a digit at either end has no other digit next to it ("error 40" isn't in
// "error 403"), and a word nothing a word is made of.
func (m *imageMatcher) stands(s *imageSubject, start, end int) bool {
	before, _ := utf8.DecodeLastRuneInString(s.text[:s.reduced.from[start]])
	after, _ := utf8.DecodeRuneInString(s.text[s.reduced.to[end-1]:])
	if m.kind == MatchWord && (wordRune(before) || wordRune(after)) {
		return false
	}
	first, _ := utf8.DecodeRuneInString(m.literal)
	last, _ := utf8.DecodeLastRuneInString(m.literal)
	inNumber := unicode.IsDigit(first) && unicode.IsDigit(before) || unicode.IsDigit(last) && unicode.IsDigit(after)
	return !inNumber
}

// captures is what the regex captured in s, which matched, each cut to what an answer repeats; the
// zero captures for another type.
func (m *imageMatcher) captures(s *imageSubject) captures {
	if m.kind != MatchRegex {
		return captures{}
	}
	return captures{names: m.re.SubexpNames(), text: s.head, at: m.re.FindStringSubmatchIndex(s.head), image: true}
}

// reads reports whether r reads the files from from posted in p.
func (r *rule) reads(from imagetext.Source, p place) bool {
	on := r.readImages
	if from == imagetext.FromLog {
		on = r.readLogs
	}
	return on && r.allowed(p)
}

// reads reports whether any rule reads the files from from posted in p.
func (set *ruleset) reads(from imagetext.Source, p place) bool {
	return slices.ContainsFunc(set.rules, func(r *rule) bool { return r.reads(from, p) })
}

// findIn is the first rule that reads files from from in p and matches s, one's text; nil for none.
func (set *ruleset) findIn(from imagetext.Source, s *imageSubject, p place) *rule {
	for _, r := range set.rules {
		if r.reads(from, p) && r.image.match(s) {
			return r
		}
	}
	return nil
}
