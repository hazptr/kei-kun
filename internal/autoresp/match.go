package autoresp

import (
	"cmp"
	"errors"
	"regexp"
	"regexp/syntax"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/disgoorg/snowflake/v2"
	"golang.org/x/text/unicode/norm"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
)

// The matcher (ADR 0023): pure decisions over compiled rules and one message's text.

const (
	// maxInsts bounds one regex's compiled instructions, maxTotalInsts all enabled rules' together:
	// RE2's time is the text's length times the instructions, so they bound a message's cost.
	maxInsts      = 1000
	maxTotalInsts = 10_000
)

// matchOrder is the order rules are tried in: the more specific match type first.
func matchOrder() []Match {
	return []Match{MatchExact, MatchStartsWith, MatchWord, MatchContains, MatchRegex}
}

// matcher is a compiled pattern. Safe for concurrent use.
type matcher struct {
	kind       Match
	ignoreCase bool
	literal    string         // every type but regex: in NFC, folded when ignoreCase
	re         *regexp.Regexp // regex
	insts      int            // re's compiled instructions
}

// compile makes the matcher of pattern, or the refusal: an unknown type, a blank pattern, and for a
// regex one that doesn't compile (with the engine's reason), one over maxInsts, one that matches
// the empty text (it would answer every message), and a group named as a placeholder or by a number.
func compile(kind Match, pattern string, ignoreCase bool) (matcher, core.Msg) {
	switch {
	case !slices.Contains(matchOrder(), kind):
		return matcher{}, msgTypeInvalid()
	case strings.TrimSpace(pattern) == "":
		return matcher{}, msgPatternEmpty()
	case kind == MatchRegex:
		return compileRegex(pattern, ignoreCase)
	}
	lit := norm.NFC.String(pattern)
	if kind == MatchExact || kind == MatchWord {
		lit = strings.TrimSpace(lit)
	}
	if ignoreCase {
		lit = fold(lit)
	}
	return matcher{kind: kind, ignoreCase: ignoreCase, literal: lit}, core.Msg{}
}

func compileRegex(pattern string, ignoreCase bool) (matcher, core.Msg) {
	// Parsed as typed first, so the engine's reason quotes nothing the editor didn't type.
	if _, err := syntax.Parse(pattern, syntax.Perl); err != nil {
		return matcher{}, msgPatternInvalid(reason(err))
	}
	expr := pattern
	if ignoreCase {
		expr = "(?i)" + expr
	}
	tree, err := syntax.Parse(expr, syntax.Perl)
	if err != nil {
		return matcher{}, msgPatternInvalid(reason(err))
	}
	prog, err := syntax.Compile(tree.Simplify())
	if err != nil {
		return matcher{}, msgPatternInvalid(reason(err))
	}
	if n := len(prog.Inst); n > maxInsts {
		return matcher{}, msgPatternComplex(n, maxInsts)
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return matcher{}, msgPatternInvalid(reason(err))
	}
	if re.MatchString("") {
		return matcher{}, msgPatternMatchesEmpty()
	}
	for _, n := range re.SubexpNames() {
		if n == keyUser || n == keyMention || n == keyChannel {
			return matcher{}, msgGroupReserved(n)
		}
		if n != "" && strings.Trim(n, "0123456789") == "" { // {1} is the first group, whatever its name
			return matcher{}, msgGroupNumber(n)
		}
	}
	return matcher{kind: MatchRegex, ignoreCase: ignoreCase, re: re, insts: len(prog.Inst)}, core.Msg{}
}

// reason is the engine's reason for refusing a pattern: "invalid or unsupported Perl syntax:
// (?=".
func reason(err error) string {
	if e, ok := errors.AsType[*syntax.Error](err); ok {
		return e.Code.String() + ": " + e.Expr
	}
	return err.Error()
}

// subject is a message's text as matchers compare it: normalised once per message, folded once
// when a rule ignores case.
type subject struct {
	text   string // in NFC
	folded string // fold(text); "" until asked
	head   string // what a regex reads: the first MaxSample characters of text
}

func newSubject(content string) subject {
	text := norm.NFC.String(content)
	return subject{text: text, head: firstChars(text, MaxSample)}
}

