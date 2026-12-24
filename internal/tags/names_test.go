package tags

import (
	"strings"
	"testing"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/reply"
)

func TestNameRules(t *testing.T) {
	t.Parallel()
	if got := cleanName("  café \n"); got != "café" {
		t.Errorf("cleanName = %q", got)
	}
	for name, want := range map[string]core.MsgID{
		"cf":                           "",
		"Ünïcode-ok_1.2":               "",
		strings.Repeat("é", MaxName):   "",
		"":                             msgNameEmpty().ID,
		strings.Repeat("a", MaxName+1): msgNameLong(MaxName).ID,
		"two words":                    msgNameChars().ID,
		"tab\there":                    msgNameChars().ID,
		"nbsp ":                        msgNameChars().ID,
		"ctl\x01":                      msgNameChars().ID,
		"zw\u200bj":                    msgNameChars().ID, // a format character
		"nul\x00":                      msgNameChars().ID,
		"bad\xff":                      msgNameChars().ID, // not UTF-8
		".":                            msgNameDots().ID,
		"..":                           msgNameDots().ID,
		"...":                          msgNameDots().ID,
		".cf":                          "",
	} {
		if got := nameRefusal(name).ID; got != want {
			t.Errorf("nameRefusal(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestContentRules(t *testing.T) {
	t.Parallel()
	if got := cleanContent("body\x00 \xff  \n\n"); got != "body �" {
		t.Errorf("cleanContent = %q", got)
	}
	if got := cleanContent("  lead kept"); got != "  lead kept" {
		t.Errorf("cleanContent kept = %q", got)
	}
	emoji := strings.Repeat("😀", MaxContent/2) // 2 UTF-16 units each: exactly the limit
	for content, want := range map[string]core.MsgID{
		"text":                            "",
		emoji:                             "",
		strings.Repeat("a", MaxContent):   "",
		"":                                msgContentEmpty().ID,
		"\x20\n\t":                        msgContentEmpty().ID,
		emoji + "a":                       msgContentLong(MaxContent).ID,
		strings.Repeat("a", MaxContent+1): msgContentLong(MaxContent).ID,
	} {
		if got := contentRefusal(content).ID; got != want {
			t.Errorf("contentRefusal(%d bytes) = %q, want %q", len(content), got, want)
		}
	}
}

// TestMaxName: a tag's name and a typed one have the same limit, else a call couldn't reach a tag.
func TestMaxName(t *testing.T) {
	t.Parallel()
	if MaxName != reply.MaxName {
		t.Errorf("a tag's name has %d characters, a typed one %d", MaxName, reply.MaxName)
	}
}
