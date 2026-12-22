package extlookup

import (
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extissues"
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
	maxAuthor       = 100  // Discord's limit on an embed's author name
	maxShownName    = 100  // runes of a source's name before escaping
	// issueRoom is what the answer keeps free within maxAnswerEmbeds for the open issues field
	// (ADR 0011 §10), which goes last: its name and a full value.
	issueRoom     = maxIssueName + maxField
	maxIssueName  = 50  // of the open issues field's name
	maxIssues     = 3   // issues the field lists
	maxIssueTitle = 100 // runes of an issue's title, as hints cut it
	maxIssueRepo  = 140 // runes of an issue's repository: GitHub's owner (39), "/" and name (100)
	maxIssueURL   = 200 // bytes of an issue's link; a longer one isn't linked
)

// githubLink is the prefix of every link the open issues field makes: the issue itself on
// GitHub, never a URL from its text (ADR 0011's links in GitHub text).
const githubLink = "https://github.com/"

// Field select keys of the catalog, in the answer's order.
const (
	fieldVersion  = "version"
	fieldLanguage = "language"
	fieldContent  = "content"
	fieldLibrary  = "library"
	fieldPackage  = "package"
	fieldSources  = "sources"
	fieldIssues   = "issues"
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
	pkg       extindex.Package
	repo      extindex.Repo
	versionAt *time.Time // when the bot saw its code published; nil from the seed
	// issues are the open issues that name the package (ADR 0011 §10); nil leaves the field out.
	issues *extissues.Issues
}

// removedRow is a tombstone: its name, last version and code, repository and removal.
type removedRow struct {
	pkg      extindex.Package
	repoName string
	at       time.Time
}

