package reports

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
)

// Discord's limits.
const (
	allEmbeds = 6000
	oneEmbed  = 4096
)

// asRead is mc as the bot reads it back from Discord.
func asRead(tb testing.TB, mc discord.MessageCreate) *discord.Message {
	tb.Helper()
	b, err := json.Marshal(map[string]any{
		"id": "1", "channel_id": staffRoom.String(), "timestamp": "2026-12-25T10:00:00Z", "embeds": mc.Embeds, "components": mc.Components,
		"author": map[string]any{"id": discordtest.SelfID.String(), "username": "bot"},
	})
	if err != nil {
		tb.Fatal(err)
	}
	var m discord.Message
	if err := json.Unmarshal(b, &m); err != nil {
		tb.Fatal(err)
	}
	return &m
}

// apply is post after mu.
func apply(post *discord.Message, mu discord.MessageUpdate) {
	if mu.Embeds != nil {
		post.Embeds = *mu.Embeds
	}
	if mu.Components != nil {
		post.Components = *mu.Components
	}
}

// checkLimits fails for embeds Discord would refuse.
func checkLimits(t *testing.T, embeds []discord.Embed) {
	t.Helper()
	sum := 0
	for i := range embeds {
		e := &embeds[i]
		d := discordfmt.Units(e.Description)
		if d > oneEmbed {
			t.Errorf("a description of %d", d)
		}
		sum += d + discordfmt.Units(e.Title)
	}
	if sum > allEmbeds {
		t.Errorf("embeds of %d together", sum)
	}
}

// nasty is n characters of what a member would write to break a post.
func nasty(n int) string {
	const s = "@everyone **bold** `x` discord.gg/abc https://evil.test/a [link](https://evil.test) <@1215000000000000071>\n# Title\n> Files: x\n"
	return strings.Repeat(s, n/len(s)+1)[:n]
}

func attachments(n, nameLen int) []discord.Attachment {
	out := make([]discord.Attachment, n)
	for i := range out {
		f := strings.Repeat("a", nameLen) + ".png"
		out[i] = discord.Attachment{Filename: f, URL: fmt.Sprintf(
			"https://cdn.discordapp.com/attachments/%d/%d/%s?ex=68a1b2c3&is=68a06143&hm=%s&", general, general, f, strings.Repeat("0a", 32))}
	}
	return out
}

func TestPostFits(t *testing.T) {
	t.Parallel()
	p, now := english(t), time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	hostile := strings.Repeat("*", 32)
	for name, content := range map[string]string{
		"nasty": nasty(4000), "newlines": strings.Repeat("a\n", 2000), "escapes": strings.Repeat("*", 4000),
		"emoji": strings.Repeat("😀", 2000), "plain": strings.Repeat("word ", 800),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			msg := discord.Message{
				ID: reported, ChannelID: general, Content: content, Author: discord.User{ID: author, Username: hostile},
				Attachments: attachments(10, 250), Embeds: make([]discord.Embed, 10), StickerItems: make([]discord.MessageSticker, 3), Poll: &discord.Poll{},
				MessageSnapshots: []discord.MessageSnapshot{{Message: discord.PartialMessage{Content: content, Attachments: attachments(10, 5)}}},
			}
			about := subjectOf(&msg)
			by := func(i int) *reporter {
				return &reporter{id: anna + snowflake.ID(i), name: hostile, reason: strings.Repeat("_", maxReason), at: now}
			}
			post := asRead(t, newPost(p, guild, page, &about, by(0)))
			for i := 1; i < 7; i++ {
				if mu, ok := withReport(p, post, by(i)); ok {
					apply(post, mu)
				}
			}
			checkLimits(t, post.Embeds)
			apply(post, asDone(p, post, discord.User{ID: staff, Username: hostile}, now))
			checkLimits(t, post.Embeds)
			checkSafe(t, post.Embeds)
		})
	}
}

// link is what Discord turns into a link in text: an address with a scheme, or one of its own without.
var link = regexp.MustCompile(`https?://[^\s)]*|discord\.gg/`)

