package msgtext

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"
)

// names knows member 1, role 2 and channel 3, and a member whose name is markup and more.
type names struct{}

func (names) User(id snowflake.ID) (string, bool) {
	switch id {
	case 1:
		return "Wren", true
	case 11:
		return "**a** ||b||\n\u202e> c <@1>", true
	case 12:
		return "\u200b", true
	}
	return "", false
}
func (names) Role(id snowflake.ID) (string, bool)    { return "Readers", id == 2 }
func (names) Channel(id snowflake.ID) (string, bool) { return "books", id == 3 }

func parse(s string) Text {
	return Parse(s, names{}, Words{Unknown: "unknown", Customize: "Channels & Roles", Browse: "Browse Channels", Guide: "Server Guide", LinkedRoles: "Linked Roles"})
}

// notation writes t so a test can compare it: a line each, "> " before a quoted one, "[~ ~]" around
// struck text, "[#n]" for a bar, "(:name: id)" for an emoji.
func notation(t Text) string {
	lines := make([]string, 0, len(t))
	for _, p := range t {
		b := ""
		if p.Quoted {
			b = "> "
		}
		for _, s := range p.Spans {
			v := s.Text
			if s.Covered > 0 {
				v = fmt.Sprintf("[#%d%s]", s.Covered, s.Text)
			}
			if s.Emoji != 0 {
				v = fmt.Sprintf("(%s %d)", s.Text, s.Emoji)
			}
			if s.Struck {
				v = "[~" + v + "~]"
			}
			b += v
		}
		lines = append(lines, b)
	}
	return strings.Join(lines, "|")
}

