package msgtext

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordfmt"
)

// The markup is read as Discord's apps do: from left to right, at each place the first form that is
// closed later on, whose inside is then read alone.
//
// The apps' rules are only known from how they behave, and showing what a spoiler hides is worse than
// covering too much. So there is one rule for spoilers: every bar ("||") and backtick must find its
// partner, both in the text read form by form and in each line read alone, and what either reading
// hides is covered. When one is left over, the signs may pair in another way (a heading, a list item
// and the like end where their line does), and everything from the first bar to the last is covered.

// bars is the sign of a spoiler.
const bars = "||"

// char is a character of the message.
type char struct {
	r rune
	// hidden: a spoiler covers it, whatever the form it is read in says.
	hidden bool
}

// look is how the text being read shows.
type look struct {
	quoted, struck bool
	// lines: marks at the start of a line count, as they don't inside bold text and the like.
	lines bool
}

// parser reads one message.
type parser struct {
	names Names
	words Words
	out   Text
	line  Paragraph // the one being read
	open  []byte    // the text of its last span
	flag  bool      // the character before is the black flag or one of its tags
	alone bool      // a bar or backtick has no partner
}

// Parse reads a message's content. The names and words in it are text whatever is in them.
func Parse(content string, names Names, words Words) Text {
	content = strings.ToValidUTF8(content, "\uFFFD")
	cs := make([]char, 0, len(content))
	for _, r := range content {
		cs = append(cs, char{r: r})
	}
	paired := cover(cs)
	p := parser{names: names, words: words}
	p.message(cs)
	if !paired || p.alone {
		coverAll(cs)
		p = parser{names: names, words: words}
		p.message(cs)
	}
	return p.out.tidy()
}

func (p *parser) message(cs []char) {
	p.read(cs, look{lines: true})
	p.endLine(false)
}

// cover hides what the spoilers of cs cover when each line is read alone, looking at nothing but code
// and escapes; false when a bar or backtick is left over.
func cover(cs []char) (paired bool) {
	paired = true
	listed := false // the line is part of a list item
	for i := 0; i < len(cs); i++ {
		alone := false // the line is a heading or in a list item, so no code goes on after it
		alone, listed = endsWithLine(cs[i:], listed)
		for end := lineEnd(cs, i); i < end; {
			line, n, ok := cs[i:end], 1, true
			switch {
			case escaped(line):
				n = 2
			case line[0].r == '`':
				n, ok = codeSize(cs[i:], line, alone)
				end = lineEnd(cs, i+n)
			case starts(line, bars):
				n = spoilerAt(line)
				hide(line[:n])
				ok = n > 0 && !leavesLink(line[:n])
				n = max(n, 1)
			}
			paired = paired && ok
			i += n
		}
	}
	return paired
}

// ownLine is the start of a line that is read alone: a heading, small text (the group) or a list item.
// quoteSign is what a quoted line starts with.
var (
	ownLine   = regexp.MustCompile(`^[ >]*(?:(-?#{1,3})|[-*+]|\d{1,9}[.)])(?:\s|$)`)
	quoteSign = regexp.MustCompile(`^ *>+ ?`)
)

// endsWithLine reports whether the form of the line cs starts with ends with it, and whether that is a list
// item, to which indented and blank lines after it belong; listed: the line before is one.
func endsWithLine(cs []char, listed bool) (ends, item bool) {
	line := text(cs[:lineEnd(cs, 0)])
	if m := ownLine.FindStringSubmatch(line); m != nil {
		return true, m[1] == ""
	}
	inside := quoteSign.ReplaceAllString(line, "")
	item = listed && (inside == "" || inside[0] == ' ')
	return item, item
}

// codeSize is the size of the code cs starts with, in its line or, unless that is read alone, a block of
// more lines; false, with that of the backticks, when there is none.
func codeSize(cs, line []char, alone bool) (size int, ok bool) {
	c, ok := codeAt(line)
	if !ok && !alone {
		c, ok = codeAt(cs)
		ok = ok && c.block
	}
	if !ok || leavesLink(cs[:c.size]) {
		return run(line), false
	}
	return c.size, true
}

