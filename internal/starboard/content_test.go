package starboard

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
)

const cdn = "https://cdn.discordapp.com/attachments/1/2/"

func attachment(name, contentType string, width int, flags discord.AttachmentFlags) discord.Attachment {
	a := discord.Attachment{Filename: name, URL: cdn + name + "?ex=68&is=67&hm=ab", Flags: flags}
	if contentType != "" {
		a.ContentType = &contentType
	}
	if width > 0 {
		a.Width = &width
	}
	return a
}

func imageLink(url string) discord.Embed {
	return discord.Embed{Type: discord.EmbedTypeImage, URL: url, Thumbnail: &discord.EmbedResource{URL: url, ProxyURL: "https://images-ext-1.discordapp.net/x"}}
}

func gif(url string) discord.Embed {
	return discord.Embed{
		Type: discord.EmbedTypeGifV, URL: "https://tenor.example/view/1", Provider: &discord.EmbedProvider{Name: "Tenor"},
		Thumbnail: &discord.EmbedResource{URL: "https://media.tenor.example/1.png"}, Video: &discord.EmbedResource{URL: url},
	}
}

// TestContent: what can be shown, and of whom, and the spoilers.
func TestContent(t *testing.T) {
	t.Parallel()
	const link = "https://example.org/a.png"
	shown := func(c content) content { return c }
	for _, tt := range []struct {
		name string
		m    discord.Message
		want content
		why  unshown
	}{
		{"text", discord.Message{Content: " hi "}, shown(content{text: "hi"}), ""},
		{"reply", discord.Message{Type: discord.MessageTypeReply, Content: "hi"}, content{text: "hi"}, ""},
		{"picture", discord.Message{Attachments: []discord.Attachment{attachment("a.png", "image/png", 10, 0)}}, content{pictures: []picture{{url: cdn + "a.png"}}}, ""},
		{"video", discord.Message{Attachments: []discord.Attachment{attachment("a.mp4", "video/mp4", 10, 0)}}, content{pictures: []picture{{url: cdn + "a.mp4"}}}, ""},
		{"image link", discord.Message{Content: link, Embeds: []discord.Embed{imageLink(link)}}, content{text: link, pictures: []picture{{url: link}}}, ""},
		{
			"a link to Discord's CDN",
			discord.Message{Content: "x", Embeds: []discord.Embed{imageLink(cdn + "b.png?ex=1&is=2&hm=3")}},
			content{text: "x", pictures: []picture{{url: cdn + "b.png"}}},
			"",
		},
		{"GIF", discord.Message{Content: "x", Embeds: []discord.Embed{gif("https://media.example/1.mp4")}}, content{text: "x", pictures: []picture{{url: "https://media.example/1.mp4"}}}, ""},
		{
			"video link",
			discord.Message{Content: "x", Embeds: []discord.Embed{{Type: discord.EmbedTypeVideo, Video: &discord.EmbedResource{URL: "https://example.org/a.mp4", ProxyURL: "p"}}}},
			content{text: "x", pictures: []picture{{url: "https://example.org/a.mp4"}}},
			"",
		},
		{
			"video site",
			discord.Message{Content: "x", Embeds: []discord.Embed{{
				Type: discord.EmbedTypeVideo, Provider: &discord.EmbedProvider{Name: "Tube"}, Video: &discord.EmbedResource{URL: "https://tube.example/embed/1"},
			}}},
			content{text: "x"},
			"",
		},
		{"article", discord.Message{Content: "x", Embeds: []discord.Embed{{Type: discord.EmbedTypeArticle, Thumbnail: &discord.EmbedResource{URL: link}}}}, content{text: "x"}, ""},
		{
			"text and files",
			discord.Message{Content: "x", Attachments: []discord.Attachment{attachment("a.pdf", "application/pdf", 0, 0), attachment("b", "", 0, 0)}},
			content{text: "x", files: []file{{name: "a.pdf"}, {name: "b"}}},
			"",
		},

		{"empty", discord.Message{Content: " \n"}, content{}, unshownEmpty},
		{"nothing", discord.Message{}, content{}, unshownBlank},
		{"sticker", discord.Message{StickerItems: []discord.MessageSticker{{Name: "s"}}}, content{}, unshownBlank},
		{"file", discord.Message{Attachments: []discord.Attachment{attachment("a.pdf", "application/pdf", 0, 0)}}, content{}, unshownEmpty},
		{"sound", discord.Message{Attachments: []discord.Attachment{attachment("a.mp3", "audio/mpeg", 0, 0)}}, content{}, unshownEmpty},
		{"voice message", discord.Message{Content: "x", Flags: discord.MessageFlagIsVoiceMessage}, content{}, unshownKind},
		{"bot", discord.Message{Content: "x", Author: discord.User{Bot: true}}, content{}, unshownKind},
		{"webhook", discord.Message{Content: "x", WebhookID: new(snowflake.ID(5))}, content{}, unshownKind},
		{"Discord's account", discord.Message{Content: "x", Author: discord.User{System: true}}, content{}, unshownKind},
		{"notice", discord.Message{Type: discord.MessageTypeUserJoin, Content: "x"}, content{}, unshownKind},
		{"poll", discord.Message{Content: "x", Poll: &discord.Poll{}}, content{}, unshownKind},
		{"forward", discord.Message{Content: "x", MessageSnapshots: []discord.MessageSnapshot{{}}}, content{}, unshownKind},

		{"spoiler flag", discord.Message{Attachments: []discord.Attachment{attachment("a.png", "image/png", 10, discord.AttachmentFlagIsSpoiler)}}, content{pictures: []picture{{url: cdn + "a.png", spoiler: true}}}, ""},
		{"spoiler name", discord.Message{Attachments: []discord.Attachment{attachment("SPOILER_a.png", "image/png", 10, 0)}}, content{pictures: []picture{{url: cdn + "SPOILER_a.png", spoiler: true}}}, ""},
		{
			"spoiler file",
			discord.Message{Content: "x", Attachments: []discord.Attachment{attachment("SPOILER_a.pdf", "", 0, 0)}},
			content{text: "x", files: []file{{name: "a.pdf", spoiler: true}}},
			"",
		},
		{"link in a text with a spoiler", discord.Message{Content: "||" + link + "||", Embeds: []discord.Embed{imageLink(link)}}, content{text: "||" + link + "||"}, ""},

		{"explicit", discord.Message{Content: "x", Attachments: []discord.Attachment{attachment("a.png", "image/png", 10, discord.AttachmentFlagContainsExplicitContent)}}, content{}, unshownFlagged},
		{"gore", discord.Message{Content: "x", Attachments: []discord.Attachment{attachment("a.png", "image/png", 10, discord.AttachmentFlagContainsGoreContent)}}, content{}, unshownFlagged},
		{"self-harm", discord.Message{Content: "x", Attachments: []discord.Attachment{attachment("a.png", "image/png", 10, discord.AttachmentFlagContainsSelfHarmContent)}}, content{}, unshownFlagged},
		{"explicit preview", discord.Message{Content: "x", Embeds: []discord.Embed{{Type: discord.EmbedTypeImage, Flags: discord.EmbedFlagContainsExplicitContent}}}, content{}, unshownFlagged},
		{"gore preview in a spoiler", discord.Message{Content: "||x||", Embeds: []discord.Embed{{Type: discord.EmbedTypeArticle, Flags: discord.EmbedFlagContainsGoreContent}}}, content{}, unshownFlagged},
		{"self-harm preview", discord.Message{Content: "x", Embeds: []discord.Embed{{Flags: discord.EmbedFlagContainsSelfHarmContent}}}, content{}, unshownFlagged},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, why := contentOf(&tt.m)
			if !reflect.DeepEqual(got, tt.want) || why != tt.why {
				t.Errorf("contentOf = %+v %q, want %+v %q", got, why, tt.want, tt.why)
			}
		})
	}
}

