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

// fromMessage is a job for m's files to read, without takers: its first log and its first PNG, JPEG or
// WebP attachment within the limits, neither hidden as a spoiler, since an answer would reveal it.
// Embeds, links, stickers and a forward's files are no attachments of the message.
func fromMessage(m *discord.Message) job {
	j := job{author: m.Author.ID, posted: m.CreatedAt}
	for i := range m.Attachments {
		switch a := &m.Attachments[i]; {
		case spoiler(a):
		case isLog(a):
			if j.log == "" {
				j.log = a.URL
			}
		case readable(a):
			j.several = j.image != ""
			if j.image == "" {
				j.image = a.URL
			}
		}
	}
	return j
}

func spoiler(a *discord.Attachment) bool {
	return a.Flags&discord.AttachmentFlagIsSpoiler != 0 || strings.HasPrefix(a.Filename, spoilerPrefix)
}

// isLog reports whether a is a text file. Its charset is Discord's guess, and often wrong.
func isLog(a *discord.Attachment) bool {
	if a.ContentType == nil || a.Size <= 0 || !strings.HasSuffix(strings.ToLower(a.Filename), ".txt") {
		return false
	}
	typ, _, _ := strings.Cut(*a.ContentType, ";")
	return strings.EqualFold(strings.TrimSpace(typ), "text/plain")
}

// readable reports whether the reader takes the image a.
func readable(a *discord.Attachment) bool {
	if a.ContentType == nil || a.Width == nil || a.Height == nil || a.Flags&discord.AttachmentFlagIsAnimated != 0 {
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
