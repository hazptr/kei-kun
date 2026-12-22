package autoresp

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
)

// compiled is compile, failing tb when it refuses.
func compiled(tb testing.TB, kind Match, pattern string, ignoreCase bool) matcher {
	tb.Helper()
	m, msg := compile(kind, pattern, ignoreCase)
	if refused(msg) {
		tb.Fatalf("compile(%s, %q): %s", kind, pattern, msg.English())
	}
	return m
}

func TestMatch(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		kind       Match
		pattern    string
		ignoreCase bool
		message    string
		want       bool
	}{
		{MatchExact, "hello", false, "hello", true},
		{MatchExact, " hello ", false, "\n hello\t", true}, // surrounding space aside, on both sides
		{MatchExact, "hello", false, "hello there", false},
		{MatchExact, "hello", false, "Hello", false},
		{MatchExact, "HeLLo", true, "hEllO", true},
		{MatchExact, "two words", false, "two  words", false},

		{MatchStartsWith, "how do i", true, "How do I install it?", true},
		{MatchStartsWith, "how do i", false, "How do I install it?", false},
		{MatchStartsWith, "how", false, "so how", false},
		{MatchStartsWith, "how", false, " how", false},
		{MatchStartsWith, "how", false, "however", true},

		{MatchContains, "err", false, "an error", true},
		{MatchContains, "ERR", true, "an error", true},
		{MatchContains, "ERR", false, "an error", false},
		{MatchContains, "a.c", false, "abc", false}, // never a pattern

		{MatchWord, "cat", false, "a cat sat", true},
		{MatchWord, "cat", false, "cat", true},
		{MatchWord, "cat", false, "(cat)", true},
		{MatchWord, "cat", false, "concat", false},
		{MatchWord, "cat", false, "cats", false},
		{MatchWord, "cat", false, "cat_1", false},
		{MatchWord, "cat", false, "cat2", false},
		{MatchWord, "cat", false, "cats, then a cat", true}, // a later occurrence
		{MatchWord, "CAT", true, "a cat", true},
		{MatchWord, "a a", false, "xa a a", true}, // overlapping occurrences
		{MatchWord, "c++", false, "use c++!", true},
		{MatchWord, "two words", false, "in two words.", true},

		// Boundaries in other scripts: \b in RE2 knows ASCII only.
		{MatchWord, "été", false, "un été chaud", true},
		{MatchWord, "t", false, "été", false},
		{MatchWord, "привет", true, "Привет, мир", true},
		{MatchWord, "привет", true, "приветик", false},
		{MatchWord, "漫画", false, "「漫画」", true},
		{MatchWord, "漫画", false, "漫画家", false},
		{MatchWord, "x", false, "x٣", false}, // an Arabic digit

		// Folding is Unicode's simple one, as RE2's.
		{MatchContains, "ÉCOLE", true, "l'école", true},
		{MatchContains, "σας", true, "ΣΑΣ", true},
		{MatchContains, "ı", true, "I", false}, // Turkish dotless i has no simple folding
		{MatchContains, "k", true, "\u212a", true},
		{MatchContains, "straße", true, "STRASSE", false}, // full folding, not simple

		// U+0345 is a variant of iota, and no letter.
		{MatchWord, "κα", true, "και", false},
		{MatchWord, "κα", true, "ικα", false},
		{MatchWord, "και", true, "ΚΑΙ", true},
		{MatchContains, "ι", true, "\u0345", true},

		// Typed with a space around it, a word is the word.
		{MatchWord, " cat ", false, "a cat.", true},
		{MatchWord, " cat ", false, "concat", false},

		// NFC: composed and decomposed text match each other.
		{MatchExact, "caf\u00e9", false, "cafe\u0301", true},
		{MatchExact, "cafe\u0301", false, "caf\u00e9", true},
		{MatchWord, "cafe\u0301", true, "CAF\u00c9!", true},
		{MatchRegex, "^caf\u00e9$", false, "cafe\u0301", true},

		{MatchRegex, `v(\d+)`, false, "on v12", true},
		{MatchRegex, `V(\d+)`, false, "on v12", false},
		{MatchRegex, `V(\d+)`, true, "on v12", true},
		{MatchRegex, `foo|BAR`, true, "a bar", true}, // the flag covers every branch
		{MatchRegex, `^b`, false, "a\nb", false},
		{MatchRegex, `(?m)^b`, false, "a\nb", true},
	} {
		t.Run(fmt.Sprintf("%s %q in %q", tt.kind, tt.pattern, tt.message), func(t *testing.T) {
			t.Parallel()
			m := compiled(t, tt.kind, tt.pattern, tt.ignoreCase)
			s := newSubject(tt.message)
			if got := m.match(&s); got != tt.want {
				t.Errorf("match = %v, want %v (ignore case %v)", got, tt.want, tt.ignoreCase)
			}
		})
	}
}

