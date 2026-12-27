package antispam

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/shadowlog"
)

// richEmbed is an embed as an app writes it.
func richEmbed(title, description string) discord.Embed {
	return discord.Embed{Type: discord.EmbedTypeRich, Title: title, Description: description}
}

func pollOf(question string, answers ...string) *discord.Poll {
	p := &discord.Poll{Question: discord.PollMedia{Text: &question}}
	for _, a := range answers {
		p.Answers = append(p.Answers, discord.PollAnswer{PollMedia: discord.PollMedia{Text: &a}})
	}
	return p
}

// TestCardDuplicates: what an app or a poll shows besides text is compared as text is; link previews never are.
func TestCardDuplicates(t *testing.T) {
	t.Parallel()
	const link = "https://example.com/a"
	app := func(edit func(i int, m *discord.Message)) func(int, snowflake.ID) discord.Message {
		return func(i int, ch snowflake.ID) discord.Message {
			m := appMessage(i+1, ch, "", userID, userInstalled())
			edit(i, &m)
			return m
		}
	}
	member := func(edit func(i int, m *discord.Message)) func(int, snowflake.ID) discord.Message {
		return func(i int, ch snowflake.ID) discord.Message {
			m := message(i+1, ch, "")
			edit(i, &m)
			return m
		}
	}
	inGuild, elsewhere := guildID, otherGuildID
	forward := func(from *snowflake.ID, edit func(i int, m *discord.PartialMessage)) func(int, snowflake.ID) discord.Message {
		return member(func(i int, m *discord.Message) {
			m.MessageReference = &discord.MessageReference{Type: discord.MessageReferenceTypeForward, GuildID: from}
			f := discord.PartialMessage{}
			edit(i, &f)
			m.MessageSnapshots = []discord.MessageSnapshot{{Message: f}}
		})
	}
	upload := func(i int, hash string) *discord.EmbedResource {
		return &discord.EmbedResource{
			URL: fmt.Sprintf("https://cdn.discordapp.com/attachments/1/%d/cat.png?ex=%d", i, i), Placeholder: hash, Width: 9, Height: 9,
		}
	}
	gift := func(_ int, m *discord.PartialMessage) {
		m.Embeds = []discord.Embed{richEmbed("Free gifts", "claim yours today")}
	}
	standing := []discord.Embed{richEmbed("Enjoying the app?", "Vote for it and join the support server")}
	file := func(i int) []discord.Attachment {
		return []discord.Attachment{{ID: snowflake.ID(600 + i), Filename: "image.png", Size: 4096 + i}}
	}
	tests := []struct {
		name string
		msg  func(i int, ch snowflake.ID) discord.Message
		want bool
	}{
		{"app answers that differ over a standing embed", app(func(i int, m *discord.Message) {
			m.Content, m.Embeds = fmt.Sprintf("The answer is %d", i), standing
		}), false},
		{"app pictures that differ over a standing embed", app(func(i int, m *discord.Message) {
			m.Attachments, m.Embeds = file(i), standing
		}), false},
		{"app answer and embed", app(func(_ int, m *discord.Message) { m.Content, m.Embeds = "Look!", standing }), true},
		{"app embed, uploaded pictures without a thumbhash", app(func(i int, m *discord.Message) {
			e := richEmbed("Here is your picture", "Use the buttons to change it")
			e.Image = upload(i, "")
			m.Embeds = []discord.Embed{e}
		}), false},
		{"app quiz with other options", app(func(i int, m *discord.Message) {
			m.Components = []discord.LayoutComponent{
				discord.NewTextDisplay("Which of these is the right one?"),
				discord.NewActionRow(discord.NewStringSelectMenu("quiz", "Pick", discord.NewStringSelectMenuOption(fmt.Sprint("answer ", i), "x"))),
			}
		}), false},
		{"forwarded embed of this server", forward(&inGuild, gift), false},
		{"forwarded embed, its server not given", forward(nil, gift), false},
		{"forwarded answers that differ over a standing embed", forward(&elsewhere, func(i int, m *discord.PartialMessage) {
			m.Content, m.Embeds = fmt.Sprintf("The answer is %d", i), standing
		}), false},
		{"app embed", app(func(_ int, m *discord.Message) {
			m.Embeds = []discord.Embed{richEmbed("Free gifts", "claim yours today")}
		}), true},
		{"app embed, a field in capitals", app(func(i int, m *discord.Message) {
			value := "claim yours today"
			if i == 1 {
				value = strings.ToUpper(value)
			}
			m.Embeds = []discord.Embed{{Type: discord.EmbedTypeRich, Fields: []discord.EmbedField{{Name: "Free gifts", Value: value}}}}
		}), true},
		{"app embed, a link preview on one copy", app(func(i int, m *discord.Message) {
			m.Embeds = []discord.Embed{richEmbed("Free gifts", "claim yours today")}
			if i == 1 {
				m.Embeds = append(m.Embeds, discord.Embed{Type: discord.EmbedTypeLink, Title: "Example", URL: link})
			}
		}), true},
		{"app text component in a container", app(func(_ int, m *discord.Message) {
			m.Components = []discord.LayoutComponent{discord.NewContainer(discord.NewTextDisplay("free gifts, claim yours today"))}
		}), true},
		{"app embeds that differ", app(func(i int, m *discord.Message) {
			m.Embeds = []discord.Embed{richEmbed("Definition", fmt.Sprintf("the meaning of word %d", i))}
		}), false},
		{"app embed, same uploaded picture", app(func(i int, m *discord.Message) {
			e := richEmbed("Here is your picture", "")
			e.Image = upload(i, "abc")
			m.Embeds = []discord.Embed{e}
		}), true},
		{"app embed, other uploaded pictures", app(func(i int, m *discord.Message) {
			e := richEmbed("Here is your picture", "")
			e.Image = upload(i, fmt.Sprint("abc", i))
			m.Embeds = []discord.Embed{e}
		}), false},
		{"short app answer with a long footer", app(func(_ int, m *discord.Message) {
			e := richEmbed("Heads", "")
			e.Footer = &discord.EmbedFooter{Text: "Coin flips by an example app"}
			m.Embeds = []discord.Embed{e}
			m.Components = []discord.LayoutComponent{discord.NewActionRow(discord.NewLinkButton("Add this app", link))}
		}), false},
		{"app texts that differ, one link's preview", app(func(i int, m *discord.Message) {
			m.Content = fmt.Sprintf("answer %d: %s", i, link)
			m.Embeds = []discord.Embed{{Type: discord.EmbedTypeRich, URL: link, Title: "A post", Description: "with a long description"}}
		}), false},
		{"member's texts that differ, one link's preview", member(func(i int, m *discord.Message) {
			m.Content = fmt.Sprintf("answer %d: %s", i, link)
			m.Embeds = []discord.Embed{{Type: discord.EmbedTypeRich, URL: link, Title: "A post", Description: "with a long description"}}
		}), false},
		{"member's link, a preview on one copy", member(func(i int, m *discord.Message) {
			m.Content = link
			if i == 1 {
				m.Embeds = []discord.Embed{{Type: discord.EmbedTypeArticle, URL: link, Title: "A post", Description: "with a long description"}}
			}
		}), true},
		{"poll", member(func(_ int, m *discord.Message) { m.Poll = pollOf("Want free gifts?", "example.com", "no") }), true},
		{"polls with other answers", member(func(i int, m *discord.Message) {
			m.Poll = pollOf("Which one is better?", fmt.Sprint("number ", i), "none")
		}), false},
		{"short poll", member(func(_ int, m *discord.Message) { m.Poll = pollOf("Ok?", "y", "n") }), false},
		{"forwarded embed of another server", forward(&elsewhere, gift), true},
		{"forwarded texts that differ, one link's preview", forward(&elsewhere, func(i int, m *discord.PartialMessage) {
			m.Content = fmt.Sprintf("answer %d: %s", i, link)
			m.Embeds = []discord.Embed{{Type: discord.EmbedTypeRich, URL: link, Title: "A post", Description: "with a long description"}}
		}), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, baseConfig())
			h.client.Caches.AddMember(discord.Member{
				GuildID: guildID, User: discord.User{ID: userID, Username: username}, RoleIDs: []snowflake.ID{plainRole},
			})
			for i, ch := range []snowflake.ID{chanA, chanB, chanC} {
				h.send(tt.msg(i, ch))
			}
			if got := slices.Contains(h.rest.Methods(), discordtest.MethodUpdateMember); got != tt.want {
				t.Errorf("triggered = %v, want %v (calls %v)", got, tt.want, h.rest.Methods())
			}
		})
	}
}