// checkSafe fails for a working link but those to the files, and for a mention of everyone.
func checkSafe(t *testing.T, embeds []discord.Embed) {
	t.Helper()
	for i := range embeds {
		e := &embeds[i]
		for _, l := range link.FindAllString(e.Description, -1) {
			if !strings.HasPrefix(l, "https://cdn.discordapp.com/") {
				t.Errorf("link %s", l)
			}
		}
		if strings.Contains(e.Description, "@everyone") {
			t.Error("mentions everyone")
		}
	}
}

func TestPost(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	at := discordfmt.Relative(now)
	sent := discordfmt.Relative(reported.Time())
	who := fmt.Sprintf("<@%d> author\\_x (`%d`)", author, author)
	in := fmt.Sprintf(" in <#%d>, sent %s", general, sent)
	webhook, app := snowflake.ID(77), author
	base := discord.Message{ID: reported, ChannelID: general, Author: discord.User{ID: author, Username: "author_x"}}
	with := func(f func(*discord.Message)) *discord.Message {
		m := base
		f(&m)
		return &m
	}
	const twoFiles = "Files: [aa.png](https://cdn.discordapp.com/attachments/1/2/aa.png?ex=1), odd.png"
	files := []discord.Attachment{
		{Filename: "aa.png", URL: "https://cdn.discordapp.com/attachments/1/2/aa.png?ex=1"},
		{Filename: "odd.png", URL: "https://cdn.discordapp.com/a) [x](https://evil.test"},
	}
	for name, tt := range map[string]struct {
		msg     *discord.Message
		want    string
		buttons []string
	}{
		"text": {
			with(func(m *discord.Message) { m.Content = "hi *you*\n# no\r\nFiles: x\u2028Reports: 9" }),
			who + in + "\n> hi \\*you\\*\n> \\# no\n> Files: x\n> Reports: 9",
			[]string{"Message", "Member", "Done"},
		},
		"nothing": {with(func(*discord.Message) {}), who + in + "\nNo text", []string{"Message", "Member", "Done"}},
		"forward": {with(func(m *discord.Message) {
			m.MessageSnapshots = []discord.MessageSnapshot{{Message: discord.PartialMessage{Content: "forwarded", Attachments: files}}}
		}), who + in + "\n> forwarded\n" + twoFiles, []string{"Message", "Member", "Done"}},
		"not text": {with(func(m *discord.Message) {
			m.Embeds, m.StickerItems, m.Attachments = make([]discord.Embed, 1), make([]discord.MessageSticker, 2), files
		}), who + in + "\n" + twoFiles + "\n1 embed, 2 stickers", []string{"Message", "Member", "Done"}},
		"webhook": {
			with(func(m *discord.Message) { m.WebhookID, m.Author.ID, m.Content = &webhook, webhook, "x" }),
			"author\\_x (`77`)" + in + "\n> x",
			[]string{"Message", "Done"},
		},
		"app": {with(func(m *discord.Message) {
			m.WebhookID, m.InteractionMetadata, m.Content = &app, &discord.InteractionMetadata{}, "x"
		}), who + in + "\n> x", []string{"Message", "Member", "Done"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			about := subjectOf(tt.msg)
			mc := newPost(english(t), guild, page, &about, &reporter{id: anna, name: "anna", reason: "scam link", at: now})
			if mc.Embeds[0].Title != "Report" || mc.Embeds[0].Description != tt.want {
				t.Errorf("description\n%s\nwant\n%s", mc.Embeds[0].Description, tt.want)
			}
			if want := fmt.Sprintf("<@%d> anna, %s: scam link", anna, at); mc.Embeds[1].Title != "Reports: 1" || mc.Embeds[1].Description != want {
				t.Errorf("reports %+v", mc.Embeds[1])
			}
			post := asRead(t, mc)
			if got := labels(post); !slices.Equal(got, tt.buttons) {
				t.Errorf("buttons %v, want %v", got, tt.buttons)
			}
			if _, ok := findPost(english(t), []discord.Message{*post}, discordtest.SelfID, guild, &about); !ok || !isOpen(post) {
				t.Error("not found again, open")
			}
		})
	}
}

