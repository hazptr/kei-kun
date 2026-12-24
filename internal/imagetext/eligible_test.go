package imagetext

import (
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
)

// attachment is a phone screenshot, changed by edit.
func attachment(name string, edit func(*discord.Attachment)) discord.Attachment {
	a := discord.Attachment{
		Filename: name, ContentType: new("image/png"), Width: new(1080), Height: new(2400), Size: 300_000,
		URL: "https://cdn.discordapp.com/attachments/1/2/" + name,
	}
	if edit != nil {
		edit(&a)
	}
	return a
}

func TestEligible(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		edit func(*discord.Attachment)
		ok   bool
	}{
		{"png", nil, true},
		{"jpeg", func(a *discord.Attachment) { a.ContentType = new("image/jpeg") }, true},
		{"webp", func(a *discord.Attachment) { a.ContentType = new("image/webp") }, true},
		{"gif", func(a *discord.Attachment) { a.ContentType = new("image/gif") }, false},
		{"video", func(a *discord.Attachment) { a.ContentType = new("video/mp4") }, false},
		{"no type", func(a *discord.Attachment) { a.ContentType = nil }, false},
		{"no size in pixels", func(a *discord.Attachment) { a.Width = nil }, false},
		{"animated", func(a *discord.Attachment) { a.Flags = discord.AttachmentFlagIsAnimated }, false},
		{"spoiler by flag", func(a *discord.Attachment) { a.Flags = discord.AttachmentFlagIsSpoiler }, false},
		{"spoiler by name", func(a *discord.Attachment) { a.Filename = "SPOILER_a.png" }, false},
		{"8 MiB", func(a *discord.Attachment) { a.Size = 8 << 20 }, true},
		{"over 8 MiB", func(a *discord.Attachment) { a.Size = 8<<20 + 1 }, false},
		{"16 megapixels", func(a *discord.Attachment) { a.Width, a.Height = new(4000), new(4000) }, true},
		{"over 16 megapixels", func(a *discord.Attachment) { a.Width, a.Height = new(4000), new(4001) }, false},
		{"200 px high", func(a *discord.Attachment) { a.Height = new(200) }, true},
		{"199 px high", func(a *discord.Attachment) { a.Height = new(199) }, false},
		{"no height", func(a *discord.Attachment) { a.Height = new(0) }, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := &discord.Message{Attachments: []discord.Attachment{attachment("a.png", tt.edit)}}
			if img, ok := fromMessage(m); ok != tt.ok {
				t.Errorf("fromMessage = %+v, %v; want one: %v", img, ok, tt.ok)
			}
		})
	}
}

func TestFromMessage(t *testing.T) {
	t.Parallel()
	posted := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	gif := attachment("a.gif", func(a *discord.Attachment) { a.ContentType = new("image/gif") })
	one, two := attachment("one.png", nil), attachment("two.png", nil)
	tests := []struct {
		name        string
		attachments []discord.Attachment
		url         string // "" for none
		several     bool
	}{
		{"none", nil, "", false},
		{"only a GIF", []discord.Attachment{gif}, "", false},
		{"one after a GIF", []discord.Attachment{gif, one}, one.URL, false},
		{"the first of two", []discord.Attachment{one, two}, one.URL, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := &discord.Message{Author: discord.User{ID: 7}, CreatedAt: posted, Attachments: tt.attachments}
			img, ok := fromMessage(m)
			want := image{}
			if tt.url != "" {
				want = image{url: tt.url, author: 7, posted: posted, several: tt.several}
			}
			if ok != (tt.url != "") || img != want {
				t.Errorf("fromMessage = %+v, %v; want %+v", img, ok, want)
			}
		})
	}
}
