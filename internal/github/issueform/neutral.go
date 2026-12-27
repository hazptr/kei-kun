package issueform

import (
	"cmp"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark/parser"
	"golang.org/x/text/unicode/norm"

	"github.com/hazptr/kei-kun/internal/discordfmt"
)

// gap is the zero-width space that breaks what it stands in. Members can't type one: clean drops it.
const gap = "\u200b"

// maxPasses bounds how often an answer is read to settle its structure. Each pass ends what the last
// one uncovered; text that needs more was made to.
const maxPasses = 6

// maxHeading is how much of a label is compared, in characters.
const maxHeading = 100

// neutraliser makes what members typed harmless on GitHub (ADR 0026 §6). A gap keeps the text as it
// looks; only what a page can't show whole changes.
type neutraliser struct {
	parser parser.Parser
	labels []string // as a script would search for them
	keys   []string // as a reader would take them for a section's: headingKey
}

func newNeutraliser(f *Form) *neutraliser {
	n := &neutraliser{parser: newParser()}
	for i := range f.Elements {
		e := &f.Elements[i]
		if e.Type == Markdown {
			continue
		}
		for _, label := range []string{oneLine(e.Label), plain(e.Label)} {
			if label = start(label, maxHeading); label != "" && !slices.Contains(n.labels, label) {
				n.labels = append(n.labels, label)
			}
		}
		if key := start(headingKey(plain(e.Label)), maxHeading); key != "" {
			n.keys = append(n.keys, key)
		}
	}
	return n
}

// start is the first n characters of s.
func start(s string, n int) string {
	for i := range s {
		if n == 0 {
			return s[:i]
		}
		n--
	}
	return s
}

// headingKey is s as headings are compared: the letters and digits it shows, whatever their case or
// width.
func headingKey(s string) string {
	return strings.Map(func(r rune) rune {
		if (!unicode.IsLetter(r) && !unicode.IsDigit(r)) || !shows(r) {
			return -1
		}
		return unicode.ToLower(r)
	}, norm.NFKC.String(s))
}

// answer is s, a Markdown answer, neutralised: nothing in it mentions, refers to or closes anything,
// and it stays in its section.
func (n *neutraliser) answer(s string) string {
	raw := n.raw(s)
	s = raw
	for range maxPasses {
		r := n.read(s)
		if fixes := r.fixes; len(fixes) > 0 {
			s = apply(s, fixes)
			continue
		}
		out := apply(s, r.breaks())
		if after := n.read(out); len(after.fixes) == 0 && len(after.breaks()) == 0 {
			return out
		}
		break
	}
	return n.flat(raw)
}

// flat is s with everything broken, code included, so that no parser finds structure in it: for text
// that doesn't settle.
func (n *neutraliser) flat(s string) string {
	s = n.raw(s)
	b := breaker{src: s, linkless: true, all: true}
	return apply(s, b.text(0, len(s)))
}

// title is a title, neutralised. GitHub renders no Markdown there but code.
func (n *neutraliser) title(s string) string {
	s = n.raw(strings.TrimSpace(oneLine(clean(s))))
	b := breaker{src: s}
	return apply(s, b.text(0, len(s)))
}

// rendered is s, for a code block of language: math is no code to GitHub.
func (n *neutraliser) rendered(s, language string) string {
	if isMath(language) {
		return n.flat(s)
	}
	return n.raw(s)
}

// name is a username for a code span: one line, no backtick.
func (n *neutraliser) name(s string) string {
	return strings.TrimSpace(n.raw(strings.ReplaceAll(discordfmt.Plain(s), "`", "")))
}

// reporter is r as the issue names them, the ID in code so that it can't read as a commit; "" without one.
func (n *neutraliser) reporter(r *Reporter) string {
	username := n.name(r.Username)
	if username == "" {
		return ""
	}
	by := " by "
	if name := n.name(r.Name); name != "" && name != username {
		by += "`" + name + "` · "
	}
	id := strconv.FormatUint(r.ID, 10)
	return by + "[`" + username + "`](https://discord.com/users/" + id + ") · ID `" + id + "`"
}

// isMath reports whether a code block of info is math.
func isMath(info string) bool {
	words := strings.Fields(info)
	return len(words) > 0 && strings.EqualFold(words[0], "math")
}

