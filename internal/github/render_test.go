package github

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/github/ghhttp"
)

// Discord's limits on a message's embeds, in UTF-16 code units.
const (
	limitEmbeds      = 10
	limitTitle       = 256
	limitDescription = 4096
	limitAuthor      = 256
	limitEmbedsTotal = 6000
)

var created = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC) //nolint:gochecknoglobals // a fixture

func issue(number int, title string) Item {
	return Item{
		Number: number, Title: title, State: "open", Author: "octo",
		URL: "https://github.com/example-org/app/issues/" + strconv.Itoa(number), Labels: []string{"bug", "help wanted"},
		Comments: 3, Created: created,
	}
}

func pull(number int, title string) Item {
	it := issue(number, title)
	it.IsPR = true
	it.URL = "https://github.com/example-org/app/pull/" + strconv.Itoa(number)
	return it
}

func with(it Item, f func(*Item)) Item { f(&it); return it }

func TestItemReplyStates(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		item  Item
		state string
		color int
	}{
		{"issue open", issue(1, "T"), "Open", discordfmt.ColorGreen},
		{"issue reopened", with(issue(1, "T"), func(it *Item) { it.StateReason = "reopened" }), "Open", discordfmt.ColorGreen},
		{"issue closed completed", with(issue(1, "T"), func(it *Item) { it.State, it.StateReason = "closed", "completed" }), "Closed", discordfmt.ColorPurple},
		{"issue closed without reason", with(issue(1, "T"), func(it *Item) { it.State = "closed" }), "Closed", discordfmt.ColorPurple},
		{"issue closed not planned", with(issue(1, "T"), func(it *Item) { it.State, it.StateReason = "closed", "not_planned" }), "Closed as not planned", discordfmt.ColorGrey},
		{"issue closed duplicate", with(issue(1, "T"), func(it *Item) { it.State, it.StateReason = "closed", "duplicate" }), "Closed", discordfmt.ColorGrey},
		{"pull request open", pull(1, "T"), "Open", discordfmt.ColorGreen},
		{"pull request draft", with(pull(1, "T"), func(it *Item) { it.Draft = true }), "Draft", discordfmt.ColorGrey},
		{"pull request merged", with(pull(1, "T"), func(it *Item) { it.State, it.Merged = "closed", true }), "Merged", discordfmt.ColorPurple},
		{"pull request closed", with(pull(1, "T"), func(it *Item) { it.State = "closed" }), "Closed", discordfmt.ColorRed},
		{"draft closed", with(pull(1, "T"), func(it *Item) { it.State, it.Draft = "closed", true }), "Closed", discordfmt.ColorRed},
		{"pull request not planned reads closed", with(pull(1, "T"), func(it *Item) { it.State, it.StateReason = "closed", "not_planned" }), "Closed", discordfmt.ColorRed},
		{"unknown state reads closed", with(issue(1, "T"), func(it *Item) { it.State = "weird" }), "Closed", discordfmt.ColorPurple},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := ItemReply(Ref{Repo: "example-org/app", Item: tt.item}, true)
			e := m.Embeds[0]
			if want := tt.state + " · bug, help wanted · by octo · 3 comments"; e.Description != want {
				t.Errorf("description %q, want %q", e.Description, want)
			}
			if e.Color != tt.color {
				t.Errorf("colour %#x, want %#x", e.Color, tt.color)
			}
		})
	}
}

func TestItemEmbed(t *testing.T) {
	t.Parallel()
	m := ItemReply(Ref{Repo: "example-org/app", Item: issue(123, "Example Scans doesn't load")}, true)
	if len(m.Embeds) != 1 {
		t.Fatalf("%d embeds", len(m.Embeds))
	}
	e := m.Embeds[0]
	if e.Title != "#123 Example Scans doesn't load" {
		t.Errorf("title %q", e.Title)
	}
	if e.URL != "https://github.com/example-org/app/issues/123" {
		t.Errorf("URL %q", e.URL)
	}
	if e.Author == nil || e.Author.Name != "example-org/app" {
		t.Errorf("author %+v", e.Author)
	}
	if e.Timestamp == nil || !e.Timestamp.Equal(created) {
		t.Errorf("timestamp %v, want %v", e.Timestamp, created)
	}
	if m.MessageReference != nil {
		t.Error("a search answer isn't a reply")
	}

	bare := with(issue(7, "T"), func(it *Item) {
		it.Labels, it.Author, it.Comments, it.URL, it.Created = nil, "", 1, "", time.Time{}
	})
	e = ItemReply(Ref{Repo: "example-org/app", Item: bare}, true).Embeds[0]
	if e.Description != "Open · 1 comment" {
		t.Errorf("no labels, no author: %q", e.Description)
	}
	if e.URL != "" || e.Timestamp != nil {
		t.Errorf("no URL, no date: URL %q, timestamp %v", e.URL, e.Timestamp)
	}

	many := with(issue(8, "T"), func(it *Item) {
		it.Labels, it.Comments = []string{"a", "b", "c", "d", "e", "f", "g"}, 12345
	})
	if got := ItemReply(Ref{Repo: "r/r", Item: many}, true).Embeds[0].Description; got != "Open · a, b, c, d, e · by octo · 12,345 comments" {
		t.Errorf("seven labels: %q", got)
	}
}

