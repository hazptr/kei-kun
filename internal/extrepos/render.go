package extrepos

import (
	"bytes"
	"cmp"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/disgoorg/disgo/discord"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
)

// Limits of a post (ADR 0010 §9): Discord's, in UTF-16 code units, and the summary's own.
const (
	maxEmbeds      = 10
	maxEmbedsTotal = 6000
	maxDescription = 4096
	maxTitle       = 256
	maxAuthor      = 100
	maxShownName   = 100     // runes of a name before escaping
	summaryBudget  = 3500    // units of the summary's description
	maxAttachment  = 1 << 20 // bytes of changes.md
)

// AttachmentName is the summary's attached file.
const AttachmentName = "changes.md"

// Form is how a post lays out its changes.
type Form string

// Forms of a post.
const (
	FormFull    Form = "full"    // every line, in up to ten embeds
	FormSummary Form = "summary" // counts and names in one embed, every line attached
	FormMinimal Form = "minimal" // counts only, for a message Discord refused
)

// LinkMode is what each line links to.
type LinkMode string

// Link modes.
const (
	LinkAPK  LinkMode = "apk"
	LinkPage LinkMode = "page"
	LinkNone LinkMode = "none"
)

// ContentFilter is which content warnings a post lists.
type ContentFilter string

// Content filters.
const (
	ContentAll      ContentFilter = "all"       // every package, NSFW ones marked 18+
	ContentHideNSFW ContentFilter = "hide_nsfw" // no NSFW packages
	ContentSafeOnly ContentFilter = "safe_only" // no NSFW or mixed packages
)

// Repo is what a post shows of its repository.
type Repo struct {
	Name    string // the index's name (v2); "" shows the URL's host and path
	URL     string
	Link    LinkMode
	PageURL string // https URL with {pkg}, for LinkPage
}

// Filter picks the changes a post lists; the zero value lists every one, an unknown Content
// only safe ones.
type Filter struct {
	Content   ContentFilter
	Languages []string // none: every language
}

// Post is a rendered message.
type Post struct {
	Form       Form
	Embeds     []discord.Embed
	Attachment []byte // AttachmentName's content in the summary form, else nil
}

// Render renders changes as one message, the full form when every line fits and the summary
// otherwise (ADR 0010 §9). omitted counts changes by kind that weren't stored (an outbox row's
// cap): they are added, unfiltered, to the section counts and the attachment's last line, and
// force the summary form. False when the filter leaves no change and nothing was omitted.
func Render(repo Repo, changes []Change, omitted map[ChangeKind]int, f Filter) (Post, bool) {
	return newRenderer(core.Msg.English, language.English, repo, f).render(changes, omitted)
}

// RenderMinimal renders changes in the minimal form, the retry for a message Discord refused as
// invalid; omitted as for Render. False when the filter leaves no change and nothing was omitted.
func RenderMinimal(repo Repo, changes []Change, omitted map[ChangeKind]int, f Filter) (Post, bool) {
	r := newRenderer(core.Msg.English, language.English, repo, f)
	secs := r.sections(changes, omitted)
	if secs == nil {
		return Post{}, false
	}
	e := discord.Embed{Author: r.author(), Description: r.countLines(secs)}
	return Post{Form: FormMinimal, Embeds: []discord.Embed{e}}, true
}

// renderer renders posts in one locale: text renders a message, coll sorts names.
type renderer struct {
	text   func(core.Msg) string
	coll   *collate.Collator
	repo   Repo
	filter Filter
}

func newRenderer(text func(core.Msg) string, tag language.Tag, repo Repo, f Filter) *renderer {
	return &renderer{text: text, coll: collate.New(tag), repo: repo, filter: f}
}

// Section select keys of the catalog, in the full form's order.
const (
	secNew     = "new"
	secUpdated = "updated"
	secRenamed = "renamed"
	secRemoved = "removed"
)

// section is the changes of one kind a post lists, sorted, and how many of that kind were
// omitted (not stored, so not listed).
type section struct {
	key     string
	changes []Change
	omitted int
}

// count is the section's count: its listed changes and the omitted ones.
func (s *section) count() int { return len(s.changes) + s.omitted }

