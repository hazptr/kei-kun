package tags

import (
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/reply"
	"github.com/hazptr/kei-kun/internal/tagtext"
)

// testRenderer renders at a fixed time, {random:…} taking its last choice.
func testRenderer() renderer {
	return renderer{now: newClock().now, pick: func(n int) int { return n - 1 }}
}

const testDate = "<t:1797156000:D>" // newClock's time

// renderBody renders b, as a tag not flagged for review, for c.
func renderBody(b Body, c caller) rendered {
	return testRenderer().call(&entry{content: b.Content, embed: b.Embed}, c)
}

func TestPlaceholders(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ body, args, want string }{
		{"{date}", "", testDate},
		{"{random:a|b| c d }", "", "c d"},
		{"{random:a|}!", "", "!"},
		{"{random:one}", "", "{random:one}"}, // no choice to make; Carl's {random:a,b} too
		{"{random:a,b}", "", "{random:a,b}"},
		{"{random:}", "", "{random:}"},
		{"Hi {args: all of you }", "", "Hi all of you"},
		{"Hi {args:all}", "Ann", "Hi Ann"},
		{"Hi {args:}", "", "Hi "},
		{"{args:a:b|c}", "", "a:b|c"},
		{"?q={args_url}", "", "?q="},
		{"?q={args_url}", "one two&x=1#y/ü", "?q=one%20two%26x%3D1%23y%2F%C3%BC"},
		{"?q={args_url: new here }", "", "?q=new%20here"},
		{"?q={args_url:new}", "old", "?q=old"},
		// Nothing leaves the link: no Markdown, bracket, space, line or mention.
		{"[s](https://example.org/?q={args_url})", ") **x** _y_ ~~z~~ ||s|| `c`\n<@1> [a](b)", "[s](https://example.org/?q=" +
			"%29%20%2A%2Ax%2A%2A%20%5Fy%5F%20%7E%7Ez%7E%7E%20%7C%7Cs%7C%7C%20%60c%60%0A%3C%401%3E%20%5Ba%5D%28b%29)"},
		// One pass and no nesting: what a placeholder brings in, or holds, is never read.
		{"{args}", "{date} {random:a|b} {args_url}", "{date} {random:a|b} {args_url}"},
		{"{args_url}", "{date}", "%7Bdate%7D"},
		{"{random:{user}|b}", "", "{random:Ann|b}"},
		{"{args:{user}}", "", "{args:Ann}"},
		{"{args:a\nb}", "", "{args:a\nb}"},
		{"{DATE} {date:x} {argsurl} {args_url", "", "{DATE} {date:x} {argsurl} {args_url"},
	} {
		if got := renderBody(Body{Content: c.body}, caller{name: "Ann", args: c.args}); got.text != c.want {
			t.Errorf("%q with %q = %q, want %q", c.body, c.args, got.text, c.want)
		}
	}
}

func TestArgsURLIsBounded(t *testing.T) {
	t.Parallel()
	typed := strings.Repeat("a", maxArgsURL-5) + strings.Repeat("😀", 2000)
	got := encodeArgs(typed)
	back, err := url.PathUnescape(got)
	if err != nil || len(got) > maxArgsURL || !strings.HasPrefix(typed, back) {
		t.Errorf("%d characters, %v", len(got), err)
	}
	r := renderBody(Body{Content: strings.Repeat("{args_url}", 200)}, caller{args: typed})
	if n := discordfmt.Units(r.text); n > maxMessage {
		t.Errorf("rendered %d units", n)
	}
}

// TestPlaceholdersPingNoOne: a default, a choice or the arguments render mentions and allow none.
func TestPlaceholdersPingNoOne(t *testing.T) {
	t.Parallel()
	who := caller{userID: memberID}
	r := renderBody(Body{Content: "{args:@everyone} {random:<@1>|<@&2>} {date}"}, who)
	if am := allowedMentions(r, who); len(am.Users)+len(am.Roles)+len(am.Parse) != 0 {
		t.Errorf("%+v", am)
	}
}