func testPost(c content) post {
	return post{
		guild: discordtest.GuildID, channel: general, message: 77, at: time.Unix(1766530000, 0), stars: 7, head: star, name: "Mira", content: c,
	}
}

func container(t *testing.T, p *post) discord.ContainerComponent {
	t.Helper()
	parts := p.components(i18ntest.Catalog(t).Printer())
	box, ok := parts[0].(discord.ContainerComponent)
	if !ok || len(parts) != 1 {
		t.Fatalf("components %+v", parts)
	}
	return box
}

// TestPostLook: the whole post, as Discord gets it.
func TestPostLook(t *testing.T) {
	t.Parallel()
	p := testPost(content{
		text: "Finished the harbour", pictures: []picture{{url: "https://example.org/a.png"}, {url: "https://example.org/b.mp4", spoiler: true}},
		files: []file{{name: "notes_*1*.pdf"}, {name: "end.txt", spoiler: true}},
	})
	p.nonce = newNonce(p.message, time.UnixMilli(36))
	got, err := json.Marshal(p.create(i18ntest.Catalog(t).Printer()))
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"nonce":"25-10","components":[{"type":17,"accent_color":15844367,"components":[` +
		`{"type":9,"components":[{"type":10,"content":"⭐ **7** · \u003c#1215000000000000051\u003e · \u003ct:1766530000:D\u003e"}],` +
		`"accessory":{"type":2,"style":5,"label":"Open","url":"https://discord.com/channels/1215000000000000001/1215000000000000051/77"}},` +
		`{"type":10,"content":"**Mira**\nFinished the harbour"},` +
		`{"type":12,"items":[{"media":{"url":"https://example.org/a.png","flags":0}},{"media":{"url":"https://example.org/b.mp4","flags":0},"spoiler":true}]},` +
		`{"type":10,"content":"📎 notes\\_\\*1\\*.pdf\n📎 ||end.txt||"}]}],` +
		`"allowed_mentions":{"parse":null,"roles":null,"users":null,"replied_user":false},"flags":32768,"enforce_nonce":true}`
	var g, w any
	if err := json.Unmarshal(got, &g); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(g, w) {
		t.Errorf("post\n got %s\nwant %s", got, want)
	}
	if u := p.update(i18ntest.Catalog(t).Printer()); u.AllowedMentions == nil || len(u.AllowedMentions.Parse) != 0 {
		t.Errorf("an edit would ping: %+v", u.AllowedMentions)
	}
	p.stars = maxShown + 1
	section, _ := container(t, &p).Components[0].(discord.SectionComponent)
	if text, _ := section.Components[0].(discord.TextDisplayComponent); !strings.HasPrefix(text.Content, "⭐ **1,000+** · ") {
		t.Errorf("past the most counted: %q", text.Content)
	}
}

// TestPostSpoiler: a post is a spoiler as a whole when it is from a Spoiler Channel, or when a cut could
// take the end of a spoiler in the text.
func TestPostSpoiler(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("word ", 800)
	for _, tt := range []struct {
		name    string
		text    string
		covered bool
		want    bool
	}{
		{"text", "x", false, false},
		{"spoiler", "||x||", false, false},
		{"long", long, false, false},
		{"long with a spoiler", "||" + long + "||", false, true},
		{"spoiler past the cut", long + "||x||", false, true},
		{"spoiler channel", "x", true, true},
	} {
		p := testPost(content{text: tt.text})
		p.covered = tt.covered
		if got := container(t, &p).Spoiler; got != tt.want {
			t.Errorf("%s: spoiler %v, want %v", tt.name, got, tt.want)
		}
	}
}

// TestPostFits: whatever a message holds, its post is within Discord's 4000 characters and 10 pictures.
func TestPostFits(t *testing.T) {
	t.Parallel()
	c := content{}
	for range 12 {
		c.pictures = append(c.pictures, picture{url: "https://example.org/a.png"})
		c.files = append(c.files, file{name: strings.Repeat("_*", 100) + ".pdf", spoiler: true})
	}
	for name, text := range map[string]string{
		"words": strings.Repeat("word ", 800), "emoji": strings.Repeat("🎉", 2000), "mentions": strings.Repeat("<@1215000000000000100>", 180),
		"custom emoji": "x" + strings.Repeat("<:a_long_name:1215000000000000100>", 118), "just fits": strings.Repeat("x", maxText),
	} {
		p := testPost(c)
		p.stars, p.content.text = maxShown+1, text
		p.head = "<a:" + strings.Repeat("e", 32) + ":1215000000000000100>"
		p.name = authorName(discord.User{Username: strings.Repeat("*", 32)}, nil)
		raw, err := json.Marshal(p.components(i18ntest.Catalog(t).Printer()))
		if err != nil {
			t.Fatal(err)
		}
		var units, pictures int
		var walk func(v any)
		walk = func(v any) {
			switch v := v.(type) {
			case []any:
				for _, x := range v {
					walk(x)
				}
			case map[string]any:
				if s, ok := v["content"].(string); ok {
					units += discordfmt.Units(s)
				}
				if s, ok := v["label"].(string); ok {
					units += discordfmt.Units(s)
				}
				if _, ok := v["media"]; ok {
					pictures++
				}
				for _, x := range v {
					walk(x)
				}
			}
		}
		var all any
		if err := json.Unmarshal(raw, &all); err != nil {
			t.Fatal(err)
		}
		walk(all)
		if units > 4000 || pictures != maxPictures {
			t.Errorf("%s: %d characters, %d pictures", name, units, pictures)
		}
		cut, was := shorten(text)
		if discordfmt.Units(cut) > maxText || was != (discordfmt.Units(text) > maxText) || was && !strings.HasSuffix(cut, "…") || discordfmt.Units(cut) < maxText*9/10 {
			t.Errorf("%s: cut to %d, %v", name, discordfmt.Units(cut), was)
		}
		if strings.Contains(name, "mentions") && strings.Count(cut, "<") != strings.Count(cut, ">") {
			t.Errorf("a mention is cut in two: %q", cut[len(cut)-40:])
		}
	}
}

// TestAuthorName: no name can carry a link, a heading or a second line, and there always is one.
func TestAuthorName(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		u    discord.User
		nick string
		want string
	}{
		{"nickname", discord.User{ID: 5, Username: "mira"}, "Mira", "Mira"},
		{"global name", discord.User{ID: 5, Username: "mira", GlobalName: new("M")}, "", "M"},
		{"markdown", discord.User{ID: 5, Username: "x"}, "**[a](b)**\n# c", `\*\*\[a\](b)\*\* # c`},
		{"blank", discord.User{ID: 5, Username: "mira"}, "\u3164 \u200b", "mira"},
		{"none", discord.User{ID: 5}, "", "5"},
	} {
		if got := authorName(tt.u, &discord.Member{Nick: &tt.nick}); got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}

// TestPostOf: a post is found by its link to the original, as Discord gives it back, and only among the
// bot's own.
func TestPostOf(t *testing.T) {
	t.Parallel()
	p := testPost(content{text: "x", pictures: []picture{{url: "https://example.org/a.png"}}})
	raw, err := json.Marshal(map[string]any{
		"id": "5", "channel_id": "6", "author": map[string]any{"id": discordtest.SelfID.String()}, "components": p.components(i18ntest.Catalog(t).Printer()),
	})
	if err != nil {
		t.Fatal(err)
	}
	m := discordtest.DecodeMessage(t, json.RawMessage(raw))
	if !postOf(&m, discordtest.SelfID, p.url()) {
		t.Error("the post isn't found")
	}
	if postOf(&m, fan, p.url()) || postOf(&m, discordtest.SelfID, p.url()+"8") || postOf(&discord.Message{Author: discord.User{ID: discordtest.SelfID}}, discordtest.SelfID, p.url()) {
		t.Error("something else is found")
	}
}
