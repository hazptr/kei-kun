package tags

import (
	"reflect"
	"strings"
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordfmt"
)

func TestRender(t *testing.T) {
	t.Parallel()
	who := caller{userID: memberID, name: "*Kei* _x_", channelID: chanA, args: "{user} @everyone <@&1>"}
	for _, c := range []struct {
		body, want string
		mention    bool
	}{
		{"plain", "plain", false},
		{"hi {user}", `hi \*Kei\* \_x\_`, false},
		{"{mention} see {channel}", "<@" + memberID.String() + "> see <#" + chanA.String() + ">", true},
		// {args} as typed, never read again: its {user} stays text.
		{"you said: {args}", "you said: {user} @everyone <@&1>", false},
		{"{unknown} {USER} {{user}}", `{unknown} {USER} {\*Kei\* \_x\_}`, false},
		{"{user}{user}", `\*Kei\* \_x\_\*Kei\* \_x\_`, false},
	} {
		got := render(c.body, who)
		if got.text != c.want || got.mention != c.mention {
			t.Errorf("render(%q) = %+v, want %q mention %v", c.body, got, c.want, c.mention)
		}
	}
}

func TestRenderSuppressesEmbedsForLinksInArgs(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		body, args string
		want       bool
	}{
		{"see {args}", "https://example.com", true},
		{"see {args}", "look HTTP://example.com now", true},
		{"see {args}", "example.com", false},
		{"see {args}", "", false},
		// The body's own link embeds while the arguments bring none in.
		{"https://keiyoushi.github.io {args}", "thanks", false},
		// Arguments the body doesn't use never reach the message.
		{"no placeholder", "https://example.com", false},
	} {
		r := render(c.body, caller{userID: memberID, channelID: chanA, args: c.args})
		if r.noEmbeds != c.want {
			t.Errorf("render(%q, args %q).noEmbeds = %v", c.body, c.args, r.noEmbeds)
		}
		want := discord.MessageFlags(0)
		if c.want {
			want = discord.MessageFlagSuppressEmbeds
		}
		if got := r.flags(0); got != want {
			t.Errorf("flags %v, want %v", got, want)
		}
	}
	if got := (rendered{noEmbeds: true}).flags(discord.MessageFlagEphemeral); got != discord.MessageFlagEphemeral|discord.MessageFlagSuppressEmbeds {
		t.Errorf("ephemeral flags %v", got)
	}
}

func TestRenderCutsToTheMessageLimit(t *testing.T) {
	t.Parallel()
	body := strings.Repeat("a", 1990) + " {args}"
	got := render(body, caller{args: strings.Repeat("😀", 500)})
	if n := discordfmt.Units(got.text); n > maxMessage {
		t.Fatalf("rendered %d units", n)
	}
	if !strings.HasSuffix(got.text, "…") || !strings.HasPrefix(got.text, strings.Repeat("a", 1990)) {
		t.Errorf("cut text ends %q", got.text[len(got.text)-12:])
	}
	short := render("{args}", caller{args: "x"})
	if short.text != "x" {
		t.Errorf("short = %q", short.text)
	}
}

func TestAllowedMentions(t *testing.T) {
	t.Parallel()
	who := caller{userID: memberID}
	none := allowedMentions(rendered{text: "@everyone <@&1> <@2>"}, who)
	if !reflect.DeepEqual(none, &discord.AllowedMentions{}) {
		t.Errorf("without {mention}: %+v", none)
	}
	one := allowedMentions(rendered{mention: true}, who)
	want := &discord.AllowedMentions{Users: []snowflake.ID{memberID}}
	if !reflect.DeepEqual(one, want) {
		t.Errorf("with {mention}: %+v", one)
	}
	// Nothing in the struct parses: no everyone, roles or replied user.
	for _, am := range []*discord.AllowedMentions{none, one} {
		if len(am.Parse) != 0 || len(am.Roles) != 0 || am.RepliedUser {
			t.Errorf("allowed mentions %+v", am)
		}
	}
}

func TestShownName(t *testing.T) {
	t.Parallel()
	nick, global, empty := "nick", "global", ""
	u := discord.User{Username: "user", GlobalName: &global}
	for _, c := range []struct {
		u    discord.User
		m    *discord.Member
		want string
	}{
		{u, &discord.Member{Nick: &nick}, "nick"},
		{u, &discord.Member{Nick: &empty}, "global"},
		{u, nil, "global"},
		{discord.User{Username: "user", GlobalName: &empty}, nil, "user"},
		{discord.User{Username: "user"}, &discord.Member{}, "user"},
	} {
		if got := shownName(c.u, c.m); got != c.want {
			t.Errorf("shownName = %q, want %q", got, c.want)
		}
	}
}
