package reply

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestEmbedEmptyAndOver(t *testing.T) {
	t.Parallel()
	if !(&Embed{Color: 1, URL: "https://x.example"}).Empty() || (&Embed{Footer: &EmbedFooter{Text: "f"}}).Empty() {
		t.Error("Empty")
	}
	for _, c := range []struct {
		e     Embed
		part  string
		limit int
	}{
		{Embed{Title: strings.Repeat("x", MaxEmbedTitle)}, "", 0},
		{Embed{Title: strings.Repeat("x", MaxEmbedTitle+1)}, PartTitle, MaxEmbedTitle},
		{Embed{Description: strings.Repeat("😀", MaxEmbedDescription/2+1)}, PartDescription, MaxEmbedDescription},
		{Embed{Fields: []EmbedField{{Name: strings.Repeat("x", MaxEmbedFieldName+1), Value: "v"}}}, PartFieldName, MaxEmbedFieldName},
		{Embed{Fields: []EmbedField{{Name: "n", Value: strings.Repeat("x", MaxEmbedFieldValue+1)}}}, PartFieldValue, MaxEmbedFieldValue},
		{Embed{Footer: &EmbedFooter{Text: strings.Repeat("x", MaxEmbedFooter+1)}}, PartFooter, MaxEmbedFooter},
		{Embed{Author: &EmbedAuthor{Name: strings.Repeat("x", MaxEmbedAuthor+1)}}, PartAuthor, MaxEmbedAuthor},
		{Embed{Description: strings.Repeat("x", 4000), Footer: &EmbedFooter{Text: strings.Repeat("x", 2001)}}, PartTotal, MaxEmbedTotal},
	} {
		part, limit, over := c.e.Over()
		if part != c.part || limit != c.limit || over != (c.part != "") {
			t.Errorf("Over() = %q %d %v, want %q %d", part, limit, over, c.part, c.limit)
		}
	}
}

func TestLinkOK(t *testing.T) {
	t.Parallel()
	for link, want := range map[string]bool{
		"https://example.com/a": true, "HTTP://example.com": true, "{avatar}": true, "{args}x": false,
		"ftp://x": false, "https://a b": false, "/relative": false, "https://" + strings.Repeat("x", MaxEmbedURL): false,
	} {
		if got := LinkOK(link, "{avatar}"); got != want {
			t.Errorf("LinkOK(%q) = %v", link, got)
		}
	}
}

func TestRender(t *testing.T) {
	t.Parallel()
	if Render(nil, strings.ToUpper) != nil {
		t.Error("nil embed rendered")
	}
	fill := strings.NewReplacer("{user}", "Kei", "{avatar}", "https://cdn.example/a.png", "{args}", "two words").Replace
	e := &Embed{
		Title: "Hi {user}", URL: "https://example.com/{args}", Color: 0x123456,
		Description: strings.Repeat("d", MaxEmbedDescription),
		Fields: []EmbedField{
			{Name: "Who", Value: "{user}", Inline: true}, {Name: "{args}", Value: "{nothing}"}, {Name: "Empty", Value: "{empty}"},
		},
		Author:    &EmbedAuthor{Name: "{user}", IconURL: "{avatar}", URL: "not a link"},
		Footer:    &EmbedFooter{Text: strings.Repeat("f", MaxEmbedFooter), IconURL: "{avatar}"},
		Image:     &EmbedImage{URL: "{args}"},
		Thumbnail: &EmbedImage{URL: "https://example.com/t.png"},
	}
	fillEmpty := func(s string) string { return strings.ReplaceAll(fill(s), "{empty}", "") }
	got := Render(e, fillEmpty)
	switch {
	case got.Title != "Hi Kei" || got.Color != 0x123456:
		t.Errorf("title %q color %x", got.Title, got.Color)
	case got.URL != "": // "two words" makes no link
		t.Errorf("url %q", got.URL)
	case len(got.Fields) != 2 || got.Fields[0].Value != "Kei" || !*got.Fields[0].Inline || *got.Fields[1].Inline:
		t.Errorf("fields %+v", got.Fields)
	case got.Author == nil || got.Author.IconURL != "https://cdn.example/a.png" || got.Author.URL != "":
		t.Errorf("author %+v", got.Author)
	case got.Footer == nil || got.Footer.IconURL == "" || got.Image != nil || got.Thumbnail == nil:
		t.Errorf("footer %+v image %+v thumbnail %+v", got.Footer, got.Image, got.Thumbnail)
	}
	n := utf8.RuneCountInString // all in the BMP: a rune is a unit
	total := n(got.Title) + n(got.Description) + n(got.Footer.Text) + n(got.Author.Name)
	for _, f := range got.Fields {
		total += n(f.Name) + n(f.Value)
	}
	if total > MaxEmbedTotal || !strings.HasSuffix(got.Description, "…") {
		t.Errorf("total %d, description cut %v", total, strings.HasSuffix(got.Description, "…"))
	}
	// Every part filled with nothing: no embed.
	if Render(&Embed{Title: "{empty}", Fields: []EmbedField{{Name: "x", Value: "{empty}"}}}, fillEmpty) != nil {
		t.Error("empty embed rendered")
	}
}

func TestWrapLinks(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"see https://a.example/x and HTTP://b.example": "see <https://a.example/x> and <HTTP://b.example>",
		"<https://a.example> kept":                     "<https://a.example> kept",
		"no links":                                     "no links",
	} {
		if got := WrapLinks(in); got != want {
			t.Errorf("WrapLinks(%q) = %q", in, got)
		}
	}
}
