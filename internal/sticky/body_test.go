package sticky

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/reply"
)

// embedInput is an enabled embed sticky titled title.
func embedInput(title string) Input {
	return Input{Kind: KindEmbed, Embed: &reply.Embed{Title: title}, Quiet: "30s", Every: 3, Enabled: true}
}

// textInput is an enabled text sticky.
func textInput(content string) Input {
	return Input{Kind: KindText, Content: content, Quiet: "30s", Every: 3, Enabled: true}
}

func TestClean(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		in   Input
		set  func(in *Input)
		want []string // the refused fields
	}{
		{"embed", embedInput("Rules"), nil, nil},
		{"text", textInput("Read the rules"), nil, nil},
		{"longest text", textInput(strings.Repeat("a", MaxContent)), nil, nil},
		{"bounds", textInput("a"), func(in *Input) { in.Quiet, in.Every = "10m", MaxEvery }, nil},
		{"no kind", textInput("a"), func(in *Input) { in.Kind = "" }, []string{fieldKind}},
		{"empty text", textInput(" \n"), nil, []string{fieldContent}},
		{"long text", textInput(strings.Repeat("a", MaxContent+1)), nil, []string{fieldContent}},
		{"text of surrogate pairs", textInput(strings.Repeat("😀", MaxContent/2+1)), nil, []string{fieldContent}},
		{"no embed", Input{Kind: KindEmbed, Quiet: "30s", Every: 3}, nil, []string{fieldEmbed}},
		{"empty embed", embedInput("  "), nil, []string{fieldEmbed}},
		{"all wrong", textInput(""), func(in *Input) { in.Quiet, in.Every = "4s", 0 }, []string{fieldContent, fieldQuiet, fieldEvery}},
		{"too quiet", textInput("a"), func(in *Input) { in.Quiet = "11m" }, []string{fieldQuiet}},
		{"part of a second", textInput("a"), func(in *Input) { in.Quiet = "5500ms" }, []string{fieldQuiet}},
		{"no duration", textInput("a"), func(in *Input) { in.Quiet = "soon" }, []string{fieldQuiet}},
		{"text on an embed", embedInput("Rules"), func(in *Input) { in.Content = "x" }, []string{fieldContent}},
		{"embed on a text", textInput("a"), func(in *Input) { in.Embed = &reply.Embed{} }, []string{fieldEmbed}},
		{"too many", textInput("a"), func(in *Input) { in.Every = MaxEvery + 1 }, []string{fieldEvery}},
	} {
		if tt.set != nil {
			tt.set(&tt.in)
		}
		_, bad := clean(&tt.in)
		var got []string
		for _, b := range bad {
			got = append(got, b.Field)
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("%s: refused %q, want %q", tt.name, got, tt.want)
		}
	}
	in := embedInput("Rules")
	f, _ := clean(&in)
	if f.body.Content != "" || f.quiet != 30*time.Second || f.every != 3 || !f.enabled {
		t.Errorf("fields %+v", f)
	}
}

// TestBodyMessages: a post and an edit ping nobody, a post notifies nobody and carries its
// nonce, and an edit empties what the other kind had.
func TestBodyMessages(t *testing.T) {
	t.Parallel()
	text, embed := body{Content: "@everyone <@1> hi"}, body{Embed: &reply.Embed{Title: "Rules"}}
	for _, b := range []body{text, embed} {
		c, u := b.create("n"), b.update()
		for _, am := range []*discord.AllowedMentions{c.AllowedMentions, u.AllowedMentions} {
			if am == nil || len(am.Parse)+len(am.Roles)+len(am.Users) != 0 || am.RepliedUser {
				t.Errorf("mentions allowed: %+v", am)
			}
		}
		if c.Nonce != "n" || !c.EnforceNonce || !c.Flags.Has(discord.MessageFlagSuppressNotifications) {
			t.Errorf("post %+v", c)
		}
		if u.Content == nil || *u.Content != b.Content || u.Embeds == nil || (len(*u.Embeds) == 1) != (b.Embed != nil) {
			t.Errorf("edit %+v", u)
		}
	}
	if text.sum() == embed.sum() || text.sum() != (body{Content: text.Content}).sum() {
		t.Error("sums don't tell bodies apart")
	}
}

