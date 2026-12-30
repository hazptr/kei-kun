package github

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/extmatch"
	"github.com/hazptr/kei-kun/internal/extstatus"
	"github.com/hazptr/kei-kun/internal/githubapi"
	"github.com/hazptr/kei-kun/internal/githubapi/ghhttp"
)

// Limits of a reply: Discord's, in UTF-16 code units, and the ADR's (§6, §7, §9).
const (
	maxEmbedTitle  = 256
	maxDescription = 4096
	maxRefs        = 3                  // references in one reply (§6)
	maxLabels      = 5                  // labels on a reference (§6)
	maxListItems   = 10                 // matches in a search answer (§7)
	maxHintIssues  = 3                  // issues in a hint (§9)
	maxHintTitle   = extissues.MaxTitle // runes of a hint line's title (§9)
	maxHintName    = extissues.MaxName  // runes of an extension's name in a hint (§9)
	maxListTitle   = 80                 // runes of a search line's title: 10 lines at their longest fit a description
	maxLabel       = 50                 // runes of a label: GitHub's limit on a label name
	maxLogin       = 39                 // runes of a login: GitHub's limit on a username
	maxURL         = 200                // bytes of a link; longer ones aren't linked
	maxAuthor      = 256                // units of an embed's author line: Discord's limit
)

// cardURL is the prefix of an embed's card image.
const cardURL = "https://opengraph.githubassets.com/"

// State select keys of the catalog's state message.
const (
	stateOpen       = "open"
	stateDraft      = "draft"
	stateMerged     = "merged"
	stateNotPlanned = "not_planned"
	stateClosed     = "closed"
)

// Ref is an item a reply shows and the repository (owner/name) it is in.
type Ref struct {
	Repo string
	Item githubapi.Item
}

// ReferenceReply is the reply to a message with references (§6): one compact embed per
// reference, at most 3, with GitHub's card image when image is set, as a reply to replyTo that
// pings nobody.
func ReferenceReply(replyTo snowflake.ID, refs []Ref, image bool) discord.MessageCreate {
	r := newRenderer(core.Msg.English)
	refs = refs[:min(len(refs), maxRefs)]
	embeds := make([]discord.Embed, len(refs))
	for i := range refs {
		embeds[i] = r.itemEmbed(&refs[i])
		if image {
			embeds[i].Image = card(&refs[i])
		}
	}
	return reply(replyTo, embeds)
}

// ItemReply is /issue search's answer for a chosen item (§7): its compact embed, with GitHub's
// card image when image is set, pinging nobody.
func ItemReply(ref Ref, image bool) discord.MessageCreate {
	e := newRenderer(core.Msg.English).itemEmbed(&ref)
	if image {
		e.Image = card(&ref)
	}
	return message(e)
}

// SearchReply is /issue search's answer for free text (§7): the first 10 items of repo, one line
// each, under the total count of matches, pinging nobody.
func SearchReply(repo string, items []githubapi.Item, total int) discord.MessageCreate {
	return message(newRenderer(core.Msg.English).list(repo, items, total))
}

// HintIssue is an issue a hint shows and the names of the extensions it is about: one, or
// two when the message named both. For a fixed issue Versions are the ones to be on, in the same order;
// for one of removed extensions Removed is when each was. Other issues have neither.
type HintIssue struct {
	Issue      extissues.Issue
	Extensions []string
	Versions   []string
	Removed    []time.Time
}

// hintGroup is what a hint shows an issue as.
type hintGroup int

const (
	groupOpen hintGroup = iota
	groupSite
	groupFixed
	groupRemoved
)

func (h *HintIssue) group() hintGroup {
	switch {
	case len(h.Removed) > 0:
		return groupRemoved
	case len(h.Versions) > 0:
		return groupFixed
	case h.Issue.Site:
		return groupSite
	}
	return groupOpen
}

// HintUpdate is a status update a hint tells of and the names of the extensions it is told for.
type HintUpdate struct {
	Update     *extstatus.Update
	Extensions []string
}

// HintReply is a support hint (§9): the status updates (ADR 0044 §4), then up to 3 issues, each group (hintGroup) together, as a reply to replyTo that
// pings nobody. With fromImage the extension was read in replyTo's image: the embed's footer says so, and
// the hint isn't sent when replyTo is gone, since nothing would show what it is about.
func HintReply(replyTo snowflake.ID, issues []HintIssue, fromImage bool, updates ...HintUpdate) discord.MessageCreate {
	r := newRenderer(core.Msg.English)
	e := r.hint(updates, issues)
	if fromImage {
		e.Footer = &discord.EmbedFooter{Text: r.text(msgFromImage())}
	}
	m := reply(replyTo, []discord.Embed{e})
	m.MessageReference.FailIfNotExists = fromImage
	return m
}