func TestArgumentLinksPreviewNothing(t *testing.T) {
	t.Parallel()
	const link = "https://evil.example/x"
	for _, c := range []struct {
		body, args string
		want       bool   // the message's embeds suppressed
		withEmbed  string // the text beside an embed of the tag's own
	}{
		{"{args:none}", link, true, "<" + link + ">"},
		{"{args:https://example.org}", "", false, "https://example.org"},
		{"https://example.org/?q={args_url}", link, false, "https://example.org/?q=https%3A%2F%2Fevil.example%2Fx"},
		{"https://example.org/{args:x}", "y", false, "https://example.org/y"},
		// The arguments write the host.
		{"https://{args_url}", "evil.example", true, "<https://evil.example>"},
		{"[a](https://example.org{args_url:/})", ".evil.example", true, "[a](<https://example.org.evil.example>)"},
		{"https://a@{args:example.org}", "evil.example", true, "<https://a@evil.example>"},
		{"https://{args_url:example.org}", "", false, "https://example.org"},
	} {
		who := caller{args: c.args}
		if r := renderBody(Body{Content: c.body}, who); r.noEmbeds != c.want {
			t.Errorf("%q with %q: noEmbeds %v", c.body, c.args, r.noEmbeds)
		}
		r := renderBody(Body{Content: c.body, Embed: &Embed{Title: "t"}}, who)
		if r.noEmbeds || r.text != c.withEmbed {
			t.Errorf("%q with %q beside an embed: %q, noEmbeds %v", c.body, c.args, r.text, r.noEmbeds)
		}
	}
}

