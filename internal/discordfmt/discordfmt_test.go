package discordfmt

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func runes(s string) int { return len([]rune(s)) }

func TestTruncate(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   string
		n    int
		want string
	}{
		{"empty", "", 5, ""},
		{"shorter", "héllo", 10, "héllo"},
		{"exactly n runes", "héllo", 5, "héllo"},
		{"cut, counting runes", "héllo world", 5, "héll…"},
		{"only the mark fits", "héllo", 1, "…"},
		{"wide characters", "日本語のテキスト", 4, "日本語…"},
		{"zero", "héllo", 0, ""},
		{"negative", "héllo", -3, ""},
		{"zero, empty", "", 0, ""},
		{"user mention not cut", "hi <@1215000000000000020> there", 10, "hi …"},
		{"nickname mention not cut", "hi <@!1215000000000000020>", 6, "hi …"},
		{"role mention not cut", "<@&1215000000000000061> <@&1215000000000000062>", 30, "<@&1215000000000000061> …"},
		{"channel mention not cut", "in <#1215000000000000041>!", 12, "in …"},
		{"timestamp not cut", "at <t:1750000000:R> ok", 10, "at …"},
		{"emoji not cut", "x <:kei:1215000000000000099> y", 8, "x …"},
		{"cut right after a mention", "<@42> <@43>", 6, "<@42>…"},
		{"cut at the mention's start", "ab <@42>", 4, "ab …"},
		{"a lone < is text", "a < b and more", 6, "a < b…"},
	}
	for _, c := range cases {
		got := Truncate(c.in, c.n)
		if got != c.want {
			t.Errorf("%s: Truncate(%q, %d) = %q, want %q", c.name, c.in, c.n, got, c.want)
		}
		if runes(got) > max(c.n, 0) {
			t.Errorf("%s: Truncate(%q, %d) is %d runes", c.name, c.in, c.n, runes(got))
		}
	}
}

func TestCutCharacters(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		in   string
		n    int
		want string
	}{
		{"", 0, ""},
		{"a", 0, "…"},
		{"abc", 3, "abc"},
		{"abcd", 3, "abc…"},
		{"ab cd", 3, "ab…"},
		{"e\u0301e\u0301", 2, "e\u0301e\u0301"},
		{"e\u0301e\u0301", 1, "e\u0301…"},
	} {
		if got := CutCharacters(tt.in, tt.n); got != tt.want {
			t.Errorf("CutCharacters(%q, %d) = %q, want %q", tt.in, tt.n, got, tt.want)
		}
	}
}

func TestQuote(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		in    string
		limit int
		want  string
	}{
		{"empty", "", 100, "*(no text)*"},
		{"plain", "hi", 100, "```\nhi\n```"},
		{"inner fence broken", "a```b", 100, "```\na`\u200b``b\n```"},
		{"run of four", "a````b", 100, "```\na`\u200b`\u200b``b\n```"},
		{"run of six", "``````", 100, "```\n`\u200b`\u200b``\u200b``\n```"},
		{"limit below the fences", "hello", 3, "```\n\n```"},
		{"fits exactly", strings.Repeat("x", 12), 20, "```\n" + strings.Repeat("x", 12) + "\n```"},
		{"one over", strings.Repeat("x", 13), 20, "```\n" + strings.Repeat("x", 11) + "…\n```"},
	}
	for _, c := range cases {
		if got := Quote(c.in, c.limit); got != c.want {
			t.Errorf("%s: Quote = %q, want %q", c.name, got, c.want)
		}
	}
	for _, limit := range []int{9, 100, 1024, 4096 - 200} {
		if n := runes(Quote(strings.Repeat("y", 5000), limit)); n > limit {
			t.Errorf("Quote at limit %d is %d runes", limit, n)
		}
	}
}