// firstChars is the first n characters of s. NFC can make a text three times as long, which would
// cost a regex three times the instructions the caps allow for.
func firstChars(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for i := range s {
		if n == 0 {
			return s[:i]
		}
		n--
	}
	return s
}

func (s *subject) forCase(ignore bool) string {
	if !ignore {
		return s.text
	}
	if s.folded == "" {
		s.folded = fold(s.text)
	}
	return s.folded
}

// match reports whether s matches.
func (m *matcher) match(s *subject) bool {
	if m.kind == MatchRegex {
		return m.re.MatchString(s.head)
	}
	text := s.forCase(m.ignoreCase)
	switch m.kind {
	case MatchExact:
		return strings.TrimSpace(text) == m.literal
	case MatchStartsWith:
		return strings.HasPrefix(text, m.literal)
	case MatchWord:
		return containsWord(text, m.literal)
	case MatchContains:
		return strings.Contains(text, m.literal)
	case MatchRegex:
	}
	return false
}

// containsWord reports whether word is in text with no letter, digit or _ of any script next to
// it.
func containsWord(text, word string) bool {
	for from := 0; ; {
		i := strings.Index(text[from:], word)
		if i < 0 {
			return false
		}
		start := from + i
		before, _ := utf8.DecodeLastRuneInString(text[:start])
		after, _ := utf8.DecodeRuneInString(text[start+len(word):])
		if !wordRune(before) && !wordRune(after) {
			return true
		}
		_, size := utf8.DecodeRuneInString(text[start:])
		from = start + size
	}
}

// wordRune reports whether r is part of a word; utf8.RuneError, a text's end, isn't.
func wordRune(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }

// iotaMark is U+0345, the combining iota subscript.
const iotaMark = '\u0345'

// fold is s with every character replaced by the smallest of its case variants (Unicode simple
// folding, as RE2's (?i)), so texts that differ in case only are equal. Never U+0345, a combining
// mark that is a variant of the letter iota: as one, iota would end a word.
func fold(s string) string {
	return strings.Map(func(r rune) rune {
		if r <= unicode.MaxASCII {
			if 'a' <= r && r <= 'z' {
				r -= 'a' - 'A'
			}
			return r
		}
		least := unicode.MaxRune
		for v := unicode.SimpleFold(r); ; v = unicode.SimpleFold(v) {
			if v != iotaMark {
				least = min(least, v)
			}
			if v == r {
				return least
			}
		}
	}, s)
}

// captures is what the regex captured in s, which matched; the zero captures for another type.
func (m *matcher) captures(s *subject) captures {
	if m.kind != MatchRegex {
		return captures{}
	}
	return captures{names: m.re.SubexpNames(), text: s.head, at: m.re.FindStringSubmatchIndex(s.head)}
}

// captures are a regex's groups in one match: group 0 is the whole match.
type captures struct {
	names []string // by group; "" for an unnamed one
	text  string
	image bool  // read in an image or a log: a value is cut to what an answer repeats
	at    []int // each group's start and end in text; -1 for one that took no part
}

// maxNumbered is the highest group a response can use by its number: {0} to {9}.
const maxNumbered = 9

func (c *captures) groups() int { return len(c.at) / 2 }

// value is group i's text, "" with took false when it took no part.
func (c *captures) value(i int) (v string, took bool) {
	if c.at[2*i] < 0 {
		return "", false
	}
	v = c.text[c.at[2*i]:c.at[2*i+1]]
	if c.image {
		v, _, _ = strings.Cut(strings.TrimSpace(v), "\n")
		v = discordfmt.Truncate(discordfmt.Plain(v), maxImageCapture)
	}
	return v, true
}

// lookup is the group the placeholder key names, by number ("0" to "9") or by name; ok is false
// for a key that is no group's.
func (c *captures) lookup(key string) (v string, ok bool) {
	if len(key) == 1 && key[0] >= '0' && key[0] <= '9' {
		if i := int(key[0] - '0'); i < c.groups() {
			v, _ = c.value(i)
			return v, true
		}
	}
	if key == "" || c.groups() == 0 {
		return "", false
	}
	if i := slices.Index(c.names, key); i > 0 {
		v, _ = c.value(i)
		return v, true
	}
	return "", false
}

