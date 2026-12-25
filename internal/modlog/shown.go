package modlog

import (
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordfmt"
)

// piece finds what shown keeps whole or leaves alone in a message's text: an escaped character, code, a
// custom emoji (its "a", name and ID captured), a masked link, a link.
var piece = regexp.MustCompile("(?s)\\\\[^\\w\\s]|```.*?```|``.*?``|`[^`]+`|<(a?):(\\w+):(\\d+)>|" +
	`\[[^\]\n]*\]\([^)\s]+\)|https?://[^\s<>|)]+`)

// shown is a message's text as it looked, for a field or description of at most limit runes: as it was
// sent, markdown and all. An embed shows only the server's own emoji (own), and of any other just its name,
// so those become links to their picture. A cut never splits a link or an emoji.
func shown(text string, limit int, own func(snowflake.ID) bool) string {
	if text == "" {
		return "*(no text)*"
	}
	type part struct {
		text  string
		whole bool // not to be split
	}
	var parts []part
	size := 0
	add := func(s string, whole bool) {
		parts = append(parts, part{s, whole})
		size += utf8.RuneCountInString(s)
	}
	end := 0
	for _, m := range piece.FindAllStringSubmatchIndex(text, -1) {
		add(text[end:m[0]], false)
		s := text[m[0]:m[1]]
		if m[6] >= 0 {
			s = emojiShown(s, m[3] > m[2], text[m[4]:m[5]], text[m[6]:m[7]], own)
		}
		add(s, s[0] != '`')
		end = m[1]
	}
	add(text[end:], false)

	var b strings.Builder
	if size <= limit {
		for _, p := range parts {
			b.WriteString(p.text)
		}
		return b.String()
	}
	left := limit - 1 // the mark of the cut
	for _, p := range parts {
		n := utf8.RuneCountInString(p.text)
		if n > left {
			if p.whole {
				break
			}
			b.WriteString(discordfmt.Truncate(p.text, left+1))
			return b.String()
		}
		b.WriteString(p.text)
		left -= n
	}
	return b.String() + "…"
}

// emojiShown is the custom emoji written as token: token itself if the server has it, else a link to its picture.
func emojiShown(token string, animated bool, name, id string, own func(snowflake.ID) bool) string {
	n, err := snowflake.Parse(id)
	if err != nil || own(n) {
		return token
	}
	ext := "webp"
	if animated {
		ext = "gif"
	}
	return fmt.Sprintf("[:%s:](https://cdn.discordapp.com/emojis/%d.%s?size=96)", name, n, ext)
}

var (
	spoiler = regexp.MustCompile(`(?s)\|\|.*?\|\|`)
	cdnLink = regexp.MustCompile(`https://(?:cdn\.discordapp\.com|media\.discordapp\.net)/[^\s<>|)]+`)
)

// linkedImage is the first link in text to an image on Discord's CDN, "" for none; one behind a spoiler stays there.
func linkedImage(text string) string {
	for _, link := range cdnLink.FindAllString(spoiler.ReplaceAllString(text, " "), -1) {
		u, err := url.Parse(link)
		if err != nil {
			continue
		}
		switch strings.ToLower(path.Ext(u.Path)) {
		case ".png", ".jpg", ".jpeg", ".gif", ".webp":
			return link
		}
	}
	return ""
}
