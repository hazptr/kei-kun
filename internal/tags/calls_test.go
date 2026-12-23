package tags

import (
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
)

func TestParseCall(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", MaxName)
	for _, c := range []struct {
		content, prefix string
		want            call
		ok              bool
	}{
		{"!cf", "!", call{name: "cf"}, true},
		{"!CF", "!", call{name: "CF"}, true},
		{"!ua  some   args here ", "!", call{name: "ua", args: "some   args here"}, true},
		{"!rules\nline two", "!", call{name: "rules", args: "line two"}, true},
		{"?cf", "!", call{}, false},
		{"cf", "!", call{}, false},
		{"!", "!", call{}, false},
		{"! cf", "!", call{}, false},
		{"!\tcf", "!", call{}, false},
		{" !cf", "!", call{}, false}, // the prefix starts the message
		{"!!!", "!", call{name: "!!"}, true},
		{"t!cf x", "t!", call{name: "cf", args: "x"}, true},
		{"!" + long, "!", call{name: long}, true},
		{"!" + long + "a", "!", call{}, false},
		{"!café", "!", call{name: "café"}, true}, // NFC
		{"", "!", call{}, false},
	} {
		got, ok := parseCall(c.content, c.prefix)
		if got != c.want || ok != c.ok {
			t.Errorf("parseCall(%q, %q) = %+v, %v; want %+v, %v", c.content, c.prefix, got, ok, c.want, c.ok)
		}
	}
}

// TestPrefixes: the longest first, the setting's order among equals, split again only when the
// setting changes.
func TestPrefixes(t *testing.T) {
	t.Parallel()
	var p prefixes
	for _, tt := range []struct {
		setting string
		want    []string
	}{
		{"!", []string{"!"}},
		{"! ?", []string{"!", "?"}},
		{"? ! !! k!", []string{"!!", "k!", "?", "!"}},
		{"", nil},
	} {
		got := p.of(tt.setting)
		if !slices.Equal(got, tt.want) {
			t.Errorf("of(%q) = %q, want %q", tt.setting, got, tt.want)
		}
		if again := p.of(tt.setting); len(got) > 0 && &again[0] != &got[0] {
			t.Errorf("of(%q) split the same setting twice", tt.setting)
		}
	}
}

// callModule is a module that knows the tags of rows and nothing else.
func callModule(rows []stored) *Module {
	m := &Module{index: newIndex(discordtest.GuildID, nil), log: slog.New(slog.DiscardHandler)}
	m.index.cur.Store(build(1, rows))
	return m
}

// calledBy is the tag content calls in m under the prefix setting, and its arguments; "" for none.
func calledBy(t *testing.T, m *Module, setting, content string) (tag, args string) {
	t.Helper()
	e, args, ok := m.called(t.Context(), &discord.Message{Content: content}, m.prefixes.of(setting))
	if !ok {
		return "", ""
	}
	return e.name, args
}

func TestCalledPrefixes(t *testing.T) {
	t.Parallel()
	m := callModule(rowsOf([]string{"cf", "cloudflare"}, []string{"!odd"}, []string{"both"}, []string{"!both"}))
	for _, tt := range []struct{ setting, content, tag, args string }{
		{"!", "!cf now", "cf", "now"},
		{"!", "?cf", "", ""},
		{"! ?", "!cf", "cf", ""},
		{"! ?", "?CloudFlare now", "cf", "now"},
		{"! ?", ".cf", "", ""},
		{"! ?", "!?cf", "", ""},
		{"", "!cf", "", ""},
		{"", "cf", "", ""},
		// Overlapping, in either order: the longest that finds a tag.
		{"! !!", "!!cf", "cf", ""},
		{"!! !", "!cf", "cf", ""},
		{"! !!", "!!odd x", "!odd", "x"},
		{"! !!", "!!both", "both", ""},
		{"! !!", "!!!both", "!both", ""},
		{"! !!", "!!nope", "", ""},
		// Everyday messages.
		{"! ?", "?", "", ""},
		{"! ?", "??", "", ""},
		{"! ?", "?!", "", ""},
		{"! ?", "? cf", "", ""},
		{"! ?", "?unknown cf", "", ""},
		{"! ?", "cf?", "", ""},
	} {
		if tag, args := calledBy(t, m, tt.setting, tt.content); tag != tt.tag || args != tt.args {
			t.Errorf("prefixes %q, %q calls %q with %q, want %q with %q", tt.setting, tt.content, tag, args, tt.tag, tt.args)
		}
	}
}

// TestCalledAllocates nothing for a message that calls no tag: the step sees every message.
func TestCalledAllocates(t *testing.T) { //nolint:paralleltest // testing.AllocsPerRun counts the whole process's
	m := callModule(rowsOf([]string{"cf"}))
	const setting = "! ? !!"
	for _, content := range []string{"just talking, nothing else", "?", "??", "? cf", "!!!", "?unknown word after it", ""} {
		dm := &discord.Message{Content: content}
		if n := testing.AllocsPerRun(100, func() {
			if _, _, ok := m.called(t.Context(), dm, m.prefixes.of(setting)); ok {
				t.Errorf("%q calls a tag", content)
			}
		}); n != 0 {
			t.Errorf("%q: %v allocations", content, n)
		}
	}
}

// TestStepPrefixForbidden: a tag the caller may not use is an unknown name under every prefix, so
// a shorter one still finds its own; who may use it gets it.
func TestStepPrefixForbidden(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.createWith("cf", "Restricted", Options{AllowedRoles: []snowflake.ID{staffRole}})
	e.create("!cf", "Open")
	e.set.change(func(s *Settings) { s.Prefix, s.Cooldown = "! !!", 0 })
	e.start()
	if v := e.step(chanA, "!cf"); v != core.Pass {
		t.Errorf("a restricted tag: verdict %v, want pass", v)
	}
	if v := e.step(chanA, "!!cf"); v != core.Claim {
		t.Errorf("the shorter prefix: verdict %v, want claim", v)
	}
	e.settle()
	if v := e.step(chanA, "!!cf", msgOpts{author: staffID, roles: []snowflake.ID{staffRole}}); v != core.Claim {
		t.Errorf("staff: verdict %v, want claim", v)
	}
	e.settle()
	if got := contents(e); !slices.Equal(got, []string{"Open", "Restricted"}) {
		t.Errorf("sent %q", got)
	}
}

// contents is what was sent, in order.
func contents(e *env) []string {
	sent := e.sent()
	out := make([]string, 0, len(sent))
	for _, mc := range sent {
		out = append(out, mc.Content)
	}
	return out
}