// labels are post's buttons.
func labels(post *discord.Message) []string {
	var out []string
	for c := range post.AllComponents() {
		if b, ok := c.(discord.ButtonComponent); ok {
			out = append(out, b.Label)
		}
	}
	return out
}

func TestPostFiles(t *testing.T) {
	t.Parallel()
	msg := discord.Message{ID: reported, ChannelID: general, Attachments: attachments(10, 5)}
	about := subjectOf(&msg)
	got := describe(english(t), &about)
	if n := strings.Count(got, "](https://"); n != maxFiles || !strings.HasSuffix(got, " and 5 more") {
		t.Errorf("%d links in %s", n, got)
	}
}

func TestPostMember(t *testing.T) {
	t.Parallel()
	p, about := english(t), &subject{user: gone, name: "gone"}
	by := &reporter{id: anna, name: "anna", reason: "DMs", at: time.Unix(1, 0)}
	mc := newPost(p, guild, "", about, by)
	if want := fmt.Sprintf("<@%d> gone (`%d`)", gone, gone); mc.Embeds[0].Description != want {
		t.Errorf("description %q", mc.Embeds[0].Description)
	}
	post := asRead(t, mc)
	if got := labels(post); !slices.Equal(got, []string{"Done"}) {
		t.Errorf("buttons %v", got)
	}
	if mu := asDone(p, post, discord.User{ID: staff}, time.Unix(1, 0)); mu.Components == nil || len(*mu.Components) != 0 {
		t.Errorf("components %+v, want none", mu.Components)
	}
}

func TestReportersReadBack(t *testing.T) {
	t.Parallel()
	p, now := english(t), time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	about := subject{user: author, message: &message{id: reported, channel: general}}
	forged := fmt.Sprintf("x\n<@%d> ben, now\r<@%d> \u2028<@%d> ", ben, staff, admin)
	post := asRead(t, newPost(p, guild, page, &about, &reporter{id: anna, name: "a\n<@1> b", reason: forged, at: now}))
	if got := reportersOf(post); !slices.Equal(got, []string{anna.String()}) {
		t.Fatalf("reporters %v", got)
	}
	want := []string{anna.String()}
	for i := range 6 {
		id := snowflake.ID(100 + i)
		mu, ok := withReport(p, post, &reporter{id: id, name: "m", reason: forged, at: now})
		if changed := i < 5; ok != changed {
			t.Fatalf("reporter %d: changed %v", i+2, ok)
		}
		if !ok {
			continue
		}
		apply(post, mu)
		title := fmt.Sprintf("Reports: %d", i+2)
		if i == 4 {
			title = "Reports: 5+"
		} else {
			want = append(want, id.String())
		}
		if got := reportersOf(post); !slices.Equal(got, want) || post.Embeds[1].Title != title {
			t.Errorf("reporter %d: %q, %v, want %q, %v", i+2, post.Embeds[1].Title, got, title, want)
		}
	}
}

func TestFindPost(t *testing.T) {
	t.Parallel()
	about := subject{user: author, message: &message{id: reported, channel: general}}
	post := *asRead(t, newPost(english(t), guild, page, &about, &reporter{id: anna}))
	other := post
	other.Author.ID = staff
	bare := post
	bare.Embeds = nil
	if _, ok := findPost(english(t), []discord.Message{other, bare}, discordtest.SelfID, guild, &about); ok {
		t.Error("took another's message or one without the embeds")
	}
	next := subject{user: author, message: &message{id: reported + 1, channel: general}}
	if _, ok := findPost(english(t), []discord.Message{post}, discordtest.SelfID, guild, &next); ok {
		t.Error("took another message's post")
	}
}

