package autoresp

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
	f := filled{user: "Ann", mention: "<@1>", channel: "<#2>"}
	m := compiled(t, MatchRegex, `(?P<what>\S+) (\S+)(?: (x))?`, false)
	for _, tt := range []struct {
		name, message, response, want string
		mention, noEmbeds             bool
		user                          string // Ann when empty
	}{
		{name: "plain", message: "a b", response: "Hi", want: "Hi"},
		{name: "built-in", message: "a b", response: "{user} {channel}", want: "Ann <#2>"},
		{name: "mention", message: "a b", response: "{mention}!", want: "<@1>!", mention: true},
		{name: "groups", message: "a b", response: "{0}|{1}|{what}|{2}", want: "a b|a|a|b"},
		{name: "group that took no part", message: "a b", response: "[{3}]", want: "[]"},
		{name: "unknown stay", message: "a b", response: "{4} {nope} {User} {} {10}", want: "{4} {nope} {User} {} {10}"},
		{name: "braces", message: "a b", response: "{ {{1}} } {", want: "{ {a} } {"},
		{name: "one pass", message: "{mention} {user}", response: "{1}{2}", want: "{mention}{user}"},
		{name: "capture's link", message: "see https://example.com", response: "{2}", want: "https://example.com", noEmbeds: true},
		{name: "capture's link, unused", message: "see https://example.com", response: "{1}", want: "see"},
		{name: "staff's link", message: "a b", response: "https://example.org {1}", want: "https://example.org a"},
		{name: "link of two captures", message: "https //evil.example", response: "{1}:{2}", want: "https://evil.example", noEmbeds: true},
		{name: "protocol and capture", message: "a evil.example", response: "https://{2}", want: "https://evil.example", noEmbeds: true},
		{name: "staff's link with a member's end", message: "a b", response: "https://example.org/{1}", want: "https://example.org/a", noEmbeds: true},
		{name: "staff's link twice", message: "see https://example.org", response: "{2} https://example.org", want: "https://example.org https://example.org"},
		{name: "staff's link with the channel", message: "a b", response: "https://example.org/{channel}", want: "https://example.org/<#2>"},
		{name: "name", message: "a b", response: "Hi {user}", want: "Hi https://evil.example", user: "https://evil.example", noEmbeds: true},
		{name: "name, unused", message: "a b", response: "https://example.org", want: "https://example.org", user: "https://evil.example"},
		{name: "blank", message: "a b", response: "{3} \n", want: ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := newSubject(tt.message)
			f := f
			if tt.user != "" {
				f.user = tt.user
			}
			got := render(tt.response, f, m.captures(&s))
			if got.text != tt.want || got.mention != tt.mention || got.noEmbeds != tt.noEmbeds {
				t.Errorf("render = %+v, want %q, mention %v, no embeds %v", got, tt.want, tt.mention, tt.noEmbeds)
			}
		})
	}
}

func TestRenderCut(t *testing.T) {
	t.Parallel()
	m := compiled(t, MatchRegex, `(?s).+`, false)
	s := newSubject(strings.Repeat("😀", 1500))
	out := render("{0}{0}", filled{}, m.captures(&s))
	if n := discordfmt.Units(out.text); n > MaxResponse || n < MaxResponse-3 || !strings.HasSuffix(out.text, "…") {
		t.Errorf("%d units", n)
	}
}

// TestMessageMentions: a capture can bring in any mention; only {mention} pings, and only the
// author.
func TestMessageMentions(t *testing.T) {
	t.Parallel()
	const author, trigger = snowflake.ID(7), snowflake.ID(9)
	m := compiled(t, MatchRegex, `say (.+)`, false)
	s := newSubject("say @everyone @here <@&5> <@6>")
	f := filled{mention: "<@7>"}

	quiet := render("{1}", f, m.captures(&s))
	mc := quiet.message(author, trigger)
	if mc.Content != "@everyone @here <@&5> <@6>" || !reflect.DeepEqual(mc.AllowedMentions, &discord.AllowedMentions{}) {
		t.Errorf("content %q, allowed mentions %+v; want none", mc.Content, mc.AllowedMentions)
	}
	if mc.MessageReference == nil || *mc.MessageReference.MessageID != trigger || mc.Flags != 0 {
		t.Errorf("reference %+v, flags %v", mc.MessageReference, mc.Flags)
	}

	ping := render("{mention} {1}", f, m.captures(&s))
	mc = ping.message(author, 0)
	if !reflect.DeepEqual(mc.AllowedMentions, &discord.AllowedMentions{Users: []snowflake.ID{author}}) || mc.MessageReference != nil {
		t.Errorf("allowed mentions %+v, reference %v; want the author only", mc.AllowedMentions, mc.MessageReference)
	}

	s = newSubject("say HTTPS://example.com")
	link := render("{1}", f, m.captures(&s))
	if mc = link.message(author, 0); mc.Flags != discord.MessageFlagSuppressEmbeds {
		t.Errorf("a captured link: flags %v", mc.Flags)
	}
}
