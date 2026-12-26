package modlog

import (
	"strings"
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
)

// ownNone is a server without emoji.
func ownNone(snowflake.ID) bool { return false }

func TestShown(t *testing.T) {
	t.Parallel()
	own := func(id snowflake.ID) bool { return id == 7 }
	const link = "[:cat:](https://cdn.discordapp.com/emojis/8.webp?size=96)"
	tests := []struct{ name, text, want string }{
		{"no text", "", "*(no text)*"},
		{"markdown", "# a\n**b** ||c|| [d](https://x.example/)", "# a\n**b** ||c|| [d](https://x.example/)"},
		{"own emoji", "a <:dog:7> b", "a <:dog:7> b"},
		{"another server's", "a <:cat:8> b <:dog:7>", "a " + link + " b <:dog:7>"},
		{"animated", "<a:cat:8>", "[:cat:](https://cdn.discordapp.com/emojis/8.gif?size=96)"},
		{"in inline code", "`<:cat:8>` ``a ` <:cat:8>`` <:cat:8>", "`<:cat:8>` ``a ` <:cat:8>`` " + link},
		{"in a code block", "```\n<:cat:8>\n``` <:cat:8>", "```\n<:cat:8>\n``` " + link},
		{"after an unclosed code block", "``` <:cat:8>", "``` " + link},
		{"after an escaped backtick", "\\` <:cat:8> `", "\\` " + link + " `"},
		{"escaped", "\\<:cat:8>", "\\<:cat:8>"},
		{"in a link", "[<:cat:8>](https://x.example/)", "[<:cat:8>](https://x.example/)"},
		{"not an ID", "<:cat:99999999999999999999999>", "<:cat:99999999999999999999999>"},
	}
	for _, tt := range tests {
		if got := shown(tt.text, maxFieldValue, own); got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}

// TestShownCut: the limit holds after the emoji became links, and a cut goes before what it would split.
func TestShownCut(t *testing.T) {
	t.Parallel()
	const link = "[:cat:](https://cdn.discordapp.com/emojis/8.webp?size=96)"
	tests := []struct {
		name, text, want string
		limit            int
	}{
		{"fits", "abc", "abc", 3},
		{"text", "abcdef", "abcd…", 5},
		{"fits as a link", "a <:cat:8>", "a " + link, len(link) + 2},
		{"emoji", "a <:cat:8>", "a …", len(link) + 1},
		{"after an emoji", "<:cat:8> abc", link + " …", len(link) + 2},
		{"emoji that fills it", "<:cat:8> abc", link + "…", len(link) + 1},
		{"link", "a https://x.example/abc def", "a …", 20},
		{"masked link", "a [b c](https://x.example/) def", "a …", 20},
		{"mention", "a <@1215000000000000001> def", "a …", 20},
		{"code", "`abcdef`", "`abc…", 5},
		{"multi-byte", "éééééé", "éééé…", 5},
	}
	for _, tt := range tests {
		if got := shown(tt.text, tt.limit, ownNone); got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
	for _, limit := range []int{maxFieldValue, maxDescription - 200} {
		if n := runes(shown(strings.Repeat("é <:cat:8>", 400), limit, ownNone)); n > limit || n < limit-100 {
			t.Errorf("%d runes at limit %d", n, limit)
		}
	}
}

func TestLinkedImage(t *testing.T) {
	t.Parallel()
	const a, b = "https://cdn.discordapp.com/attachments/1/2/a.png?ex=1&hm=2", "https://media.discordapp.net/attachments/1/2/b.JPG"
	tests := []struct{ name, text, want string }{
		{"none", "a", ""},
		{"first", "see " + a + " and " + b, a},
		{"proxy", "<" + b + ">", b},
		{"masked", "[x](" + b + ")", b},
		{"another site's", "https://x.example/a.png https://cdn.discordapp.com.x.example/a.png", ""},
		{"no image", "https://cdn.discordapp.com/attachments/1/2/a.mp4 https://cdn.discordapp.com/attachments/1/2/a.png.zip " + b, b},
		{"spoiler", "||" + a + "||", ""},
	}
	for _, tt := range tests {
		if got := linkedImage(tt.text); got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}

// TestPostEmoji: the posts of an edit and a delete keep the server's own emoji and link another server's.
func TestPostEmoji(t *testing.T) {
	t.Parallel()
	h := newCopyHarness(t)
	h.client.Caches.AddEmoji(discord.Emoji{ID: 7, GuildID: guildID, Name: "dog"})
	h.client.Caches.AddEmoji(discord.Emoji{ID: 8, GuildID: guildID + 1, Name: "cat"})
	const sent, want = "<:dog:7><:cat:8>", "<:dog:7>[:cat:](https://cdn.discordapp.com/emojis/8.webp?size=96)"
	m := message(1, chanA, sent)
	h.create(m)
	h.edit(m, "b "+sent)
	h.deleteMessage(chanA, 1)
	posts := h.rest.Created()
	if len(posts) != 2 {
		t.Fatalf("%d posts, want 2", len(posts))
	}
	edit, del := posts[0].Message.Embeds[0], posts[1].Message.Embeds[0]
	if before, after := edit.Fields[0].Value, edit.Fields[1].Value; before != want || after != "b "+want {
		t.Errorf("before %q after %q", before, after)
	}
	if !strings.HasSuffix(del.Description, "\n\nb "+want) {
		t.Errorf("deleted %q", del.Description)
	}
}

// TestPostImage: a deleted message's link to an image on Discord's CDN shows it, only while the log channel gets files.
func TestPostImage(t *testing.T) {
	t.Parallel()
	const link = "https://cdn.discordapp.com/attachments/1/2/a.png"
	for name, tt := range map[string]struct {
		set  func(*Settings)
		want bool
	}{
		"on":         {func(*Settings) {}, true},
		"off":        {func(s *Settings) { s.AttachmentUploads = false }, false},
		"copies off": {func(s *Settings) { s.AttachmentCopies = false }, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newCopyHarness(t)
			h.set.Change(tt.set)
			h.create(message(1, chanA, "see "+link))
			h.deleteMessage(chanA, 1)
			posts := h.rest.Created()
			if len(posts) != 1 {
				t.Fatalf("%d posts, want 1", len(posts))
			}
			e := posts[0].Message.Embeds[0]
			if got := e.Image != nil && e.Image.URL == link; got != tt.want {
				t.Errorf("image %+v, want it: %v", e.Image, tt.want)
			}
			if !strings.HasSuffix(e.Description, link) {
				t.Errorf("description %q", e.Description)
			}
		})
	}
}
