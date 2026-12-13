package i18n

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/language"

	"github.com/hazptr/kei-kun/internal/msgfmt"
)

// The marks the pseudo-locale's printer writes (ADR 0007 §10), so a test can tell the text of a
// message from its arguments and from text that bypassed the catalog: an argument's rendered
// value between ArgStart and ArgEnd, a Rendered argument (a nested message) between NestedStart
// and NestedEnd, and each message between "⟦" and "⟧".
const (
	ArgStart    = ''
	ArgEnd      = ''
	NestedStart = ''
	NestedEnd   = ''
)

// Rendered is a message already rendered by a Printer, passed as an argument of another message
// rendered by the same Printer. It prints as it is; the pseudo-locale marks it as a nested
// message, checked as one, rather than as an argument.
type Rendered string

const (
	// The accented forms of a–z and A–Z, in order: each letter has its own, so the pseudo-locale
	// reads back.
	accentedLower = "åƀçðéƒĝĥîĵķļɱñöþǫŕŝţûṽŵẋýž"
	accentedUpper = "ÅƁÇÐÉƑĜĤÎĴĶĻṀÑÖÞǪŔŜŢÛṼŴẊÝŽ"
	// The marks around each pseudo-locale message.
	msgOpen  = '⟦'
	msgClose = '⟧'
	// argMark stands for an argument, or a nested message, in text joined across one, so a span
	// of markup around it ("<@{user}>") is seen whole.
	argMark = string(ArgStart) + string(ArgEnd)
)

// The text kept as written in every locale (ADR 0007 §1, §10), as regular expressions; mark is
// an argument, so one can stand inside markup ("<t:{ts}:R>"): argMark, or for Markup its name
// between ArgStart and ArgEnd.
const (
	mark     = `\x{E000}[^\x{E000}-\x{E003}]*\x{E001}`
	snowflk  = `(?:[0-9]+|` + mark + `)`
	cmdName  = `(?:[-_\p{Ll}\p{Lo}\p{N}]{1,32}|` + mark + `)`
	noMsg    = `\x{27E6}\x{27E7}` // ⟦ and ⟧
	markupRE = `<@[!&]?` + snowflk + `>` + `|<#` + snowflk + `>` +
		`|<t:(?:-?[0-9]+|` + mark + `)(?::[tTdDfFR])?>` +
		`|<a?:(?:[A-Za-z0-9_~]{2,32}|` + mark + `):` + snowflk + `>` +
		`|</` + cmdName + `(?: ` + cmdName + `){0,2}:` + snowflk + `>` +
		`|@everyone|@here` +
		`|https?://[^\s\p{Z}<>)*` + noMsg + `]+`
	codeRE  = "```[^`" + noMsg + "]*```" + "|`[^`\n" + noMsg + "]+`"
	identRE = `\b[A-Za-z0-9]+(?:_[A-Za-z0-9]+)+\b`
	valueRE = `\b[0-9][A-Za-z0-9]*\b`
)

// discordMarkup matches what Discord renders itself, in any language: mentions (<@1>, <@!1>,
// <@&1>, <#1>), timestamps (<t:1:R>), custom emoji, slash-command mentions (</ban:1>),
// @everyone, @here and URLs.
var discordMarkup = regexp.MustCompile(markupRE)

// stayEnglish matches the text the pseudo-locale keeps inside a message: discordMarkup, code
// spans and blocks, identifiers and codes joined by "_" (not_found), and values starting with a
// digit (1d12h, 42ms).
var stayEnglish = regexp.MustCompile(markupRE + "|" + codeRE + "|" + identRE + "|" + valueRE)

// markupTokens matches discordMarkup and code spans and blocks.
var markupTokens = regexp.MustCompile(markupRE + "|" + codeRE)