func TestCompileRefusals(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		kind    Match
		pattern string
		want    core.Msg
	}{
		{"unknown type", "glob", "x", msgTypeInvalid()},
		{"no type", "", "x", msgTypeInvalid()},
		{"empty", MatchContains, "", msgPatternEmpty()},
		{"blank", MatchRegex, " \n", msgPatternEmpty()},
		{"unclosed group", MatchRegex, "(a", msgPatternInvalid("missing closing ): (a")},
		{"lookahead", MatchRegex, "a(?=b)", msgPatternInvalid("invalid or unsupported Perl syntax: (?=")},
		{"negative lookbehind", MatchRegex, "(?<!a)b", msgPatternInvalid("invalid named capture: (?<!a)b")},
		{"backreference", MatchRegex, `(a)\1`, msgPatternInvalid(`invalid escape sequence: \1`)},
		{"repeat over RE2's own cap", MatchRegex, "a{1001}", msgPatternInvalid("invalid repeat count: {1001}")},
		{"matches empty", MatchRegex, "a*", msgPatternMatchesEmpty()},
		{"optional group", MatchRegex, "(hello)?", msgPatternMatchesEmpty()},
		{"group user", MatchRegex, "(?P<user>a)", msgGroupReserved("user")},
		{"group mention", MatchRegex, "(?<mention>a)", msgGroupReserved("mention")},
		{"group by number", MatchRegex, "(?P<1>a)", msgGroupNumber("1")},
		{"group by a longer number", MatchRegex, "(a)(?<12>b)", msgGroupNumber("12")},
		{"group channel", MatchRegex, "(a)(?P<channel>b)", msgGroupReserved("channel")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			for _, ignoreCase := range []bool{false, true} {
				if _, got := compile(tt.kind, tt.pattern, ignoreCase); got.English() != tt.want.English() || got.ID != tt.want.ID {
					t.Errorf("ignore case %v: %q, want %q", ignoreCase, got.English(), tt.want.English())
				}
			}
		})
	}
	// The groups' own names may differ from the reserved ones in case.
	compiled(t, MatchRegex, "(?P<User>a)", false)
	compiled(t, MatchRegex, "(?P<v1>a)", false)
}

// TestFoldKeepsWords: folding never turns a letter or digit into a mark or back, which would move
// a word's ends; U+0345 itself becomes the letter it is a variant of.
func TestFoldKeepsWords(t *testing.T) {
	t.Parallel()
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if !utf8.ValidRune(r) || r == iotaMark {
			continue
		}
		f, _ := utf8.DecodeRuneInString(fold(string(r)))
		if wordRune(r) != wordRune(f) {
			t.Errorf("%U folds to %U", r, f)
		}
	}
}