// TestParse: every form of docs/cards.md#quotes.
func TestParse(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, in, want string }{
		// The signs of the markup go, their text stays.
		{"plain", "just text", "just text"},
		{"bold", "a **b** c", "a b c"},
		{"italic", "*a* _b_", "a b"},
		{"underlined", "__a__ b", "a b"},
		{"all at once", "***a*** __**b**__ *a **b***", "a b a b"},
		{"over lines", "**a\nb**", "a|b"},
		{"bold not closed", "**a *b", "**a *b"},
		{"times", "5 * 3 * 2", "5 * 3 * 2"},
		{"snake case", "snake_case_name", "snake_case_name"},
		{"starred out", "f**** that", "f**** that"},
		{"tildes in a row", "~~~~~~", "~~~~~~"},
		{"headings", "# a\n## b\n### c\n-# d\n#e", "a|b|c|d|#e"},
		{"heading in the middle", "a # b", "a # b"},
		{"lists", "- a\n* b\n  - c\n1. d\n12. e\n-f", "• a|• b|  • c|1. d|12. e|-f"},

		// Code: nothing in it is markup.
		{"code", "`**a** ||b|| <@1>`", "**a** ||b|| <@1>"},
		{"code with a backtick", "``a`b`` c", "a`b c"},
		{"code not closed", "it`s **a**", "it`s a"},
		{"code block", "a\n```go\nif x {\n\ty()\n}\n```\nb", "a|if x {|\ty()|}|b"},
		{"code block inside a line", "a ```b!\nc``` d", "a |b!|c| d"},
		{"code block of one word", "```go```", "go"},
		{"code block with marks at line starts", "```\n> a\n# b\n- c\n```", "> a|# b|- c"},

		// Spoilers.
		{"spoiler", "a ||bcd|| e", "a [#3] e"},
		{"long spoiler", "||" + strings.Repeat("ab ", 100) + "||", "[#24]"},
		{"spoiler over lines", "||a\nb||\nc", "[#2]|c"},
		{"spoiler not closed", "a || b", "a || b"},
		{"four bars", "a |||| b", "a |||| b"},
		{"five bars", "|||||", "[#1]"},
		{"spoiler and style", "**||ab||** ||**c**||", "[#2] [#5]"},
		{"two spoilers", "||a||||b|| c ||d||", "[#2] c [#1]"},
		{"mention in a spoiler", "||<@1>||", "[#4]"},
		{"emoji in a spoiler", "||<:cool:5>||", "[#9]"},
		{"spoiler in code", "`||a||` ||b||", "||a|| [#1]"},
		{"spoiler escaped", `\|\|a\|\| b`, "||a|| b"},
		{"half escaped", `\||a|| b`, "[#5] b"},
		{"spoiler in a link", "[a ||bc||](https://x.example)", "a [#2]"},
		{"spoiler in an address", "https://x.example/||abc||", "https://x.example/[#7]"},
		{"spoiler across a link's end", "[a||b](https://x.example) ||c||", "a[#5]"},
		{"spoiler across a quote's end", "> ||a\nb||", "> [#3]|[#3]"},
		{"spoiler with doubtful code", "`` a || b` ||c||", "`` a [#7]"},
		{"bar left over", "a || b", "a || b"},
		{"bar left over in a heading", "# a || b\n||c||", "a [#5]"},
		{"in small text", "-# a || b\n||c||", "a [#5]"},
		{"in a list", "- x || y\n- ||c||", "• x [#7]"},
		{"in a numbered list", "1. x || y\n2. ||c||", "1. x [#8]"},
		{"in a quoted list", "> - x || y\n> - ||c||", "> • x [#7]"},
		{"bar left over after a spoiler", "||a|| b || c", "[#6] c"},
		{"backtick left over", "``||a`||b||", "``[#5]"},
		{"backtick left over in a heading", "# `\n||a|| `||b||", "[#7]"},
		{"bars left over in bold and italic", "**|| a** b *|| c* ||d|| e", "[#13] e"},
		{"backticks left over in italic", "*` a* ||b|| *` c* ||d|| e", "` a [#7] e"},
		{"bars in code of two lines", "`a || b\nc || d` ||e||", "a [#4]|[#8]"},
		{"bars in a code block", "```\na || b\nc || d\n```\n||e||", "a || b|c || d|[#1]"},
		{"bars in a code block behind words", "try this: ```js\na || b\nc || d\n``` ||e||", "try this: |a || b|c || d| [#1]"},
		{"bars in a quoted code block behind words", "> so ```\n> a || b\n> c || d\n> ```", "> so |> a || b|> c || d"},
		{"bars in a code block in a heading", "# a ```\nb || c\nd || e\n```", "a |b [#4]|[#4] e"},
		{"bars in a code block under a list", "- a\n  ```\nb || c\nd || e\n```", "• a||b [#4]|[#4] e"},
		{"bars in a code block after a list", "- a\nso ```\nb || c\nd || e\n```", "• a|so |b || c|d || e"},
		{"code across list items", "- a\n  `x\n- ||s||` ||t|| u", "• a|  x|- [#7] u"},
		{"code across a link's end", "[https://a.example `](https://x.example) ||s|| ` ||t|| u", "[https://a.example ](https://x.example) [#8] u"},
		{"spoiler across a link's end again", "[a ||b](https://x.example)|| c ||d|| e", "a [#9] e"},
		{"spoiler across an address's end", "[https://a.example ||b](https://x.example)|| c ||d|| e", "[https://a.example [#24] e"},
		{"bars in a code block under a quoted list", "> - a\n>   ```\n> b || c\n> d || e\n> ```", "> • a|> |> b [#4]|> [#4] e"},
		{"links in spoilers", "||[a](https://x.example)|| b ||`c[0](1)`||", "[#22] b [#9]"},
		{"code block closed by more backticks", "a ```js\n````b||c`||d||e", "a |`|b[#5]e"},
		{"code block that starts with backticks", "```js\n```||a```b|| c ||d||", "```[#3]|[#7]"},
		{"bars in a listed code block", "- ```\na || b\nc || d\n```", "• |a [#4]|[#4] d"},
		{"emoji covered by another reading", "> ||a\n<:cool:5><@1> b||", "> [#3]|[#6]"},

		// Struck text says the opposite without its line.
		{"struck", "~~a b~~ c", "[~a b~] c"},
		{"struck bold", "~~a **b**~~ **~~c~~**", "[~a b~] [~c~]"},
		{"struck spoiler", "~~a ||bc||~~", "[~a ~][~[#2]~]"},
		{"struck not closed", "~~a", "~~a"},
		{"one tilde", "~a~", "~a~"},
		{"struck with combining lines", "a\u0336b\u0336 \u0336c\u0336 d", "[~ab c~] d"},
		{"struck among other marks", "e\u0301\u0336x", "[~e\u0301~]x"},
		{"struck signs", "a\u0336,\u0336 \u0336\U0001f44d\u0336", "[~a, \U0001f44d~]"},
		{"not equal", "a =\u0338 b", "a =\u0338 b"},

		// Other people's words.
		{"quoted", "> a\nb", "> a|b"},
		{"quoted lines", "> a\n> **b**\nc", "> a|> b|c"},
		{"all quoted", "a\n>>> b\nc\n> d", "a|> b|> c|> > d"},
		{"all quoted after spaces", ">>>   a", "> a"},
		{"not quoted", ">a\n1 > 2", ">a|1 > 2"},
		{"quoted code", "> ```\n> a\n> ```\nb", "> a|b"},
		{"quoted twice over", "> > a", "> > a"},
		{"quoted list", "> - a", "> • a"},

		// Mentions, by the names it is given.
		{"member", "hi <@1> <@!1>", "hi @Wren @Wren"},
		{"member not there", "<@9>", "@unknown"},
		{"member with nothing for a name", "<@12>", "@unknown"},
		{"role", "<@&2> <@&9>", "@Readers @unknown"},
		{"channel", "<#3> <#9>", "#books #unknown"},
		{"a name is text", "<@11>", "@**a** ||b|| > c <@1>"},
		{"ID out of range", "<@99999999999999999999>", "<@99999999999999999999>"},
		{"everyone", "@everyone", "@everyone"},
		{"command", "</emoji add:123>", "/emoji add"},
		{"time", "<t:1766678400> <t:0:R>", "2025-12-25 16:00 UTC 1970-01-01 00:00 UTC"},
		{"time out of range", "<t:9999999999999>", "<t:9999999999999>"},
		{"pages", "<id:customize> <id:browse> <id:guide> <id:linked-roles:5>", "#Channels & Roles #Browse Channels #Server Guide #Linked Roles"},
		{"another page", "<id:other>", "<id:other>"},
		{"custom emoji", "a <:cool:5><a:wave_1:6>", "a (:cool: 5)(:wave_1: 6)"},
		{"not a mention", "a <b> <3 <@x>", "a <b> <3 <@x>"},

		// Links.
		{"link", "see [the **page**](https://x.example/a_b_c) now", "see the page now"},
		{"link with a title", `[a](<https://x.example> "b")`, "a"},
		{"link with brackets", "[a [b]](https://x.example/c_(d))", "a [b]"},
		{"link that says another address", "[https://a.example](https://b.example)", "[https://a.example](https://b.example)"},
		{"no link", "[a](b) [c]", "[a](b) [c]"},
		{"address", "https://x.example/*a*_b_~~c~~ *d*", "https://x.example/*a*_b_~~c~~ d"},
		{"address without preview", "<https://x.example/_a_>", "https://x.example/_a_"},

		// Lines.
		{"blank lines", "\n\na\n\n\n \n\u200b\nb\n\n", "a||b"},
		{"nothing", " \n\u3164\n", ""},

		// Escapes.
		{"escapes", `\*a\* \\ \_ \a`, `*a* \ _ \a`},
		{"shrug", `¯\\\_(ツ)\_/¯`, `¯\_(ツ)_/¯`},
		{"shrug as typed", `¯\_(ツ)_/¯ _a_`, `¯\_(ツ)_/¯ a`},
		{"escaped mark", `**a\*\*`, `**a**`},
		{"escaped mention", `\<@1>`, "<@1>"},

		// Characters nobody sees, and those that turn text around.
		{"direction overrides", "\u202eabc\u202c \u2066d\u2069", "\u202eabc\u202c \u2066d\u2069"},
		{"direction marks", "a\u200e b\u200f \u061cc", "a\u200e b\u200f \u061cc"},
		{"invisible", "a\u200bb\u2060\ufeff\u00adc\x07", "abc"},
		{"hidden tags", "a\U000e0062\U000e0063 \U0001f3f4\U000e0067\U000e007f", "a \U0001f3f4\U000e0067\U000e007f"},
		{"joiners", "\u0645\u06cc\u200c\u062e \U0001f469\u200d\U0001f680", "\u0645\u06cc\u200c\u062e \U0001f469\u200d\U0001f680"},
		{"broken bytes", "a\xffb", "a\ufffdb"},
	} {
		if got := notation(parse(c.in)); got != c.want {
			t.Errorf("%s: %q reads\n%q, want\n%q", c.name, c.in, got, c.want)
		}
	}
}

