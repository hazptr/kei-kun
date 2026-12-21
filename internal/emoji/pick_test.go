package emoji

import (
	"slices"
	"testing"

	"github.com/disgoorg/disgo/discord"
)

// TestSniff: the bytes decide the format and the slot kind, whatever a name or type said.
func TestSniff(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		b    []byte
		want Sniffed
		ok   bool
	}{
		{"png", pngImage(64), Sniffed{Format: FormatPNG}, true},
		{"jpeg", jpegImage(64), Sniffed{Format: FormatJPEG}, true},
		{"gif89a", gifImage(64), Sniffed{Format: FormatGIF, Animated: true}, true},
		{"gif87a", pad([]byte("GIF87a"), 64), Sniffed{Format: FormatGIF, Animated: true}, true},
		{"webp still", webpImage(false, 200), Sniffed{Format: FormatWebP}, true},
		{"webp animated", webpImage(true, 200), Sniffed{Format: FormatWebP, Animated: true}, true},
		{"webp chunk past the end", append(webpImage(false, 40)[:20], "ANIM"...), Sniffed{Format: FormatWebP}, true},
		{"avif still", avifImage("avif", "mif1", "miaf"), Sniffed{Format: FormatAVIF}, true},
		{"avif sequence", avifImage("avis", "avif", "msf1"), Sniffed{Format: FormatAVIF, Animated: true}, true},
		{"avif as a compatible brand", avifImage("mif1", "avif"), Sniffed{Format: FormatAVIF}, true},
		{"heic", avifImage("heic", "mif1"), Sniffed{}, false},
		{"riff wave", pad([]byte("RIFF\x00\x00\x00\x00WAVE"), 64), Sniffed{}, false},
		{"html", []byte("<!doctype html><svg/onload=alert(1)>"), Sniffed{}, false},
		{"svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`), Sniffed{}, false},
		{"empty", nil, Sniffed{}, false},
		{"truncated png", []byte("\x89PNG"), Sniffed{}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, ok := Sniff(tt.b)
			if got != tt.want || ok != tt.ok {
				t.Errorf("Sniff = %+v %v, want %+v %v", got, ok, tt.want, tt.ok)
			}
		})
	}
}

// TestDiscordRenditions: a custom emoji's downloads, 128 px first then 96 and 64, animated only
// when the input says so.
func TestDiscordRenditions(t *testing.T) {
	t.Parallel()
	want := []string{rendition(emojiA, true, 128), rendition(emojiA, true, 96), rendition(emojiA, true, 64)}
	if got := discordRenditions(emojiA, true); !slices.Equal(got, want) {
		t.Errorf("animated %v", got)
	}
	want = []string{rendition(emojiA, false, 128), rendition(emojiA, false, 96), rendition(emojiA, false, 64)}
	if got := discordRenditions(emojiA, false); !slices.Equal(got, want) {
		t.Errorf("still %v", got)
	}
	for _, u := range discordRenditions(emojiA, true) {
		if _, err := imageURL(u); err != nil {
			t.Errorf("%s refused by the fetcher: %v", u, err)
		}
	}
}

// TestImageURL: the fetcher takes Discord's CDN only, on its emoji and attachment paths.
func TestImageURL(t *testing.T) {
	t.Parallel()
	for u, ok := range map[string]bool{
		"https://cdn.discordapp.com/emojis/1.webp?size=128":                    true,
		"https://media.discordapp.net/attachments/1/2/cat.png?ex=1&is=2":       true,
		"https://cdn.discordapp.com/ephemeral-attachments/1/2/cat.png":         true,
		"http://cdn.discordapp.com/emojis/1.webp":                              false,
		"https://cdn.discordapp.com:444/emojis/1.webp":                         false,
		"https://u:p@cdn.discordapp.com/emojis/1.webp":                         false,
		"https://cdn.7tv.app/emote/1/4x.webp":                                  false,
		"https://cdn.discordapp.com/avatars/1/a.png":                           false,
		"https://cdn.discordapp.com/attachments/1/2/../../avatars/x.png":       false,
		"https://cdn.discordapp.com/attachments/1/2/sub/x.png":                 false,
		"https://evil.test/emojis/1.webp":                                      false,
		"https://cdn.discordapp.com.evil.test/emojis/1.webp":                   false,
		"https://cdn.discordapp.com/emojis/1.webp#https://cdn.discordapp.com/": true,
	} {
		if _, err := imageURL(u); (err == nil) != ok {
			t.Errorf("imageURL(%q) = %v, want ok %v", u, err, ok)
		}
	}
}

// TestSlotLimit: 50, 100, 150, 250 by boost level; MORE_EMOJI raises the base to 200.
func TestSlotLimit(t *testing.T) {
	t.Parallel()
	more := []discord.GuildFeature{"MORE_EMOJI"}
	for _, tt := range []struct {
		tier     discord.PremiumTier
		features []discord.GuildFeature
		want     int
	}{
		{discord.PremiumTierNone, nil, 50},
		{discord.PremiumTier1, nil, 100},
		{discord.PremiumTier2, nil, 150},
		{discord.PremiumTier3, nil, 250},
		{discord.PremiumTierNone, more, 200},
		{discord.PremiumTier3, more, 250},
	} {
		if got := SlotLimit(tt.tier, tt.features); got != tt.want {
			t.Errorf("SlotLimit(%d, %v) = %d, want %d", tt.tier, tt.features, got, tt.want)
		}
	}
}