// TestCardRepeats: a card repeated in one channel, as a game's answer, is no run however often; its text sent as
// text still is.
func TestCardRepeats(t *testing.T) {
	t.Parallel()
	const answer = "You lost. Better luck next time!"
	for _, tt := range []struct {
		name string
		edit func(m *discord.Message)
		want bool
	}{
		{"embed", func(m *discord.Message) { m.Embeds = []discord.Embed{richEmbed("", answer)} }, false},
		{"text", func(m *discord.Message) { m.Content = answer }, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, baseConfig())
			h.client.Caches.AddMember(discord.Member{GuildID: guildID, User: discord.User{ID: userID, Username: username}})
			for i := range 6 {
				m := appMessage(i+1, chanA, "", userID, userInstalled())
				tt.edit(&m)
				h.send(m)
			}
			if got := slices.Contains(h.rest.Methods(), discordtest.MethodUpdateMember); got != tt.want {
				t.Errorf("triggered = %v, want %v (calls %v)", got, tt.want, h.rest.Methods())
			}
		})
	}
}

// TestCardHoneypot: a honeypot hit and its alert have the card of a message without text.
func TestCardHoneypot(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	m := message(1, honeypotCh, "")
	m.Poll = pollOf("Want free gifts?", "example.com")
	h.send(m)
	const want = "Want free gifts?\nexample.com"
	if hits := h.hits(t); len(hits) != 1 || hits[0].Content != want {
		t.Errorf("hits = %+v, want one with the poll", hits)
	}
	if created := h.rest.Created(); len(created) != 1 || !strings.Contains(alertOf(created[0]).Description, want) {
		t.Errorf("posted %+v, want an alert quoting the poll", created)
	}
}

