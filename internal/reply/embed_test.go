package reply

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/discordfmt"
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
	if Render(nil, Fill{Text: strings.ToUpper, Plain: strings.ToUpper, Link: strings.ToUpper}) != nil {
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
	got := Render(e, Fill{Text: fillEmpty, Plain: fillEmpty, Link: fillEmpty})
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
	if Render(&Embed{Title: "{empty}", Fields: []EmbedField{{Name: "x", Value: "{empty}"}}}, Fill{Text: fillEmpty, Plain: fillEmpty, Link: fillEmpty}) != nil {
		t.Error("empty embed rendered")
	}
}

func TestWrapLinks(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"see https://a.example/x and HTTP://b.example":           "see <https://a.example/x> and <HTTP://b.example>",
		"<https://a.example> kept":                               "<https://a.example> kept",
		"no links":                                               "no links",
		"[x](https://a.example/y) z":                             "[x](<https://a.example/y>) z",
		"https://a.example/y_(z)":                                "<https://a.example/y_(z)>",
		"Use [the site](https://a.example).":                     "Use [the site](<https://a.example>).",
		"[x](https://a.example/y_(z)), then":                     "[x](<https://a.example/y_(z)>), then",
		"**https://a.example** ||http://b.example||":             "**<https://a.example>** ||<http://b.example>||",
		"[https://a.example](https://b.example)":                 "[<https://a.example>](<https://b.example>)",
		"[this](https://a.example/watch?v=abc_)":                 "[this](<https://a.example/watch?v=abc_>)",
		"[x](https://a.example/wiki/A._(b)_.)":                   "[x](<https://a.example/wiki/A._(b)_.>)",
		"https://a.example/watch?v=abc_":                         "<https://a.example/watch?v=abc_>",
		"https://a.example/wiki/Jeopardy!, or":                   "<https://a.example/wiki/Jeopardy!>, or",
		"Is it https://a.example/?q=1.2?":                        "Is it <https://a.example/?q=1.2?>",
		"_https://a.example/x_ ~~https://b.example~~":            "_<https://a.example/x>_ ~~<https://b.example>~~",
		"**_https://a.example/x__**.":                            "**_<https://a.example/x_>_**.",
		"**https://a.example/x_**":                               "**<https://a.example/x_>**",
		"**Use https://a.example/x_** or *b*":                    "**Use <https://a.example/x_>** or *b*",
		"(see https://a.example/x).":                             "(see <https://a.example/x>).",
		`"https://a.example/x" 'https://b.example'`:              `"<https://a.example/x>" '<https://b.example>'`,
		"Add `https://a.example/min.json` or https://b.example":  "Add `https://a.example/min.json` or <https://b.example>",
		"``a ` https://a.example`` https://b.example":            "``a ` https://a.example`` <https://b.example>",
		"```\nhttps://a.example\n`x` <y\n```\nhttps://b.example": "```\nhttps://a.example\n`x` <y\n```\n<https://b.example>",
		"one ` and https://a.example":                            "one ` and <https://a.example>",
		"https://a.example> and <https://b.example x":            "<https://a.example> and <https://b.example> x",
	} {
		if got := WrapLinks(in); got != want {
			t.Errorf("WrapLinks(%q) = %q", in, got)
		}
	}
}

// total is what Discord counts against MaxEmbedTotal.
func total(e *discord.Embed) int {
	n := discordfmt.Units(e.Title) + discordfmt.Units(e.Description)
	for _, f := range e.Fields {
		n += discordfmt.Units(f.Name) + discordfmt.Units(f.Value)
	}
	if e.Author != nil {
		n += discordfmt.Units(e.Author.Name)
	}
	if e.Footer != nil {
		n += discordfmt.Units(e.Footer.Text)
	}
	return n
}

func TestRenderKeepsTheTotal(t *testing.T) {
	t.Parallel()
	e := &Embed{Title: "{args}", Description: "{args}", Footer: &EmbedFooter{Text: "{args}"}, Author: &EmbedAuthor{Name: "{args}"}}
	for range 10 {
		e.Fields = append(e.Fields, EmbedField{Name: "{args}", Value: "{args}"})
	}
	for _, n := range []int{2000, 3000} {
		args := strings.Repeat("x", n)
		fill := func(s string) string { return strings.ReplaceAll(s, "{args}", args) }
		out := Render(e, Fill{Text: fill, Plain: fill, Link: fill})
		if out == nil || total(out) > MaxEmbedTotal {
			t.Fatalf("args %d: total %d", n, total(out))
		}
		if out.Title == "" || out.Author == nil || out.Footer == nil || len(out.Fields) == 0 || len(out.Fields) == 10 {
			t.Errorf("args %d: parts %q author %v footer %v fields %d", n, out.Title, out.Author, out.Footer, len(out.Fields))
		}
		for _, f := range out.Fields {
			if f.Name == "" || f.Value == "" {
				t.Errorf("args %d: empty field %+v", n, f)
			}
		}
	}
}

func TestSentLink(t *testing.T) {
	t.Parallel()
	for s, want := range map[string]bool{
		"https://example.com/a":    true,
		"HTTP://example.com":       true,
		"https://":                 false,
		"https:///path":            false,
		"https://exa mple.com":     false,
		`https://example.com\a`:    false,
		"https://example.com/%5Ca": false,
		"https://[::1":             false,
		"ftp://example.com":        false,
		"https://:80/x":            false,
		"https://" + strings.Repeat("a", MaxEmbedURL): false,
	} {
		if got := sentLink(s); got != want {
			t.Errorf("sentLink(%q) = %v", s, got)
		}
	}
}

func TestShown(t *testing.T) {
	t.Parallel()
	e := &discord.Embed{Title: "T", Fields: []discord.EmbedField{{Name: "n", Value: "v"}, {Name: "", Value: "w"}}}
	for _, tt := range []struct {
		text string
		e    *discord.Embed
		want string
	}{{"", nil, ""}, {"hi", nil, "hi"}, {"hi", e, "hi\nT\nn\nv\nw"}, {"", &discord.Embed{Description: "d"}, "d"}} {
		if got := Shown(tt.text, tt.e); got != tt.want {
			t.Errorf("Shown(%q, %+v) = %q, want %q", tt.text, tt.e, got, tt.want)
		}
	}
}

func TestRenderFillsByPart(t *testing.T) {
	t.Parallel()
	as := func(name string) func(string) string { return func(string) string { return name } }
	img := &EmbedImage{URL: "x"}
	got := Render(&Embed{
		Title: "x", Description: "x", URL: "x", Image: img, Thumbnail: img, Fields: []EmbedField{{Name: "x", Value: "x"}},
		Author: &EmbedAuthor{Name: "x", URL: "x", IconURL: "x"}, Footer: &EmbedFooter{Text: "x", IconURL: "x"},
	}, Fill{Text: as("text"), Plain: as("plain"), Link: as("https://example.org")})
	for i, s := range []string{got.Title, got.Description, got.Fields[0].Name, got.Fields[0].Value} {
		if s != "text" {
			t.Errorf("text %d: %q", i, s)
		}
	}
	if got.Author.Name != "plain" || got.Footer.Text != "plain" {
		t.Errorf("author %q, footer %q", got.Author.Name, got.Footer.Text)
	}
	for i, s := range []string{got.URL, got.Image.URL, got.Thumbnail.URL, got.Author.URL, got.Author.IconURL, got.Footer.IconURL} {
		if s != "https://example.org" {
			t.Errorf("link %d: %q", i, s)
		}
	}
}