var (
	// markStart is a filing's mark.
	markStart = regexp.MustCompile(`(?i)<(!--\s*filing:)`)
	// slashCommand is a line that is a command to a bot; a path isn't.
	slashCommand = regexp.MustCompile(`(?m)^([\t\p{Zs}]*/)([A-Za-z][\w-]*(?:[^\w/.\-]|$))`)
	// workflowCommand is a line that is a command to GitHub Actions, once a workflow logs it.
	workflowCommand = regexp.MustCompile(`(?mi)^([\t\p{Zs}]*:)(:(?:add-mask|add-matcher|add-path|debug|echo|` +
		`endgroup|error|group|notice|remove-matcher|save-state|set-env|set-output|stop-commands|warning)\b)`)
	hashSpace = regexp.MustCompile(`#[\t\p{Zs}]+`)
)

// raw breaks what a script finds in an issue's source, in code too: the heading of one of the form's
// sections, a filing's mark, commands.
func (n *neutraliser) raw(s string) string {
	s = markStart.ReplaceAllString(s, "<"+gap+"$1")
	s = slashCommand.ReplaceAllString(s, "$1"+gap+"$2")
	s = workflowCommand.ReplaceAllString(s, "$1"+gap+"$2")
	s = strings.ReplaceAll(s, "##[", "##"+gap+"[")
	var edits []edit
	for _, m := range hashSpace.FindAllStringIndex(s, -1) {
		if slices.ContainsFunc(n.labels, func(label string) bool { return startsWith(s[m[1]:], label) }) {
			edits = append(edits, insert(m[0]+1))
		}
	}
	return apply(s, edits)
}

// startsWith reports whether s starts with prefix, ignoring case.
func startsWith(s, prefix string) bool {
	return strings.EqualFold(start(s, utf8.RuneCountInString(prefix)), prefix)
}

// span is a range of a text.
type span struct{ from, to int }

// edit replaces a range of a text.
type edit struct {
	span
	text string
}

// insert is a gap at a place.
func insert(at int) edit { return edit{span{at, at}, gap} }

// apply is s with edits, which don't overlap; two at one place are one.
func apply(s string, edits []edit) string {
	slices.SortStableFunc(edits, func(a, b edit) int { return cmp.Or(cmp.Compare(a.from, b.from), cmp.Compare(a.to, b.to)) })
	edits = slices.Compact(edits)
	var b strings.Builder
	at := 0
	for _, e := range edits {
		b.WriteString(s[at:e.from] + e.text)
		at = e.to
	}
	b.WriteString(s[at:])
	return b.String()
}

// breaker finds what to break in src.
type breaker struct {
	src      string
	linkless bool // no address links: what is in one is text too
	all      bool // structure too: tags, fences, addresses, links, headings
}

// text are the edits that leave no mention, reference or character reference in src[from:to], which is
// neither code nor a link.
func (b *breaker) text(from, to int) []edit {
	var edits []edit
	broken := from // where an address ends that is broken as text: none starts in it
	for i := from; i < to; {
		if i >= broken {
			e, end, stays := b.address(i, to)
			if stays {
				edits = append(edits, e...)
				i = end
				continue
			}
			broken = end
		}
		if n := b.hash(i, to); n > 0 {
			for at := i + 6; at < i+n; at += 6 {
				edits = append(edits, insert(at))
			}
			i += n
			continue
		}
		if b.splits(i) || (b.all && b.joins(i)) {
			edits = append(edits, insert(i+1))
		}
		if b.all && b.opens(i) {
			edits = append(edits, insert(i))
		}
		i++
	}
	return edits
}

// closedBrackets are brackets that every parser closes, such as those around a log's level.
var closedBrackets = regexp.MustCompile(`\[[\w .:-]*\]`)

