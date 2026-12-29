package starboard

import (
	"cmp"
	"fmt"
	"hash/fnv"
	"slices"
	"strings"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cdnfetch"
	"github.com/hazptr/kei-kun/internal/msgtext"
	"github.com/hazptr/kei-kun/internal/reply"
)

// What of a message can be shown (ADR 0042 §3), pure.

// spoilerMark is what hides a text between two of it.
const spoilerMark = "||"

// spoilerPrefix is what the name of a file starts with that was sent as a spoiler.
const spoilerPrefix = "SPOILER_"

// The scans of Discord a picture isn't posted after.
const (
	flaggedAttachment = discord.AttachmentFlagContainsExplicitContent | discord.AttachmentFlagContainsGoreContent |
		discord.AttachmentFlagContainsSelfHarmContent
	flaggedEmbed = discord.EmbedFlagContainsExplicitContent | discord.EmbedFlagContainsGoreContent |
		discord.EmbedFlagContainsSelfHarmContent
)

// flaggedMedia are the flags of a scan of a picture in a post.
const flaggedMedia = discord.UnfurledMediaItemContentScanMetadataFlagIsExplicitContent |
	discord.UnfurledMediaItemContentScanMetadataFlagIsGoreContent | discord.UnfurledMediaItemContentScanMetadataFlagIsSelfHarmContent

// flagged reports whether Discord flagged a picture in a post, whose components these are.
func flagged(components []discord.LayoutComponent) bool {
	for _, c := range components {
		box, ok := c.(discord.ContainerComponent)
		if !ok {
			continue
		}
		for _, part := range box.Components {
			g, ok := part.(discord.MediaGalleryComponent)
			if ok && slices.ContainsFunc(g.Items, func(i discord.MediaGalleryItem) bool {
				return i.Media.ContentScanMetadata != nil && i.Media.ContentScanMetadata.Flags&flaggedMedia != 0
			}) {
				return true
			}
		}
	}
	return false
}

// content is what a post shows of a message.
type content struct {
	text     string
	pictures []picture // and videos
	files    []file
	// original is the message a quote is of; 0: it is none. alt describes its picture, for screen readers. Neither is in
	// sum, and both stay as they are for as long as the quote is there.
	original snowflake.ID
	alt      string
}

// first is the message a message and its quote both go by: that of the quote, else message itself.
func (c *content) first(message snowflake.ID) snowflake.ID { return cmp.Or(c.original, message) }

type picture struct {
	url     string
	spoiler bool
}

type file struct {
	name    string
	spoiler bool
}

// sum is a checksum of what is shown under head, covered or not: another after an edit that shows. Never 0. It says of
// a custom emoji which one it is, not by which copy it is shown, so a new copy is no edit. What came later is written only
// where it applies, so that other posts keep the sum an earlier version stored: a head that isn't ⭐, and a mark on a text with
// custom emoji, which that version showed as names.
func (c *content) sum(covered bool, head emoji) int64 {
	h := fnv.New64a()
	_, _ = fmt.Fprintf(h, "%t %q %+v %+v", covered, c.text, c.pictures, c.files) // a hash takes every write
	switch {
	case head.id != 0:
		_, _ = fmt.Fprintf(h, " head %d", head.id)
	case head.name != star:
		_, _ = fmt.Fprintf(h, " head %q", head.name)
	}
	if c.hasEmoji() {
		_, _ = fmt.Fprint(h, " emoji")
	}
	return int64(h.Sum64() | 1) //nolint:gosec // a pattern of bits
}

// hasEmoji reports whether the text shows a custom emoji.
func (c *content) hasEmoji() bool {
	has := false
	msgtext.SwapEmoji(c.text, func(snowflake.ID, string) string {
		has = true
		return ""
	})
	return has
}

// unshown is why a message isn't for the starboard; "" when it is.
type unshown string

const (
	unshownKind    unshown = "not a member's message"
	unshownFlagged unshown = "a picture Discord flagged"
	unshownEmpty   unshown = "no text, picture or video"
	unshownBlank   unshown = "nothing in it" // see errBlank
)

// contentOf is what is shown of m, or why nothing is.
func contentOf(m *discord.Message) (content, unshown) {
	if !byMember(m) {
		return content{}, unshownKind
	}
	return partsOf(m)
}

// partsOf is contentOf for a message of any kind.
func partsOf(m *discord.Message) (content, unshown) {
	if blank(m) {
		return content{}, unshownBlank
	}
	c := content{text: strings.TrimSpace(m.Content)}
	for i := range m.Attachments {
		a := &m.Attachments[i]
		switch {
		case a.Flags&flaggedAttachment != 0:
			return content{}, unshownFlagged
		case a.Flags.Has(discord.AttachmentFlagIsThumbnail): // a video's still
		default:
			spoiler := a.Flags.Has(discord.AttachmentFlagIsSpoiler) || strings.HasPrefix(a.Filename, spoilerPrefix)
			if isPicture(a) {
				c.pictures = append(c.pictures, picture{url: cdnfetch.BareLink(a.URL), spoiler: spoiler})
			} else {
				c.files = append(c.files, file{name: strings.TrimPrefix(a.Filename, spoilerPrefix), spoiler: spoiler})
			}
		}
	}
	covered := strings.Contains(m.Content, spoilerMark) // the link may be what is hidden
	for i := range m.Embeds {
		e := &m.Embeds[i]
		if e.Flags&flaggedEmbed != 0 {
			return content{}, unshownFlagged
		}
		if link := previewed(e); link != "" && !covered {
			c.pictures = append(c.pictures, picture{url: cdnfetch.BareLink(link)})
		}
	}
	if c.text == "" && len(c.pictures) == 0 {
		return content{}, unshownEmpty
	}
	return c, ""
}

// blank reports whether m has nothing of what Discord leaves out without the Message Content intent. A sticker
// is answered all the same, and says nothing.
func blank(m *discord.Message) bool {
	return m.Content == "" && len(m.Attachments)+len(m.Embeds)+len(m.Components) == 0
}

// byMember reports whether m is a member's own message: no bot's or webhook's, no notice of Discord's, no
// forward, poll or voice message.
func byMember(m *discord.Message) bool {
	return reply.MemberText(m) && m.Poll == nil && len(m.MessageSnapshots) == 0 && !m.Flags.Has(discord.MessageFlagIsVoiceMessage)
}

// isPicture reports whether Discord shows a as a picture or a video.
func isPicture(a *discord.Attachment) bool {
	if a.ContentType == nil || a.Width == nil || *a.Width <= 0 {
		return false
	}
	return strings.HasPrefix(*a.ContentType, "image/") || strings.HasPrefix(*a.ContentType, "video/")
}

// previewed is the picture or video e is a preview of: a link to an image, a GIF, or a video file. "" for a
// page's preview, a video site's included, whose link stays a link.
func previewed(e *discord.Embed) string {
	var r *discord.EmbedResource
	switch {
	case e.Type == discord.EmbedTypeImage:
		r = e.Thumbnail
		if r == nil {
			r = e.Image
		}
	case e.Type == discord.EmbedTypeGifV:
		r = e.Video
	case e.Type == discord.EmbedTypeVideo && e.Provider == nil && e.Video != nil && e.Video.ProxyURL != "":
		r = e.Video
	}
	if r == nil {
		return ""
	}
	return r.URL
}