// TestRegexReadsSampleOnly: NFC makes this text three times as long; a regex reads the first
// MaxSample characters of it, a literal all.
func TestRegexReadsSampleOnly(t *testing.T) {
	t.Parallel()
	s := newSubject(strings.Repeat("\ufb2c", MaxSample-1) + "é")
	if n := utf8.RuneCountInString(s.text); n != 3*(MaxSample-1)+1 {
		t.Fatalf("%d characters after NFC", n)
	}
	all := compiled(t, MatchRegex, `(?s)^.+$`, false)
	c := all.captures(&s)
	if v, _ := c.lookup("0"); !all.match(&s) || utf8.RuneCountInString(v) != MaxSample {
		t.Errorf("the regex read %d characters", utf8.RuneCountInString(v))
	}
	end, lit := compiled(t, MatchRegex, "é", false), compiled(t, MatchContains, "é", false)
	if end.match(&s) || !lit.match(&s) {
		t.Errorf("past the limit: regex %v, literal %v", end.match(&s), lit.match(&s))
	}
	whole := newSubject(strings.Repeat("é", MaxSample))
	if whole.head != whole.text {
		t.Error("a message of MaxSample characters was cut")
	}
}

func TestCompileInstructionCap(t *testing.T) {
	t.Parallel()
	m := compiled(t, MatchRegex, "a{900}", false)
	if m.insts < 900 || m.insts > maxInsts {
		t.Errorf("a{900}: %d instructions", m.insts)
	}
	if _, msg := compile(MatchRegex, "a{1000}", false); msg.ID != msgPatternComplex(0, 0).ID {
		t.Errorf("a{1000}: %q", msg.English())
	}
}

func TestCaptures(t *testing.T) {
	t.Parallel()
	m := compiled(t, MatchRegex, `(?P<app>\w+) v(\d+)(?:-(beta))?`, false)
	s := newSubject("get kei v12 now")
	c := m.captures(&s)
	for key, want := range map[string]string{"0": "kei v12", "1": "kei", "app": "kei", "2": "12", "3": ""} {
		if v, ok := c.lookup(key); !ok || v != want {
			t.Errorf("{%s} = %q, %v; want %q", key, v, ok, want)
		}
	}
	for _, key := range []string{"4", "9", "10", "App", "", "-1", "beta"} {
		if v, ok := c.lookup(key); ok {
			t.Errorf("{%s} = %q, want no such group", key, v)
		}
	}
	if _, took := c.value(3); took {
		t.Error("group 3 took part")
	}
	lit := compiled(t, MatchContains, "kei", false)
	c = lit.captures(&s)
	if v, ok := c.lookup("0"); ok || c.groups() != 0 {
		t.Errorf("a literal captured %q", v)
	}
}