func TestEscape(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, in, want string }{
		{"plain", "plain", "plain"},
		{"underscore", "a_b", `a\_b`},
		{"bold and underline", "*bold* __u__", `\*bold\* \_\_u\_\_`},
		{"strike and spoiler", "~~s~~ ||spoiler||", `\~\~s\~\~ \|\|spoiler\|\|`},
		{"code", "`code`", "\\`code\\`"},
		{"quote", "> quote", `\> quote`},
		{"masked link", "[x](https://example.com)", `\[x\](https://example.com)`},
		{"backslash before a marker", `\*bold*`, `\\\*bold\*`},
		{"heading", "# big", `\# big`},
		{"subtext", "-# small", `\-# small`},
		{"list", "- item", `\- item`},
		{"numbered list", "12. item", `12\. item`},
		{"markers after a newline, indented", "a\n  # b\n-c\n3.d", "a\n  \\# b\n\\-c\n3\\.d"},
		{"markers mid-line stay", "a # b - c 1. d", "a # b - c 1. d"},
	}
	for _, c := range cases {
		if got := Escape(c.in); got != c.want {
			t.Errorf("%s: Escape(%q) = %q, want %q", c.name, c.in, got, c.want)
		}
	}
}

func TestEscapeInline(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, in, want string }{
		{"plain", "1.4.1", "1.4.1"},
		{"markers", "*a*_b_~c~`d`|e|>f[g]", "\\*a\\*\\_b\\_\\~c\\~\\`d\\`\\|e\\|\\>f\\[g\\]"},
		{"backslash", `\*`, `\\\*`},
		{"line-start markers stay", "# a\n- b\n1. c", "# a\n- b\n1. c"},
	}
	for _, c := range cases {
		if got := EscapeInline(c.in); got != c.want {
			t.Errorf("%s: EscapeInline(%q) = %q, want %q", c.name, c.in, got, c.want)
		}
	}
}

func TestUserLine(t *testing.T) {
	t.Parallel()
	if got := UserLine(42, ""); got != "<@42> (`42`)" {
		t.Errorf("no name: %q", got)
	}
	if got := UserLine(42, "a_b"); got != "<@42> a\\_b (`42`)" {
		t.Errorf("escaped name: %q", got)
	}
}

func TestTimestamps(t *testing.T) {
	t.Parallel()
	at := time.Unix(1_750_000_000, 0)
	if got := Relative(at); got != "<t:1750000000:R>" {
		t.Errorf("Relative = %q", got)
	}
	if got := Full(at); got != "<t:1750000000:f>" {
		t.Errorf("Full = %q", got)
	}
	if got := Date(at); got != "<t:1750000000:D>" {
		t.Errorf("Date = %q", got)
	}
}

func TestPlain(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, in, want string
	}{
		{"as it is", "Example Scans", "Example Scans"},
		{"line breaks and tabs to one space", "a\n# b\r\n\tc", "a # b c"},
		{"runs collapsed, trimmed", "  a    b  ", "a b"},
		{"line and paragraph separators", "a\u2028b\u2029c", "a b c"},
		{"bidirectional overrides stripped", "\u202egnp.exe\u202c", "gnp.exe"},
		{"zero-width space and soft hyphen stripped", "a\u200bb\u00adc", "abc"},
		{"control characters stripped", "a\x00b\x1bc\x7f", "abc"},
		{"joiners kept", "👨\u200d👩 \u200c", "👨\u200d👩 \u200c"},
		{"invalid UTF-8 replaced", "a\xffb", "a�b"},
	}
	for _, tc := range cases {
		if got := Plain(tc.in); got != tc.want {
			t.Errorf("%s: Plain(%q) = %q, want %q", tc.name, tc.in, got, tc.want)
		}
	}
}