// mention matches a user, role or channel mention, custom emoji or timestamp Discord would render.
var mention = regexp.MustCompile(`<(@[!&]?|#|a?:\w+:|t:)\d+(:\w)?>`)

func TestEscaping(t *testing.T) {
	t.Parallel()
	hostile := "**bold** <@123> <@!123> <@&456> <#789> <:e:1> <t:1:R> @everyone @here [x](https://evil.example) `c` ||s|| ~~s~~ _i_ > q"
	it := with(issue(1, hostile), func(it *Item) {
		it.Labels = []string{hostile, "@everyone", "<@&456>"}
		it.Author = "<@123>@here"
	})
	r := ItemReply(Ref{Repo: "example-org/app", Item: it}, true)
	l := SearchReply("example-org/app", []Item{it}, 1)
	h := HintReply(1, 2, 0, []HintIssue{{Issue: extissues.Issue{Repo: "example-org/app", Number: 1, Title: hostile, URL: it.URL}, Extensions: []string{hostile, "x " + hostile}}}, true)
	for _, s := range []string{r.Embeds[0].Title, r.Embeds[0].Description, l.Embeds[0].Description, h.Embeds[0].Title, h.Embeds[0].Description} {
		if m := mention.FindString(s); m != "" {
			t.Errorf("%q renders the mention %q", s, m)
		}
		for _, ping := range []string{"@everyone", "@here"} {
			if strings.Contains(s, ping) {
				t.Errorf("%q holds %s", s, ping)
			}
		}
		for _, md := range []string{"**bold**", "[x](https://evil", "||s||", "~~s~~", " _i_", "`c`"} {
			if strings.Contains(s, md) {
				t.Errorf("%q holds the markdown %q unescaped", s, md)
			}
		}
	}
	if want := `#1 \*\*bold\*\* <@123\>`; !strings.HasPrefix(r.Embeds[0].Title, want) {
		t.Errorf("title %q, want it to start %q", r.Embeds[0].Title, want)
	}
}

// TestCardImage pins the compact embed's card image: GitHub's opengraph card for the issue or
// pull request, keyed by the item's last update so a changed item gets a new card, and none with
// the setting off.
func TestCardImage(t *testing.T) {
	t.Parallel()
	updated := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	key := strconv.FormatInt(updated.Unix(), 10)
	at := func(it Item) Item { it.Updated = updated; return it }
	for _, tt := range []struct {
		name string
		ref  Ref
		want string
	}{
		{"issue", Ref{Repo: "example-org/app", Item: at(issue(123, "T"))}, "https://opengraph.githubassets.com/" + key + "/example-org/app/issues/123"},
		{"pull", Ref{Repo: "Example-Org/Extensions", Item: at(pull(45, "T"))}, "https://opengraph.githubassets.com/" + key + "/Example-Org/Extensions/pull/45"},
		{"unlinked", Ref{Repo: "example-org/app\n#x", Item: at(issue(1, "T"))}, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			for name, m := range map[string]discord.MessageCreate{
				"item": ItemReply(tt.ref, true), "reference": ReferenceReply(1, []Ref{tt.ref}, true),
			} {
				img := m.Embeds[0].Image
				switch {
				case tt.want == "" && img != nil:
					t.Errorf("%s: image %+v, want none", name, img)
				case tt.want != "" && (img == nil || img.URL != tt.want):
					t.Errorf("%s: image %+v, want %s", name, img, tt.want)
				}
			}
		})
	}

	it := at(issue(123, "T"))
	before := ItemReply(Ref{Repo: "example-org/app", Item: it}, true).Embeds[0].Image.URL
	it.Updated = updated.Add(time.Second)
	if after := ItemReply(Ref{Repo: "example-org/app", Item: it}, true).Embeds[0].Image.URL; after == before {
		t.Errorf("image %s unchanged after an update", after)
	}

	refs := []Ref{{Repo: "example-org/app", Item: it}, {Repo: "example-org/app", Item: pull(2, "T")}}
	if e := ItemReply(refs[0], false).Embeds[0]; e.Image != nil {
		t.Errorf("item with the image off: %+v", e.Image)
	}
	for i, e := range ReferenceReply(1, refs, false).Embeds {
		if e.Image != nil {
			t.Errorf("reference %d with the image off: %+v", i, e.Image)
		}
	}
	body, err := json.Marshal(ReferenceReply(1, refs, false))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), `"image"`) {
		t.Errorf("image sent with the setting off: %s", body)
	}
}

