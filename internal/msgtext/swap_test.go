package msgtext

import (
	"strings"
	"testing"

	"github.com/disgoorg/snowflake/v2"
)

// TestSwapEmoji: every custom emoji that shows as one is swapped, and nothing else is touched.
func TestSwapEmoji(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ name, in, want string }{
		{"none", "a < b > c", "a < b > c"},
		{"one", "a <:x:1> b", "a [x 1] b"},
		{"animated", "<a:x_2:1>", "[x_2 1]"},
		{"named a", "<:a:1>", "[a 1]"},
		{"side by side", "<:x:1><:y:2>", "[x 1][y 2]"},
		{"left as it is", "<:x:1><:keep:9><:x:1>", "[x 1]<:keep:9>[x 1]"},
		{"spoiler", "||<:x:1>||", "||[x 1]||"},
		{"quoted, bold", "> **<:x:1>**", "> **[x 1]**"},
		{"code", "`<:x:1>` <:x:1>", "`<:x:1>` [x 1]"},
		{"code of two", "``<:x:1>` `` <:x:1>", "``<:x:1>` `` [x 1]"},
		{"block", "```go\n<:x:1>\n```<:x:1>", "```go\n<:x:1>\n```[x 1]"},
		{"open code", "`` <:x:1>", "`` [x 1]"},
		{"open block", "```\n<:x:1>", "```\n[x 1]"},
		{"escaped", `\<:x:1>`, `\<:x:1>`},
		{"escaped backslash", `\\<:x:1>`, `\\[x 1]`},
		{"escaped backtick", "\\`<:x:1>`", "\\`[x 1]`"},
		{"no emoji", "<:x:0><:x:><@1><t:1><:x y:1><:x:99999999999999999999>", "<:x:0><:x:><@1><t:1><:x y:1><:x:99999999999999999999>"},
		{"opened twice", "<<:x:1>", "<[x 1]"},
		{"not valid UTF-8", "\xff<:x:1>\xfe🔥", "\xff[x 1]\xfe🔥"},
	} {
		got := SwapEmoji(tt.in, func(id snowflake.ID, name string) string {
			if name == "keep" {
				return ""
			}
			return "[" + name + " " + id.String() + "]"
		})
		if got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}

// FuzzSwapEmoji: whatever the text, leaving every emoji as it is leaves the text.
func FuzzSwapEmoji(f *testing.F) {
	for _, s := range []string{"<:x:1>", "`<a:x:1>`\\<:x:1>", "```\n<", "\xff<:x:1>"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		out := SwapEmoji(s, func(snowflake.ID, string) string { return "" })
		if out != s {
			t.Errorf("%q became %q", s, out)
		}
		if n := strings.Count(s, "<"); n > 0 {
			seen := 0
			SwapEmoji(s, func(snowflake.ID, string) string { seen++; return "x" })
			if seen > n {
				t.Errorf("%d emoji in %q", seen, s)
			}
		}
	})
}
