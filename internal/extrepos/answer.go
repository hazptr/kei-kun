package extrepos

import (
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"golang.org/x/text/language"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
)

// Bounds of /ext's answers (ADR 0010's lookup amendment), in UTF-16 code units unless named
// otherwise.
const (
	maxField        = 1024 // Discord's limit on a field's value
	maxShownSources = 10   // sources an answer lists
	maxChoiceName   = 100  // Discord's limit on a choice's name
	maxChoiceRepo   = 30   // of the repository's name in a choice
	maxChoiceVer    = 20   // runes of the version in a choice
	maxListRepo     = 50   // runes of the repository's name in a list line
	maxAnswerEmbeds = 6000 // Discord's limit across a message's embeds
	// issueRoom is what the answer keeps free within maxAnswerEmbeds for the open issues field
	// a later slice adds (ADR 0011 §10): its name and a full value.
	issueRoom = 50 + maxField
)

// Field select keys of the catalog, in the answer's order.
const (
	fieldVersion  = "version"
	fieldLanguage = "language"
	fieldContent  = "content"
	fieldLibrary  = "library"
	fieldPackage  = "package"
	fieldSources  = "sources"
)

// answer is what /ext found: one package (found), a removed one (removed), a list (list,
// total), or nothing.
type answer struct {
	found   *foundRow
	removed *removedRow
	list    []listedRow // at most maxListed, of total
	total   int
}

// shows reports whether the answer shows an extension: anything but nothing found.
func (a *answer) shows() bool { return a.found != nil || a.removed != nil || len(a.list) > 0 }

// foundRow is a listed package and its repository, as the answer shows it.
type foundRow struct {
	pkg       Package
	repo      Repo
	versionAt *time.Time // when the bot saw its code published; nil from the seed
}

// removedRow is a tombstone: its name, last version and code, repository and removal.
type removedRow struct {
	pkg      Package
	repoName string
	at       time.Time
}

// listedRow is a line of a free-text answer's list.
type listedRow struct {
	pkg      Package // Pkg, Name, Langs
	repoName string
}

// answerMessage is a's message, pinging nobody, in the locale text renders.
func answerMessage(text func(core.Msg) string, a *answer) discord.MessageCreate {
	mc := discord.MessageCreate{AllowedMentions: &discord.AllowedMentions{}}
	switch {
	case a.found != nil:
		mc.Embeds = []discord.Embed{packageEmbed(text, a.found)}
	case a.removed != nil:
		mc.Embeds = []discord.Embed{removedEmbed(text, a.removed)}
	case len(a.list) > 0:
		mc.Embeds = []discord.Embed{listEmbed(text, a.list, a.total)}
	default:
		mc.Content = text(msgNotFound())
	}
	return mc
}

// packageEmbed is a package's answer: the repository as author line, the name linking to the
// line link of the repository's link setting, the icon, and the fields Version, Language,
// Content, Library, Package and Sources (those with a value). Within Discord's limits by
// construction, with issueRoom to spare.
func packageEmbed(text func(core.Msg) string, f *foundRow) discord.Embed {
	r := newRenderer(text, language.English, f.repo, Filter{})
	p := &f.pkg
	e := discord.Embed{
		Author: r.author(), Title: text(msgValue(discordfmt.Escape(shownName(p)))), URL: packageLink(f.repo, p),
		Color: discordfmt.ColorBlue,
	}
	if p.Icon != "" {
		e.Thumbnail = &discord.EmbedResource{URL: p.Icon}
	}
	version := text(msgValue(r.versionOf(p, false)))
	if f.versionAt != nil {
		version += text(msgSep()) + text(msgValue(discordfmt.Relative(*f.versionAt)))
	}
	field := func(key, value string, inline bool) {
		e.Fields = append(e.Fields, discord.EmbedField{Name: text(msgField(key)), Value: value, Inline: &inline})
	}
	field(fieldVersion, version, true)
	if l := shownLang(p.Langs); l != "" {
		field(fieldLanguage, text(msgValue(l)), true)
	}
	field(fieldContent, text(msgContent(string(p.Content))), true)
	if p.Lib != "" {
		field(fieldLibrary, text(msgValue(p.Lib)), true)
	}
	field(fieldPackage, text(msgPackage(p.Pkg)), false)
	if s := sourceLines(text, p.Sources); s != "" {
		field(fieldSources, s, false)
	}
	return e
}

