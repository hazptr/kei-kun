package extannounce

import (
	"bytes"
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/extindex"
)

// Limits of a post (ADR 0010, ext-bulk §1): Discord's, in UTF-16 code units, and the post's own.
const (
	maxEmbedsTotal = 6000
	maxDescription = 4096
	maxTitle       = 256
	maxAuthor      = 100
	maxAttachment  = 1 << 20 // bytes of changes.md

	maxUpdatedLines = 25   // updates listed line by line; more collapse to names or languages
	maxNames        = 1000 // units of the names of a collapsed section
	maxShownLangs   = 15   // languages of a collapsed section
)

// attachmentName is the attached file of a post that can't have a button.
const attachmentName = "changes.md"

// post is a rendered message.
type post struct {
	embeds []discord.Embed
	// partial: some change isn't a line of the post, so it needs a way to the rest (the button
	// or the file).
	partial bool
}

// renderer renders posts and their lists with one printer: text renders a message.
type renderer struct {
	text   func(core.Msg) string
	repo   extindex.Repo
	filter extindex.Filter
}

// postRenderer renders channel posts, which are English until the module's i18n slice.
func postRenderer(repo extindex.Repo, f extindex.Filter) *renderer {
	return &renderer{text: core.Msg.English, repo: repo, filter: f}
}

// Section select keys of the catalog.
const (
	secNew     = "new"
	secRenamed = "renamed"
	secRemoved = "removed"
	secUpdated = "updated"
)

// sectionKeys are the sections in the post's order.
func sectionKeys() []string { return []string{secNew, secRenamed, secRemoved, secUpdated} }

// sectionKey is the section of a kind of change; "" for an unknown kind.
func sectionKey(k extindex.ChangeKind) string {
	switch k {
	case extindex.Added, extindex.Readded:
		return secNew
	case extindex.Updated:
		return secUpdated
	case extindex.Renamed:
		return secRenamed
	case extindex.Removed:
		return secRemoved
	default:
		return ""
	}
}

// section is the changes of one kind a post lists, in order, and how many of that kind were
// omitted (not stored, so not listed).
type section struct {
	key     string
	changes []*extindex.Change
	omitted int
}

// count is the section's count: its listed changes and the omitted ones.
func (s *section) count() int { return len(s.changes) + s.omitted }

// collapsed reports whether the section is too long to list line by line: updates only.
func (s *section) collapsed() bool { return s.key == secUpdated && s.count() > maxUpdatedLines }

// sections are the changes of p the filter passes in the post's order, with the omitted counts
// (unfiltered), empty sections left out; nil when none is left.
func (r *renderer) sections(p *publish) []section {
	byKey := map[string][]*extindex.Change{}
	for i := range p.changes {
		if c := &p.changes[i]; r.filter.Pass(c.Shown()) {
			key := sectionKey(c.Kind)
			byKey[key] = append(byKey[key], c)
		}
	}
	var secs []section
	for _, key := range sectionKeys() {
		if s := (section{key: key, changes: byKey[key], omitted: p.omittedOf(key)}); s.count() > 0 {
			secs = append(secs, s)
		}
	}
	return secs
}

// omittedCount is how many changes the sections count but don't list.
func omittedCount(secs []section) int {
	n := 0
	for i := range secs {
		n += secs[i].omitted
	}
	return n
}

// render renders p as one message: an embed per section, each change a line while the lines
// fit, a long Updated section collapsed. False when the filter leaves no change and nothing was
// omitted.
func (r *renderer) render(p *publish) (post, bool) {
	secs := r.sections(p)
	if len(secs) == 0 {
		return post{}, false
	}
	author := r.author()
	left := maxEmbedsTotal - discordfmt.Units(author.Name)
	out := post{embeds: make([]discord.Embed, len(secs))}
	var listed []*block
	for i := range secs {
		s, e := &secs[i], &out.embeds[i]
		e.Title = r.title(s, p)
		if s.collapsed() {
			e.Description = r.collapse(s, p)
			out.partial = true
		} else {
			listed = append(listed, r.block(s, e))
		}
		left -= discordfmt.Units(e.Title) + discordfmt.Units(e.Description)
	}
	// Smallest need first: what a section leaves of its even share goes to the ones after it.
	slices.SortStableFunc(listed, func(a, b *block) int { return cmp.Compare(a.need, b.need) })
	for i, b := range listed {
		if r.fill(b, min(left/(len(listed)-i), maxDescription)) {
			out.partial = true
		}
		left -= discordfmt.Units(b.embed.Description)
	}
	out.embeds[0].Author = author
	return out, true
}