// message is a message of embeds that pings nobody: no allowed mention, and every title,
// label and login made inline as well.
func message(embeds ...discord.Embed) discord.MessageCreate {
	return discord.MessageCreate{Embeds: embeds, AllowedMentions: &discord.AllowedMentions{}}
}

// reply is message as a reply to replyTo, without a ping (RepliedUser false). disgo drops
// fail_if_not_exists when false (omitempty), so Discord's default applies: a reply to a message
// deleted meanwhile is refused, and the sender sends it again without the reference (ADR 0011 §6)
// unless FailIfNotExists is set.
func reply(replyTo snowflake.ID, embeds []discord.Embed) discord.MessageCreate {
	m := message(embeds...)
	m.MessageReference = &discord.MessageReference{MessageID: &replyTo}
	return m
}

// renderer renders replies in one locale: text renders a message.
type renderer struct {
	text func(core.Msg) string
}

func newRenderer(text func(core.Msg) string) *renderer { return &renderer{text: text} }

// itemEmbed is a reference's compact embed (§6): `#123 <title>` linking to the item, the
// repository as author line, the state, labels, author and comment count, coloured by state and
// dated by its creation.
func (r *renderer) itemEmbed(ref *Ref) discord.Embed {
	it := &ref.Item
	num := r.text(msgNumber(it.Number))
	room := maxEmbedTitle - discordfmt.Units(r.text(msgTitle(num, "")))
	e := discord.Embed{
		Author:      author(ref.Repo),
		Title:       r.text(msgTitle(num, fit(it.Title, room))),
		URL:         link(it.URL),
		Description: r.details(it),
		Color:       color(it),
	}
	if !it.Created.IsZero() {
		t := it.Created
		e.Timestamp = &t
	}
	return e
}

// details is a reference's description: the state, up to 5 labels, the author and the comment
// count.
func (r *renderer) details(it *githubapi.Item) string {
	parts := []string{r.text(msgState(state(it)))}
	if len(it.Labels) > 0 {
		labels := make([]string, 0, maxLabels)
		for _, l := range it.Labels[:min(len(it.Labels), maxLabels)] {
			labels = append(labels, short(l, maxLabel))
		}
		parts = append(parts, strings.Join(labels, r.text(msgLabelSep())))
	}
	if login := short(it.Author, maxLogin); login != "" {
		parts = append(parts, r.text(msgAuthor(login)))
	}
	parts = append(parts, r.text(msgComments(max(it.Comments, 0))))
	return strings.Join(parts, r.text(msgSep()))
}

// list is the search answer's embed: the total as title, then a line per item, at most 10:
// `[#123](url) · Open · <title>`.
func (r *renderer) list(repo string, items []githubapi.Item, total int) discord.Embed {
	items = items[:min(len(items), maxListItems)]
	return discord.Embed{
		Author:      author(repo),
		Title:       r.text(msgMatches(max(total, len(items)))),
		Description: strings.Join(r.listLines(items), "\n"),
		Color:       discordfmt.ColorBlue,
	}
}

// listLines are the search list's lines within one description whatever the catalog's words:
// each line gets an equal share of the room left, its title cut to 80 runes and then to what its
// share leaves; a line whose number and state alone take its share ends the list there.
func (r *renderer) listLines(items []githubapi.Item) []string {
	sep := r.text(msgSep())
	lines := make([]string, 0, len(items))
	left := maxDescription
	for i := range items {
		it := &items[i]
		if i > 0 {
			left-- // the line break
		}
		rest := len(items) - i
		share := (left - (rest - 1)) / rest
		head := r.linked(r.text(msgNumber(it.Number)), it.URL) + sep + r.text(msgState(state(it))) + sep
		room := share - discordfmt.Units(head)
		if room < 1 {
			break
		}
		line := head + fit(discordfmt.Truncate(discordfmt.Plain(it.Title), maxListTitle), room)
		lines = append(lines, line)
		left -= discordfmt.Units(line)
	}
	return lines
}

// hint is hintOf for at most 3 issues, the last left out until it fits: only beside updates, as 3 alone do.
func (r *renderer) hint(updates []HintUpdate, issues []HintIssue) discord.Embed {
	issues = issues[:min(len(issues), maxHintIssues)]
	e := r.hintOf(updates, issues)
	for len(issues) > 0 && discordfmt.Units(e.Description) > maxDescription {
		issues = issues[:len(issues)-1]
		e = r.hintOf(updates, issues)
	}
	return e
}