func TestAllowed(t *testing.T) {
	t.Parallel()
	in := func(ids ...snowflake.ID) []snowflake.ID { return ids }
	inA := place{channel: chanA, known: true}
	inThread := place{channel: threadA, parent: chanA, known: true}
	inUnknown := place{channel: unknown}
	byMod := place{channel: chanA, known: true, roles: in(exemptRole, modRole)}
	for _, tt := range []struct {
		name          string
		onlyIn, notIn []snowflake.ID
		notFor        []snowflake.ID
		at            place
		want          bool
	}{
		{"no lists", nil, nil, nil, inA, true},
		{"no lists, uncached", nil, nil, nil, inUnknown, true},
		{"only-in", in(chanA), nil, nil, inA, true},
		{"only-in another", in(chanB), nil, nil, inA, false},
		{"only-in, thread of it", in(chanA), nil, nil, inThread, true},
		{"only-in the thread", in(threadA), nil, nil, inThread, true},
		{"only-in the thread, parent", in(threadA), nil, nil, inA, false},
		{"not-in", nil, in(chanA), nil, inA, false},
		{"not-in another", nil, in(chanB), nil, inA, true},
		{"not-in, thread of it", nil, in(chanA), nil, inThread, false},
		{"not-in wins", in(chanA), in(chanA), nil, inA, false},
		{"not-in the parent wins over the thread", in(threadA), in(chanA), nil, inThread, false},
		{"only-in the parent, not in the thread", in(chanA), in(threadA), nil, inThread, false},
		{"not-in, uncached", nil, in(chanB), nil, inUnknown, false},
		{"only-in, uncached", in(chanB), nil, nil, inUnknown, false},
		{"not for a role of the author", nil, nil, in(staffRole, modRole), byMod, false},
		{"not for another role", nil, nil, in(staffRole), byMod, true},
		{"not for the role, only-in the channel", in(chanA), nil, in(modRole), byMod, false},
		{"not for a role, author without roles", nil, nil, in(modRole), inA, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := rule{onlyIn: tt.onlyIn, notIn: tt.notIn, notFor: tt.notFor}
			if got := r.allowed(tt.at); got != tt.want {
				t.Errorf("allowed = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestFindOrder: by match type, the oldest first within one; a rule that is disabled or not
// allowed in the channel gives way to the next.
func TestFindOrder(t *testing.T) {
	t.Parallel()
	mk := func(id int64, kind Match, pattern string) stored {
		return stored{ID: id, fields: fields{
			Name: fmt.Sprintf("%s %d", kind, id), MatchType: kind, Pattern: pattern, Response: "x", Enabled: true,
		}}
	}
	rows := []stored{
		mk(1, MatchRegex, "help"), mk(2, MatchContains, "help"), mk(3, MatchWord, "help"), mk(4, MatchStartsWith, "help"),
		mk(5, MatchExact, "help"), mk(6, MatchExact, "help"),
	}
	find := func(rows []stored, text string) string {
		s := newSubject(text)
		if r := build(rows).find(&s, place{channel: chanA, known: true}); r != nil {
			return r.name
		}
		return ""
	}
	for text, want := range map[string]string{
		"help": "exact 5", "help me": "starts_with 4", "please help": "word 3", "unhelpful": "contains 2", "hi": "",
	} {
		if got := find(rows, text); got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
	off := slices.Clone(rows)
	off[4].Enabled = false
	off[5].NotIn = []snowflake.ID{chanA}
	if got := find(off, "help"); got != "starts_with 4" {
		t.Errorf("with the exact rules out: %q", got)
	}
	off[0].Pattern = "(" // stored before a check refused it
	set := build(off)
	if !slices.Equal(set.bad, []string{"regex 1"}) || set.total != 6 || len(set.rules) != 4 {
		t.Errorf("bad %q, total %d, %d rules", set.bad, set.total, len(set.rules))
	}
}

// benchRules are 200 enabled rules, the most a server may have, none matching the benchmark's
// messages: 40 of each type, the regexes within the total instruction cap.
func benchRules(tb testing.TB) *ruleset {
	tb.Helper()
	rows := make([]stored, 0, MaxRules)
	for i := range MaxRules {
		kind := matchOrder()[i%5]
		pattern := fmt.Sprintf("some trigger phrase %d", i)
		if kind == MatchRegex {
			pattern = fmt.Sprintf(`(?:how|where) (?:do|can) (?:i|we) (?P<verb>\w+) (?:the )?extension%d (\d{1,3})`, i)
		}
		rows = append(rows, stored{ID: int64(i + 1), fields: fields{
			Name: fmt.Sprint(i), MatchType: kind, Pattern: pattern, IgnoreCase: true, Response: "x", Enabled: true,
			NotIn: []snowflake.ID{chanB},
		}})
	}
	set := build(rows)
	total := 0
	for _, r := range set.rules {
		total += r.insts
	}
	if len(set.rules) != MaxRules || total > maxTotalInsts {
		tb.Fatalf("%d rules, %d instructions", len(set.rules), total)
	}
	return set
}

// benchMessages are the benchmark's messages by name.
func benchMessages() map[string]string {
	const line = "How do I update the reader so that some pages load in the right order? "
	return map[string]string{
		"normal": line,
		"4000":   strings.Repeat(line, MaxSample/len(line)+1)[:MaxSample],
	}
}