// sourceLines is the Sources field: a line per source, at most maxShownSources, while they fit in
// maxField with room for the "and N more" line closing a list that was cut.
func sourceLines(text func(core.Msg) string, sources []Source) string {
	lines := make([]string, 0, min(len(sources), maxShownSources))
	for i := range sources {
		if i == maxShownSources {
			break
		}
		lines = append(lines, sourceLine(text, &sources[i]))
	}
	if len(lines) == len(sources) {
		if all := strings.Join(lines, "\n"); units(all) <= maxField {
			return all
		}
	}
	room := maxField - 1 - units(text(msgMore(len(sources))))
	n, used := 0, 0
	for _, l := range lines {
		cost := units(l)
		if n > 0 {
			cost++
		}
		if used+cost > room {
			break
		}
		used += cost
		n++
	}
	more := text(msgMore(len(sources) - n))
	if n == 0 {
		return more
	}
	return strings.Join(lines[:n], "\n") + "\n" + more
}

// sourceLine is one source: name, language and a link to its site shown as the host, each
// left out when empty.
func sourceLine(text func(core.Msg) string, s *Source) string {
	var parts []string
	if n := discordfmt.Truncate(discordfmt.Plain(s.Name), maxShownName); n != "" {
		parts = append(parts, text(msgValue(discordfmt.Escape(n))))
	}
	if s.Lang != "" {
		parts = append(parts, text(msgValue(s.Lang)))
	}
	if u, err := url.Parse(s.URL); s.URL != "" && err == nil && u.Hostname() != "" {
		parts = append(parts, text(msgSourceLink(discordfmt.EscapeInline(u.Hostname()), linkTarget(s.URL))))
	}
	return strings.Join(parts, text(msgSep()))
}

// linkTarget percent-encodes what would end a markdown link's target early or break it: the
// source URL rule (§3) allows parentheses and angle brackets.
func linkTarget(u string) string {
	return strings.NewReplacer("(", "%28", ")", "%29", "<", "%3C", ">", "%3E", " ", "%20").Replace(u)
}

// removedEmbed is a removed package's answer: the repository as author line and `<name>
// <version>: removed <date>`.
func removedEmbed(text func(core.Msg) string, rm *removedRow) discord.Embed {
	r := newRenderer(text, language.English, Repo{Name: rm.repoName}, Filter{})
	date := text(msgValue("<t:" + strconv.FormatInt(rm.at.Unix(), 10) + ":D>"))
	return discord.Embed{
		Author:      r.author(),
		Description: text(msgRemoved(discordfmt.EscapeInline(shownName(&rm.pkg)), r.versionOf(&rm.pkg, false), date)),
		Color:       discordfmt.ColorGrey,
	}
}

// listEmbed is a free-text answer naming several packages: the count as title, then a line per
// package (`<name> · <lang> · <repository>`), and "and N more" past the lines listed.
func listEmbed(text func(core.Msg) string, rows []listedRow, total int) discord.Embed {
	rows = rows[:min(len(rows), maxListed)]
	lines := make([]string, 0, len(rows)+1)
	for i := range rows {
		parts := []string{text(msgName(discordfmt.EscapeInline(shownName(&rows[i].pkg))))}
		if l := shownLang(rows[i].pkg.Langs); l != "" {
			parts = append(parts, text(msgValue(l)))
		}
		parts = append(parts, text(msgValue(discordfmt.EscapeInline(discordfmt.Truncate(rows[i].repoName, maxListRepo)))))
		lines = append(lines, strings.Join(parts, text(msgSep())))
	}
	if total > len(rows) {
		lines = append(lines, text(msgMore(total-len(rows))))
	}
	return discord.Embed{
		Title: text(msgMatches(max(total, len(rows)))), Description: strings.Join(lines, "\n"), Color: discordfmt.ColorBlue,
	}
}

// choiceName is an autocomplete choice's name: `<name> · <lang> · <version> · <repository>`,
// plain text (Discord shows it as typed), the version cut to maxChoiceVer runes, the
// repository to maxChoiceRepo units and the name to what is left of maxChoiceName.
func choiceName(text func(core.Msg) string, c *choiceRow) string {
	sep := text(msgSep())
	var tail string
	if l := shownLang(c.pkg.Langs); l != "" {
		tail += sep + text(msgValue(l))
	}
	version := c.pkg.Version
	if version == "" {
		version = strconv.FormatInt(c.pkg.Code, 10)
	}
	tail += sep + text(msgValue(discordfmt.Truncate(discordfmt.Plain(version), maxChoiceVer)))
	tail += sep + text(msgValue(cutUnits(discordfmt.Plain(c.repoName), maxChoiceRepo)))
	name := text(msgValue(cutUnits(discordfmt.Plain(shownName(&c.pkg)), maxChoiceName-units(tail))))
	return cutUnits(name+tail, maxChoiceName)
}

// cutUnits is s in at most room UTF-16 units: whole when it fits, else its longest prefix that
// fits with "…" after it.
func cutUnits(s string, room int) string {
	if units(s) <= room {
		return s
	}
	if room <= 1 {
		return ""
	}
	var b strings.Builder
	used := 0
	for _, c := range s {
		n := units(string(c))
		if used+n+1 > room {
			break
		}
		b.WriteRune(c)
		used += n
	}
	return b.String() + "…"
}