// hintOf is the hint's embed: each update's text, then a line per issue: `[owner/name#123](url) <title>`,
// titles cut to 100 runes. The first update, or without any the first group of issues, makes the title, with the
// extensions it is about; another follows under a heading of its own. With two extensions that don't share a
// name, each issue's line starts with the name of its own. After a group comes what it means (groupNotes), set
// off when the group made the title but for the fixed one.
func (r *renderer) hintOf(updates []HintUpdate, issues []HintIssue) discord.Embed {
	about := extensionNames(issues)
	var title string
	lines := make([]string, 0, 3*len(updates)+2*len(issues)+4)
	for i := range updates {
		u := &updates[i]
		about = distinctNames(append(about, u.Extensions...))
		if names := distinctNames(u.Extensions); i == 0 {
			title = r.hintTitle(extstatus.Title, names)
		} else {
			lines = append(lines, "", "**"+r.text(extstatus.Title(r.names(names, func(n string) string { return short(n, maxHintName) })))+"**")
		}
		lines = append(lines, u.Update.Text(r.text))
	}
	named := len(about) > 1
	for rest := issues; len(rest) > 0; {
		g := rest[0].group()
		n := slices.IndexFunc(rest, func(h HintIssue) bool { return h.group() != g })
		if n < 0 {
			n = len(rest)
		}
		part, first := rest[:n], len(updates) == 0 && len(rest) == len(issues)
		rest = rest[n:]
		if first {
			title = r.hintTitle(groupTitle(g), extensionNames(part))
		} else {
			lines = append(lines, "", r.text(groupHeading(g)))
		}
		for i := range part {
			lines = append(lines, r.hintLine(&part[i], named))
		}
		if first && g != groupFixed {
			lines = append(lines, "")
		}
		lines = append(lines, r.groupNotes(g, part)...)
	}
	return discord.Embed{Title: title, Description: strings.Join(lines, "\n"), Color: discordfmt.ColorBlue}
}

// groupTitle is the title of a hint that starts with a group.
func groupTitle(g hintGroup) func(names string) core.Msg {
	switch g {
	case groupSite:
		return msgHintSiteOnly
	case groupFixed:
		return msgHintFixedOnly
	case groupRemoved:
		return msgHintRemoved
	default:
		return msgHint
	}
}

// groupHeading is the heading of a group after another, or after an update.
func groupHeading(g hintGroup) core.Msg {
	switch g {
	case groupSite:
		return msgHintSite()
	case groupFixed:
		return msgHintFixed()
	case groupRemoved:
		return msgHintRemovedOnly()
	default:
		return msgHintOpen()
	}
}

// groupNotes are the lines after a group's issues: to wait for the fix of open ones, that a site problem
// needs no report, the versions to be on, or when the extensions were removed.
func (r *renderer) groupNotes(g hintGroup, issues []HintIssue) []string {
	switch g {
	case groupSite:
		return []string{r.text(msgHintSiteNote())}
	case groupFixed:
		return r.extensionLines(issues, func(h *HintIssue, i int) core.Msg {
			return msgHintVersion(r.text(msgFixedExtension(short(h.Extensions[i], maxHintName), short(h.Versions[i], maxVersion))))
		})
	case groupRemoved:
		return r.extensionLines(issues, func(h *HintIssue, i int) core.Msg {
			return msgHintRemovedNote(short(h.Extensions[i], maxHintName), discordfmt.Date(h.Removed[i]))
		})
	default:
		return []string{r.text(msgHintOpenNote())}
	}
}

// extensionNames are the names of the extensions issues are about, each once.
func extensionNames(issues []HintIssue) []string {
	var all []string
	for i := range issues {
		all = append(all, issues[i].Extensions...)
	}
	return distinctNames(all)
}

// hintTitle is title with names, each cut to its share of the room; "" without names.
func (r *renderer) hintTitle(title func(names string) core.Msg, names []string) string {
	if len(names) == 0 {
		return ""
	}
	room := maxEmbedTitle - discordfmt.Units(r.text(title(r.names(names, func(string) string { return "" }))))
	return r.text(title(r.names(names, func(n string) string {
		return discordfmt.Cut(discordfmt.Defuse(shownName(n)), room/len(names), discordfmt.EscapeInline)
	})))
}

// hintLine is an issue's line, with named after the names of its extensions.
func (r *renderer) hintLine(h *HintIssue, named bool) string {
	ref := r.text(msgRepoNumber(short(h.Issue.Repo, maxRepo), h.Issue.Number))
	line := r.text(msgTitle(r.linked(ref, h.Issue.URL), short(h.Issue.Title, maxHintTitle)))
	if !named {
		return line
	}
	// Escape, not EscapeInline: the name starts its line.
	return r.text(msgHintAbout(r.names(distinctNames(h.Extensions), func(n string) string {
		return discordfmt.Escape(discordfmt.Defuse(shownName(n)))
	}), line))
}