// TestIsCopy: the bot's post is found as Discord gives it back, and nothing else is.
func TestIsCopy(t *testing.T) {
	t.Parallel()
	b := body{Embed: &reply.Embed{Title: "Rules ", Description: "one\n\ntwo", Image: &reply.EmbedImage{URL: "https://example.com/a.png?x=1"}}}
	msg := func(set func(m *discord.Message)) *discord.Message {
		m := &discord.Message{Author: discord.User{ID: discordtest.SelfID, Bot: true}, Flags: discord.MessageFlagSuppressNotifications, Embeds: []discord.Embed{{
			Type: discord.EmbedTypeRich, Title: "Rules", Description: "one\n\ntwo", Image: &discord.EmbedResource{URL: "https://example.com/a.png?ex=9"},
		}}}
		if set != nil {
			set(m)
		}
		return m
	}
	for _, tt := range []struct {
		name string
		set  func(m *discord.Message)
		want bool
	}{
		{"as returned", nil, true},
		{"with a link's preview", func(m *discord.Message) {
			m.Embeds = append(m.Embeds, discord.Embed{Type: discord.EmbedTypeLink, Title: "x"})
		}, true},
		{"another author", func(m *discord.Message) { m.Author.ID++ }, false},
		{"another text", func(m *discord.Message) { m.Embeds[0].Title = "Rule" }, false},
		{"a reply", func(m *discord.Message) { m.MessageReference = &discord.MessageReference{} }, false},
		{"another feature's post", func(m *discord.Message) { m.Flags = 0 }, false},
		{"a command's answer", func(m *discord.Message) { m.InteractionMetadata = &discord.InteractionMetadata{} }, false},
	} {
		if got := isCopy(msg(tt.set), discordtest.SelfID, b.match()); got != tt.want {
			t.Errorf("%s: %v, want %v", tt.name, got, tt.want)
		}
	}
}

// TestIsCopyText: a text's post is found whatever previews its links got, rich ones too.
func TestIsCopyText(t *testing.T) {
	t.Parallel()
	b := body{Content: "Read  https://example.com/post\n"}
	m := &discord.Message{
		Author: discord.User{ID: discordtest.SelfID, Bot: true}, Flags: discord.MessageFlagSuppressNotifications,
		Content: "Read  https://example.com/post",
	}
	for _, typ := range []discord.EmbedType{"", discord.EmbedTypeLink, discord.EmbedTypeRich} {
		m.Embeds = nil
		if typ != "" {
			m.Embeds = []discord.Embed{{Type: typ, Description: "the post"}}
		}
		if !isCopy(m, discordtest.SelfID, b.match()) {
			t.Errorf("not found with preview %q", typ)
		}
	}
	m.Content = "Read https://example.com/other"
	if isCopy(m, discordtest.SelfID, b.match()) {
		t.Error("another text found")
	}
}

func TestPreview(t *testing.T) {
	t.Parallel()
	for want, b := range map[string]body{
		"a b":                       {Content: "a\n\n b"},
		"text":                      {Embed: &reply.Embed{Title: "T", Description: "text"}},
		"n: v":                      {Embed: &reply.Embed{Fields: []reply.EmbedField{{Name: "n", Value: "v"}}}},
		"":                          {Embed: &reply.Embed{Title: "T"}},
		"foot":                      {Embed: &reply.Embed{Footer: &reply.EmbedFooter{Text: "foot"}}},
		"https://example.com/a.png": {Embed: &reply.Embed{Image: &reply.EmbedImage{URL: "https://example.com/a.png"}}},
	} {
		if got := b.preview(); got != want {
			t.Errorf("preview %q, want %q", got, want)
		}
	}
}