// sections groups the changes the filter passes into the full form's order, with the omitted
// counts, dropping empty sections and changes of an unknown kind; nil when none is left.
func (r *renderer) sections(changes []Change, omitted map[ChangeKind]int) []section {
	byKey := map[string][]Change{}
	for i := range changes {
		c := &changes[i]
		if key := sectionKey(c.Kind); key != "" && r.filter.pass(c.shown()) {
			byKey[key] = append(byKey[key], *c)
		}
	}
	skipped := map[string]int{}
	for kind, n := range omitted {
		if key := sectionKey(kind); key != "" && n > 0 {
			skipped[key] += n
		}
	}
	var secs []section
	for _, key := range []string{secNew, secUpdated, secRenamed, secRemoved} {
		if cs := byKey[key]; len(cs) > 0 || skipped[key] > 0 {
			secs = append(secs, section{key: key, changes: r.sorted(cs), omitted: skipped[key]})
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

func sectionKey(k ChangeKind) string {
	switch k {
	case Added, Readded:
		return secNew
	case Updated:
		return secUpdated
	case Renamed:
		return secRenamed
	case Removed:
		return secRemoved
	default:
		return ""
	}
}

// sorted sorts changes by name in the locale's collation, then pkg: the old name for a rename
// or a removal, the new one otherwise.
func (r *renderer) sorted(cs []Change) []Change {
	type keyed struct {
		key []byte
		c   Change
	}
	var buf collate.Buffer
	ks := make([]keyed, len(cs))
	for i := range cs {
		ks[i] = keyed{key: r.coll.KeyFromString(&buf, shownName(cs[i].sortedBy())), c: cs[i]}
	}
	slices.SortStableFunc(ks, func(a, b keyed) int {
		return cmp.Or(bytes.Compare(a.key, b.key), cmp.Compare(a.c.pkg(), b.c.pkg()))
	})
	for i := range ks {
		cs[i] = ks[i].c
	}
	return cs
}

// shown is the package a line is about: the old one for a removal, else the new one.
func (c *Change) shown() *Package {
	if c.Kind == Removed {
		return &c.Old
	}
	return &c.New
}

// sortedBy is the package whose name orders a line: the old one for a rename or a removal.
func (c *Change) sortedBy() *Package {
	if c.Kind == Renamed {
		return &c.Old
	}
	return c.shown()
}

func (f Filter) pass(p *Package) bool {
	return f.passContent(p.Content) && f.passLangs(p.Langs)
}

func (f Filter) passContent(c Content) bool {
	switch f.Content {
	case ContentAll, "":
		return true
	case ContentHideNSFW:
		return c == ContentSafe || c == ContentMixed
	case ContentSafeOnly:
		return c == ContentSafe
	default: // an unknown filter fails closed
		return c == ContentSafe
	}
}

func (f Filter) passLangs(langs []string) bool {
	if len(f.Languages) == 0 || len(langs) == 0 || slices.Contains(langs, "all") {
		return true
	}
	return slices.ContainsFunc(f.Languages, func(l string) bool {
		return slices.ContainsFunc(langs, func(pl string) bool { return strings.EqualFold(l, pl) })
	})
}

func (r *renderer) render(changes []Change, omitted map[ChangeKind]int) (Post, bool) {
	secs := r.sections(changes, omitted)
	if secs == nil {
		return Post{}, false
	}
	lines := make([][]string, len(secs))
	for i := range secs {
		for j := range secs[i].changes {
			lines[i] = append(lines[i], r.line(&secs[i].changes[j], true))
		}
	}
	if omittedCount(secs) == 0 {
		if embeds, ok := r.full(secs, lines); ok {
			return Post{Form: FormFull, Embeds: embeds}, true
		}
	}
	return Post{Form: FormSummary, Embeds: []discord.Embed{r.summary(secs)}, Attachment: r.attachment(secs)}, true
}

// full lays the lines out as the full form: one embed per section titled with its count,
// continued in untitled embeds past one description. False when they pass a message's limits.
func (r *renderer) full(secs []section, lines [][]string) ([]discord.Embed, bool) {
	author := r.author()
	total := units(author.Name)
	var embeds []discord.Embed
	for i := range secs {
		title := r.title(&secs[i])
		total += units(title)
		e, n := discord.Embed{Title: title}, 0
		for _, l := range lines[i] {
			ln := units(l)
			if n > 0 && n+1+ln > maxDescription {
				embeds = append(embeds, e)
				e, n = discord.Embed{}, 0
			}
			if n > 0 {
				e.Description += "\n"
				n++
				total++
			}
			e.Description += l
			n += ln
			total += ln
			if n > maxDescription || total > maxEmbedsTotal || len(embeds) >= maxEmbeds {
				return nil, false
			}
		}
		embeds = append(embeds, e)
	}
	embeds[0].Author = author
	return embeds, true
}

// summary is the summary form's embed: the count lines, then the names of each section while
// they fit in summaryBudget, a section that ran out of room closed by its "and N more" line.
// Room for every later section's heading and "and N more" line is kept, so the description
// stays within the budget whatever the names.
func (r *renderer) summary(secs []section) discord.Embed {
	desc := r.countLines(secs)
	used := units(desc)
	order := make([]*section, 0, len(secs))
	for _, key := range []string{secNew, secRenamed, secRemoved, secUpdated} {
		if i := slices.IndexFunc(secs, func(s section) bool { return s.key == key }); i >= 0 {
			order = append(order, &secs[i])
		}
	}
	reserve := 0
	for _, s := range order {
		reserve += r.reserve(s)
	}
	for _, s := range order {
		reserve -= r.reserve(s)
		block := r.names(s, summaryBudget-used-2-reserve)
		desc += "\n\n" + block
		used += 2 + units(block)
	}
	return discord.Embed{Author: r.author(), Description: desc}
}

// reserve is the least room a section's block takes: the blank line before it, its heading and
// its "and N more" line at its longest count.
func (r *renderer) reserve(s *section) int {
	return 2 + units(r.text(msgListHeading(s.key))) + 1 + r.moreLen(s)
}

// moreLen measures the "and N more" line at the section's count, its longest in English. Slice 4
// (other locales) must measure the longest plural form instead.
func (r *renderer) moreLen(s *section) int {
	return units(r.text(msgMore(s.count())))
}

// names is a section's block of the summary in at most room runes, given room for at least its
// heading and "and N more" line: the heading, then every name, or as many as fit and the line.
func (r *renderer) names(s *section, room int) string {
	if len(s.changes) == 0 {
		return r.text(msgMoreSection(s.omitted, s.key))
	}
	heading := r.text(msgListHeading(s.key))
	sep := r.text(msgListSep())
	names := make([]string, len(s.changes))
	for i := range s.changes {
		// Escape, not EscapeInline: the first name starts a line.
		names[i] = r.text(msgValue(discordfmt.Escape(shownName(s.changes[i].shown()))))
	}
	if s.omitted == 0 {
		if all := heading + "\n" + strings.Join(names, sep); units(all) <= room {
			return all
		}
	}
	left := room - units(heading) - 1 - 1 - r.moreLen(s)
	n, sepLen := 0, units(sep)
	for _, name := range names {
		cost := units(name)
		if n > 0 {
			cost += sepLen
		}
		if cost > left {
			break
		}
		left -= cost
		n++
	}
	more := r.text(msgMore(s.count() - n))
	if n == 0 {
		return heading + "\n" + more
	}
	return heading + "\n" + strings.Join(names[:n], sep) + "\n" + more
}

// attachment is changes.md: each listed section's heading and lines, links as plain URLs, cut at
// a line boundary to maxAttachment bytes with a last line counting what was left out, the
// omitted changes included.
func (r *renderer) attachment(secs []section) []byte {
	var lines []string
	var headings []bool
	for i := range secs {
		if len(secs[i].changes) == 0 {
			continue
		}
		lines = append(lines, r.text(msgFileHeading(r.title(&secs[i]))))
		headings = append(headings, true)
		for j := range secs[i].changes {
			lines = append(lines, r.line(&secs[i].changes[j], false))
			headings = append(headings, false)
		}
	}
	return cutLines(lines, headings, omittedCount(secs), maxAttachment, func(n int) string { return r.text(msgFileMore(n)) })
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

// line is one change: name, language, version, downgrade and 18+ marks and link, the link as
// markdown or, for the attachment, as a plain URL.
func (r *renderer) line(c *Change, markdown bool) string {
	p := c.shown()
	var parts []string
	if c.Kind == Renamed {
		parts = append(parts, r.text(msgRename(discordfmt.EscapeInline(shownName(&c.Old)), discordfmt.EscapeInline(shownName(&c.New)))))
	} else {
		parts = append(parts, r.text(msgName(discordfmt.EscapeInline(shownName(p)))))
	}
	if l := shownLang(p.Langs); l != "" {
		parts = append(parts, r.text(msgValue(l)))
	}
	parts = append(parts, r.version(c))
	if c.Downgrade {
		parts = append(parts, r.text(msgDowngrade()))
	}
	if p.Content == ContentNSFW { // listed only with ContentAll
		parts = append(parts, r.text(msgNsfw()))
	}
	if u := r.link(c); u != "" {
		switch {
		case !markdown:
			parts = append(parts, u)
		case r.repo.Link == LinkPage:
			parts = append(parts, r.text(msgLinkPage(u)))
		default:
			parts = append(parts, r.text(msgLinkApk(u)))
		}
	}
	return strings.Join(parts, r.text(msgSep()))
}

// version is a line's version: one for an added or removed package or an unchanged one, old →
// new otherwise, each with its code when the two versions are the same string.
func (r *renderer) version(c *Change) string {
	switch c.Kind {
	case Added:
		return r.text(msgValue(r.versionOf(&c.New, false)))
	case Removed:
		return r.text(msgValue(r.versionOf(&c.Old, false)))
	case Readded, Updated, Renamed:
		if c.Old.Version == c.New.Version && c.Old.Code == c.New.Code {
			return r.text(msgValue(r.versionOf(&c.New, false)))
		}
		withCode := c.Old.Version == c.New.Version
		return r.text(msgVersionChange(r.versionOf(&c.Old, withCode), r.versionOf(&c.New, withCode)))
	default:
		return ""
	}
}

// versionOf is p's version, escaped, with its code when withCode; an empty version shows the
// code alone.
func (r *renderer) versionOf(p *Package, withCode bool) string {
	code := strconv.FormatInt(p.Code, 10)
	switch {
	case p.Version == "":
		return code
	case withCode:
		return r.text(msgVersionCode(discordfmt.EscapeInline(p.Version), code))
	default:
		return discordfmt.EscapeInline(p.Version)
	}
}

// link is a line's link: the new package's APK or page, none for a removal.
func (r *renderer) link(c *Change) string {
	if c.Kind == Removed {
		return ""
	}
	return packageLink(r.repo, &c.New)
}

// packageLink is p's link by repo's link setting: its APK, its page, or none.
func packageLink(repo Repo, p *Package) string {
	switch repo.Link {
	case LinkAPK:
		return p.APK
	case LinkPage:
		if repo.PageURL == "" {
			return ""
		}
		return strings.ReplaceAll(repo.PageURL, pkgPlaceholder, url.PathEscape(p.Pkg))
	default:
		return ""
	}
}

// title is a section's embed title and count line.
func (r *renderer) title(s *section) string {
	return discordfmt.Truncate(r.text(msgSection(s.key, s.count())), maxTitle)
}

func (r *renderer) countLines(secs []section) string {
	lines := make([]string, len(secs))
	for i := range secs {
		lines[i] = r.title(&secs[i])
	}
	return strings.Join(lines, "\n")
}

// author is the first embed's author line: the repository's name, else its URL's host and path.
// Discord doesn't render markdown there, so it isn't escaped.
func (r *renderer) author() *discord.EmbedAuthor {
	name := r.repo.Name
	if name == "" {
		if u, err := url.Parse(r.repo.URL); err == nil {
			name = u.Host + u.Path
		} else {
			name = r.repo.URL
		}
	}
	return &discord.EmbedAuthor{Name: discordfmt.Truncate(name, maxAuthor)}
}

// shownName is p's name, or its pkg when the name is empty, cut to maxShownName runes.
func shownName(p *Package) string {
	return discordfmt.Truncate(cmp.Or(p.Name, p.Pkg), maxShownName)
}

// shownLang is the language a line shows: the package's one, "all" for several or "all", ""
// for none.
func shownLang(langs []string) string {
	switch {
	case len(langs) == 0:
		return ""
	case len(langs) == 1:
		return langs[0]
	default:
		return "all"
	}
}

// units is s's length in UTF-16 code units, what Discord's limits count at most: a character
// outside the BMP is two.
func units(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}