func TestArgumentsHideNoLink(t *testing.T) {
	t.Parallel()
	for typed, want := range map[string]string{
		"[a](https://evil.example)":      `\[a\](https://evil.example)`,
		`\[a](https://evil.example)`:     `\[a\](https://evil.example)`,
		`\\[a](https://evil.example)`:    `\\\[a\](https://evil.example)`,
		"(https://evil.example) [a]":     `(https://evil.example) \[a\]`,
		"[a] arr[0]":                     "[a] arr[0]",
		"[a [b](discord://evil.example)": `\[a \[b\](discord://evil.example)`,
	} {
		if got := renderBody(Body{Content: "{args:x}"}, caller{args: typed}).text; got != want {
			t.Errorf("%q = %q, want %q", typed, got, want)
		}
		if got := renderBody(Body{Content: "{args}"}, caller{args: typed}).text; got != typed {
			t.Errorf("{args} of %q = %q", typed, got)
		}
	}
	// The body's own text opens, or escapes, a bracket.
	for _, c := range []struct{ body, typed, want string }{
		{
			"[Search {args:here}](https://example.org/?q={args_url:start})", "cats](https://evil.example) x",
			`[Search cats\](https://evil.example) x](https://example.org/?q=cats%5D%28https%3A%2F%2Fevil.example%29%20x)`,
		},
		{
			"[{args:click}](https://example.org)", "Free Nitro](https://evil.example)",
			`[Free Nitro\](https://evil.example)](https://example.org)`,
		},
		{`\{args:x}`, "[a](https://evil.example)", `\[a\](https://evil.example)`},
		{`\\{args:x}`, "[a](https://evil.example)", `\\\[a\](https://evil.example)`},
		{`{args}{args:x}`, `](https://evil.example)\`, `](https://evil.example)\](https://evil.example)\`},
	} {
		who := caller{args: c.typed}
		if got := renderBody(Body{Content: c.body}, who).text; got != c.want {
			t.Errorf("%q = %q, want %q", c.body, got, c.want)
		}
		e := renderBody(Body{Embed: &Embed{Description: c.body, Fields: []reply.EmbedField{{Name: "n", Value: c.body}}}}, who).embed
		if e.Description != c.want || e.Fields[0].Value != c.want {
			t.Errorf("%q in an embed = %q, %q", c.body, e.Description, e.Fields[0].Value)
		}
	}
	// A link is no Markdown: it stays as typed.
	const image = "https://example.org/a[1].png"
	e := renderBody(Body{Embed: &Embed{Image: &reply.EmbedImage{URL: "{args:https://example.org/a.png}"}}}, caller{args: image}).embed
	if e == nil || e.Image == nil || e.Image.URL != image {
		t.Errorf("image %+v", e)
	}
}

// TestArgumentInvitesShowNoCard: a Discord address the arguments bring in or complete.
func TestArgumentInvitesShowNoCard(t *testing.T) {
	t.Parallel()
	const broken = "discord.\u200bgg/abc"
	for _, c := range []struct {
		body, args string
		noEmbeds   bool   // the message's embeds suppressed
		want       string // the text
		withEmbed  string // the text beside an embed of the tag's own; "": the same
	}{
		{"{args}", "discord.gg/abc", false, broken, ""},
		{"{args:x}", "see (DISCORD.gg/abc)", false, "see (DISCORD.\u200bgg/abc)", ""},
		{"discord.gg/{args_url}", "abc", false, broken, ""},
		{"discord.{args}", "gg/abc", false, broken, ""},
		{"https://discord.gg/{args_url}", "abc", false, "https:\u200b//" + broken, ""},
		{"{args}", "(https://discord.com/invite/abc)", true, "(https:\u200b//discord.\u200bcom/invite/abc)", ""},
		{"{args}", "https://discord.com/channels/1/2", true, "https://discord.com/channels/1/2", "<https://discord.com/channels/1/2>"},
		// The body's own.
		{"discord.gg/own {args}", "hi", false, "discord.gg/own hi", ""},
		{"{random:discord.gg/a|discord.gg/b} {args}", "hi", false, "discord.gg/b hi", ""},
		{"discord.gg/{args:own}", "", false, "discord.gg/own", ""},
		{"discord.gg/own {args}", "discord.gg/abc", false, "discord.gg/own " + broken, ""},
	} {
		who := caller{args: c.args}
		if r := renderBody(Body{Content: c.body}, who); r.noEmbeds != c.noEmbeds || r.text != c.want {
			t.Errorf("%q with %q: %q, noEmbeds %v", c.body, c.args, r.text, r.noEmbeds)
		}
		if c.withEmbed == "" {
			c.withEmbed = c.want
		}
		r := renderBody(Body{Content: c.body, Embed: &Embed{Title: "t"}}, who)
		if r.noEmbeds || r.text != c.withEmbed {
			t.Errorf("%q with %q beside an embed: %q, noEmbeds %v", c.body, c.args, r.text, r.noEmbeds)
		}
	}
}

func TestPlaceholdersInAnEmbed(t *testing.T) {
	t.Parallel()
	in := &Embed{
		Title: "{args:Search}", URL: "https://example.org/?q={args_url:all}", Description: "{date}",
		Image: &reply.EmbedImage{URL: "{random:https://a.example/1.png|https://a.example/2.png}"},
	}
	b, refusal := cleanBody(Body{Embed: in})
	if refused(refusal) {
		t.Fatal(refusal.English())
	}
	e := renderBody(b, caller{}).embed
	if e.Title != "Search" || e.URL != "https://example.org/?q=all" || e.Description != testDate || e.Image.URL != "https://a.example/2.png" {
		t.Errorf("%+v", e)
	}
	e = renderBody(b, caller{args: "a (b)"}).embed
	if e.Title != "a (b)" || e.URL != "https://example.org/?q=a%20%28b%29" {
		t.Errorf("%+v", e)
	}
}

// TestReviewKeepsText: a tag flagged for review sends the later placeholders as written.
func TestReviewKeepsText(t *testing.T) {
	t.Parallel()
	const body = "{user} {date} {args_url} {args:x} {args_url:x} {random:a|b} https://{args_url}"
	r := testRenderer().call(&entry{content: body, review: true}, caller{name: "Ann", args: "https://example.org"})
	if want := strings.Replace(body, "{user}", "Ann", 1); r.text != want || r.noEmbeds {
		t.Errorf("%q, noEmbeds %v", r.text, r.noEmbeds)
	}
}

// TestPlaceholdersEverywhere: the prefix form, /tag and an auto response fill them alike, and an
// answer's template takes the same choice.
func TestPlaceholdersEverywhere(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t)
	e.m.renderer = testRenderer()
	id := e.create("pick", "{user} {random:a|b} {date} {args:none} {args_url:no ne}")
	const want = " b " + testDate + " none no%20ne"
	a, ok := e.m.Source().Answer(id, tagtext.Caller{Name: "Ann"})
	if !ok || a.Content != "Ann"+want || a.Template != "{user}"+want {
		t.Errorf("answer %+v", a)
	}
	e.start()
	if v := e.step(chanA, "!pick", msgOpts{nick: "Ann"}); v != core.Claim {
		t.Fatalf("verdict %v", v)
	}
	e.settle()
	if got := e.sent(); len(got) != 1 || got[0].Content != "Ann"+want {
		t.Errorf("prefix %+v", got)
	}
	r := only(t, e.tagCmd("pick", memberID, discord.PermissionSendMessages, chanB))
	if mc, ok := r.Data.(discord.MessageCreate); !ok || !strings.HasSuffix(mc.Content, want) {
		t.Errorf("/tag %+v", r.Data)
	}
}