// renderMinimal renders p's counts alone, the retry for a message Discord refused as invalid.
// False as for render.
func (r *renderer) renderMinimal(p *publish) (post, bool) {
	secs := r.sections(p)
	if len(secs) == 0 {
		return post{}, false
	}
	lines := make([]string, len(secs))
	for i := range secs {
		lines[i] = r.countLine(&secs[i])
	}
	return post{embeds: []discord.Embed{{Author: r.author(), Description: strings.Join(lines, "\n")}}}, true
}

// countLine is a section's count in words.
func (r *renderer) countLine(s *section) string {
	return discordfmt.Truncate(r.text(msgSection(s.key, s.count())), maxTitle)
}

// title is a section's embed title: its count, or that all or nearly all (90 %) of the
// repository was updated. That is judged on the whole publish, filters aside: the packages that
// could have been updated are those listed now less the new and renamed ones.
func (r *renderer) title(s *section, p *publish) string {
	if could := p.listed - p.count(secNew) - p.count(secRenamed); s.collapsed() && p.listed > 0 && could > 0 {
		switch n := p.count(secUpdated); {
		case n >= could:
			return discordfmt.Truncate(r.text(msgUpdatedAll(s.count())), maxTitle)
		case 10*n >= 9*could:
			return discordfmt.Truncate(r.text(msgUpdatedNearly(s.count())), maxTitle)
		}
	}
	return r.countLine(s)
}

// collapse is a collapsed section's description: every name when they fit maxNames, else the
// counts by language, or nothing when the title says it was the whole repository. Omitted
// changes have neither a name nor a language: they are its last line.
func (r *renderer) collapse(s *section, p *publish) string {
	if s.omitted == 0 {
		if names, ok := r.names(s); ok {
			return names
		}
	}
	if r.title(s, p) != r.countLine(s) {
		return ""
	}
	var lines []string
	if len(s.changes) > 0 {
		lines = append(lines, r.languages(s))
	}
	if s.omitted > 0 {
		lines = append(lines, r.text(msgMore(s.omitted)))
	}
	return strings.Join(lines, "\n")
}

// names are the section's names in one line; false when they pass maxNames.
func (r *renderer) names(s *section) (string, bool) {
	sep := r.text(msgListSep())
	var b strings.Builder
	used := 0
	for i, c := range s.changes {
		// Escape, not EscapeInline: the first name starts a line.
		name := r.text(msgValue(discordfmt.Escape(extindex.ShownName(c.Shown()))))
		if i > 0 {
			name = sep + name
		}
		if used += discordfmt.Units(name); used > maxNames {
			return "", false
		}
		b.WriteString(name)
	}
	return b.String(), true
}

// languages is the section's counts by language, the most first, at most maxShownLangs.
func (r *renderer) languages(s *section) string {
	langs := countLangs(s.changes)
	parts := make([]string, 0, maxShownLangs+1)
	for _, l := range langs[:min(len(langs), maxShownLangs)] {
		parts = append(parts, r.text(msgLangCount(l.lang, l.count)))
	}
	if more := len(langs) - maxShownLangs; more > 0 {
		parts = append(parts, r.text(msgLangMore(more)))
	}
	return strings.Join(parts, r.text(msgSep()))
}

// langCount is a language and its number of changes.
type langCount struct {
	lang  string
	count int
}

// langOf is the language a change counts under: the one its line shows, "all" for none.
func langOf(c *extindex.Change) string { return cmp.Or(extindex.ShownLang(c.Shown().Langs), "all") }

// countLangs counts changes by language, the most first, ties by code.
func countLangs(cs []*extindex.Change) []langCount {
	counts := map[string]int{}
	for _, c := range cs {
		counts[langOf(c)]++
	}
	out := make([]langCount, 0, len(counts))
	for l, n := range counts {
		out = append(out, langCount{l, n})
	}
	slices.SortFunc(out, func(a, b langCount) int {
		return cmp.Or(cmp.Compare(b.count, a.count), cmp.Compare(a.lang, b.lang))
	})
	return out
}

