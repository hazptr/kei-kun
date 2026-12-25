package emoji

import (
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
)

// TestParse: every input form /emoji add and the dashboard's paste take, and hostile text.
func TestParse(t *testing.T) {
	t.Parallel()
	d := func(id uint64, animated bool, name string) Candidate {
		return Candidate{Kind: KindDiscord, ID: snowflake.ID(id), Animated: animated, Name: name}
	}
	const cdn = "https://cdn.discordapp.com/emojis/"
	tags11 := ""
	for i := range 11 {
		tags11 += "<:e" + itoa(i) + ":" + itoa(100+i) + "> "
	}
	for _, tt := range []struct {
		name string
		text string
		want []Candidate
		msg  core.Msg
	}{
		{"static", "<:blob:123>", []Candidate{d(123, false, "blob")}, core.Msg{}},
		{"animated", "<a:party_blob:456>", []Candidate{d(456, true, "party_blob")}, core.Msg{}},
		{"several, any spacing", "<:a1:1><a:b2:2>\n\t<:c3:3>", []Candidate{d(1, false, "a1"), d(2, true, "b2"), d(3, false, "c3")}, core.Msg{}},
		{"duplicates dropped", "<:a1:1> <:a1:1> <a:other:1>", []Candidate{d(1, false, "a1")}, core.Msg{}},
		{"ten", strings.Join(strings.Fields(tags11)[:10], " "), nil, core.Msg{}},
		{"eleven", tags11, nil, msgTooMany(maxAdd)},
		{"cdn png link", "https://cdn.discordapp.com/emojis/789.png", []Candidate{d(789, false, "")}, core.Msg{}},
		{"cdn gif link", "https://cdn.discordapp.com/emojis/789.gif?size=48", []Candidate{d(789, true, "")}, core.Msg{}},
		{"media webp animated", "https://media.discordapp.net/emojis/789.webp?size=96&animated=true", []Candidate{d(789, true, "")}, core.Msg{}},
		{"link and emoji", "https://cdn.discordapp.com/emojis/789.png <:a:1>", nil, msgOneLink()},
		{"two links", "https://cdn.discordapp.com/emojis/1.png https://cdn.discordapp.com/emojis/2.png", nil, msgOneLink()},
		{"named link", cdn + "789.webp?size=48&name=SideEye&lossless=true", []Candidate{d(789, false, "SideEye")}, core.Msg{}},
		{
			"masked links, touching", "[cat](" + cdn + "1.webp?size=48&animated=true&name=cat~1&lossless=true)[dog](<" + cdn + "2.gif?name=dog>)",
			[]Candidate{d(1, true, "cat"), d(2, true, "dog")},
			core.Msg{},
		},
		{"named link and emoji", "<:a1:1> " + cdn + "2.png?name=b2 [a1](" + cdn + "1.png?name=a1)", []Candidate{d(1, false, "a1"), d(2, false, "b2")}, core.Msg{}},
		{"named and nameless link", cdn + "1.png?name=a1 " + cdn + "2.png", nil, msgOneLink()},
		{"masked link without a name", "[x](" + cdn + "1.png)", []Candidate{d(1, false, "")}, core.Msg{}},
		{"unusable name", cdn + "1.png?name=%F0%9F%98%80a", []Candidate{d(1, false, "")}, core.Msg{}},
		{"name with markup in a link", cdn + "1.png?name=%3C%40%261%3Eab", []Candidate{d(1, false, "1ab")}, core.Msg{}},
		{"masked link elsewhere", "[a](https://evil.test/emojis/1.png)", nil, unrec("[a](https://evil.test/emojis/1.png)")},
		{"empty", "   ", nil, msgNoInput()},
		{"unicode emoji", "😀", nil, unrec("😀")},
		{"plain word", "<:a:1> hello", nil, unrec("hello")},
		{"http", "http://cdn.discordapp.com/emojis/1.png", nil, unrec("http://cdn.discordapp.com/emojis/1.png")},
		{"other host", "https://cdn.discordapp.com.evil.test/emojis/1.png", nil, unrec("https://cdn.discordapp.com.evil.test/emojis/1.png")},
		{"user info", "https://x@cdn.discordapp.com/emojis/1.png", nil, unrec("https://x@cdn.discordapp.com/emojis/1.png")},
		{"port", "https://cdn.discordapp.com:8443/emojis/1.png", nil, unrec("https://cdn.discordapp.com:8443/emojis/1.png")},
		{"attachment path", "https://cdn.discordapp.com/attachments/1/2/a.png", nil, unrec("https://cdn.discordapp.com/attachments/1/2/a.png")},
		{"traversal", "https://cdn.discordapp.com/emojis/../1.png", nil, unrec("https://cdn.discordapp.com/emojis/../1.png")},
		{"svg", "https://cdn.discordapp.com/emojis/1.svg", nil, unrec("https://cdn.discordapp.com/emojis/1.svg")},
		{"zero id", "<:a:0>", nil, msgNoInput()},
		{"id too long", "<:a:123456789012345678901>", nil, unrec("<:a:123456789012345678901>")},
		{"name too long", "<:" + strings.Repeat("n", 33) + ":1>", nil, unrec("<:" + strings.Repeat("n", 33) + ":1>")},
		{"name with markup", "<:a*b:1>", nil, unrec("<:a*b:1>")},
		{"long garbage quoted cut", strings.Repeat("x", 200), nil, msgUnrecognised(core.Quoted(strings.Repeat("x", maxQuoted-1) + "…"))},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, msg := Parse(tt.text)
			if msg.ID != tt.msg.ID || msg.English() != tt.msg.English() {
				t.Fatalf("Parse(%q) refusal %q, want %q", tt.text, msg.English(), tt.msg.English())
			}
			if tt.want != nil && !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Parse(%q) = %+v, want %+v", tt.text, got, tt.want)
			}
			if tt.msg.ID == "" && (len(got) == 0 || len(got) > maxAdd) {
				t.Errorf("Parse(%q) = %d candidates", tt.text, len(got))
			}
		})
	}
}