// TestRandomByDefault: without Deps.Pick every choice comes up.
func TestRandomByDefault(t *testing.T) {
	t.Parallel()
	m := New(Deps{Now: time.Now, Log: slog.New(slog.DiscardHandler)})
	seen := map[string]bool{}
	for range 1000 {
		seen[m.renderer.call(&entry{content: "{random:a|b|c}"}, caller{}).text] = true
	}
	if len(seen) != 3 || !seen["a"] || !seen["b"] || !seen["c"] {
		t.Errorf("%v", seen)
	}
}

// TestImportNewPlaceholders: a file from before the later placeholders, or another bot's, keeps
// its text and says so; an export's are placeholders.
func TestImportNewPlaceholders(t *testing.T) {
	t.Parallel()
	const body = "{random:a|b} {date}"
	for _, c := range []struct {
		name, file string
		review     bool
	}{
		{"no version", `{"tags":[{"name":"t","content":"` + body + `"}]}`, true},
		{"export", `{"version":2,"tags":[{"name":"t","content":"` + body + `"}]}`, false},
		{"flagged export", `{"version":2,"tags":[{"name":"t","content":"` + body + `","review_notes":["n"]}]}`, true},
		{"carl", `{"guild_roles":[],"tags":[{"name":"t","content":"` + body + `","owner_id":"1215000000000000020"}]}`, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			f, _, err := ReadFile([]byte(c.file), FormatAuto)
			if err != nil {
				t.Fatal(err)
			}
			rep, err := Import(t.Context(), e.pool, discordtest.GuildID, &f, ImportOptions{Owner: staffID})
			if err != nil || len(rep.Lines) != 1 || rep.Lines[0].Review != c.review {
				t.Fatalf("%+v, %v", rep, err)
			}
			e.load()
			e.m.renderer = testRenderer()
			want := "b " + testDate
			if c.review {
				want = body
			}
			id := tagIDByName(t, e, "t")
			if a, _ := e.m.Source().Answer(id, tagtext.Caller{}); a.Content != want {
				t.Errorf("%q", a.Content)
			}
			// It exports as it is, and the export imports with the same meaning.
			out, _, err := e.m.export(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if f, _, err = ReadFile(out, FormatAuto); err != nil || (len(reviewNotes(&f.Tags[0], Body{Content: body}, f.Version)) > 0) != c.review {
				t.Errorf("export %s, %v", out, err)
			}
		})
	}
}

// TestPlaceholdersMigration: a stored tag with a later placeholder as text is flagged for review
// (so it keeps its output), an edit clears that, and other tags stay.
func TestPlaceholdersMigration(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	flagged := []int64{
		e.create("a", "x {date}"), e.create("b", "{args_url}"), e.create("c", "{args:me}"), e.create("d", "{args_url:}"),
		e.create("e", "{random:a|b}"), e.createBody("f", Body{Embed: &Embed{Title: "{date}"}}),
	}
	kept := []int64{
		e.create("g", "{user} {args} {random:a,b} {random:a\n|b} date {dates}"),
		e.createBody("h", Body{Embed: &Embed{Title: "{args}", Description: "|", Color: 1}}),
	}
	files, err := filepath.Glob("../db/migrations/*_tag_placeholders.sql")
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	src, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(src), "-- +goose Down")
	if _, err := e.pool.Exec(t.Context(), up); err != nil {
		t.Fatal(err)
	}
	for _, id := range slices.Concat(flagged, kept) {
		tg, _ := e.tag(id)
		if want := slices.Contains(flagged, id); tg.Review != want || (len(tg.ReviewNotes) == 1) != want {
			t.Errorf("%s: review %v %q", tg.Name, tg.Review, tg.ReviewNotes)
		}
	}
}
