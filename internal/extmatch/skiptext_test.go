package extmatch

import "testing"

// Each skipped span becomes a space; what is around it stays.
func TestSkipText(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ name, in, want string }{
		{"plain", "Example Scans 1.4", "Example Scans 1.4"},
		{"code", "a `b` ``c`d`` ```\ne\n``` f", "a       f"},
		{"spoiler", "a||b||c", "a c"},
		{"quotes", "a\n> b\nc\n>>> d\ne", "a\n\nc"},
		{"links", "a https://example.org/x <https://example.org> [b](https://example.org) c", "a       c"},
		{"mentions, emoji and timestamps", "a<@1><@&2><#3></x:4><:e:5><t:6:R>b", "a      b"},
		{"code first", "`||`a||b", " a||b"},
	} {
		if got := SkipText(tt.in); got != tt.want {
			t.Errorf("%s: SkipText(%q) = %q, want %q", tt.name, tt.in, got, tt.want)
		}
	}
}