// leavesLink reports whether cs starts in the text of a link and ends after it: the link may come first.
func leavesLink(cs []char) bool {
	depth := 0
	for i := range cs {
		switch {
		case cs[i].r == '[':
			depth++
		case cs[i].r == ']' && depth > 0:
			depth--
		case cs[i].r == ']' && at(cs, i+1) == '(':
			return true
		}
	}
	return false
}

// lineEnd is where the line of the character at i ends.
func lineEnd(cs []char, i int) int {
	if end := index(cs, i, "\n"); end >= 0 {
		return end
	}
	return len(cs)
}

// coverAll hides everything from the first bar to the last.
func coverAll(cs []char) {
	first, last := index(cs, 0, bars), len(cs)-len(bars)
	for last > first && !starts(cs[last:], bars) {
		last--
	}
	if first >= 0 && last > first+len(bars) {
		hide(cs[first : last+len(bars)])
	}
}

func hide(cs []char) {
	for i := range cs {
		cs[i].hidden = true
	}
}

// spoilerAt is the size of the spoiler cs starts with, its signs included; 0 without one.
func spoilerAt(cs []char) int {
	if !starts(cs, bars) {
		return 0
	}
	if end := index(cs, 3, bars); end > 0 {
		return end + 2
	}
	return 0
}

// read reads cs, the message or the inside of a form.
func (p *parser) read(cs []char, l look) {
	start := l.lines
	for i := 0; i < len(cs); {
		if start {
			if n, again := p.lineStart(cs[i:], l); n > 0 {
				i, start = i+n, again
				continue
			}
		}
		n := p.next(cs[i:], l)
		start = l.lines && cs[i+n-1].r == '\n'
		i += n
	}
}

// lineStart reads the mark a line starts with and returns its size, 0 without one; again: a line
// starts after it.
func (p *parser) lineStart(cs []char, l look) (size int, again bool) {
	at := indent(cs)
	rest := cs[at:]
	switch {
	case !l.quoted && starts(rest, ">>> "):
		l.quoted = true
		p.read(rest[4+indent(rest[4:]):], l)
		p.endBlock()
		return len(cs), false
	case !l.quoted && starts(rest, "> "):
		inside, n := quotedLines(cs)
		l.quoted = true
		p.read(inside, l)
		p.endBlock()
		return n, true
	case starts(rest, "-# "), starts(rest, "# "), starts(rest, "## "), starts(rest, "### "):
		return at + slices.IndexFunc(rest, func(c char) bool { return c.r == ' ' }) + 1, false
	case starts(rest, "- "), starts(rest, "* "):
		for range at {
			p.say(" ", l, false)
		}
		p.say("• ", l, false)
		return at + 2, false
	}
	return 0, false
}

// indent is how many spaces cs starts with.
func indent(cs []char) int {
	n := 0
	for n < len(cs) && cs[n].r == ' ' {
		n++
	}
	return n
}

// quotedLines are the lines quoted with "> " that cs starts with, without that sign, and their size.
func quotedLines(cs []char) (inside []char, size int) {
	for size < len(cs) {
		at := size + indent(cs[size:])
		if !starts(cs[at:], "> ") {
			break
		}
		end := index(cs, at, "\n")
		if end < 0 {
			end = len(cs) - 1
		}
		inside = append(inside, cs[at+2:end+1]...)
		size = end + 1
	}
	if n := len(inside); n > 0 && inside[n-1].r == '\n' {
		inside = inside[:n-1] // the end of the last line, which ends the quote
	}
	return inside, size
}

// next reads the form or character cs starts with and returns its size.
func (p *parser) next(cs []char, l look) int {
	size := 0
	switch cs[0].r {
	case '\n':
		p.endLine(l.quoted)
		return 1
	case '\\':
		if escaped(cs) {
			p.show(cs[1:2], l)
			return 2
		}
	case '`':
		size = p.code(cs, l)
	case '|':
		size = p.spoiler(cs, l)
	case '*', '_', '~':
		size = p.styled(cs, l)
	case '<':
		size = p.angle(cs, l)
	case '[':
		size = p.link(cs, l)
	case '¯':
		size = shrug(cs)
		p.show(cs[:size], l)
	case 'h', 'H':
		size = address(cs)
		p.show(cs[:size], l)
	}
	if size > 0 {
		return size
	}
	size = 1
	for size < len(cs) && unicode.Is(unicode.M, cs[size].r) {
		size++
	}
	p.show(cs[:size], l)
	return size
}