// TestDescribe: the description says what is covered, struck and quoted.
func TestDescribe(t *testing.T) {
	t.Parallel()
	got := parse("> not me\n~~No~~ ||yes|| <:cool:5> <@1>").Describe("[spoiler]")
	if want := "> not me\n~~No~~ [spoiler] :cool: @Wren"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
}

// TestEmoji: different custom emoji in the open, no more than MaxEmoji.
func TestEmoji(t *testing.T) {
	t.Parallel()
	if got := parse("<:a:5> <:b:6> <:a:5> ||<:c:7>||").Emoji(); !reflect.DeepEqual(got, []snowflake.ID{5, 6}) {
		t.Errorf("%v", got)
	}
	many := ""
	for i := range 2 * MaxEmoji {
		many += fmt.Sprintf("<:a:%d>", i+1)
	}
	if got := parse(many).Emoji(); len(got) != MaxEmoji {
		t.Errorf("%d emoji", len(got))
	}
}

// secret are characters used for nothing but what a spoiler covers.
const secret = "\u10d0\u10d1\u10d2"

// leaked reports whether a covered character is anywhere in t.
func leaked(t Text) bool {
	return strings.ContainsAny(fmt.Sprintf("%#v", t)+t.Describe("[spoiler]"), secret)
}

// TestSpoilersStay: what stands in a closed spoiler is nowhere in the result, whatever markup is around
// and in it: messages put together at random, each part closed or not, bars and backticks before it too.
func TestSpoilersStay(t *testing.T) {
	t.Parallel()
	parts := []string{
		"a", " ", "\n", "*", "**", "_", "__", "~~", "> ", ">>> ", "# ", "-# ", "- ", "1. ", "||", "`", "``", "```", "\\", "\n# ", "\n- ", "[", "](https://x.example)", "](", ")",
		"https://x.example/", "<", ">", "<@1>", "<:a:5>", "\u0336", "\u200b", "\u202e", "(", "1. ", "||z||", "`c`", "```d```", `\*`,
	}
	// A lone bar or backtick after the spoiler's could be the partner of one before, which opens the spoiler.
	open := strings.NewReplacer("|", "", "`", "")
	rnd := rand.New(rand.NewPCG(7, 0))
	for range 60_000 {
		some := func(n int) string {
			b := ""
			for range rnd.IntN(n) {
				b += parts[rnd.IntN(len(parts))]
			}
			return b
		}
		in := some(8) + "||" + secret + open.Replace(some(4)) + secret + "||" + open.Replace(some(8))
		if got := parse(in); leaked(got) {
			t.Fatalf("%q reads %q", in, notation(got))
		}
	}
}