// address handles an address without markup at i, which ends at end, i when there is none: one GitHub
// links stays, a reference is written anew, and any other is to be broken as text.
func (b *breaker) address(i, to int) (edits []edit, end int, stays bool) {
	end = bareEnd(b.src[:to], i)
	if b.linkless || end == i {
		return nil, i, false
	}
	// Nothing links after an open bracket, and whether one is still open parsers differ on.
	open := strings.Contains(closedBrackets.ReplaceAllString(b.above(i), ""), "[")
	where, anew := lookUp(b.src[i:end], false)
	if where != reference {
		// To GitHub the address may have started before what ended the last one here.
		run := b.src[strings.LastIndexAny(b.src[:i], " \t\n<")+1 : end]
		return nil, end, where == elsewhere && !open && !embedding.MatchString(run)
	}
	if open {
		b := breaker{src: anew, linkless: true}
		anew = apply(anew, b.text(0, len(anew)))
	}
	if anew != b.src[i:end] {
		edits = []edit{{span{i, end}, anew}}
	}
	return edits, end, true
}

// hash is the length of the run of hexadecimal digits at i that may be a commit's, else 0. GitHub knows
// none after a "/", so paths stay.
func (b *breaker) hash(i, to int) int {
	if !isHex(b.src[i]) || isHex(b.at(i-1)) || (b.at(i-1) == '/' && !b.splits(i-1)) {
		return 0
	}
	n := 1
	for i+n < to && isHex(b.src[i+n]) {
		n++
	}
	if n < 7 || n > 40 {
		return 0
	}
	return n
}

// above is the text before i in its block, and more where that isn't plain: from the last empty line on.
func (b *breaker) above(i int) string {
	return b.src[strings.LastIndex(b.src[:i], "\n\n")+1 : i]
}

// at is the byte at i, 0 outside.
func (b *breaker) at(i int) byte {
	if i < 0 || i >= len(b.src) {
		return 0
	}
	return b.src[i]
}

// splits reports whether a gap belongs after the byte at i: between a sign and the name or number it
// makes a mention, a reference or a character of. A backslash after it may vanish. An "@" right after a
// letter or digit is an email's or a version's: GitHub mentions nobody there. A "$" before a backtick
// starts a formula, where no code or link stays one.
func (b *breaker) splits(i int) bool {
	next := b.at(i + 1)
	switch b.src[i] {
	case '@':
		return (isAlnum(next) || strings.IndexByte(`_-\`, next) >= 0) && !isAlnum(b.at(i-1))
	case '#':
		return isDigit(next) || next == '\\' || b.at(i-1) == '&'
	case '&':
		return isAlnum(next) || next == '#'
	case '$':
		return next == '`'
	case '-', '/':
		return b.numbers(i)
	default:
		return false
	}
}

// numbers reports whether the "-" or "/" at i stands between a number and what makes a reference of it.
func (b *breaker) numbers(i int) bool {
	if next := b.at(i + 1); !isDigit(next) && next != '\\' {
		return false
	}
	before := strings.ToLower(strings.TrimSuffix(b.src[max(0, i-len(`/discussions\`)):i], `\`))
	if b.src[i] == '-' {
		return strings.HasSuffix(before, "gh")
	}
	return strings.HasSuffix(before, "/issues") || strings.HasSuffix(before, "/pull") || strings.HasSuffix(before, "/discussions")
}

// joins reports whether a gap belongs after the byte at i to end structure: a heading, an address, a
// tag, a link or its definition.
func (b *breaker) joins(i int) bool {
	next := b.at(i + 1)
	switch b.src[i] {
	case '#':
		return next == ' ' || next == '\t'
	case ':':
		return next == '/'
	case '<':
		return opensTag(next)
	case ']':
		return next == ':' || next == '(' || next == '['
	case 'w', 'W':
		return next == '.' && strings.EqualFold(b.src[max(0, i-2):i], "ww")
	default:
		return false
	}
}

// opensTag reports whether "<" before c may start a tag, a comment or the like.
func opensTag(c byte) bool { return isLetter(c) || c == '/' || c == '!' || c == '?' }

// opens reports whether i starts a run of backticks or tildes that may fence, or a line's run of signs
// that may underline a heading.
func (b *breaker) opens(i int) bool {
	c := b.src[i]
	if c == b.at(i-1) {
		return false
	}
	switch c {
	case '`', '~':
		return b.at(i+1) == c && b.at(i+2) == c
	case '=', '-':
		line := b.src[strings.LastIndexByte(b.src[:i], '\n')+1 : i]
		after, _, _ := strings.Cut(b.src[i:], "\n")
		return strings.Trim(line, " \t>") == "" && strings.Trim(strings.TrimRight(after, " \t"), string(c)) == ""
	default:
		return false
	}
}