func TestNoPing(t *testing.T) {
	t.Parallel()
	const replyTo = snowflake.ID(1234567890123456789)
	refs := []Ref{{Repo: "example-org/app", Item: issue(1, "@everyone <@1>")}}
	msgs := map[string]discord.MessageCreate{
		"reference": ReferenceReply(replyTo, refs, true),
		"item":      ItemReply(refs[0], true),
		"search":    SearchReply("example-org/app", []Item{refs[0].Item}, 1),
		"hint":      HintReply(replyTo, 2, 0, []HintIssue{{Issue: extissues.Issue{Repo: "example-org/app", Number: 1, Title: "@here"}, Extensions: []string{"@here"}}}, true),
	}
	for name, m := range msgs {
		am := m.AllowedMentions
		if am == nil || len(am.Parse) != 0 || len(am.Users) != 0 || len(am.Roles) != 0 || am.RepliedUser {
			t.Errorf("%s: allowed mentions %+v, want none", name, am)
		}
		if m.Content != "" {
			t.Errorf("%s: content %q, want embeds only", name, m.Content)
		}
	}
	for _, name := range []string{"reference", "hint"} {
		ref := msgs[name].MessageReference
		if ref == nil || ref.MessageID == nil || *ref.MessageID != replyTo || ref.Type != discord.MessageReferenceTypeDefault {
			t.Errorf("%s: message reference %+v, want a reply to %d", name, ref, replyTo)
		}
	}
}

func TestReferenceReplyCap(t *testing.T) {
	t.Parallel()
	refs := []Ref{
		{Repo: "example-org/app", Item: issue(1, "One")},
		{Repo: "example-org/extensions", Item: pull(2, "Two")},
		{Repo: "example-org/app", Item: issue(3, "Three")},
		{Repo: "example-org/app", Item: issue(4, "Four")},
	}
	m := ReferenceReply(1, refs, true)
	if len(m.Embeds) != 3 {
		t.Fatalf("%d embeds, want 3", len(m.Embeds))
	}
	if m.Embeds[1].Title != "#2 Two" || m.Embeds[1].Author.Name != "example-org/extensions" {
		t.Errorf("second embed %q by %q", m.Embeds[1].Title, m.Embeds[1].Author.Name)
	}
}

func TestSearchReply(t *testing.T) {
	t.Parallel()
	items := []Item{
		issue(12, "Example Scans: chapters missing"),
		with(pull(13, "Fix Example Scans"), func(it *Item) { it.State, it.Merged = "closed", true }),
		with(issue(14, "No link"), func(it *Item) { it.URL = "javascript:alert(1)" }),
	}
	e := SearchReply("example-org/app", items, 42).Embeds[0]
	want := "[#12](https://github.com/example-org/app/issues/12) · Open · Example Scans: chapters missing\n" +
		"[#13](https://github.com/example-org/app/pull/13) · Merged · Fix Example Scans\n" +
		"#14 · Open · No link"
	if e.Description != want {
		t.Errorf("description\n%s\nwant\n%s", e.Description, want)
	}
	if e.Title != "42 matches" || e.Author.Name != "example-org/app" {
		t.Errorf("title %q, author %q", e.Title, e.Author.Name)
	}
	for _, tt := range []struct {
		items []Item
		total int
		title string
	}{
		{nil, 0, "No matches"},
		{items[:1], 1, "1 match"},
		{items, 1, "3 matches"}, // a total below the items shown counts the items
		{items, 12345, "12,345 matches"},
	} {
		if got := SearchReply("r/r", tt.items, tt.total).Embeds[0].Title; got != tt.title {
			t.Errorf("%d items, total %d: title %q, want %q", len(tt.items), tt.total, got, tt.title)
		}
	}
	eleven := make([]Item, 11)
	for i := range eleven {
		eleven[i] = issue(i+1, "T")
	}
	if got := strings.Count(SearchReply("r/r", eleven, 11).Embeds[0].Description, "\n") + 1; got != 10 {
		t.Errorf("11 items: %d lines, want 10", got)
	}
}

