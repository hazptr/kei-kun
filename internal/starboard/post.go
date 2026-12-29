package starboard

import (
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/msgtext"
	"github.com/hazptr/kei-kun/internal/reply"
)

// The post of a message (ADR 0042 §3), pure: a container with the stars, where and when, a button to the
// original, its author's name and text, and its pictures.

const (
	// maxText is the most of a message's text that is shown, in the UTF-16 units Discord counts: 4000 for a
	// message's texts together, the rest for the line of stars, the name and the files.
	maxText = 3500
	// maxPictures is what one gallery holds.
	maxPictures = 10
	// maxFileName and maxFiles bound the names of a message's other files.
	maxFileName = 60
	maxFiles    = 240
	// maxShown is the highest number of stars counted: past it a post says so.
	maxShown = 1000
	// cutMark ends the names when not all fit.
	cutMark = "…"
)

// post is what a post on the starboard shows.
type post struct {
	guild, channel, message snowflake.ID // the original's
	at                      time.Time    // when it was sent
	stars                   int          // past maxShown: more than that
	head                    string       // the emoji before the number, as a message has it
	name                    string
	content                 content
	// covered: from a channel members opt in to see, so all of it is a spoiler.
	covered bool
	// nonce names this posting to Discord, which makes one message of it. It is the row's.
	nonce string
}

// newNonce is the nonce of a posting of message begun at at. One of the message alone would, for a few
// minutes after its post was deleted, get that one for an answer and no new one. At most 22 of the 25
// characters Discord takes.
func newNonce(message snowflake.ID, at time.Time) string {
	return strconv.FormatUint(uint64(message), 36) + "-" + strconv.FormatInt(at.UnixMilli(), 36)
}

// url is the address of the original, which finds a post again.
func (p *post) url() string { return discord.MessageURL(p.guild, p.channel, p.message) }

// texts renders the post's fixed texts (i18n.Printer).
type texts interface{ Text(m core.Msg) string }

// components are the post's.
func (p *post) components(t texts) []discord.LayoutComponent {
	text, cut := shorten(p.content.text)
	head := msgStars(p.head, p.stars, discord.ChannelMention(p.channel), discordfmt.Date(p.at))
	if p.stars > maxShown {
		head = msgStarsMore(p.head, maxShown, discord.ChannelMention(p.channel), discordfmt.Date(p.at))
	}
	parts := []discord.ContainerSubComponent{
		discord.NewSection(discord.NewTextDisplay(t.Text(head))).WithAccessory(discord.NewLinkButton(t.Text(msgButtonOpen()), p.url())),
		discord.NewTextDisplay(strings.TrimSpace("**" + p.name + "**\n" + text)),
	}
	if g := p.content.gallery(); len(g) > 0 {
		parts = append(parts, discord.NewMediaGallery(g...))
	}
	if names := p.content.fileNames(); names != "" {
		parts = append(parts, discord.NewTextDisplay(names))
	}
	return []discord.LayoutComponent{discord.ContainerComponent{
		AccentColor: discordfmt.ColorYellow, Components: parts,
		// A cut may take the mark that ends a spoiler, and show the rest of it.
		Spoiler: p.covered || cut && strings.Contains(p.content.text, spoilerMark),
	}}
}

// create is the message that posts p. It pings nobody, and Discord takes it once.
func (p *post) create(t texts) discord.MessageCreate {
	return discord.MessageCreate{
		Flags: discord.MessageFlagIsComponentsV2, Components: p.components(t), AllowedMentions: &discord.AllowedMentions{},
		Nonce: p.nonce, EnforceNonce: true,
	}
}

// update is the edit that makes a post show p. It pings nobody either: without the field Discord would.
func (p *post) update(t texts) discord.MessageUpdate {
	flags, c := discord.MessageFlagIsComponentsV2, p.components(t)
	return discord.MessageUpdate{Flags: &flags, Components: &c, AllowedMentions: &discord.AllowedMentions{}}
}

func (c *content) gallery() []discord.MediaGalleryItem {
	out := make([]discord.MediaGalleryItem, 0, min(len(c.pictures), maxPictures))
	for _, p := range c.pictures[:min(len(c.pictures), maxPictures)] {
		out = append(out, discord.MediaGalleryItem{Media: discord.UnfurledMediaItem{URL: p.url}, Description: c.alt, Spoiler: p.spoiler})
	}
	return out
}

// fileNames names the files that aren't pictures, a line each, as many as fit.
func (c *content) fileNames() string {
	var b strings.Builder
	for _, f := range c.files {
		name := discordfmt.Cut(discordfmt.Plain(f.name), maxFileName, discordfmt.EscapeInline)
		if name == "" {
			continue
		}
		if f.spoiler {
			name = spoilerMark + name + spoilerMark
		}
		line := "📎 " + name + "\n"
		if discordfmt.Units(b.String()+line) > maxFiles {
			b.WriteString(cutMark)
			break
		}
		b.WriteString(line)
	}
	return strings.TrimSpace(b.String())
}

// shorten is s in at most maxText UTF-16 units, and whether that cut it. No mention or custom emoji is cut
// in two.
func shorten(s string) (string, bool) {
	if discordfmt.Units(s) <= maxText {
		return s, false
	}
	for n := maxText; ; n -= max(1, n/50) {
		if out := discordfmt.Truncate(s, n); discordfmt.Units(out) <= maxText {
			return out, true
		}
	}
}

// authorName is the name u shows, as text for a line of its own, with nothing in it that Discord formats.
func authorName(u discord.User, m *discord.Member) string {
	for _, name := range []string{reply.ShownName(u, m), u.Username} {
		if strings.ContainsFunc(name, func(r rune) bool { return !msgtext.Blank(r) && unicode.IsPrint(r) }) {
			return discordfmt.Inline(name)
		}
	}
	return u.ID.String()
}

// postOf reports whether m is a post of the message at link, by self.
func postOf(m *discord.Message, self snowflake.ID, link string) bool {
	if m.Author.ID != self {
		return false
	}
	for _, c := range m.Components {
		box, ok := c.(discord.ContainerComponent)
		if !ok || len(box.Components) == 0 {
			continue
		}
		head, ok := box.Components[0].(discord.SectionComponent)
		if !ok {
			continue
		}
		if b, ok := head.Accessory.(discord.ButtonComponent); ok && b.URL == link {
			return true
		}
	}
	return false
}