// block is a section listed line by line into its embed.
type block struct {
	sec   *section
	embed *discord.Embed
	lines []blockLine // as many as one description could hold
	need  int         // the units they take, links included
}

// blockLine is a line with its link and without.
type blockLine struct{ linked, bare string }

// block renders s's lines, up to the first that no description could hold after the ones before
// it even without links, so its work is bounded whatever the section's length.
func (r *renderer) block(s *section, e *discord.Embed) *block {
	b := &block{sec: s, embed: e}
	for bare, i := 0, 0; i < len(s.changes) && bare <= maxDescription; i++ {
		l := blockLine{linked: r.line(s.changes[i], lineLinked), bare: r.line(s.changes[i], lineBare)}
		b.lines = append(b.lines, l)
		b.need += discordfmt.Units(l.linked) + 1
		bare += discordfmt.Units(l.bare) + 1
	}
	return b
}

// fill sets the block's description to at most room units: every line, or as many as fit and
// the "and N more" line, whose room is kept first. It reports whether changes were left out.
func (r *renderer) fill(b *block, room int) (cut bool) {
	if b.sec.omitted == 0 {
		if text, n := takeLines(b.lines, room); n == len(b.sec.changes) {
			b.embed.Description = text
			return false
		}
	}
	// The line at its longest in English, the only language of posts: with every change left.
	text, n := takeLines(b.lines, room-1-discordfmt.Units(r.text(msgMore(b.sec.count()))))
	if n == b.sec.count() { // a line lost its link to the smaller room, and now all fit
		b.embed.Description = text
		return false
	}
	if n > 0 {
		text += "\n"
	}
	b.embed.Description = text + r.text(msgMore(b.sec.count()-n))
	return true
}

// takeLines joins the first n lines, as many as fit in room units. A line over room by itself
// loses its link (a page URL that repeats {pkg} has no useful bound).
func takeLines(lines []blockLine, room int) (text string, n int) {
	var b strings.Builder
	left := room
	for i, l := range lines {
		s := l.linked
		if discordfmt.Units(s) > room {
			s = l.bare
		}
		if i > 0 {
			s = "\n" + s
		}
		if left -= discordfmt.Units(s); left < 0 {
			return b.String(), i
		}
		b.WriteString(s)
	}
	return b.String(), len(lines)
}

// file is changes.md: each listed section's heading and lines, links as plain URLs, cut at a line
// boundary to maxAttachment bytes with a last line counting what was left out, the omitted
// changes included.
func (r *renderer) file(p *publish) []byte {
	secs := r.sections(p)
	var lines []string
	var headings []bool
	size, extra := 0, omittedCount(secs)
	for i := range secs {
		s := &secs[i]
		if len(s.changes) == 0 {
			continue
		}
		lines, headings = append(lines, r.text(msgFileHeading(r.countLine(s)))), append(headings, true)
		for _, c := range s.changes {
			if size > maxAttachment { // cut already: the rest is only counted
				extra++
				continue
			}
			l := r.line(c, lineURL)
			size += len(l) + 1
			lines, headings = append(lines, l), append(headings, false)
		}
	}
	return cutLines(lines, headings, extra, maxAttachment, func(n int) string { return r.text(msgFileMore(n)) })
}

// cutLines joins lines, each ended by a newline, into at most limit bytes: all of them when they
// fit and extra is 0, else as many as fit before the line more(n) renders for the n left out
// plus extra (lines never given), measured at n = len(lines)+extra, never ending on a heading
// (headings[i]) whose lines were all cut.
func cutLines(lines []string, headings []bool, extra, limit int, more func(n int) string) []byte {
	size := 0
	for _, l := range lines {
		size += len(l) + 1
	}
	if size <= limit && extra == 0 {
		return []byte(strings.Join(lines, "\n") + "\n")
	}
	left := limit - len(more(len(lines)+extra)) - 1
	n := 0
	for ; n < len(lines) && len(lines[n])+1 <= left; n++ {
		left -= len(lines[n]) + 1
	}
	for n > 0 && headings[n-1] {
		n--
	}
	var b bytes.Buffer
	for _, l := range lines[:n] {
		b.WriteString(l)
		b.WriteByte('\n')
	}
	b.WriteString(more(len(lines) - n + extra))
	b.WriteByte('\n')
	return b.Bytes()
}

