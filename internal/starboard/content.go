package starboard

import (
	"strings"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/cdnfetch"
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

// content is what a post shows of a message.
type content struct {
	text     string
	pictures []picture // and videos
	files    []file
}

type picture struct {
	url     string
	spoiler bool
}

type file struct {
	name    string
	spoiler bool
}

// unshown is why a message isn't for the starboard; "" when it is.
type unshown string

const (
	unshownKind    unshown = "not a member's message"
	unshownFlagged unshown = "a picture Discord flagged"
	unshownEmpty   unshown = "no text, picture or video"
)

// contentOf is what is shown of m, or why nothing is.
func contentOf(m *discord.Message) (content, unshown) {
	if !byMember(m) {
		return content{}, unshownKind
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