func TestHintReply(t *testing.T) {
	t.Parallel()
	issues := []HintIssue{
		{Issue: extissues.Issue{Repo: "example-org/extensions", Number: 5, Title: "Example Scans: 403", URL: "https://github.com/example-org/extensions/issues/5"}, Extensions: []string{"Example Scans"}},
		{Issue: extissues.Issue{Repo: "example_org/ext", Number: 6, Title: strings.Repeat("x", 150), URL: "https://github.com/example_org/ext/issues/6"}, Extensions: []string{"Example Scans"}},
		{Issue: extissues.Issue{Repo: "example-org/extensions", Number: 7, Title: "No link", URL: "http://github.com/example-org/extensions/issues/7"}, Extensions: []string{"Example Scans"}},
		{Issue: extissues.Issue{Repo: "example-org/extensions", Number: 8, Title: "Fourth"}, Extensions: []string{"Example Scans"}},
	}
	m := HintReply(99, 1215000000000000001, 1215000000000000002, issues, false)
	if len(m.Embeds) != 1 {
		t.Fatalf("%d embeds, want one", len(m.Embeds))
	}
	if b := hintButton(t, &m); b.Label != "Dismiss" || b.Style != discord.ButtonStyleSecondary ||
		b.CustomID != "/github/dismiss/1215000000000000001/1215000000000000002" {
		t.Errorf("button %+v", b)
	}
	if b := hintButton(t, new(HintReply(99, 1215000000000000001, 0, issues, false))); b.CustomID != "/github/dismiss/1215000000000000001/0" {
		t.Errorf("outside a thread: custom ID %q", b.CustomID)
	}
	e := m.Embeds[0]
	if e.Title != "Open issues with Example Scans" {
		t.Errorf("title %q", e.Title)
	}
	want := "[example-org/extensions#5](https://github.com/example-org/extensions/issues/5) Example Scans: 403\n" +
		`[example\_org/ext#6](https://github.com/example_org/ext/issues/6) ` + strings.Repeat("x", 99) + "…\n" +
		"example-org/extensions#7 No link"
	if e.Description != want {
		t.Errorf("description\n%s\nwant\n%s", e.Description, want)
	}
}

// The hint's title names the extensions whose issues it shows. With two, each line starts with
// its own; two of one name show it once, in the title alone.
func TestHintNames(t *testing.T) {
	t.Parallel()
	about := func(n int, names ...string) HintIssue {
		return HintIssue{Issue: extissues.Issue{Repo: "r/r", Number: n, Title: "T"}, Extensions: names}
	}
	long := strings.Repeat("y", 70)
	for _, tt := range []struct {
		name        string
		issues      []HintIssue
		title, body string
	}{
		{"one", []HintIssue{about(1, "Example Scans"), about(2, "Example Scans")}, "Open issues with Example Scans", "r/r#1 T\nr/r#2 T"},
		{
			"two",
			[]HintIssue{about(1, "Example Scans"), about(2, "Other Reader"), about(3, "Other Reader", "Example Scans")},
			"Open issues with Example Scans and Other Reader",
			"Example Scans: r/r#1 T\nOther Reader: r/r#2 T\nOther Reader and Example Scans: r/r#3 T",
		},
		{"one name shared", []HintIssue{about(1, "Example Scans", "example scans"), about(2, "example scans")}, "Open issues with Example Scans", "r/r#1 T\nr/r#2 T"},
		{
			"markdown, a line start and a long name",
			[]HintIssue{about(1, "# *Star*"), about(2, long)},
			`Open issues with # \*Star\* and ` + long[:59] + "…", `\# \*Star\*: r/r#1 T` + "\n" + long[:59] + "…: r/r#2 T",
		},
	} {
		if e := HintReply(1, 2, 0, tt.issues, false).Embeds[0]; e.Title != tt.title || e.Description != tt.body {
			t.Errorf("%s: title %q, body %q; want %q, %q", tt.name, e.Title, e.Description, tt.title, tt.body)
		}
	}
}

