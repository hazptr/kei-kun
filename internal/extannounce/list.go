package extannounce

import (
	"slices"
	"strconv"
	"strings"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/extindex"
)

// The list of all changes (ADR 0010, ext-bulk §2).
const (
	listPageLines = 15
	// listLineUnits is a line's room: 15 of them with every section's heading and the last line's
	// count of omitted changes fit one description.
	listLineUnits = 260
	maxOptions    = 25 // a select menu's, Discord's limit

	langAll   = "_"      // every language; a language never holds "_"
	langOther = "_other" // the languages the menu has no room for
)

// Paths of the list's components under the module's mount.
const (
	pathOpen = "/open"
	pathPage = "/page"
	pathLang = "/lang"
)

// Places of a page button. They only keep the four custom IDs of a message apart: on page 2,
// First and Previous lead to the same page.
const (
	navFirst = "first"
	navPrev  = "prev"
	navNext  = "next"
	navLast  = "last"
)

// openID is the custom ID of the post's All changes button.
func openID(post int64) string { return "/" + Name + pathOpen + "/" + strconv.FormatInt(post, 10) }

// pageID is the custom ID of the button nav, leading to page of the list of post in lang.
func pageID(post int64, lang, nav string, page int) string {
	return "/" + Name + pathPage + "/" + strconv.FormatInt(post, 10) + "/" + lang + "/" + nav + "/" + strconv.Itoa(page)
}

// langID is the custom ID of the list's language menu.
func langID(post int64) string { return "/" + Name + pathLang + "/" + strconv.FormatInt(post, 10) }

// openButton is the row a partial post ends with: All changes.
func (r *renderer) openButton(post int64) discord.LayoutComponent {
	return discord.NewActionRow(discord.NewSecondaryButton(r.text(msgButtonAll()), openID(post)))
}

// listAsk is the page of a list a press asks for.
type listAsk struct {
	post int64
	lang string // a language, langAll or langOther; one no change has reads as langAll
	page int    // from 1; past either end, the nearest
}

// listPage is a page of a list, as shown.
type listPage struct {
	embed      discord.Embed
	components []discord.LayoutComponent
}

// list renders the page of p's list that ask names. False when the filter hides every change and
// nothing was omitted.
func (r *renderer) list(p *publish, ask listAsk) (listPage, bool) {
	secs := r.sections(p)
	if len(secs) == 0 {
		return listPage{}, false
	}
	var all []*extindex.Change
	for i := range secs {
		all = append(all, secs[i].changes...)
	}
	menu := newLangMenu(countLangs(all), ask.lang)
	shown := slices.DeleteFunc(all, func(c *extindex.Change) bool { return !menu.shows(c) })
	pages := max((len(shown)+listPageLines-1)/listPageLines, 1)
	page := min(max(ask.page, 1), pages)
	from := (page - 1) * listPageLines
	lines := r.listLines(shown[from:min(from+listPageLines, len(shown))])
	if n := omittedCount(secs); n > 0 && page == pages && menu.lang == langAll {
		lines = append(lines, r.text(msgFileMore(n)))
	}
	out := listPage{embed: discord.Embed{Author: r.author(), Description: strings.Join(lines, "\n")}}
	if len(menu.langs) > 1 {
		out.components = append(out.components, discord.NewActionRow(r.langSelect(ask.post, menu)))
	}
	if pages > 1 {
		out.embed.Footer = &discord.EmbedFooter{Text: r.text(msgPage(page, pages))}
		out.components = append(out.components, r.pageButtons(ask.post, menu.lang, page, pages))
	}
	return out, true
}

// listLines are the lines of a page's changes, each section's under its heading.
func (r *renderer) listLines(cs []*extindex.Change) []string {
	lines := make([]string, 0, len(cs)+len(sectionKeys())+1)
	heading := ""
	for _, c := range cs {
		if key := sectionKey(c.Kind); key != heading {
			heading = key
			lines = append(lines, r.text(msgListHeading(key)))
		}
		lines = append(lines, r.listLine(c))
	}
	return lines
}

// listLine is a change's line in at most listLineUnits: over them it loses its link, then its
// names and versions are cut, which always fits.
func (r *renderer) listLine(c *extindex.Change) string {
	for _, style := range []lineStyle{lineLinked, lineBare} {
		if l := r.line(c, style); discordfmt.Units(l) <= listLineUnits {
			return l
		}
	}
	return r.line(c, lineShort)
}

// pageButtons turn the pages of post's list in lang: First, Previous, Next, Last.
func (r *renderer) pageButtons(post int64, lang string, page, pages int) discord.LayoutComponent {
	return discord.NewActionRow(
		discord.NewSecondaryButton(r.text(msgFirst()), pageID(post, lang, navFirst, 1)).WithDisabled(page == 1),
		discord.NewSecondaryButton(r.text(msgPrev()), pageID(post, lang, navPrev, max(page-1, 1))).WithDisabled(page == 1),
		discord.NewSecondaryButton(r.text(msgNext()), pageID(post, lang, navNext, min(page+1, pages))).WithDisabled(page == pages),
		discord.NewSecondaryButton(r.text(msgLast()), pageID(post, lang, navLast, pages)).WithDisabled(page == pages),
	)
}

// langMenu is a list's languages and the one shown.
type langMenu struct {
	langs []langCount // the most first
	// own is how many of langs have an option of their own; the rest, other, share langOther.
	own   int
	other map[string]bool
	lang  string // a language, langAll or langOther
}

// newLangMenu is the menu of langs showing lang: langOther when lang has no option of its own any
// more, langAll when no change has it or there is one language only.
func newLangMenu(langs []langCount, lang string) langMenu {
	m := langMenu{langs: langs, own: len(langs), other: map[string]bool{}, lang: langAll}
	if m.own > maxOptions-1 { // All languages takes one
		m.own = maxOptions - 2 // and Other one
	}
	for _, l := range langs[m.own:] {
		m.other[l.lang] = true
	}
	switch {
	case len(langs) < 2: // no menu to change it with
	case m.other[lang], lang == langOther && len(m.other) > 0:
		m.lang = langOther
	case slices.ContainsFunc(langs, func(l langCount) bool { return l.lang == lang }):
		m.lang = lang
	}
	return m
}

// shows reports whether the menu's choice lists c.
func (m *langMenu) shows(c *extindex.Change) bool {
	switch m.lang {
	case langAll:
		return true
	case langOther:
		return m.other[langOf(c)]
	default:
		return m.lang == langOf(c)
	}
}

// langSelect is the language menu of post's list.
func (r *renderer) langSelect(post int64, m langMenu) discord.StringSelectMenuComponent {
	option := func(label, value string) discord.StringSelectMenuOption {
		return discord.NewStringSelectMenuOption(label, value).WithDefault(value == m.lang)
	}
	opts := []discord.StringSelectMenuOption{option(r.text(msgLangAll()), langAll)}
	for _, l := range m.langs[:m.own] {
		opts = append(opts, option(r.text(msgLangOption(l.lang, l.count)), l.lang))
	}
	if rest := m.langs[m.own:]; len(rest) > 0 {
		n := 0
		for _, l := range rest {
			n += l.count
		}
		opts = append(opts, option(r.text(msgLangOption(r.text(msgLangOther()), n)), langOther))
	}
	return discord.NewStringSelectMenu(langID(post), "", opts...)
}