// TestMemberKeysUnchanged: embeds Discord adds to a member's message give it no key.
func TestMemberKeysUnchanged(t *testing.T) {
	t.Parallel()
	m := message(1, chanA, dupText)
	m.Embeds = []discord.Embed{richEmbed("A post", "with a long description"), {Type: discord.EmbedTypeVideo, Title: "A long video title"}}
	if got := cardKeys(&m, guildID, false, 1); got != nil {
		t.Errorf("keys = %q, want none", got)
	}
}

// TestCardAlert: the alert and the shadow log quote the card of a message without text.
func TestCardAlert(t *testing.T) {
	t.Parallel()
	for _, shadow := range []bool{false, true} {
		cfg := baseConfig()
		cfg.Shadow = shadow
		h := newHarness(t, cfg)
		for i, ch := range []snowflake.ID{chanA, chanB, chanC} {
			m := message(i+1, ch, "")
			m.Poll = pollOf("Want free gifts?", "example.com")
			h.send(m)
		}
		created := h.rest.Created()
		if len(created) != 1 || !strings.Contains(alertOf(created[0]).Description, "Want free gifts?\nexample.com") {
			t.Errorf("shadow %v: posted %+v, want an alert quoting the poll", shadow, created)
		}
		got := h.would.Take()
		if shadow && (len(got) != 1 || got[0].Kind != shadowlog.KindTimeout || got[0].Content != "Want free gifts?\nexample.com") {
			t.Errorf("shadow log %+v, want the poll", got)
		}
	}
}