// TestHintFixed: the fixed issues follow the open ones under their own heading, or give the title
// alone; the version to be on closes the hint, once per extension.
func TestHintFixed(t *testing.T) {
	t.Parallel()
	open := func(n int, names ...string) HintIssue {
		return HintIssue{Issue: extissues.Issue{Repo: "r/r", Number: n, Title: "T"}, Extensions: names}
	}
	fixed := func(n int, version string, names ...string) HintIssue {
		h := open(n, names...)
		for range names {
			h.Versions = append(h.Versions, version)
		}
		return h
	}
	for _, tt := range []struct {
		name        string
		issues      []HintIssue
		title, body string
	}{
		{
			"fixed alone",
			[]HintIssue{fixed(1, "1.6.33", "Example Scans"), fixed(2, "1.6.33", "Example Scans")},
			"Recently fixed: Example Scans", "r/r#1 T\nr/r#2 T\nMake sure you're on **Example Scans 1.6.33** or newer.",
		},
		{
			"open and fixed",
			[]HintIssue{open(1, "Example Scans"), fixed(2, "1.6.33", "Example Scans")},
			"Open issues with Example Scans", "r/r#1 T\n\n**Recently fixed**\nr/r#2 T\nMake sure you're on **Example Scans 1.6.33** or newer.",
		},
		{
			"open with one, fixed with another",
			[]HintIssue{open(1, "Example Scans"), fixed(2, "1.6.9", "Other Reader")},
			"Open issues with Example Scans",
			"Example Scans: r/r#1 T\n\n**Recently fixed**\nOther Reader: r/r#2 T\nMake sure you're on **Other Reader 1.6.9** or newer.",
		},
		{
			"fixed with two",
			[]HintIssue{fixed(1, "1.6.9", "Other Reader"), fixed(2, "1.6.9", "Example Scans", "Other Reader")},
			"Recently fixed: Other Reader and Example Scans",
			"Other Reader: r/r#1 T\nExample Scans and Other Reader: r/r#2 T\nMake sure you're on **Other Reader 1.6.9** or newer.\n" +
				"Make sure you're on **Example Scans 1.6.9** or newer.",
		},
		{
			"fourth cut",
			[]HintIssue{open(1, "A"), open(2, "A"), open(3, "A"), fixed(4, "1.6.9", "A")},
			"Open issues with A", "r/r#1 T\nr/r#2 T\nr/r#3 T",
		},
		{
			"markdown",
			[]HintIssue{fixed(1, "1.*6", "*Star*")},
			`Recently fixed: \*Star\*`, "r/r#1 T\nMake sure you're on **\\*Star\\* 1.\\*6** or newer.",
		},
	} {
		if e := HintReply(1, 2, 0, tt.issues, false).Embeds[0]; e.Title != tt.title || e.Description != tt.body {
			t.Errorf("%s: title %q, body %q; want %q, %q", tt.name, e.Title, e.Description, tt.title, tt.body)
		}
	}
}

func TestLink(t *testing.T) {
	t.Parallel()
	long := ghhttp.Web + strings.Repeat("a", maxURL-len(ghhttp.Web))
	tests := []struct {
		url  string
		want bool
	}{
		{"https://github.com/example-org/app/issues/1", true},
		{"https://github.com/example.org_x/a-b.c/pull/2147483647", true},
		{long, true},
		{long + "a", false},
		{"", false},
		{"https://github.com/", false},
		{"http://github.com/example-org/app/issues/1", false},
		{"https://github.com.evil.example/x", false},
		{"https://gist.github.com/x", false},
		{"https://github.com/x)[y](https://evil.example", false},
		{"https://github.com/x y", false},
		{"https://github.com/x?a", false},
		{"https://github.com/x#frag", false},
		{"https://github.com/x%29", false},
		{"javascript:alert(1)", false},
	}
	for _, tt := range tests {
		if got := link(tt.url) != ""; got != tt.want {
			t.Errorf("link(%q) linked %v, want %v", tt.url, got, tt.want)
		}
	}
}

func TestFit(t *testing.T) {
	t.Parallel()
	tests := []struct {
		s    string
		room int
		want string
	}{
		{"abc", 3, "abc"},
		{"abcd", 3, "ab…"},
		{"a*b", 4, `a\*b`},
		{"a*b", 3, "a…"}, // the escape and its * stay together
		{"a*b", 2, "a…"},
		{"😀😀", 4, "😀😀"},
		{"😀😀", 3, "😀…"},
		{"😀😀", 2, "…"},
		{"@here", 6, "@\u200bhere"},
		{"x", 0, ""},
	}
	for _, tt := range tests {
		got := fit(tt.s, tt.room)
		if got != tt.want {
			t.Errorf("fit(%q, %d) = %q, want %q", tt.s, tt.room, got, tt.want)
		}
		if discordfmt.Units(got) > max(tt.room, 0) {
			t.Errorf("fit(%q, %d) = %q, %d units", tt.s, tt.room, got, discordfmt.Units(got))
		}
	}
}