// listedRow is a line of a free-text answer's list.
type listedRow struct {
	pkg      extindex.Package // Pkg, Name, Langs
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
// Content, Library, Package and Sources (those with a value), then Open issues when f has them.
// Within Discord's limits by construction: issueRoom is kept for the last field.
func packageEmbed(text func(core.Msg) string, f *foundRow) discord.Embed {
	p := &f.pkg
	e := discord.Embed{
		Author: author(extindex.ShownRepo(f.repo)), Title: text(msgValue(discordfmt.Escape(extindex.ShownName(p)))), URL: extindex.PackageLink(f.repo, p),
		Color: discordfmt.ColorBlue,
	}
	if p.Icon != "" {
		e.Thumbnail = &discord.EmbedResource{URL: p.Icon}
	}
	version := text(msgValue(versionText(p)))
	if f.versionAt != nil {
		version += text(msgSep()) + text(msgValue(discordfmt.Relative(*f.versionAt)))
	}
	field := func(key, value string, inline bool) {
		e.Fields = append(e.Fields, discord.EmbedField{Name: text(msgField(key)), Value: value, Inline: &inline})
	}
	field(fieldVersion, version, true)
	if l := extindex.ShownLang(p.Langs); l != "" {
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
	if f.issues != nil {
		field(fieldIssues, issueLines(text, f.issues), false)
	}
	return e
}

// issueLines is the Open issues field (ADR 0011 §10): the count, then a line per issue of the
// top, at most maxIssues, `[owner/name#123](url) <title>`, while they fit in maxField. Each line
// gets an even share of what is left; a title is cut to its line's room, a link that doesn't
// fit is left out (the reference stays), and a reference that doesn't fit ends the list.
func issueLines(text func(core.Msg) string, is *extissues.Issues) string {
	top := is.Top[:min(len(is.Top), maxIssues)]
	lines := make([]string, 1, 1+len(top))
	lines[0] = text(msgIssueCount(is.Count))
	used := discordfmt.Units(lines[0])
	for i := range top {
		room := (maxField-used)/(len(top)-i) - 1 // the line break before it
		line := issueLine(text, &top[i], room)
		if line == "" {
			break
		}
		lines = append(lines, line)
		used += 1 + discordfmt.Units(line)
	}
	return strings.Join(lines, "\n")
}

// issueLine is one issue in at most room UTF-16 units: its reference linked to the issue on
// GitHub when the link fits and is one a message may make (discordfmt.SafeLink), and its title
// from GitHub cut to maxIssueTitle runes and to what is left, both through discordfmt.Inline;
// "" when not even the reference fits.
func issueLine(text func(core.Msg) string, is *extissues.Issue, room int) string {
	// Escape, not EscapeInline: an unlinked reference starts its line.
	repo := discordfmt.Escape(discordfmt.Defuse(discordfmt.Plain(discordfmt.Truncate(discordfmt.Plain(is.Repo), maxIssueRepo))))
	ref := text(msgIssueRef(repo, is.Number))
	if u := discordfmt.SafeLink(is.URL, githubLink, maxIssueURL); u != "" {
		if linked := text(msgIssueLink(ref, u)); discordfmt.Units(text(msgIssueLine(linked, ""))) < room {
			ref = linked
		}
	}
	head := discordfmt.Units(text(msgIssueLine(ref, "")))
	if head >= room {
		return ""
	}
	title := discordfmt.Defuse(discordfmt.Truncate(discordfmt.Plain(is.Title), maxIssueTitle))
	if title == "" {
		return ref
	}
	return text(msgIssueLine(ref, discordfmt.Cut(title, room-head, discordfmt.EscapeInline)))
}

// sourceLines is the Sources field: a line per source, at most maxShownSources, while they fit in
// maxField with room for the "and N more" line closing a list that was cut.
func sourceLines(text func(core.Msg) string, sources []extindex.Source) string {
	lines := make([]string, 0, min(len(sources), maxShownSources))
	for i := range sources {
		if i == maxShownSources {
			break
		}
		lines = append(lines, sourceLine(text, &sources[i]))
	}
	if len(lines) == len(sources) {
		if all := strings.Join(lines, "\n"); discordfmt.Units(all) <= maxField {
			return all
		}
	}
	room := maxField - 1 - discordfmt.Units(text(msgMore(len(sources))))
	n, used := 0, 0
	for _, l := range lines {
		cost := discordfmt.Units(l)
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
func sourceLine(text func(core.Msg) string, s *extindex.Source) string {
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
	date := text(msgValue("<t:" + strconv.FormatInt(rm.at.Unix(), 10) + ":D>"))
	return discord.Embed{
		Author:      author(rm.repoName),
		Description: text(msgRemoved(discordfmt.EscapeInline(extindex.ShownName(&rm.pkg)), versionText(&rm.pkg), date)),
		Color:       discordfmt.ColorGrey,
	}
}

// listEmbed is a free-text answer naming several packages: the count as title, then a line per
// package (`<name> · <lang> · <repository>`), and "and N more" past the lines listed.
func listEmbed(text func(core.Msg) string, rows []listedRow, total int) discord.Embed {
	rows = rows[:min(len(rows), maxListed)]
	lines := make([]string, 0, len(rows)+1)
	for i := range rows {
		parts := []string{text(msgName(discordfmt.EscapeInline(extindex.ShownName(&rows[i].pkg))))}
		if l := extindex.ShownLang(rows[i].pkg.Langs); l != "" {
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
// repository to maxChoiceRepo units and the name to what is left of maxChoiceName (discordfmt.Cut:
// a room of 1 holds just "…"; the tail always leaves the name far more).
func choiceName(text func(core.Msg) string, c *choiceRow) string {
	sep := text(msgSep())
	var tail string
	if l := extindex.ShownLang(c.pkg.Langs); l != "" {
		tail += sep + text(msgValue(l))
	}
	version := c.pkg.Version
	if version == "" {
		version = strconv.FormatInt(c.pkg.Code, 10)
	}
	tail += sep + text(msgValue(discordfmt.Truncate(discordfmt.Plain(version), maxChoiceVer)))
	tail += sep + text(msgValue(discordfmt.Cut(discordfmt.Plain(c.repoName), maxChoiceRepo, asIs)))
	name := text(msgValue(discordfmt.Cut(discordfmt.Plain(extindex.ShownName(&c.pkg)), maxChoiceName-discordfmt.Units(tail), asIs)))
	return discordfmt.Cut(name+tail, maxChoiceName, asIs)
}

// asIs is discordfmt.Cut's escape for plain text (a choice's name, shown as typed): none.
func asIs(s string) string { return s }

// author is an answer's author line: the repository's shown name, cut to Discord's limit. Discord
// doesn't render markdown there, so it isn't escaped.
func author(name string) *discord.EmbedAuthor {
	return &discord.EmbedAuthor{Name: discordfmt.Truncate(name, maxAuthor)}
}

// versionText is p's version, escaped; an empty version shows the code alone.
func versionText(p *extindex.Package) string {
	if p.Version == "" {
		return strconv.FormatInt(p.Code, 10)
	}
	return discordfmt.EscapeInline(p.Version)
}
