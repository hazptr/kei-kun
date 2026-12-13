package github

import (
	"strings"
	"unicode"
	"unicode/utf16"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/extmatch"
)

// Limits of a reply: Discord's, in UTF-16 code units, and the ADR's (§6, §7, §9).
const (
	maxEmbedTitle  = 256
	maxDescription = 4096
	maxRefs        = 3   // references in one reply (§6)
	maxLabels      = 5   // labels on a reference (§6)
	maxListItems   = 10  // matches in a search answer (§7)
	maxHintIssues  = 3   // issues in a hint (§9)
	maxHintTitle   = 100 // runes of a hint line's title (§9)
	maxListTitle   = 80  // runes of a search line's title: 10 lines at their longest fit a description
	maxLabel       = 50  // runes of a label: GitHub's limit on a label name
	maxLogin       = 39  // runes of a login: GitHub's limit on a username
	maxURL         = 200 // bytes of a link; longer ones aren't linked
	maxAuthor      = 256 // units of an embed's author line: Discord's limit
)

// githubURL is the prefix of every link a reply makes.
const githubURL = "https://github.com/"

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
	Item Item
}

// ReferenceReply is the reply to a message with references (§6): one compact embed per
// reference, at most 3, as a reply to replyTo that pings nobody.
func ReferenceReply(replyTo snowflake.ID, refs []Ref) discord.MessageCreate {
	r := newRenderer(core.Msg.English)
	refs = refs[:min(len(refs), maxRefs)]
	embeds := make([]discord.Embed, len(refs))
	for i := range refs {
		embeds[i] = r.itemEmbed(&refs[i])
	}
	return reply(replyTo, embeds)
}

// ItemReply is /issue search's answer for a chosen item (§7): its compact embed, pinging nobody.
func ItemReply(ref Ref) discord.MessageCreate {
	return message(newRenderer(core.Msg.English).itemEmbed(&ref))
}

// SearchReply is /issue search's answer for free text (§7): the first 10 items of repo, one line
// each, under the total count of matches, pinging nobody.
func SearchReply(repo string, items []Item, total int) discord.MessageCreate {
	return message(newRenderer(core.Msg.English).list(repo, items, total))
}

// HintReply is a support hint (§9): up to 3 open issues, as a reply to replyTo by author that
// pings nobody, with the Dismiss button for author in thread (0 outside a thread).
func HintReply(replyTo, author, thread snowflake.ID, issues []extmatch.Issue) discord.MessageCreate {
	m := reply(replyTo, []discord.Embed{newRenderer(core.Msg.English).hint(issues)})
	m.Components = []discord.LayoutComponent{discord.NewActionRow(
		discord.NewSecondaryButton(msgDismiss().English(), dismissID(author, thread)),
	)}
	return m
}

// dismissID is the Dismiss button's custom ID, `/github/dismiss/<author>/<thread>` (thread 0
// outside a thread): at most 55 characters, within Discord's 100.
func dismissID(author, thread snowflake.ID) string {
	return "/github/dismiss/" + author.String() + "/" + thread.String()
}

// message is a message of embeds that pings nobody: no allowed mention, and every title,
// label and login made inline as well.
func message(embeds ...discord.Embed) discord.MessageCreate {
	return discord.MessageCreate{Embeds: embeds, AllowedMentions: &discord.AllowedMentions{}}
}