// sizes is what a message takes of each of Discord's limits: the longest title, description and
// author line and the total across its embeds.
type sizes struct {
	embeds, title, description, author, total int
}

func measure(m *discord.MessageCreate) sizes {
	s := sizes{embeds: len(m.Embeds)}
	for i := range m.Embeds {
		e := &m.Embeds[i]
		s.title = max(s.title, discordfmt.Units(e.Title))
		s.description = max(s.description, discordfmt.Units(e.Description))
		n := discordfmt.Units(e.Title) + discordfmt.Units(e.Description)
		if e.Author != nil {
			s.author = max(s.author, discordfmt.Units(e.Author.Name))
			n += discordfmt.Units(e.Author.Name)
		}
		if e.Footer != nil {
			n += discordfmt.Units(e.Footer.Text)
		}
		for _, f := range e.Fields {
			n += discordfmt.Units(f.Name) + discordfmt.Units(f.Value)
		}
		s.total += n
	}
	return s
}

func checkLimits(tb testing.TB, name string, m *discord.MessageCreate) sizes {
	tb.Helper()
	s := measure(m)
	if s.embeds == 0 || s.embeds > limitEmbeds {
		tb.Errorf("%s: %d embeds", name, s.embeds)
	}
	if s.title > limitTitle || s.description > limitDescription || s.author > limitAuthor || s.total > limitEmbedsTotal {
		tb.Errorf("%s: over a limit: %+v", name, s)
	}
	return s
}

