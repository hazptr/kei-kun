package reply

import (
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
)

// TestBodySum: the sums of bodies are stored, so they stay what they are.
func TestBodySum(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		b    Body
		json string
	}{
		{Body{Content: "a"}, `{"content":"a"}`},
		{Body{Embed: &Embed{Title: "T"}}, `{"embed":{"title":"T"}}`},
		{Body{Content: "a", Embed: &Embed{Title: "T"}}, `{"content":"a","embed":{"title":"T"}}`},
	} {
		if tt.b.Sum() != hash(tt.json) {
			t.Errorf("%+v: not the sum of %s", tt.b, tt.json)
		}
	}
}

// TestBodyMessages: a text and an embed go together, a post and an edit ping nobody, and a post
// carries its nonce and no flag.
func TestBodyMessages(t *testing.T) {
	t.Parallel()
	b := Body{Content: "@everyone <@&1> <@1>", Embed: &Embed{Title: "Rules", Description: "@everyone"}}
	c, u := b.Create("n"), b.Update()
	for _, am := range []*discord.AllowedMentions{c.AllowedMentions, u.AllowedMentions} {
		if am == nil || len(am.Parse)+len(am.Roles)+len(am.Users) != 0 || am.RepliedUser {
			t.Errorf("mentions allowed: %+v", am)
		}
	}
	if c.Content != b.Content || len(c.Embeds) != 1 || c.Nonce != "n" || !c.EnforceNonce || c.Flags != 0 {
		t.Errorf("post %+v", c)
	}
	if u.Content == nil || *u.Content != b.Content || u.Embeds == nil || len(*u.Embeds) != 1 {
		t.Errorf("edit %+v", u)
	}
	if u := (Body{Content: "a"}).Update(); u.Embeds == nil || len(*u.Embeds) != 0 {
		t.Error("an edit leaves the embed")
	}
}

// TestIsPost: only what the bot posted by itself.
func TestIsPost(t *testing.T) {
	t.Parallel()
	const self = snowflake.ID(5)
	hook := snowflake.ID(6)
	for name, tt := range map[string]struct {
		set  func(m *discord.Message)
		want bool
	}{
		"its post":         {func(*discord.Message) {}, true},
		"another's":        {func(m *discord.Message) { m.Author.ID++ }, false},
		"a notice":         {func(m *discord.Message) { m.Type = discord.MessageTypeUserJoin }, false},
		"a reply":          {func(m *discord.Message) { m.MessageReference = &discord.MessageReference{} }, false},
		"a webhook's":      {func(m *discord.Message) { m.WebhookID = &hook }, false},
		"a command answer": {func(m *discord.Message) { m.InteractionMetadata = &discord.InteractionMetadata{} }, false},
	} {
		m := &discord.Message{Author: discord.User{ID: self}}
		tt.set(m)
		if got := IsPost(m, self); got != tt.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// TestBodyMatch: a body is known again by what Discord makes of it.
func TestBodyMatch(t *testing.T) {
	t.Parallel()
	e := Body{Embed: &Embed{Title: "T ", Image: &EmbedImage{URL: "https://example.com/a.png?x=1"}}}
	back := []discord.Embed{{Type: discord.EmbedTypeRich, Title: "T", Image: &discord.EmbedResource{URL: "https://example.com/a.png?ex=9"}}}
	if Match("", back) != e.Match() {
		t.Error("embed not known again")
	}
	both := Body{Content: "a  b\n", Embed: e.Embed}
	if Match("a b", back) != both.Match() || Match("a b", nil) != both.Match() || Match("", back) == both.Match() {
		t.Error("a text is matched by itself")
	}
}

// TestMatchReturned: texts as sent and as Discord was seen to give them back.
func TestMatchReturned(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, sent, back string
		differ           bool
	}{
		{name: "an emoji the bot can't use", sent: "Hi <:wave:1188000000000000001>!", back: "Hi :wave:!"},
		{name: "an animated one", sent: "<a:wave:1188000000000000001>", back: ":wave:"},
		{name: "one of the bot's servers", sent: "<:wave:1188000000000000001>", back: "<:wave:1188000000000000001>"},
		{name: "space at the end", sent: "Hello \n\n", back: "Hello"},
		{name: "two spaces within", sent: "a  b", back: "a  b"},
		{name: "standard emoji and mentions", sent: ":smile: 😄 <#1> <@&1> @everyone", back: ":smile: 😄 <#1> <@&1> @everyone"},
		{name: "another emoji", sent: "<:wave:1188000000000000001>", back: ":smile:", differ: true},
		{name: "another channel", sent: "<#1>", back: "<#2>", differ: true},
	} {
		if got := (Body{Content: tt.sent}).Match() != Match(tt.back, nil); got != tt.differ {
			t.Errorf("%s, in the text: differs %v", tt.name, got)
		}
		// Color 0 comes back as none.
		e := Body{Embed: &Embed{Title: tt.sent, Description: tt.sent}}
		back := []discord.Embed{{Type: discord.EmbedTypeRich, Title: tt.back, Description: tt.back}}
		if got := e.Match() != Match("", back); got != tt.differ {
			t.Errorf("%s, in the embed: differs %v", tt.name, got)
		}
	}
}

func TestBodyPreview(t *testing.T) {
	t.Parallel()
	for want, b := range map[string]Body{
		"a b":  {Content: "a\n b", Embed: &Embed{Description: "text"}},
		"text": {Content: " ", Embed: &Embed{Title: "T", Description: "text"}},
		"":     {Embed: &Embed{Title: "T"}},
	} {
		if got := b.Preview(); got != want {
			t.Errorf("preview %q, want %q", got, want)
		}
	}
}
