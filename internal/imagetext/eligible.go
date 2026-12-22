package imagetext

import (
	"strings"

	"github.com/disgoorg/disgo/discord"
)

// The images that are read, by Discord's own fields; the reader checks the file's (ocr/).
const (
	// MaxBytes is the largest file.
	MaxBytes  = 8 << 20
	maxPixels = 16_000_000
	// minSide is the least shorter side: a smaller image is an icon or an emoji.
	minSide = 200
)

// spoilerPrefix starts the file name of an attachment its author hid as a spoiler.
const spoilerPrefix = "SPOILER_"

// Eligible is a message's image to read: its first PNG, JPEG or WebP attachment within the limits
// that isn't hidden as a spoiler, since an answer would reveal it; nil for none. Embeds, links,
// stickers and a forward's images are no attachments of the message.
func Eligible(m *discord.Message) *discord.Attachment {
	a, _ := eligible(m)
	return a
}

// FromMessage is m's image (Eligible) as Submit takes it; false for none.
func FromMessage(m *discord.Message) (Image, bool) {
	a, n := eligible(m)
	if a == nil {
		return Image{}, false
	}
	return Image{URL: a.URL, Author: m.Author.ID, Posted: m.CreatedAt, Several: n > 1}, true
}

// eligible is m's first image to read and how many it has.
func eligible(m *discord.Message) (first *discord.Attachment, n int) {
	for i := range m.Attachments {
		if a := &m.Attachments[i]; readable(a) {
			if first == nil {
				first = a
			}
			n++
		}
	}
	return first, n
}

func readable(a *discord.Attachment) bool {
	if a.ContentType == nil || a.Width == nil || a.Height == nil ||
		a.Flags&(discord.AttachmentFlagIsSpoiler|discord.AttachmentFlagIsAnimated) != 0 ||
		strings.HasPrefix(a.Filename, spoilerPrefix) {
		return false
	}
	switch *a.ContentType {
	case "image/png", "image/jpeg", "image/webp":
	default:
		return false
	}
	w, h := *a.Width, *a.Height
	return a.Size > 0 && a.Size <= MaxBytes && min(w, h) >= minSide && w <= maxPixels/h
}