// unrec is the refusal of text quoted back, cut.
func unrec(text string) core.Msg { return msgUnrecognised(core.Quoted(cut(text))) }

// TestMessageEmoji: Add emoji reads the custom emoji of the message and its snapshots, distinct
// by ID, at most 25, and those sent as links.
func TestMessageEmoji(t *testing.T) {
	t.Parallel()
	got := MessageEmoji("look <:a1:1> and <a:b2:2> https://cdn.discordapp.com/emojis/9.png, https://cdn.discordapp.com/emojis/1.svg",
		"fwd <:a1:1> <:c3:3>[SideEye](https://cdn.discordapp.com/emojis/4.webp?size=48&animated=true&name=SideEye&lossless=true) hi")
	want := []Candidate{
		{Kind: KindDiscord, ID: 1, Name: "a1"},
		{Kind: KindDiscord, ID: 2, Animated: true, Name: "b2"},
		{Kind: KindDiscord, ID: 9, Name: "emoji_9"},
		{Kind: KindDiscord, ID: 3, Name: "c3"},
		{Kind: KindDiscord, ID: 4, Animated: true, Name: "SideEye"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("MessageEmoji = %+v, want %+v", got, want)
	}
	var many strings.Builder
	for i := range 30 {
		many.WriteString("<:e" + itoa(i) + ":" + itoa(1000+i) + ">")
	}
	if got := MessageEmoji(many.String()); len(got) != maxPick || got[24].ID != 1024 {
		t.Errorf("%d emoji, want the first %d", len(got), maxPick)
	}
	if got := MessageEmoji("no emoji here", ""); len(got) != 0 {
		t.Errorf("MessageEmoji = %+v", got)
	}
}

// TestParsePick: a select value or custom ID part read back as untrusted input.
func TestParsePick(t *testing.T) {
	t.Parallel()
	c := Candidate{Kind: KindDiscord, ID: 123, Animated: true, Name: "party"}
	if got, ok := ParsePick(PickValue(c)); !ok || got != c {
		t.Errorf("round trip = %+v %v", got, ok)
	}
	if got, ok := ParsePick("s:456:"); !ok || got != (Candidate{Kind: KindDiscord, ID: 456}) {
		t.Errorf("no name = %+v %v", got, ok)
	}
	for _, v := range []string{
		"", "a", "a:1", "x:1:n", "A:1:n", "a::n", "a:0:n", "a:-1:n", "a:1e3:n", "a:123456789012345678901:n",
		"a:1:bad name", "a:1:" + strings.Repeat("n", 33), "a:1:n:extra", "a:１:n",
	} {
		if got, ok := ParsePick(v); ok {
			t.Errorf("ParsePick(%q) = %+v, want refused", v, got)
		}
	}
}

// TestNames: the default name drops what Discord refuses; a name is 2–32 of [A-Za-z0-9_].
func TestNames(t *testing.T) {
	t.Parallel()
	if got := CleanName("party-blob 🎉!"); got != "partyblob" {
		t.Errorf("CleanName = %q", got)
	}
	for name, want := range map[string]bool{
		"ab": true, strings.Repeat("a", 32): true, "a_B_9": true,
		"a": false, strings.Repeat("a", 33): false, "a b": false, "é_x": false, "": false,
	} {
		if got := ValidName(name); got != want {
			t.Errorf("ValidName(%q) = %v", name, got)
		}
	}
}

// TestParseSourceLinks: 7TV and BTTV links by their fixed hosts and paths, the ID checked by the
// source's pattern; anything else, hostile or near, unrecognised.
func TestParseSourceLinks(t *testing.T) {
	t.Parallel()
	const ulid, hex = "01F72M0M2800025C1Q6GVC52P0", "566ca04265dbbdab32ec054a"
	seven := Candidate{Kind: Kind7TV, Ref: ulid}
	bttv := Candidate{Kind: KindBTTV, Ref: hex}
	for text, want := range map[string]Candidate{
		"https://7tv.app/emotes/" + ulid:                       seven,
		"https://7tv.app/emotes/" + ulid + "/":                 seven,
		"https://cdn.7tv.app/emote/" + ulid + "/4x.webp":       seven,
		"https://cdn.7tv.app/emote/" + ulid + "/1x_static.png": seven,
		"https://7tv.app/emotes/60ae958e229664e8667aea38":      {Kind: Kind7TV, Ref: "60ae958e229664e8667aea38"},
		"https://betterttv.com/emotes/" + hex:                  bttv,
		"https://cdn.betterttv.net/emote/" + hex + "/3x":       bttv,
		"https://cdn.betterttv.net/emote/" + hex + "/2x.webp":  bttv,
		"https://cdn.betterttv.net/emote/" + hex + "/1x.gif":   {Kind: KindBTTV, Ref: hex, Animated: true},
		"https://7tv.app/emotes/" + ulid + "?tab=versions":     seven,
		"https://betterttv.com/emotes/" + hex + "#top":         bttv,
	} {
		got, msg := Parse(text)
		if msg.ID != "" || len(got) != 1 || got[0] != want {
			t.Errorf("Parse(%q) = %+v %q, want %+v", text, got, msg.English(), want)
		}
	}
	for _, text := range []string{
		"http://7tv.app/emotes/" + ulid,
		"https://7tv.app:444/emotes/" + ulid,
		"https://x@7tv.app/emotes/" + ulid,
		"https://7tv.app.evil.test/emotes/" + ulid,
		"https://evil.test/emotes/" + ulid,
		"https://7tv.app/emotes/" + strings.ToLower(ulid),
		"https://7tv.app/emotes/01F72M0M2800025C1Q6GVC52PU", // U is no Crockford digit
		"https://7tv.app/emotes/" + ulid + "/../x",
		"https://cdn.7tv.app/emote/" + ulid + "/8x.webp",
		"https://cdn.7tv.app/emote/" + ulid + "/4x.svg",
		"https://cdn.7tv.app/emotes/" + ulid,
		"https://7tv.app/emote/" + ulid + "/4x.webp",
		"https://betterttv.com/emotes/" + strings.ToUpper(hex),
		"https://betterttv.com/emotes/" + hex[:23],
		"https://cdn.betterttv.net/emote/" + hex + "/4x",
		"https://cdn.betterttv.net/emote/" + hex + "/3x.avif",
		"https://api.betterttv.net/3/emotes/" + hex,
	} {
		if got, msg := Parse(text); msg.ID != msgUnrecognised(core.Quoted("")).ID {
			t.Errorf("Parse(%q) = %+v %q, want unrecognised", text, got, msg.English())
		}
	}
	if _, msg := Parse("https://7tv.app/emotes/" + ulid + " https://betterttv.com/emotes/" + hex); msg.ID != msgOneLink().ID {
		t.Errorf("two links: %q", msg.English())
	}
	for v, want := range map[string]bool{"7tv:" + ulid: true, ulid: true, "7tv:x": false, "7tv:" + ulid + "/": false, "bttv:" + hex: false} {
		if _, ok := ParseSevenTV(v); ok != want {
			t.Errorf("ParseSevenTV(%q) = %v", v, ok)
		}
	}
}

func itoa(n int) string { return strconv.Itoa(n) }