// spoiler covers the spoiler cs starts with; 0 without one.
func (p *parser) spoiler(cs []char, l look) int {
	size := spoilerAt(cs)
	if size > 0 {
		p.covered(cs[2:size-2], l)
	} else if starts(cs, bars) {
		p.alone = true
	}
	return size
}

// shrug is the size of the shrug cs starts with, whose arm the apps don't take for an escape; 0 without one.
func shrug(cs []char) int {
	face := []rune(`¯\_(ツ)_/¯`)
	if len(cs) >= len(face) && text(cs[:len(face)]) == string(face) {
		return len(face)
	}
	return 0
}

// escaped reports whether cs starts with a backslash that makes the sign after it a character.
func escaped(cs []char) bool {
	if len(cs) < 2 || cs[0].r != '\\' {
		return false
	}
	r := cs[1].r
	return !word(r) && !unicode.IsSpace(r) || r == '_'
}

// word reports a letter, digit or underscore as the apps' rules count them: ASCII alone.
func word(r rune) bool {
	return r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
}

// codeForm is code: its inside, whether it stands on lines of its own, and its size with its signs.
type codeForm struct {
	inside []char
	block  bool
	size   int
}

// language is the name of a language on a code block's first line.
var language = regexp.MustCompile(`^(?i)[a-z0-9_+.#-]+$`)

// codeAt is the code cs starts with.
func codeAt(cs []char) (codeForm, bool) {
	n := run(cs)
	if c, ok := blockAt(cs, n); ok {
		return c, true
	}
	for i := n; i < len(cs); i++ {
		if cs[i].r != '`' {
			continue
		}
		m := run(cs[i:])
		if m == n {
			return codeForm{inside: cs[n:i], size: i + n}, true
		}
		i += m
	}
	return codeForm{}, false
}

// blockAt is the code block that cs starts with, of whose signs there are n. It has at least one character
// after its language and line breaks, whatever that is.
func blockAt(cs []char, n int) (codeForm, bool) {
	if n < 3 {
		return codeForm{}, false
	}
	if first := index(cs, 3, "\n"); first > 3 && language.MatchString(text(cs[3:first])) {
		if c, ok := blockFrom(cs, first+1); ok {
			return c, true
		}
	}
	return blockFrom(cs, 3)
}

// blockFrom is the code block whose inside starts at i or after line breaks there.
func blockFrom(cs []char, i int) (codeForm, bool) {
	for at(cs, i) == '\n' {
		i++
	}
	end := index(cs, i+1, "```")
	if end < 0 {
		return codeForm{}, false
	}
	return codeForm{inside: trim(cs[i:end]), block: true, size: end + 3}, true
}

// run is how many backticks cs starts with.
func run(cs []char) int {
	n := 0
	for n < len(cs) && cs[n].r == '`' {
		n++
	}
	return n
}

// code shows the code cs starts with, in which nothing is markup.
func (p *parser) code(cs []char, l look) int {
	c, ok := codeAt(cs)
	if !ok {
		n := run(cs)
		p.show(cs[:n], l)
		p.alone = true
		return n
	}
	if c.block && len(p.line.Spans) > 0 {
		p.endLine(l.quoted)
	}
	for inside := c.inside; ; {
		end := index(inside, 0, "\n")
		if end < 0 {
			p.show(inside, l)
			break
		}
		p.show(inside[:end], l)
		p.endLine(l.quoted)
		inside = inside[end+1:]
	}
	if c.block {
		p.endLine(l.quoted)
		if c.size < len(cs) && cs[c.size].r == '\n' {
			c.size++
		}
	}
	return c.size
}

