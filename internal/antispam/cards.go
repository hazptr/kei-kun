package antispam

import (
	"fmt"
	"iter"
	"net/url"
	"slices"
	"strings"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
)

// cardPrefix starts a card's key. Such a key makes a run by its channels only (Detector.Observe).
const cardPrefix = "card:"

// cardText is what a message shows besides its content: an app's rich embeds and components, or a poll.
type cardText struct {
	text []string // what it says
	// marks tell cards saying the same apart: the text and files they were sent with, links, pictures, buttons,
	// menus and an embed's footer and author. They are in the key, and don't make a text long enough for one.
	marks     []string
	forwarded bool
}

// cardsOf are the cards of m, posted by a user-installed app if byApp: its own, its poll and those of the
// messages it forwards. A member can't write an embed or component, so what a member's own message has of
// them is Discord's: link previews, there on one copy and missing on the next.
func cardsOf(m *discord.Message, byApp bool) []cardText {
	var out []cardText
	if byApp {
		out = append(out, appCard(m.Content, m.Attachments, m.Embeds, m.AllComponents()))
	}
	if m.Poll != nil {
		c := sentWith(m.Content, m.Attachments)
		c.poll(m.Poll)
		out = append(out, c)
	}
	for i := range m.MessageSnapshots {
		f := &m.MessageSnapshots[i].Message
		c := appCard(f.Content, f.Attachments, f.Embeds, f.AllComponents())
		c.forwarded = true
		out = append(out, c)
	}
	return slices.DeleteFunc(out, func(c cardText) bool { return len(c.text) == 0 })
}

// cardKeys are the duplicate-detection keys of the cards of m, sent in guild, apart from those of its text and
// files. As for a text, one needs minTextLen characters. A forward has them only if Discord says it comes from
// another server: passing on this one's announcements isn't spam.
func cardKeys(m *discord.Message, guild snowflake.ID, byApp bool, minTextLen int) []string {
	from := m.MessageReference
	outside := from != nil && from.GuildID != nil && *from.GuildID != guild
	var keys []string
	for _, c := range cardsOf(m, byApp) {
		if c.forwarded && !outside {
			continue
		}
		text := strings.Join(c.text, "\n")
		if !longEnough(text, minTextLen) {
			continue
		}
		if k, ok := textKey(text+"\n"+strings.Join(c.marks, "\n"), 0); ok && !slices.Contains(keys, cardPrefix+k) {
			keys = append(keys, cardPrefix+k)
		}
	}
	return keys
}

// shownText is contentOf, or, for a message without any, what its cards say.
func shownText(m *discord.Message, byApp bool) string {
	if t := contentOf(*m); t != "" {
		return t
	}
	var parts []string
	for _, c := range cardsOf(m, byApp) {
		parts = append(parts, c.text...)
	}
	return strings.Join(parts, "\n")
}

// sentWith is an empty card of a message with content and files: cards are copies only if the whole messages are.
func sentWith(content string, files []discord.Attachment) cardText {
	var c cardText
	c.mark(content)
	for i := range files {
		c.mark(attachmentInfo(&files[i]).Key())
	}
	return c
}

// appCard is the card of the embeds and components of a message with content and files.
func appCard(content string, files []discord.Attachment, embeds []discord.Embed, components iter.Seq[discord.Component]) cardText {
	c := sentWith(content, files)
	for i := range embeds {
		if e := &embeds[i]; !linkPreview(content, e) {
			c.embed(e)
		}
	}
	for comp := range components {
		c.component(comp)
	}
	return c
}

// linkPreview reports whether Discord may have made e for a link in content: any type but rich is a
// preview, and some sites' previews are rich too, those always with their link.
func linkPreview(content string, e *discord.Embed) bool {
	return e.Type != discord.EmbedTypeRich || e.URL != "" && strings.Contains(strings.ToLower(content), "://")
}

func (c *cardText) say(parts ...string) { c.text = appendFilled(c.text, parts) }

func (c *cardText) mark(parts ...string) { c.marks = appendFilled(c.marks, parts) }

// appendFilled appends to to the parts that aren't empty.
func appendFilled(to, parts []string) []string {
	for _, p := range parts {
		if p != "" {
			to = append(to, p)
		}
	}
	return to
}

func (c *cardText) embed(e *discord.Embed) {
	c.say(e.Title, e.Description)
	for _, f := range e.Fields {
		c.say(f.Name, f.Value)
	}
	c.mark(e.URL)
	if e.Author != nil {
		c.mark(e.Author.Name, e.Author.URL)
	}
	if e.Footer != nil {
		c.mark(e.Footer.Text)
	}
	for _, p := range []*discord.EmbedResource{e.Image, e.Thumbnail} {
		if p != nil {
			c.mark(pictureMark(p.URL, p.Placeholder, p.Width, p.Height))
		}
	}
}

func (c *cardText) component(comp discord.Component) {
	media := func(m *discord.UnfurledMediaItem) { c.mark(pictureMark(m.URL, m.Placeholder, m.Width, m.Height)) }
	switch v := comp.(type) {
	case discord.TextDisplayComponent:
		c.say(v.Content)
	case discord.CollapsibleComponent:
		for i := range v.Items {
			c.say(v.Items[i].Label, v.Items[i].Description)
		}
	case discord.ButtonComponent:
		c.mark(v.Label, v.URL)
	case discord.MenuActionItemComponent:
		c.mark(v.Label, v.URL)
	case discord.StringSelectMenuComponent:
		c.mark(v.Placeholder)
		for i := range v.Options {
			c.mark(v.Options[i].Label)
		}
	case discord.ThumbnailComponent:
		media(&v.Media)
	case discord.MediaGalleryComponent:
		for i := range v.Items {
			media(&v.Items[i].Media)
		}
	case discord.FileComponent:
		c.mark(fmt.Sprintf("%s:%d", v.Name, v.Size))
	}
}

// pictureMark is the same for copies of a picture: its link, or, for one uploaded to Discord, whose link is
// another for each copy, its thumbhash and size. Without a thumbhash uploads differ by their path, which has the
// upload's ID: a file name says nothing, apps give every picture the same.
func pictureMark(link, placeholder string, width, height int) string {
	u, err := url.Parse(link)
	switch {
	case err != nil || u.Host != "cdn.discordapp.com" && u.Host != "media.discordapp.net":
		return link
	case placeholder != "":
		return fmt.Sprintf("%dx%d:%s", width, height, placeholder)
	}
	return u.Path
}

func (c *cardText) poll(p *discord.Poll) {
	add := func(m discord.PollMedia) {
		if m.Text != nil {
			c.say(*m.Text)
		}
		if m.Emoji != nil && m.Emoji.Name != nil {
			c.mark(*m.Emoji.Name)
		}
	}
	add(p.Question)
	for i := range p.Answers {
		add(p.Answers[i].PollMedia)
	}
}