// FuzzParse: anything can be read, and what is between two bars isn't shown when no bar or backtick that
// could pair with them comes after.
func FuzzParse(f *testing.F) {
	for _, s := range []string{"a ||b|| c", "> ||a\nb||", "[a||b](https://x.example) ||c||", "**||a** b||", "~~||a~~||", "https://a.example||b||", "||a|||b||", "# a || b\n", "- a || b\n- ", "``||a`", "`\n"} {
		f.Add(s, s)
	}
	f.Fuzz(func(t *testing.T, before, inside string) {
		parse(before + inside)
		clean := func(s string) string {
			return strings.Map(func(r rune) rune {
				if strings.ContainsRune("`\\|"+secret, r) {
					return -1
				}
				return r
			}, s)
		}
		in := strings.Map(func(r rune) rune {
			if strings.ContainsRune(secret, r) {
				return -1
			}
			return r
		}, before) + "||" + clean(inside) + secret + "||" + clean(before)
		if got := parse(in); leaked(got) {
			t.Errorf("%q reads %q", in, notation(got))
		}
	})
}

// TestHostile: the longest messages of the worst kinds are read in no time.
func TestHostile(t *testing.T) {
	t.Parallel()
	for _, part := range []string{"*", "_", "**a", "*_", "~~", "`", "``a`", "|", "||", "[", "](", "[a](", "<", "<@1>", "\n", "> ", "> a\n", "\\", "a\u0336", "\u0301", "*a **b "} {
		in := strings.Repeat(part, 4000/len([]rune(part)))
		start := time.Now()
		parse(in).Describe("")
		if d := time.Since(start); d > 20*time.Second { // 20 ms at most, but not on a busy machine with the race detector
			t.Errorf("%q over and over: %v", part, d)
		}
	}
}