// styled reads bold, italic, underlined and struck text, of which only the last shows.
func (p *parser) styled(cs []char, l look) int {
	sign, size := style(cs)
	if size == 0 {
		return 0
	}
	inside := cs[sign : size-sign]
	if !slices.ContainsFunc(inside, func(c char) bool { return c.r != cs[0].r && !unicode.IsSpace(c.r) }) {
		return 0 // a row of signs, such as a word starred out
	}
	l.lines = false
	l.struck = l.struck || cs[0].r == '~'
	p.read(inside, l)
	return size
}

// style is the size of a style's sign and of the whole styled text cs starts with; 0 without one.
func style(cs []char) (sign, size int) {
	if cs[0].r == '~' {
		if starts(cs, "~~") {
			for end := index(cs, 3, "~~"); end > 0; end = index(cs, end+1, "~~") {
				if at(cs, end+2) != '_' {
					return 2, end + 2
				}
			}
		}
		return 0, 0
	}
	if end := italic(cs); end > 0 {
		return 1, end + 1
	}
	if at(cs, 1) != cs[0].r {
		return 0, 0
	}
	for i := 2; i < len(cs)-1; i++ {
		switch {
		case cs[i].r == '\\':
			i++
		case i > 2 && cs[i].r == cs[0].r && cs[i+1].r == cs[0].r && at(cs, i+2) != cs[0].r:
			return 2, i + 2
		}
	}
	return 0, 0
}

// italic is where the text in single "*" or "_" that cs starts with ends; 0 without one. Doubled signs
// in it are another style's.
func italic(cs []char) int {
	sign := cs[0].r
	if sign == '*' && unicode.IsSpace(at(cs, 1)) {
		return 0
	}
	for i := 1; i < len(cs); i++ {
		if cs[i].r == '\\' {
			i++
			continue
		}
		if cs[i].r != sign {
			continue
		}
		after := at(cs, i+1)
		switch {
		case after == sign:
			i++
		case i == 1, sign == '*' && unicode.IsSpace(cs[i-1].r), sign == '_' && word(after):
			return 0
		default:
			return i
		}
	}
	return 0
}

// What stands in "<…>": a mention of a member, role or channel; a command; a custom emoji; a time; a page
// of the server; an address.
var (
	mention   = regexp.MustCompile(`^(@!?|@&|#)(\d{1,20})$`)
	command   = regexp.MustCompile(`^(/[^:]{1,100}):\d{1,20}$`)
	emoji     = regexp.MustCompile(`^a?(:\w{1,32}:)(\d{1,20})$`)
	moment    = regexp.MustCompile(`^t:(-?\d{1,13})(?::[tTdDfFsSR])?$`)
	page      = regexp.MustCompile(`^id:([a-z-]+)(?::\d{1,20})?$`)
	bracketed = regexp.MustCompile(`^(?i)https?://\S+$`)
)

// angle reads what stands in "<…>" at the start of cs; 0 when it is nothing of Discord's.
func (p *parser) angle(cs []char, l look) int {
	end := angleEnd(cs)
	if end == 0 {
		return 0
	}
	hidden := slices.ContainsFunc(cs[:end+1], func(c char) bool { return c.hidden })
	in := text(cs[1:end])
	if name, id, ok := emojiIn(in); ok {
		p.add(Span{Text: name, Emoji: id}, l, hidden)
		return end + 1
	}
	if bracketed.MatchString(in) {
		p.show(cs[1:end], l)
		return end + 1
	}
	shown := p.named(in)
	if shown == "" {
		return 0
	}
	p.say(shown, l, hidden)
	return end + 1
}

// angleEnd is where the ">" of a "<…>" at the start of cs is; 0 without one.
func angleEnd(cs []char) int {
	for i := 1; i < len(cs); i++ {
		switch cs[i].r {
		case '>':
			return i
		case '<', '\n':
			return 0
		}
	}
	return 0
}

// emojiIn is the custom emoji that in, the inside of a "<…>", stands for: its name with the colons, and its ID.
func emojiIn(in string) (name string, id snowflake.ID, ok bool) {
	m := emoji.FindStringSubmatch(in)
	if m == nil {
		return "", 0, false
	}
	id, err := snowflake.Parse(m[2])
	return m[1], id, err == nil && id != 0
}

