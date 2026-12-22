package reply

import (
	"reflect"
	"strings"
	"testing"

	"github.com/hazptr/kei-kun/internal/core"
)

func TestCleanEmbed(t *testing.T) {
	t.Parallel()
	got, r := CleanEmbed(&Embed{
		Title: "t \x00 ", URL: " https://example.com ", Fields: []EmbedField{{}, {Name: "n", Value: "v  "}},
		Author: &EmbedAuthor{}, Footer: &EmbedFooter{IconURL: "https://example.com"}, Image: &EmbedImage{URL: " "},
	})
	want := &Embed{Title: "t", URL: "https://example.com", Fields: []EmbedField{{Name: "n", Value: "v"}}}
	if refused(r) || !reflect.DeepEqual(got, want) {
		t.Errorf("CleanEmbed = %+v, %q; want %+v", got, r.English(), want)
	}
	many := make([]EmbedField, MaxEmbedFields+1)
	for i := range many {
		many[i] = EmbedField{Name: "n", Value: "v"}
	}
	for _, c := range []struct {
		name         string
		e            Embed
		placeholders []string
		want         core.Msg
	}{
		{"nothing shown", Embed{Color: 1, URL: "https://example.com"}, nil, core.Msg{}},
		{"color", Embed{Title: "t", Color: 0x1000000}, nil, msgEmbedColor()},
		{"negative color", Embed{Title: "t", Color: -1}, nil, msgEmbedColor()},
		{"fields", Embed{Fields: many}, nil, msgEmbedFieldsFull(MaxEmbedFields)},
		{"field value", Embed{Fields: []EmbedField{{Name: "a", Value: "b"}, {Name: "n"}}}, nil, msgEmbedFieldEmpty(2)},
		{"title", Embed{Title: strings.Repeat("t", MaxEmbedTitle+1)}, nil, msgEmbedLong(PartTitle, MaxEmbedTitle)},
		{"link", Embed{Title: "t", URL: "javascript:alert(1)"}, nil, msgEmbedLink("javascript:alert(1)")},
		{"other placeholder", Embed{Image: &EmbedImage{URL: "{user}.png"}}, []string{"{avatar}"}, msgEmbedLink("{user}.png")},
	} {
		if got, r := CleanEmbed(&c.e, c.placeholders...); got != nil || r.English() != c.want.English() {
			t.Errorf("%s: %+v, %q; want %q", c.name, got, r.English(), c.want.English())
		}
	}
	if got, r := CleanEmbed(&Embed{Image: &EmbedImage{URL: "{avatar}"}}, "{avatar}"); got == nil || refused(r) {
		t.Errorf("placeholder link refused: %q", r.English())
	}
}

func TestEncodeEmbed(t *testing.T) {
	t.Parallel()
	e := &Embed{Title: "t", Fields: []EmbedField{{Name: "n", Value: "v", Inline: true}}}
	raw, err := EncodeEmbed(e)
	if err != nil {
		t.Fatal(err)
	}
	if got := DecodeEmbed(raw); !reflect.DeepEqual(got, e) {
		t.Errorf("read back %+v", got)
	}
	if raw, err := EncodeEmbed(nil); raw != nil || err != nil || DecodeEmbed(nil) != nil {
		t.Errorf("no embed: %q, %v", raw, err)
	}
}
