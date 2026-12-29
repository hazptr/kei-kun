package msgtext

import (
	"strings"

	"github.com/disgoorg/snowflake/v2"
)

// SwapEmoji is content with what swap returns in place of each custom emoji, from left to right; "" leaves one as it is.
// Those in code and after a backslash aren't emoji. Everything else stays byte for byte.
func SwapEmoji(content string, swap func(id snowflake.ID, name string) string) string {
	if !strings.Contains(content, "<") {
		return content
	}
	cs, at := make([]char, 0, len(content)), make([]int, 0, len(content)+1) // at: where each starts in content
	for i, r := range content {
		cs, at = append(cs, char{r: r}), append(at, i)
	}
	at = append(at, len(content))
	var b strings.Builder
	done := 0 // so much of content is in b
	for i := 0; i < len(cs); {
		n := 1
		switch {
		case escaped(cs[i:]):
			n = 2
		case cs[i].r == '`':
			n = run(cs[i:])
			if c, ok := codeAt(cs[i:]); ok {
				n = c.size
			}
		case cs[i].r == '<':
			end := angleEnd(cs[i:])
			if end == 0 {
				break
			}
			name, id, ok := emojiIn(text(cs[i+1 : i+end]))
			if !ok {
				break
			}
			n = end + 1
			if s := swap(id, strings.Trim(name, ":")); s != "" {
				b.WriteString(content[done:at[i]])
				b.WriteString(s)
				done = at[i+n]
			}
		}
		i += n
	}
	b.WriteString(content[done:])
	return b.String()
}