// extensionLines are a line per extension of issues, of its first issue there.
func (r *renderer) extensionLines(issues []HintIssue, line func(h *HintIssue, i int) core.Msg) []string {
	var names, lines []string
	for i := range issues {
		for j, n := range issues[i].Extensions {
			if all := distinctNames(append(names, n)); len(all) > len(names) {
				names = all
				lines = append(lines, r.text(line(&issues[i], j)))
			}
		}
	}
	return lines
}

// names are one or two extensions' names, each through esc, as one text.
func (r *renderer) names(names []string, esc func(string) string) string {
	if len(names) == 1 {
		return esc(names[0])
	}
	return r.text(msgHintBoth(esc(names[0]), esc(names[1])))
}

// distinctNames is names without those that are the same name as one before (extmatch.Normalize).
func distinctNames(names []string) []string {
	var out []string
	for _, n := range names {
		if !slices.ContainsFunc(out, func(o string) bool { return extmatch.Normalize(o) == extmatch.Normalize(n) }) {
			out = append(out, n)
		}
	}
	return out
}

// shownName is an extension's name as a hint cuts it, before escaping.
func shownName(n string) string { return discordfmt.Truncate(discordfmt.Plain(n), maxHintName) }

// linked is text as a markdown link to u, or text alone when u isn't a link a reply makes.
func (r *renderer) linked(text, u string) string {
	if u = link(u); u == "" {
		return text
	}
	return r.text(msgLink(text, u))
}

// state is the item's state select key: open or draft while open (draft for pull requests
// only), merged, not planned or closed once closed. GitHub has no other state; anything but
// open reads as closed.
func state(it *githubapi.Item) string {
	switch {
	case it.State == stateOpen && it.IsPR && it.Draft:
		return stateDraft
	case it.State == stateOpen:
		return stateOpen
	case it.IsPR && it.Merged:
		return stateMerged
	case !it.IsPR && it.StateReason == stateNotPlanned:
		return stateNotPlanned
	default:
		return stateClosed
	}
}

// color is the item's embed colour, after GitHub's: green open, grey draft, purple merged or
// completed, grey not planned or duplicate, red a pull request closed unmerged.
func color(it *githubapi.Item) int {
	switch st := state(it); {
	case st == stateOpen:
		return discordfmt.ColorGreen
	case st == stateMerged:
		return discordfmt.ColorPurple
	case st == stateDraft, st == stateNotPlanned, it.StateReason == "duplicate":
		return discordfmt.ColorGrey
	case it.IsPR:
		return discordfmt.ColorRed
	default:
		return discordfmt.ColorPurple
	}
}

// link is u when a reply may link to it, else "": an https URL on github.com, at most maxURL
// bytes, of letters, digits and "-._/" only (discordfmt.SafeLink). GitHub's html_url always is
// one.
func link(u string) string { return discordfmt.SafeLink(u, ghhttp.Web, maxURL) }

// card is the item's GitHub card image, the one GitHub's own link preview shows:
// `https://opengraph.githubassets.com/<key>/<owner>/<name>/issues/<n>` (`/pull/<n>` for a pull
// request). The key only names the cached copy; it is the item's last update, so Discord's media
// proxy fetches a new card once the item changes. nil when the item's link wouldn't be made.
func card(ref *Ref) *discord.EmbedResource {
	u := link(itemURL(ref.Repo, ref.Item.Number, ref.Item.IsPR))
	if u == "" {
		return nil
	}
	key := strconv.FormatInt(ref.Item.Updated.Unix(), 10)
	return &discord.EmbedResource{URL: cardURL + key + "/" + strings.TrimPrefix(u, ghhttp.Web)}
}

// author is an embed's author line: the repository, through the text rule and cut to
// Discord's 256 units. Discord doesn't render markdown there, so it isn't escaped.
func author(repo string) *discord.EmbedAuthor {
	return &discord.EmbedAuthor{Name: discordfmt.Cut(discordfmt.Plain(repo), maxAuthor, func(s string) string { return s })}
}

// short is text from GitHub cut to n runes and made inline.
func short(s string, n int) string {
	return discordfmt.Inline(discordfmt.Truncate(discordfmt.Plain(s), n))
}

// fit is discordfmt.Inline(s) in at most room UTF-16 units: whole when it fits, else the longest prefix
// that fits with "…" after it, never splitting an escape from its character.
func fit(s string, room int) string {
	return discordfmt.Cut(discordfmt.Defuse(discordfmt.Plain(s)), room, discordfmt.EscapeInline)
}