// Markup lists, in order, the Discord markup (mentions, timestamps, custom emoji, command
// mentions, @everyone, @here, URLs) and the code spans and blocks in text: the text that stays as
// written in every locale, which a translation keeps as English has it (ADR 0007 §9). An
// argument in text is ArgStart, its name (or nothing) and ArgEnd, so markup around one
// ("<@{user}>") is matched whole.
func Markup(text string) []string {
	return markupTokens.FindAllString(text, -1)
}

// Pseudo is the printer for the pseudo-locale en-XA (ADR 0007 §10), built from the English
// catalog in memory and never shipped: each message's text accented ("Ŝĥåðöŵ ɱöðé") outside
// stayEnglish and wrapped in ⟦…⟧, its placeholders, plurals and selects kept; each rendered
// argument between ArgStart and ArgEnd (those marks inside a value become U+FFFD), and a
// Rendered one between NestedStart and NestedEnd instead. A message the catalog lacks renders
// its pattern (or its ID) without ⟦…⟧, so Leftover reports it. For tests.
func (c *Catalog) Pseudo() *Printer {
	en := c.byTag["en"]
	format := msgfmt.NewLocale(language.Make(pseudo)).WrapArgs(wrapArg)
	m := &messages{format: format, byID: make(map[string]*msgfmt.Message, len(en.byID))}
	for id, msg := range en.byID {
		m.byID[id] = pseudoMessage(msg)
	}
	return &Printer{chain: []*messages{m}, english: format, formats: en.formats}
}

func wrapArg(value any, text string) string {
	if _, nested := value.(Rendered); nested {
		return string(NestedStart) + text + string(NestedEnd)
	}
	return string(ArgStart) + strings.Map(func(r rune) rune {
		if r >= ArgStart && r <= NestedEnd {
			return utf8.RuneError
		}
		return r
	}, text) + string(ArgEnd)
}

// pseudoMessage is msg in the pseudo-locale: accented, wrapped in ⟦…⟧.
func pseudoMessage(msg *msgfmt.Message) *msgfmt.Message {
	return accentMessage(msg).Surround(string(msgOpen), string(msgClose))
}

// accentMessage is msg with its letters outside stayEnglish accented. Each sequence of text and
// placeholders is seen on its own: markup spanning a plural or select boundary isn't kept
// (MarkupAcrossCases).
func accentMessage(msg *msgfmt.Message) *msgfmt.Message {
	table := []rune(accentedLower + accentedUpper)
	return msg.MapText(func(texts []string) []string { return accentRun(texts, table) })
}

// accentRun accents the texts between one sequence's placeholders, seen joined by argMark.
func accentRun(texts []string, table []rune) []string {
	joined := strings.Join(texts, argMark)
	keep := newSpans(stayEnglish, joined)
	out := make([]string, len(texts))
	at := 0
	for i, t := range texts {
		var b strings.Builder
		for j := range len(t) { // bytewise: only ASCII letters change, other bytes pass as they are
			c := t[j]
			switch {
			case keep.in(at + j):
				b.WriteByte(c)
			case c >= 'a' && c <= 'z':
				b.WriteRune(table[c-'a'])
			case c >= 'A' && c <= 'Z':
				b.WriteRune(table[26+c-'A'])
			default:
				b.WriteByte(c)
			}
		}
		out[i] = b.String()
		at += len(t) + len(argMark)
	}
	return out
}

// Leftover lists, in order, the text in output of the Pseudo printer that didn't come from the
// catalog. Argument spans are skipped. Outside any ⟦…⟧ (at the top, and inside a nested
// message's marks) every run of characters other than white space and discordMarkup is
// reported: a literal, a missing message (its ID or English pattern), a number or an emoji
// written by code. Inside ⟦…⟧ each run of three or more ASCII letters outside stayEnglish is
// reported: English the catalog's text doesn't account for.
//
// It doesn't catch English of one or two letters inside a message, English written as
// stayEnglish text inside one (a code span, an identifier joined by "_"), anything inside an
// argument (user content and values), nor a nested message passed as a plain string instead of
// Rendered. A mark left unclosed runs to the end of output.
func Leftover(output string) []string {
	sc := scanner{s: output}
	sc.level(false, -1)
	slices.SortStableFunc(sc.found, func(a, b found) int { return a.at - b.at })
	words := make([]string, 0, len(sc.found))
	for _, f := range sc.found {
		words = append(words, f.text)
	}
	if len(words) == 0 {
		return nil
	}
	return words
}