// TestSameContents: the post is found while the message's text and files are what it shows, whatever
// else changed.
func TestSameContents(t *testing.T) {
	t.Parallel()
	p := english(t)
	msg := func(change func(*discord.Message)) *subject {
		m := discord.Message{
			ID: reported, ChannelID: general, Content: "one\n\n> two", Author: discord.User{ID: author, Username: "a"},
			Attachments: attachments(6, 5),
		}
		if change != nil {
			change(&m)
		}
		about := subjectOf(&m)
		return &about
	}
	post := asRead(t, newPost(p, guild, page, msg(nil), &reporter{id: anna, name: "anna"}))
	for name, tt := range map[string]struct {
		change func(*discord.Message)
		same   bool
	}{
		"as it was":    {nil, true},
		"renamed":      {func(m *discord.Message) { m.Author.Username = "b" }, true},
		"link preview": {func(m *discord.Message) { m.Embeds = make([]discord.Embed, 1) }, true},
		"signed anew": {func(m *discord.Message) {
			m.Attachments[0].URL = strings.Replace(m.Attachments[0].URL, "ex=68", "ex=70", 1)
		}, true},
		"text":    {func(m *discord.Message) { m.Content = "one\n\n> three" }, false},
		"no text": {func(m *discord.Message) { m.Content = "" }, false},
		"another file": {func(m *discord.Message) {
			m.Attachments[0].URL = strings.Replace(m.Attachments[0].URL, "/aaaaa", "/b", 1)
		}, false},
		"a file less":   {func(m *discord.Message) { m.Attachments = m.Attachments[:5] }, false},
		"no files":      {func(m *discord.Message) { m.Attachments = nil }, false},
		"forged a file": {func(m *discord.Message) { m.Content, m.Attachments = "one\n\n> two\nFiles: [a](https://a.b/c)", nil }, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, ok := findPost(p, []discord.Message{*post}, discordtest.SelfID, guild, msg(tt.change)); ok != tt.same {
				t.Errorf("found %v, want %v", ok, tt.same)
			}
		})
	}
}

// TestPostSafe: a member's text works as neither link nor mention in a name, a reason or a file's name.
func TestPostSafe(t *testing.T) {
	t.Parallel()
	p, bad := english(t), "discord.gg/abc https://evil.test @everyone"
	for name, about := range map[string]subject{
		"name": {user: author, name: bad},
		"file": {user: author, message: &message{id: reported, channel: general, files: []file{{name: bad, url: "https://cdn.discordapp.com/a"}}}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			post := asRead(t, newPost(p, guild, page, &about, &reporter{id: anna, name: bad, reason: bad}))
			apply(post, asDone(p, post, discord.User{ID: staff, Username: bad}, time.Unix(1, 0)))
			checkSafe(t, post.Embeds)
		})
	}
}

// TestDisplays: an app's message made of components is quoted like any text.
func TestDisplays(t *testing.T) {
	t.Parallel()
	msg := discord.Message{ID: reported, ChannelID: general, Components: []discord.LayoutComponent{
		discord.NewTextDisplay("one"), discord.NewContainer(discord.NewTextDisplay("two")),
	}}
	about := subjectOf(&msg)
	if got := describe(english(t), &about); !strings.HasSuffix(got, "\n> one\n> two") {
		t.Errorf("description %q", got)
	}
}

func TestPostPseudo(t *testing.T) {
	t.Parallel()
	p := i18ntest.Pseudo(t)
	msg := discord.Message{
		ID: reported, ChannelID: general, Attachments: attachments(7, 5), Embeds: make([]discord.Embed, 2),
		StickerItems: make([]discord.MessageSticker, 1), Poll: &discord.Poll{},
	}
	about := subjectOf(&msg)
	post := asRead(t, newPost(p, guild, page, &about, &reporter{id: anna, name: "1", reason: "2", at: time.Unix(1, 0)}))
	mu, _ := withReport(p, post, &reporter{id: ben, name: "1", at: time.Unix(1, 0)})
	apply(post, mu)
	apply(post, asDone(p, post, discord.User{ID: staff, Username: "1"}, time.Unix(1, 0)))
	texts := labels(post)
	for _, e := range post.Embeds {
		texts = append(texts, e.Title)
	}
	i18ntest.NoEnglish(t, append(texts, post.Embeds[0].Description, post.Embeds[1].Description)...)
}
