package reply

import (
	"slices"
	"strings"
	"testing"
)

func TestParseCall(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", MaxName)
	for _, c := range []struct {
		content, prefix string
		want            Call
		ok              bool
	}{
		{"!cf", "!", Call{Name: "cf"}, true},
		{"!CF", "!", Call{Name: "CF"}, true},
		{"!ua  some   args here ", "!", Call{Name: "ua", Args: "some   args here"}, true},
		{"!rules\nline two", "!", Call{Name: "rules", Args: "line two"}, true},
		{"?cf", "!", Call{}, false},
		{"cf", "!", Call{}, false},
		{"!", "!", Call{}, false},
		{"! cf", "!", Call{}, false},
		{"!\tcf", "!", Call{}, false},
		{" !cf", "!", Call{}, false}, // the prefix starts the message
		{"!!!", "!", Call{Name: "!!"}, true},
		{"t!cf x", "t!", Call{Name: "cf", Args: "x"}, true},
		{"!" + long, "!", Call{Name: long}, true},
		{"!" + long + "a", "!", Call{}, false},
		{"!café", "!", Call{Name: "café"}, true}, // NFC
		{"", "!", Call{}, false},
	} {
		got, ok := ParseCall(c.content, c.prefix)
		if got != c.want || ok != c.ok {
			t.Errorf("ParseCall(%q, %q) = %+v, %v; want %+v, %v", c.content, c.prefix, got, ok, c.want, c.ok)
		}
	}
}

// TestPrefixes: the longest first, the setting's order among equals, split again only when the
// setting changes.
func TestPrefixes(t *testing.T) {
	t.Parallel()
	var p Prefixes
	for _, tt := range []struct {
		setting string
		want    []string
	}{
		{"!", []string{"!"}},
		{"! ?", []string{"!", "?"}},
		{"? ! !! k!", []string{"!!", "k!", "?", "!"}},
		{"", nil},
	} {
		got := p.Of(tt.setting)
		if !slices.Equal(got, tt.want) {
			t.Errorf("of(%q) = %q, want %q", tt.setting, got, tt.want)
		}
		if again := p.Of(tt.setting); len(got) > 0 && &again[0] != &got[0] {
			t.Errorf("of(%q) split the same setting twice", tt.setting)
		}
	}
}