// TestWorstCase renders each reply at its longest: titles of 256 runes, 7 labels (5 shown) at
// GitHub's 50-rune limit, the longest login and the longest repository name the settings allow,
// all of characters that double (Escape's, a backslash, characters outside the BMP, defused
// text), the same at four times those lengths, the largest number and comment count, the longest
// state word and the longest link a reply makes.
func TestWorstCase(t *testing.T) {
	t.Parallel()
	url := ghhttp.Web + strings.Repeat("a", maxURL-len(ghhttp.Web))
	tests := []struct {
		fill string
		over int
	}{
		{"*", 1},
		{`\`, 1},
		{"😀", 1},
		{"@here", 1},
		{"<@&1>", 1},
		{"a://", 1},
		{"e\u0301", 1},
		{"*", 4},
		{"😀", 4},
		{`\`, 4},
	}
	for _, tt := range tests {
		long := func(n int) string { n *= tt.over; return string([]rune(strings.Repeat(tt.fill, n))[:n]) }
		name := fmt.Sprintf("%q×%d", tt.fill, tt.over)
		repo := long(maxRepo)
		labels := make([]string, 7)
		for i := range labels {
			labels[i] = long(maxLabel)
		}
		item := Item{
			Number: math.MaxInt32, Title: long(256), State: "closed", StateReason: "not_planned",
			Author: long(maxLogin), URL: url, Labels: labels, Comments: math.MaxInt32, Created: created,
		}
		refs := []Ref{{repo, item}, {repo, item}, {repo, item}}
		ref := ReferenceReply(1, refs, true)
		items := make([]Item, maxListItems)
		for i := range items {
			items[i] = item
		}
		list := SearchReply(repo, items, math.MaxInt32)
		issues := make([]HintIssue, maxHintIssues)
		for i := range issues {
			issues[i] = HintIssue{
				Issue:      extissues.Issue{Repo: repo, Number: math.MaxInt32, Title: long(256), URL: url},
				Extensions: []string{"a" + long(maxHintName), "b" + long(maxHintName)},
			}
		}
		hint := HintReply(1, maxSnowflake, maxSnowflake, issues, true)
		for i := range issues[1:] { // one open, two fixed: the heading and a version line each besides
			issues[1+i].Versions = []string{long(100), long(100)}
		}
		fixed := HintReply(1, maxSnowflake, maxSnowflake, issues, true)
		if n := strings.Count(fixed.Embeds[0].Description, "Make sure"); n != 2 {
			t.Errorf("%s: %d version lines, want 2", name, n)
		}
		for what, m := range map[string]*discord.MessageCreate{"3 references": &ref, "search list": &list, "hint": &hint, "hint with fixed": &fixed} {
			s := checkLimits(t, name+" "+what, m)
			t.Logf("%s %s: %d embeds, title %d/%d, description %d/%d, author %d/%d, total %d/%d",
				name, what, s.embeds, s.title, limitTitle, s.description, limitDescription, s.author, limitAuthor, s.total, limitEmbedsTotal)
		}
		if n := len(ref.Embeds); n != 3 {
			t.Errorf("%s: %d reference embeds", name, n)
		}
		if n := strings.Count(list.Embeds[0].Description, "\n") + 1; n != maxListItems {
			t.Errorf("%s: %d search lines, want %d", name, n, maxListItems)
		}
		if !strings.HasSuffix(ref.Embeds[0].Title, "…") || utf8.RuneCountInString(ref.Embeds[0].Title) < 100 {
			t.Errorf("%s: title %q not cut near the limit", name, ref.Embeds[0].Title)
		}
	}
}

// TestListBudget: with a catalog whose state word is 40 units, ten lines at their longest still
// fit one description, titles cut shorter; with state words that leave no room, the list ends
// early rather than overflowing.
func TestListBudget(t *testing.T) {
	t.Parallel()
	url := ghhttp.Web + strings.Repeat("a", maxURL-len(ghhttp.Web))
	items := make([]Item, maxListItems)
	for i := range items {
		items[i] = Item{Number: math.MaxInt32, Title: strings.Repeat("*", 256), State: "open", URL: url}
	}
	for _, tt := range []struct {
		state     string
		wantLines int
	}{
		{strings.Repeat("S", 40), maxListItems},
		{strings.Repeat("😀", 20), maxListItems},
		{strings.Repeat("S", 400), 0},
	} {
		r := newRenderer(func(m core.Msg) string {
			if m.ID == "github.state" {
				return tt.state
			}
			return m.English()
		})
		e := r.list("example-org/app", items, 10)
		m := message(e)
		checkLimits(t, fmt.Sprintf("state of %d units", discordfmt.Units(tt.state)), &m)
		lines := 0
		if e.Description != "" {
			lines = strings.Count(e.Description, "\n") + 1
		}
		if lines != tt.wantLines {
			t.Errorf("state of %d units: %d lines, want %d", discordfmt.Units(tt.state), lines, tt.wantLines)
		}
		t.Logf("state of %d units: %d lines, description %d/%d", discordfmt.Units(tt.state), lines, discordfmt.Units(e.Description), limitDescription)
	}
}

// TestTextRule: GitHub text is one line (no heading, list or forged row of its own), loses
// invisible characters (bidirectional overrides, zero-width spaces) but keeps the joiners emoji
// need, and links nowhere: every URL scheme is broken.
func TestTextRule(t *testing.T) {
	t.Parallel()
	title := "Broken\n# Heading\r\n- [#9](https://evil.example) · Open · forged\t\u202Egnp.exe\u200b family 👨\u200d👩\u200d👧 see https://evil.example/x or http://a.example"
	it := with(issue(1, title), func(it *Item) {
		it.Labels = []string{"bug\n# x", "\u202Eright"}
		it.Author = "octo\ncat"
	})
	ref := ItemReply(Ref{Repo: "example-org/app\n#x", Item: it}, true).Embeds[0]
	list := SearchReply("example-org/app", []Item{it, it}, 2).Embeds[0]
	hint := HintReply(1, 2, 0, []HintIssue{{Issue: extissues.Issue{Repo: "example-org/app", Number: 1, Title: title, URL: it.URL}, Extensions: []string{title, "x " + title}}}, false).Embeds[0]
	if n := strings.Count(list.Description, "\n"); n != 1 {
		t.Errorf("two search lines hold %d line breaks: %q", n, list.Description)
	}
	for _, s := range []string{ref.Title, ref.Description, ref.Author.Name, hint.Title, hint.Description} {
		if strings.Contains(s, "\n") {
			t.Errorf("%q holds a line break", s)
		}
	}
	for _, s := range []string{ref.Title, ref.Description, ref.Author.Name, list.Description, hint.Title, hint.Description} {
		for _, c := range []string{"\u202E", "\r", "\t"} {
			if strings.Contains(s, c) {
				t.Errorf("%q holds %q", s, c)
			}
		}
		if strings.Contains(s, "https://evil") || strings.Contains(s, "http://a") {
			t.Errorf("%q holds a URL that links", s)
		}
	}
	if !strings.Contains(ref.Title, "👨\u200d👩\u200d👧") {
		t.Errorf("title %q lost the emoji's joiners", ref.Title)
	}
	if strings.Contains(ref.Title, "\u200bfamily") || strings.Contains(ref.Title, ".exe\u200b") {
		t.Errorf("title %q kept the zero-width space", ref.Title)
	}
	if want := "Open · bug # x, right · by octo cat · 3 comments"; ref.Description != want {
		t.Errorf("description %q, want %q", ref.Description, want)
	}
	if ref.Author.Name != "example-org/app #x" {
		t.Errorf("author %q", ref.Author.Name)
	}
	if want := "https:\u200b//evil.example/x"; !strings.Contains(ref.Title, want) {
		t.Errorf("title %q, want the URL as %q", ref.Title, want)
	}
}

// TestWire pins what goes to Discord: no allowed mention of any kind, and a reply's reference
// carries the message alone. disgo drops fail_if_not_exists when false (omitempty), so Discord's
// default (true) applies and the sender retries without the reference (ADR 0011 §6).
func TestWire(t *testing.T) {
	t.Parallel()
	m := ReferenceReply(1234567890123456789, []Ref{{Repo: "example-org/app", Item: issue(1, "T")}}, true)
	body, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]json.RawMessage
	if err = json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"allowed_mentions":  `{"parse":null,"roles":null,"users":null,"replied_user":false}`,
		"message_reference": `{"message_id":"1234567890123456789"}`,
	} {
		if string(got[key]) != want {
			t.Errorf("%s = %s, want %s", key, got[key], want)
		}
	}
	for _, key := range []string{"content", "components", "flags"} {
		if _, ok := got[key]; ok {
			t.Errorf("%s sent: %s", key, got[key])
		}
	}
	hint, err := json.Marshal(HintReply(1, 2, 0, []HintIssue{{Extensions: []string{"Example"}}}, false))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(hint), `"message_reference":{"message_id":"1"}`) {
		t.Errorf("hint %s", hint)
	}
	search, err := json.Marshal(SearchReply("r/r", nil, 0))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(search), "message_reference") || !strings.Contains(string(search), `"allowed_mentions":{"parse":null,"roles":null,"users":null,"replied_user":false}`) {
		t.Errorf("search %s", search)
	}
}

// maxSnowflake is the largest snowflake, 19 digits.
const maxSnowflake = snowflake.ID(math.MaxInt64)

// hintButton is a hint's one component: an action row of one button.
func hintButton(tb testing.TB, m *discord.MessageCreate) discord.ButtonComponent {
	tb.Helper()
	if len(m.Components) != 1 {
		tb.Fatalf("%d components, want one action row", len(m.Components))
	}
	row, ok := m.Components[0].(discord.ActionRowComponent)
	if !ok || len(row.Components) != 1 {
		tb.Fatalf("component %#v, want an action row of one button", m.Components[0])
	}
	b, ok := row.Components[0].(discord.ButtonComponent)
	if !ok {
		tb.Fatalf("component %#v, want a button", row.Components[0])
	}
	return b
}

// TestDismissIDLength: the Dismiss custom ID at the largest snowflakes is 55 characters (ADR
// 0011 §9), within Discord's 100, and the router reads both back.
func TestDismissIDLength(t *testing.T) {
	t.Parallel()
	const past = snowflake.ID(math.MaxUint64) // 20 digits: more than any snowflake has
	id := dismissID(maxSnowflake, maxSnowflake)
	if len(id) != 55 {
		t.Errorf("custom ID %q: %d characters, want 55", id, len(id))
	}
	author, thread, err := parseDismiss(strings.Split(id, "/")[3], strings.Split(id, "/")[4])
	if err != nil || author != maxSnowflake || thread != maxSnowflake {
		t.Errorf("parsed %d, %d, %v", author, thread, err)
	}
	if n := len(dismissID(past, past)); n > 100 {
		t.Errorf("uint64 snowflakes: %d characters, over Discord's 100", n)
	}
	for _, bad := range [][2]string{{"0", "1"}, {"x", "1"}, {"1", "-1"}, {"1", "18446744073709551616"}} {
		if _, _, err := parseDismiss(bad[0], bad[1]); err == nil {
			t.Errorf("parseDismiss(%q, %q) accepted", bad[0], bad[1])
		}
	}
}