// named is what Discord shows for in, the inside of a "<…>"; "" when it is nothing of Discord's.
func (p *parser) named(in string) string {
	if m := mention.FindStringSubmatch(in); m != nil {
		return p.mentioned(m[1], m[2])
	}
	if m := command.FindStringSubmatch(in); m != nil {
		return m[1]
	}
	if m := moment.FindStringSubmatch(in); m != nil {
		sec, err := strconv.ParseInt(m[1], 10, 64)
		if at := time.Unix(sec, 0).UTC(); err == nil && at.Year() > 0 && at.Year() < 10000 {
			return at.Format("2006-01-02 15:04 UTC")
		}
		return ""
	}
	if m := page.FindStringSubmatch(in); m != nil {
		if name := map[string]string{
			"customize": p.words.Customize, "browse": p.words.Browse, "guide": p.words.Guide, "linked-roles": p.words.LinkedRoles,
		}[m[1]]; name != "" {
			return "#" + name
		}
	}
	return ""
}

// mentioned is the name behind a mention, on one line; "" for an ID that can't be one.
func (p *parser) mentioned(sign, digits string) string {
	id, err := snowflake.Parse(digits)
	if err != nil {
		return ""
	}
	find := p.names.User
	switch sign {
	case "@&":
		find = p.names.Role
	case "#":
		find = p.names.Channel
	}
	name, ok := find(id)
	if name = discordfmt.Plain(name); !ok || name == "" {
		name = p.words.Unknown
	}
	return sign[:1] + name
}

// target is a link's address, with the title it may have.
var target = regexp.MustCompile(`^(?i)\s*<?(?:https?|discord)://[^\s<>]+>?(?:\s+(?:"[^"]*"|'[^']*'))?\s*$`)

// link reads "[text](address)", of which the text shows; 0 when cs starts with none, or with one whose
// text is an address too: the apps show both of those.
func (p *parser) link(cs []char, l look) int {
	end := closing(cs, '[', ']')
	if end < 0 || at(cs, end+1) != '(' {
		return 0
	}
	to := closing(cs[end+1:], '(', ')')
	if to < 0 || !target.MatchString(text(cs[end+2:end+1+to])) {
		return 0
	}
	inside := cs[1:end]
	if shown := text(inside); strings.TrimSpace(shown) == "" || strings.Contains(shown, "://") {
		return 0
	}
	l.lines = false
	p.read(inside, l)
	return end + 1 + to + 1
}