// lineStyle is how a line is written.
type lineStyle int

const (
	lineLinked lineStyle = iota // the link as markdown
	lineURL                     // the link as a plain URL, for the attachment
	lineBare                    // no link
	lineShort                   // no link, names and versions cut to maxShort units each
)

// maxShort is the units of a name or version in a lineShort line.
const maxShort = 32

// line is one change: name, language, version, downgrade and 18+ marks and link.
func (r *renderer) line(c *extindex.Change, style lineStyle) string {
	p := c.Shown()
	var parts []string
	if c.Kind == extindex.Renamed {
		parts = append(parts, r.text(msgRename(inline(extindex.ShownName(&c.Old), style), inline(extindex.ShownName(&c.New), style))))
	} else {
		parts = append(parts, r.text(msgName(inline(extindex.ShownName(p), style))))
	}
	if l := extindex.ShownLang(p.Langs); l != "" {
		parts = append(parts, r.text(msgValue(l)))
	}
	parts = append(parts, r.version(c, style))
	if c.Downgrade {
		parts = append(parts, r.text(msgDowngrade()))
	}
	if p.Content == extindex.ContentNSFW { // listed only with ContentAll
		parts = append(parts, r.text(msgNsfw()))
	}
	if u := r.link(c, style); u != "" {
		parts = append(parts, u)
	}
	return strings.Join(parts, r.text(msgSep()))
}

// inline escapes a name or version for the middle of a line, cut in a lineShort one.
func inline(s string, style lineStyle) string {
	if style == lineShort {
		return discordfmt.Cut(s, maxShort, discordfmt.EscapeInline)
	}
	return discordfmt.EscapeInline(s)
}

// version is a line's version: one for an added or removed package or an unchanged one, old →
// new otherwise, each with its code when the two versions are the same string.
func (r *renderer) version(c *extindex.Change, style lineStyle) string {
	switch c.Kind {
	case extindex.Added:
		return r.text(msgValue(r.versionOf(&c.New, false, style)))
	case extindex.Removed:
		return r.text(msgValue(r.versionOf(&c.Old, false, style)))
	case extindex.Readded, extindex.Updated, extindex.Renamed:
		if c.Old.Version == c.New.Version && c.Old.Code == c.New.Code {
			return r.text(msgValue(r.versionOf(&c.New, false, style)))
		}
		withCode := c.Old.Version == c.New.Version
		return r.text(msgVersionChange(r.versionOf(&c.Old, withCode, style), r.versionOf(&c.New, withCode, style)))
	default:
		return ""
	}
}

// versionOf is p's version, escaped, with its code when withCode; an empty version shows the
// code alone.
func (r *renderer) versionOf(p *extindex.Package, withCode bool, style lineStyle) string {
	code := strconv.FormatInt(p.Code, 10)
	switch {
	case p.Version == "":
		return code
	case withCode:
		return r.text(msgVersionCode(inline(p.Version, style), code))
	default:
		return inline(p.Version, style)
	}
}

// link is a line's link in style: the new package's APK or page; "" for a removal, a package
// without one and the styles without links.
func (r *renderer) link(c *extindex.Change, style lineStyle) string {
	if c.Kind == extindex.Removed || style == lineBare || style == lineShort {
		return ""
	}
	u := extindex.PackageLink(r.repo, &c.New)
	switch {
	case u == "" || style == lineURL:
		return u
	case r.repo.Link == extindex.LinkPage:
		return r.text(msgLinkPage(u))
	default:
		return r.text(msgLinkApk(u))
	}
}

// author is the first embed's author line: the repository's name, else its URL's host and path.
// Discord doesn't render markdown there, so it isn't escaped.
func (r *renderer) author() *discord.EmbedAuthor {
	return &discord.EmbedAuthor{Name: discordfmt.Truncate(extindex.ShownRepo(r.repo), maxAuthor)}
}