func TestUnits(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]int{"": 0, "abc": 3, "é": 1, "😀": 2, "a😀b": 4} {
		if got := Units(in); got != want {
			t.Errorf("Units(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestCut(t *testing.T) {
	t.Parallel()
	cases := []struct {
		s    string
		room int
		want string
	}{
		{"abc", 3, "abc"},
		{"abcd", 3, "ab…"},
		{"a*b", 4, `a\*b`},
		{"a*b", 3, "a…"}, // the escape and its * stay together
		{"😀😀", 3, "😀…"},
		{"😀😀", 2, "…"},
		{"e\u0301e\u0301", 3, "e\u0301…"}, // the cut keeps the accent with its letter
		{"ae\u0301x", 3, "a…"},            // the accent doesn't fit: the letter goes with it
		{"👨\u200d👩", 4, "…"},              // the joined emoji isn't split
		{"x", 0, ""},
	}
	for _, tc := range cases {
		got := Cut(tc.s, tc.room, EscapeInline)
		if got != tc.want {
			t.Errorf("Cut(%q, %d) = %q, want %q", tc.s, tc.room, got, tc.want)
		}
		if Units(got) > max(tc.room, 0) {
			t.Errorf("Cut(%q, %d) = %q, %d units", tc.s, tc.room, got, Units(got))
		}
	}
}

func TestInline(t *testing.T) {
	t.Parallel()
	cases := []struct{ in, want string }{
		{"Example Scans", "Example Scans"},
		{"**bold** <@123> @everyone @here", "\\*\\*bold\\*\\* <@123\\> @\u200beveryone @\u200bhere"},
		{"see https://evil.example/x", "see https:\u200b//evil.example/x"},
		{"[x](https://evil.example)", "\\[x\\](https:\u200b//evil.example)"},
		{"a\n# heading", "a # heading"},
	}
	for _, tc := range cases {
		if got := Inline(tc.in); got != tc.want {
			t.Errorf("Inline(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestSafeLink(t *testing.T) {
	t.Parallel()
	const prefix = "https://github.com/"
	cases := []struct {
		u    string
		want bool
	}{
		{"https://github.com/example-org/app/issues/1", true},
		{"https://github.com/", false},
		{"https://github.com/" + strings.Repeat("a", 200), false},
		{"http://github.com/example-org/app/issues/1", false},
		{"https://github.com.evil.example/x", false},
		{"https://github.com/x)[y](https://evil.example", false},
		{"https://github.com/x y", false},
		{"https://github.com/x?a", false},
		{"javascript:alert(1)", false},
	}
	for _, tc := range cases {
		if got := SafeLink(tc.u, prefix, 200) != ""; got != tc.want {
			t.Errorf("SafeLink(%q) linked %v, want %v", tc.u, got, tc.want)
		}
	}
}

func TestAddresses(t *testing.T) {
	t.Parallel()
	got := Addresses("discord.gg/abc <https://PTB.Discord.com/invite/x> discord.js discord.gg discordapp.com/ y")
	if want := []string{"discord.gg/abc", "Discord.com/invite/x", "discordapp.com/"}; !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}

// TestDefuseBareInvites: Discord's own addresses work without a scheme, so they are broken too.
func TestDefuseBareInvites(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"join discord.gg/abc":            "join discord.\u200bgg/abc",
		"DISCORD.GG/abc":                 "DISCORD.\u200bGG/abc",
		"discordapp.com/invite/abc":      "discordapp.\u200bcom/invite/abc",
		"https://ptb.discord.com/invite": "https:\u200b//ptb.discord.\u200bcom/invite",
		"discord.gift/x discord.new/y":   "discord.\u200bgift/x discord.\u200bnew/y",
		"discord.js and discord.gg":      "discord.js and discord.gg",
	} {
		if got := Defuse(in); got != want {
			t.Errorf("Defuse(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestEscapeText keeps channel mentions whole, that form only.
func TestEscapeText(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"See <#1215000000000000071>.":   "See <#1215000000000000071>.",
		"<#1><#2> **no**":               `<#1><#2> \*\*no\*\*`,
		"<@5> <@&6> <#x> <#> <# 7>":     `<@5\> <@&6\> <#x\> <#\> <# 7\>`,
		`<#7\>`:                         `<#7\\\>`,
		"<t:1:R> <https://example.org>": `<t:1:R\> <https://example.org\>`,
		"- <#7>\n> quoted":              "\\- <#7>\n\\> quoted",
	} {
		if got := EscapeText(in); got != want {
			t.Errorf("EscapeText(%q) = %q, want %q", in, got, want)
		}
	}
}