// closing is where the bracket cs starts with is closed, -1 when it isn't.
func closing(cs []char, open, end rune) int {
	depth := 0
	for i := 0; i < len(cs); i++ {
		switch cs[i].r {
		case '\\':
			i++
		case open:
			depth++
		case end:
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// address is the size of the web address cs starts with, in which nothing is markup; 0 without one.
func address(cs []char) int {
	head := strings.ToLower(text(cs[:min(len(cs), len("https://"))]))
	if !strings.HasPrefix(head, "http://") && head != "https://" {
		return 0
	}
	if end := slices.IndexFunc(cs, func(c char) bool { return unicode.IsSpace(c.r) || c.r == '<' }); end >= 0 {
		return end
	}
	return len(cs)
}

// say adds s, one of the package's own texts or a name, as it is.
func (p *parser) say(s string, l look, hidden bool) {
	p.add(Span{Text: s}, l, hidden)
}

// covered adds a bar as long as cs.
func (p *parser) covered(cs []char, l look) {
	n := 0
	for _, c := range cs {
		if !unicode.In(c.r, unicode.M, unicode.C) {
			n++
		}
	}
	p.bar(max(n, 1), l)
}

func (p *parser) bar(n int, l look) {
	if last := p.last(); last == nil || last.Covered == 0 || last.Struck != l.struck {
		p.span(Span{Struck: l.struck})
	}
	last := p.last()
	last.Covered = min(last.Covered+n, maxCovered)
}

// show adds characters of the message. Of those that show nothing only the ones a script or an emoji
// needs stay, and those that set a direction, without which the text would read in another order than
// its readers saw. What is crossed out with a combining line is struck.
func (p *parser) show(cs []char, l look) {
	struck := l.struck
	for i, c := range cs {
		if through(cs, i) {
			continue // seen with the character before
		}
		if i == 0 || !unicode.Is(unicode.M, c.r) { // else as the one before
			l.struck = struck || crossed(cs[i:])
		}
		p.flag = c.r == 0x1f3f4 || p.flag && c.r >= 0xe0020 && c.r <= 0xe007f
		switch {
		case Blank(c.r) && c.r != '\t': // a tab parts words of different directions
			p.say(" ", l, c.hidden)
		case p.flag || c.r == '\t' || Direction(c.r) || !discordfmt.Invisible(c.r):
			p.say(string(c.r), l, c.hidden)
		}
	}
}

// through reports a combining line that strikes the character before i.
func through(cs []char, i int) bool {
	if !line(cs[i].r) {
		return false
	}
	for i > 0 && unicode.Is(unicode.M, cs[i].r) {
		i--
	}
	return crossed(cs[i:])
}

// line reports a combining line through a character.
func line(r rune) bool { return r >= 0x334 && r <= 0x338 }

// crossed reports whether a combining line strikes the first character of cs. One in a sign of
// mathematics makes another sign of it (≠).
func crossed(cs []char) bool {
	if !unicode.IsGraphic(cs[0].r) || unicode.Is(unicode.M, cs[0].r) {
		return false
	}
	for _, c := range cs[1:] {
		if !unicode.Is(unicode.M, c.r) {
			return false
		}
		if line(c.r) {
			return c.r != 0x338 || !unicode.Is(unicode.Sm, cs[0].r)
		}
	}
	return false
}

// add adds a span, joined to the one before when both look the same.
func (p *parser) add(s Span, l look, hidden bool) {
	if hidden {
		p.bar(1, l)
		return
	}
	s.Struck = l.struck
	if last := p.last(); last != nil && last.Emoji == 0 && s.Emoji == 0 && last.Covered == 0 && last.Struck == s.Struck {
		p.open = append(p.open, s.Text...)
		return
	}
	p.span(s)
}

// span starts a span with s.
func (p *parser) span(s Span) {
	p.settle()
	p.open = append(p.open, s.Text...)
	p.line.Spans = append(p.line.Spans, s)
}

// settle gives the last span its text.
func (p *parser) settle() {
	if last := p.last(); last != nil {
		last.Text = string(p.open)
	}
	p.open = p.open[:0]
}

// last is the last span of the line, nil for a line without one.
func (p *parser) last() *Span {
	if n := len(p.line.Spans); n > 0 {
		return &p.line.Spans[n-1]
	}
	return nil
}

// endBlock ends a quote's last line, unless code did.
func (p *parser) endBlock() {
	if len(p.line.Spans) > 0 {
		p.endLine(true)
	}
}

func (p *parser) endLine(quoted bool) {
	p.settle()
	p.line.Quoted = quoted
	p.out = append(p.out, p.line)
	p.line = Paragraph{}
}

func text(cs []char) string {
	var b strings.Builder
	for _, c := range cs {
		b.WriteRune(c.r)
	}
	return b.String()
}

// at is the character at i, 0 past the end.
func at(cs []char, i int) rune {
	if i >= len(cs) {
		return 0
	}
	return cs[i].r
}

func starts(cs []char, s string) bool {
	for i, r := range []byte(s) {
		if at(cs, i) != rune(r) {
			return false
		}
	}
	return true
}

// index is where s is in cs from from on, -1 when it isn't.
func index(cs []char, from int, s string) int {
	for i := from; i <= len(cs)-len(s); i++ {
		if starts(cs[i:], s) {
			return i
		}
	}
	return -1
}

// trim is cs without the line breaks at its end.
func trim(cs []char) []char {
	for len(cs) > 0 && cs[len(cs)-1].r == '\n' {
		cs = cs[:len(cs)-1]
	}
	return cs
}