// rule is one enabled rule, compiled.
type rule struct {
	matcher
	id          int64
	name        string
	answer      answer
	onlyIn      []snowflake.ID
	notIn       []snowflake.ID
	notFor      []snowflake.ID // roles
	reply       bool
	deleteMatch bool
	cooldown    time.Duration
	showExt     bool
	readImages  bool
	readLogs    bool
	image       imageMatcher // set with readImages or readLogs
}

// place is where a message was posted and by whom: its channel, a thread's parent (0: no thread),
// whether the cache knew the channel (a thread's parent included), and the author's roles.
type place struct {
	channel, parent snowflake.ID
	known           bool
	roles           []snowflake.ID
}

func (p place) in(ids []snowflake.ID) bool {
	return slices.Contains(ids, p.channel) || p.parent != 0 && slices.Contains(ids, p.parent)
}

// allowed reports whether r answers in p, which a role of the author it is not for keeps it from
// like a channel. A channel the cache lacks may be a thread under a
// channel r must not answer in, so a rule with a not-in list doesn't answer there.
func (r *rule) allowed(p place) bool {
	if len(r.notIn) > 0 && (!p.known || p.in(r.notIn)) {
		return false
	}
	if r.keptFrom(p) {
		return false
	}
	return len(r.onlyIn) == 0 || p.in(r.onlyIn)
}

// keptFrom reports whether the author has a role r is not for.
func (r *rule) keptFrom(p place) bool {
	return slices.ContainsFunc(r.notFor, func(id snowflake.ID) bool { return slices.Contains(p.roles, id) })
}

// ruleset is every enabled rule in match order. Never changed once published.
type ruleset struct {
	rules  []*rule
	images int      // how many of rules read images
	logs   int      // how many read logs
	total  int      // stored rules, disabled ones too
	bad    []string // names of enabled rules that no longer compile, skipped
	// cooldowns are every stored rule's, by ID: a reload ends the running ones of a changed rule.
	cooldowns map[int64]time.Duration
}

// build compiles the enabled ones of rows, which are oldest first.
func build(rows []stored) *ruleset {
	set := &ruleset{total: len(rows), cooldowns: make(map[int64]time.Duration, len(rows))}
	for i := range rows {
		r := &rows[i]
		set.cooldowns[r.ID] = r.Cooldown
		if !r.Enabled {
			continue
		}
		m, refusal := compile(r.MatchType, r.Pattern, r.IgnoreCase)
		if refused(refusal) {
			set.bad = append(set.bad, r.Name)
			continue
		}
		var im imageMatcher
		if r.ReadImages || r.ReadLogs {
			if im, refusal = compileImage(r.MatchType, r.Pattern); refused(refusal) {
				set.bad = append(set.bad, r.Name)
				continue
			}
		}
		if r.ReadImages {
			set.images++
		}
		if r.ReadLogs {
			set.logs++
		}
		set.rules = append(set.rules, &rule{
			matcher: m, id: r.ID, name: r.Name, answer: answer{text: r.Response, tag: r.TagID}, onlyIn: r.OnlyIn, notIn: r.NotIn, notFor: r.NotForRoles,
			reply: r.Reply, deleteMatch: r.DeleteMessage, cooldown: r.Cooldown,
			showExt: r.ShowExtension, readImages: r.ReadImages, readLogs: r.ReadLogs, image: im,
		})
	}
	order := matchOrder()
	slices.SortStableFunc(set.rules, func(a, b *rule) int {
		return cmp.Compare(slices.Index(order, a.kind), slices.Index(order, b.kind))
	})
	return set
}

// find is the first rule allowed in p that matches s; nil for none.
func (set *ruleset) find(s *subject, p place) *rule {
	for _, r := range set.rules {
		if r.allowed(p) && r.match(s) {
			return r
		}
	}
	return nil
}

// refused reports whether a refusal is set: the zero Msg is none.
func refused(m core.Msg) bool { return m.ID != "" || m.Pattern != "" }