type found struct {
	at   int
	text string
}

// scanner splits output into levels: the top and each nested message's inside are outside a
// message, each ⟦…⟧ is inside one. Each level's text has argMark for every argument and for
// every level within it.
type scanner struct {
	s     string
	i     int
	found []found
}

// level reads up to closer (or the end), with the levels within it, and checks its text. at
// holds each byte's offset in the output.
func (sc *scanner) level(inside bool, closer rune) {
	var b strings.Builder
	var at []int
	write := func(text string, from int) {
		b.WriteString(text)
		for k := range len(text) {
			at = append(at, from+k)
		}
	}
	for sc.i < len(sc.s) {
		start := sc.i
		r, n := utf8.DecodeRuneInString(sc.s[sc.i:])
		sc.i += n
		switch r {
		case closer:
			sc.check(b.String(), at, inside)
			return
		case ArgStart:
			sc.skipArg()
			write(argMark, start)
		case msgOpen:
			sc.level(true, msgClose)
			write(argMark, start)
		case NestedStart:
			sc.level(false, NestedEnd)
			write(argMark, start)
		case ArgEnd:
			write(string(utf8.RuneError), start) // a stray end, not a mark
		default:
			write(sc.s[start:sc.i], start)
		}
	}
	sc.check(b.String(), at, inside)
}

// skipArg reads past the end of an argument whose start was just read.
func (sc *scanner) skipArg() {
	depth := 1
	for sc.i < len(sc.s) && depth > 0 {
		r, n := utf8.DecodeRuneInString(sc.s[sc.i:])
		sc.i += n
		switch r {
		case ArgStart:
			depth++
		case ArgEnd:
			depth--
		}
	}
}

// check reports a level's leftovers: inside a message, runs of three or more ASCII letters
// outside stayEnglish; outside, runs of anything but white space, argMark and discordMarkup.
func (sc *scanner) check(text string, at []int, inside bool) {
	allowed := discordMarkup
	if inside {
		allowed = stayEnglish
	}
	keep := newSpans(allowed, text)
	start := -1
	flush := func(end int) {
		if start >= 0 && (!inside || end-start >= 3) {
			sc.found = append(sc.found, found{at: at[start], text: text[start:end]})
		}
		start = -1
	}
	for i := 0; i < len(text); {
		r, n := utf8.DecodeRuneInString(text[i:])
		switch {
		case keep.in(i) || !counts(r, inside):
			flush(i)
		case start < 0:
			start = i
		}
		i += n
	}
	flush(len(text))
}

// counts reports whether r, outside the kept spans, is part of a leftover: an ASCII letter
// inside a message, anything but white space and argMark outside one.
func counts(r rune, inside bool) bool {
	if inside {
		return isLetter(r)
	}
	return !unicode.IsSpace(r) && r != ArgStart && r != ArgEnd
}

func isLetter(r rune) bool { return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') }

// spans are a pattern's matches in a text, asked about at increasing offsets.
type spans [][]int

func newSpans(re *regexp.Regexp, text string) *spans {
	s := spans(re.FindAllStringIndex(text, -1))
	return &s
}

// in reports whether byte i is inside a match; i never decreases between calls.
func (s *spans) in(i int) bool {
	for len(*s) > 0 && (*s)[0][1] <= i {
		*s = (*s)[1:]
	}
	return len(*s) > 0 && (*s)[0][0] <= i
}
