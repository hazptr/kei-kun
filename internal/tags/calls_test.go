package tags

import (
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/healthtest"
)

// callModule is a module that knows the tags of rows and nothing else.
func callModule(rows []stored) *Module {
	m := &Module{index: newIndex(discordtest.GuildID, nil), log: slog.New(slog.DiscardHandler)}
	m.index.cur.Store(build(1, rows))
	return m
}

// calledBy is the tag content calls in m under the prefix setting, and its arguments; "" for none.
func calledBy(t *testing.T, m *Module, setting, content string) (tag, args string) {
	t.Helper()
	e, args, ok := m.called(t.Context(), &discord.Message{Content: content}, m.prefixes.Of(setting))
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

// TestCalledChild: the word after a tag's name picks the tag named by both, joined with "-".
func TestCalledChild(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", MaxName-2)
	m := callModule(rowsOf(
		[]string{"rule", "r"}, []string{"rule-10", "rule-ten", "rule10", "R-X"}, []string{"rule-10-b"}, []string{"faq-1"},
		[]string{"Größe"}, []string{"größe-é"}, []string{"b"}, []string{"b-" + long},
	))
	for _, tt := range []struct{ name, content, tag, args string }{
		{"by name", "!rule 10", "rule-10", ""},
		{"by alias", "!rule ten", "rule-10", ""},
		{"by the parent's alias", "!r x", "rule-10", ""},
		{"an alias joins as typed", "!r 10", "rule", "10"},
		{"another case", "!RULE TEN", "rule-10", ""},
		{"more text", "!rule 10  please  read ", "rule-10", "please  read"},
		{"several spaces", "!rule   10", "rule-10", ""},
		{"a new line", "!rule\n10\nplease", "rule-10", "please"},
		{"one level", "!rule 10 b", "rule-10", "b"},
		{"the child as parent", "!rule-10 b", "rule-10-b", ""},
		{"unknown child", "!rule 11 please", "rule", "11 please"},
		{"no word", "!rule", "rule", ""},
		{"unknown parent", "!faq 1", "", ""},
		{"in full", "!rule-10 x", "rule-10", "x"},
		{"in one word", "!rule10 x", "rule-10", "x"},
		{"composed", "!größe e\u0301", "größe-é", ""},
		{"longest name", "!b " + long, "b-" + long, ""},
		{"over a name's length", "!b " + long + "a", "b", long + "a"},
	} {
		if tag, args := calledBy(t, m, "! ?", tt.content); tag != tt.tag || args != tt.args {
			t.Errorf("%s: %q calls %q with %q, want %q with %q", tt.name, tt.content, tag, args, tt.tag, tt.args)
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
			if _, _, ok := m.called(t.Context(), dm, m.prefixes.Of(setting)); ok {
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

// TestStepChild: the child answers with its text, its count, its deletion and the rest as {args}.
func TestStepChild(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	parent := e.createWith("rule", "Rules: {args}", Options{DeleteCall: true})
	child := e.create("rule-10", "Ten: {args}", "rule-ten")
	e.set.change(func(s *Settings) { s.Cooldown = 0 })
	e.start()
	for _, content := range []string{"!rule 10", "!rule TEN and more", "!rule 11 please"} {
		if v := e.step(chanA, content); v != core.Claim {
			t.Errorf("%q: verdict %v, want claim", content, v)
		}
		e.settle()
	}
	if got, want := contents(e), []string{"Ten: ", "Ten: and more", "Rules: 11 please"}; !slices.Equal(got, want) {
		t.Errorf("sent %q, want %q", got, want)
	}
	p, _ := e.tag(parent)
	c, _ := e.tag(child)
	if p.Uses != 1 || c.Uses != 2 {
		t.Errorf("uses: parent %d, child %d; want 1 and 2", p.Uses, c.Uses)
	}
	if got := methods(e); len(got) != 4 || !strings.HasPrefix(got[3], discordtest.MethodDeleteMessage) {
		t.Errorf("calls %q, want only the parent's call deleted", got)
	}
	e.m.EnterShadow()
	e.step(chanA, "!rule 10")
	if !strings.Contains(e.logs.String(), `msg="would answer tag" module=tags tag=rule-10`) {
		t.Errorf("Shadow doesn't name the child:\n%s", e.logs)
	}
}

// TestStepChildForbidden: a child the caller may not use is an unknown word: the parent answers as
// without it. A parent they may not use is an unknown name, whatever follows it.
func TestStepChildForbidden(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	staff := Options{AllowedRoles: []snowflake.ID{staffRole}}
	e.create("rule", "Rules: {args}")
	e.createWith("rule-10", "Ten", staff)
	e.createWith("staff", "Staff", staff)
	e.create("staff-list", "List")
	e.set.change(func(s *Settings) { s.Cooldown = 0 })
	e.start()
	asStaff := msgOpts{author: staffID, roles: []snowflake.ID{staffRole}}
	for _, tt := range []struct {
		content string
		o       msgOpts
		want    core.Verdict
	}{
		{"!rule 10 x", msgOpts{}, core.Claim},
		{"!staff list", msgOpts{}, core.Pass},
		{"!rule 10 x", asStaff, core.Claim},
		{"!staff list", asStaff, core.Claim},
	} {
		if v := e.step(chanA, tt.content, tt.o); v != tt.want {
			t.Errorf("%q by %d: verdict %v, want %v", tt.content, tt.o.author, v, tt.want)
		}
		e.settle()
	}
	if got, want := contents(e), []string{"Rules: 10 x", "Ten", "List"}; !slices.Equal(got, want) {
		t.Errorf("sent %q, want %q", got, want)
	}
}

// TestStepTaken: a name another feature took, as set now, is an unknown name: the tag's own, an alias
// and the two-word form, in any case. The tag's other names and /tag still answer, and health names
// each clash.
func TestStepTaken(t *testing.T) {
	t.Parallel()
	taken := []string{"CF", "nope", "rule-10", "cafe\u0301", "mute"}
	e := newCmdEnv(t, envOpts{taken: func() []string { return taken }})
	e.create("cf", "Cloudflare", "cloudflare")
	e.create("quiet", "Quiet", "mute")
	e.create("rule", "Rules: {args}")
	e.create("rule-10", "Ten")
	e.create("caf\u00e9", "Coffee")
	e.set.change(func(s *Settings) { s.Cooldown = 0 })
	e.start()
	for _, tt := range []struct {
		content string
		want    core.Verdict
	}{
		{"!cf", core.Pass},
		{"!Cf x", core.Pass},
		{"!cloudflare", core.Claim},
		{"!mute", core.Pass},
		{"!quiet", core.Claim},
		{"!rule 10", core.Claim},
		{"!rule-10", core.Pass},
		{"!caf\u00e9", core.Pass},
	} {
		if v := e.step(chanA, tt.content); v != tt.want {
			t.Errorf("%q: verdict %v, want %v", tt.content, v, tt.want)
		}
		e.settle()
	}
	if got, want := contents(e.env), []string{"Cloudflare", "Quiet", "Rules: 10"}; !slices.Equal(got, want) {
		t.Errorf("sent %q, want %q", got, want)
	}
	if mc, _ := message(t, only(t, e.tagCmd("cf", memberID, permsSend, chanB))); mc.Content != "Cloudflare" {
		t.Errorf("/tag answered %q", mc.Content)
	}
	h := e.m.Health(t.Context())
	if got, want := healthtest.Problems(&h), "CF: also a saved timeout; rule-10: also a saved timeout; cafe\u0301: also a saved timeout; mute: also a saved timeout"; got != want {
		t.Errorf("problems %q, want %q", got, want)
	}
	for i := range h.Problems {
		if h.Problems[i].State != core.StateDegraded || !reflect.DeepEqual(h.Problems[i].Fix, core.FixSetting("other", "names")) {
			t.Errorf("problem %+v", h.Problems[i])
		}
	}
	taken = nil
	if v := e.step(chanA, "!cf"); v != core.Claim {
		t.Errorf("name given back: verdict %v, want claim", v)
	}
	e.settle()
	if h := e.m.Health(t.Context()); len(h.Problems) != 0 {
		t.Errorf("problems %+v", h.Problems)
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