// reply is message as a reply to replyTo, without a ping (RepliedUser false). disgo drops
// fail_if_not_exists when false (omitempty), so Discord's default applies: a reply to a message
// deleted meanwhile is refused, and the sender sends it again without the reference (ADR 0011 §6).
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
	room := maxEmbedTitle - units(r.text(msgTitle(num, "")))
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
func (r *renderer) details(it *Item) string {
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
func (r *renderer) list(repo string, items []Item, total int) discord.Embed {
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
func (r *renderer) listLines(items []Item) []string {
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
		room := share - units(head)
		if room < 1 {
			break
		}
		line := head + fit(discordfmt.Truncate(discordfmt.Plain(it.Title), maxListTitle), room)
		lines = append(lines, line)
		left -= units(line)
	}
	return lines
}

// hint is the hint's embed: its title, then a line per issue, at most 3:
// `[owner/name#123](url) <title>`, titles cut to 100 runes.
func (r *renderer) hint(issues []extmatch.Issue) discord.Embed {
	issues = issues[:min(len(issues), maxHintIssues)]
	lines := make([]string, len(issues))
	for i := range issues {
		is := &issues[i]
		ref := r.text(msgRepoNumber(short(is.Repo, maxRepo), is.Number))
		lines[i] = r.text(msgTitle(r.linked(ref, is.URL), short(is.Title, maxHintTitle)))
	}
	return discord.Embed{Title: r.text(msgHint()), Description: strings.Join(lines, "\n"), Color: discordfmt.ColorBlue}
}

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
func state(it *Item) string {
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
func color(it *Item) int {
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
// bytes, of letters, digits and "-._/" only, so it can't break out of a markdown link or point
// anywhere else. GitHub's html_url always is one.
func link(u string) string {
	path, ok := strings.CutPrefix(u, githubURL)
	if !ok || path == "" || len(u) > maxURL {
		return ""
	}
	for i := range len(path) {
		switch c := path[i]; {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '.', c == '_', c == '/':
		default:
			return ""
		}
	}
	return u
}

// author is an embed's author line: the repository, through the text rule and cut to
// Discord's 256 units. Discord doesn't render markdown there, so it isn't escaped.
func author(repo string) *discord.EmbedAuthor {
	return &discord.EmbedAuthor{Name: cut(discordfmt.Plain(repo), maxAuthor, func(s string) string { return s })}
}

// short is text from GitHub cut to n runes and made inline.
func short(s string, n int) string {
	return inline(discordfmt.Truncate(discordfmt.Plain(s), n))
}

// inline is text from GitHub for the middle of a line: one line by the text rule
// (discordfmt.Plain: no line breaks, so no heading or forged line, no bidirectional overrides or
// other invisible characters), defused (defuse), and Discord's markdown escaped, so a mention
// (<@id>, <@&id>) loses its closing ">" to an escape and doesn't render. Embeds never ping and
// replies allow no mention; this keeps the text from even looking like one.
func inline(s string) string {
	return discordfmt.EscapeInline(defuse(discordfmt.Plain(s)))
}

// defuse breaks @everyone and @here with a zero-width space after the "@", and every URL scheme
// with one after its ":", so no URL in the text links: Discord's link pattern needs "://" whole
// (a zero-width space after it isn't whitespace to Discord, so the link would still match).
// Applied before escaping, so no backslash lands inside.
func defuse(s string) string {
	return strings.NewReplacer("@everyone", "@\u200beveryone", "@here", "@\u200bhere", "://", ":\u200b//").Replace(s)
}

// fit is inline(s) in at most room UTF-16 units: whole when it fits, else the longest prefix
// that fits with "…" after it, never splitting an escape from its character.
func fit(s string, room int) string {
	return cut(defuse(discordfmt.Plain(s)), room, discordfmt.EscapeInline)
}

// cut is esc(s) in at most room UTF-16 units: whole when it fits, else esc of the longest prefix
// whose escape fits with "…" after it, each character escaped on its own so an escape stays with
// its character. The cut moves back before combining marks and joiners so it doesn't split a
// character from its accent or an emoji sequence (an approximation of grapheme boundaries).
func cut(s string, room int, esc func(string) string) string {
	if out := esc(s); units(out) <= room {
		return out
	}
	if room <= 0 {
		return ""
	}
	rs := []rune(s)
	pieces := make([]string, 0, len(rs))
	used := 0
	for _, c := range rs {
		e := esc(string(c))
		if used+units(e)+1 > room {
			break
		}
		pieces = append(pieces, e)
		used += units(e)
	}
	n := len(pieces)
	for n > 0 && n < len(rs) && (joins(rs[n]) || rs[n-1] == zwj) {
		n--
	}
	return strings.Join(pieces[:n], "") + "…"
}

// zwj is the zero-width joiner, which ties emoji into one.
const zwj = '\u200d'

// joins reports whether c attaches to the character before it: a combining mark (variation
// selectors included), an emoji modifier or the zero-width joiner.
func joins(c rune) bool {
	return c == zwj || unicode.Is(unicode.M, c) || (c >= 0x1F3FB && c <= 0x1F3FF)
}

// units is s's length in UTF-16 code units, what Discord's limits count: a character outside
// the BMP is two.
func units(s string) int {
	n := 0
	for _, c := range s {
		n += utf16.RuneLen(c)
	}
	return n
}
