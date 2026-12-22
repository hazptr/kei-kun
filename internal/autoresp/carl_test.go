package autoresp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/carl"
	"github.com/hazptr/kei-kun/internal/discordtest"
)

// carlObj is a JSON object of a synthetic Carl export.
type carlObj map[string]any

// carlFile is a dashboard snapshot with triggers, on a server with the harness's roles (Staff,
// "\u200eHelper", Exempt) and channels (general, support).
func carlFile(tb testing.TB, triggers ...carlObj) []byte {
	tb.Helper()
	return carlFileWith(tb, carlObj{}, triggers...)
}

// carlFileWith is carlFile with further members of the triggers body.
func carlFileWith(tb testing.TB, extra carlObj, triggers ...carlObj) []byte {
	tb.Helper()
	body := carlObj{
		"triggers": triggers,
		"guild_roles": []carlObj{
			{"id": discordtest.GuildID.String(), "name": "@everyone"},
			{"id": staffRole.String(), "name": "Staff"},
			{"id": modRole.String(), "name": "\u200eHelper"},
			{"id": exemptRole.String(), "name": "Exempt"},
		},
		"channels":         []carlObj{{"id": chanA.String(), "name": "general"}, {"id": chanB.String(), "name": "support"}},
		"ignored_channels": []string{},
	}
	for k, v := range extra {
		body[k] = v
	}
	b, err := json.Marshal(carlObj{"endpoints": carlObj{"triggers": carlObj{"status": 200, "body": body}}})
	if err != nil {
		tb.Fatal(err)
	}
	return b
}

// carlTrig is a trigger as Carl exports one, with extra's members over the defaults.
func carlTrig(matchType int, text, response string, extra carlObj) carlObj {
	t := carlObj{
		"trigger": text, "response": response, "match_type": matchType, "embed": "{}", "channel": nil, "specific_channel": nil,
		"channel_wl": []string{}, "channel_bl": []string{}, "role_wl": nil, "role_bl": nil, "roles_wl": []string{}, "roles_bl": nil,
	}
	for k, v := range extra {
		t[k] = v
	}
	return t
}

// readOne reads a file of one trigger.
func readOne(tb testing.TB, file []byte) imported {
	tb.Helper()
	got, warnings, err := readCarl(tb.Context(), file, discordtest.GuildID)
	if err != nil || len(got) != 1 || len(warnings) != 0 {
		tb.Fatalf("readCarl = %+v, %q, %v", got, warnings, err)
	}
	return got[0]
}

func TestCarlMatchTypes(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		typ     int
		text    string
		extra   carlObj
		want    Match
		matches []string
		not     []string
		skip    string
	}{
		{"contains", 1, "guide", nil, MatchContains, []string{"the GUIDEs"}, []string{"guid"}, ""},
		{"strict", 2, "guide", nil, MatchWord, []string{"a Guide!"}, []string{"guides"}, ""},
		{"channel", 3, "guide", carlObj{"specific_channel": chanA.String()}, MatchContains, []string{"GUIDEs"}, []string{"x"}, ""},
		{"exact", 4, "guide", nil, MatchExact, []string{" GUIDE "}, []string{"a guide"}, ""},
		{"starts with", 5, "guide", nil, MatchStartsWith, []string{"Guides here"}, []string{"a guide"}, ""},
		{"ends with", 6, "guide (v1.0)?", nil, MatchRegex, []string{"a GUIDE (v1.0)?", "guide (v1.0)? \n"}, []string{"guide (v1.0)? x", "guide v1x0"}, ""},
		{"ends with, decomposed", 6, "cafe\u0301", nil, MatchRegex, []string{"a caf\u00e9", "cafe\u0301"}, []string{"cafe"}, ""},
		{"regex", 7, `^(a|b)\d+$`, nil, MatchRegex, []string{"A12"}, []string{"c1", "xa1"}, ""},
		{"regex RE2 refuses", 7, `guide(?=s)`, nil, "", nil, nil, "(?="},
		{"regex matching anything", 7, `.*`, nil, "", nil, nil, "empty"},
		{"role", 8, "", nil, "", nil, nil, "role trigger"},
		{"unknown", 9, "guide", nil, "", nil, nil, "match type 9 unknown"},
		{"none", 1, "guide", carlObj{"match_type": nil}, "", nil, nil, "match type missing"},
		{"a string", 1, "guide", carlObj{"match_type": "1"}, "", nil, nil, "match type unreadable: 1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if c.typ == 8 {
				c.text = "role change"
			}
			im := readOne(t, carlFile(t, carlTrig(c.typ, c.text, "See the guide", c.extra)))
			f, bad := clean(&im.rule, discordtest.GuildID)
			reasons := strings.Join(im.skip, "; ")
			if len(im.skip) == 0 && len(bad) > 0 {
				reasons = bad.english()
			}
			if c.skip != "" {
				if !strings.Contains(reasons, c.skip) {
					t.Errorf("skipped for %q, want %q", reasons, c.skip)
				}
				return
			}
			if reasons != "" || len(im.off) != 0 || !f.Enabled || f.MatchType != c.want || !f.IgnoreCase {
				t.Fatalf("rule %+v, refused %q, off %q", f, reasons, im.off)
			}
			m, _ := compile(f.MatchType, f.Pattern, f.IgnoreCase)
			for want, texts := range map[bool][]string{true: c.matches, false: c.not} {
				for _, text := range texts {
					if s := newSubject(text); m.match(&s) != want {
						t.Errorf("%q matches %q = %v", f.Pattern, text, !want)
					}
				}
			}
		})
	}
}

// Where and for whom a rule answers: what carries over, and what switches it off instead of
// widening it.
func TestCarlPlacesAndRoles(t *testing.T) {
	t.Parallel()
	a, b, gone := chanA.String(), chanB.String(), "1215000000000000999"
	none := []snowflake.ID{}
	for _, c := range []struct {
		name                 string
		typ                  int
		response             string
		extra, body          carlObj
		onlyIn, notIn, roles []snowflake.ID
		off                  string // a part of the reasons; "": on
	}{
		{"plain", 1, "x", nil, nil, none, none, none, ""},
		{"allow-list", 1, "x", carlObj{"channel_wl": []string{a, b}}, nil, []snowflake.ID{chanA, chanB}, none, none, ""},
		{"deny list", 1, "x", carlObj{"channel_bl": []string{b}}, nil, none, []snowflake.ID{chanB}, none, ""},
		{"allow-list, one gone", 1, "x", carlObj{"channel_wl": []string{gone, a}}, nil, []snowflake.ID{chanA}, none, none, ""},
		{"allow-list, all gone", 1, "x", carlObj{"channel_wl": []string{gone}}, nil, none, none, none, "only in: unknown channel " + gone},
		{"deny list, one gone", 1, "x", carlObj{"channel_bl": []string{a, gone}}, nil, none, []snowflake.ID{chanA}, none, "not in: unknown channel " + gone},
		{"ignored on the server", 1, "x", nil, carlObj{"ignored_channels": []string{a}}, none, []snowflake.ID{chanA}, none, ""},
		{"a member ignored", 1, "x", nil, carlObj{"ignored_channels": []string{gone}}, none, none, none, "ignored on the whole server"},
		{
			"channel trigger", 3, "x",
			carlObj{"specific_channel": a, "channel_wl": []string{b}, "channel_bl": []string{gone}},
			carlObj{"ignored_channels": []string{a}},
			[]snowflake.ID{chanA},
			none, none, "",
		},
		{"channel trigger, gone", 3, "x", carlObj{"specific_channel": gone}, nil, none, none, none, "unknown channel"},
		{"channel trigger, none", 3, "x", nil, nil, none, none, none, "its channel is missing"},
		{"another type with a channel", 1, "x", carlObj{"specific_channel": a}, nil, none, none, none, "limited to one channel"},
		{"answers elsewhere", 1, "x", carlObj{"channel": a}, nil, none, none, none, "another channel"},
		{"role deny lists", 1, "x", carlObj{"role_bl": staffRole.String(), "roles_bl": []string{modRole.String()}}, nil, none, none, []snowflake.ID{staffRole, modRole}, ""},
		{"role deny list, gone", 1, "x", carlObj{"roles_bl": []string{gone}}, nil, none, none, none, "unknown role " + gone},
		{"role allow-list", 1, "x", carlObj{"roles_wl": []string{staffRole.String()}}, nil, none, none, none, "only some roles"},
		{"role allow-list, older name", 1, "x", carlObj{"role_wl": []string{staffRole.String()}}, nil, none, none, none, "only some roles"},
		{"blacklist", 1, "{blacklist:Staff,Helper} x", nil, nil, none, none, []snowflake.ID{staffRole, modRole}, ""},
		{"blacklist, invisible character", 1, "{blacklist:\u200eStaff,\u200eHelper}x", nil, nil, none, none, []snowflake.ID{staffRole, modRole}, ""},
		{"blacklist, IDs and a channel", 1, "{blacklist(no):<@&" + staffRole.String() + ">,support}x", nil, nil, none, []snowflake.ID{chanB}, []snowflake.ID{staffRole}, ""},
		{"blacklist, unknown role", 1, "{blacklist:Staff,Nobody}x", nil, nil, none, none, []snowflake.ID{staffRole}, `{blacklist}: unknown role or channel "Nobody"`},
		{"require", 1, "{require:Staff}x", nil, nil, none, none, none, "{require}: no equivalent: Staff"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			im := readOne(t, carlFileWith(t, c.body, carlTrig(c.typ, "guide", c.response, c.extra)))
			f, bad := clean(&im.rule, discordtest.GuildID)
			if len(im.skip) != 0 || len(bad) != 0 || f.Response != "x" {
				t.Fatalf("rule %+v skipped for %q, refused %v", f, im.skip, bad)
			}
			if !slices.Equal(f.OnlyIn, c.onlyIn) || !slices.Equal(f.NotIn, c.notIn) || !slices.Equal(f.NotForRoles, c.roles) {
				t.Errorf("only in %v, not in %v, not for %v", f.OnlyIn, f.NotIn, f.NotForRoles)
			}
			off := strings.Join(im.off, "; ")
			if f.Enabled != (c.off == "") || f.Enabled != (off == "") || !strings.Contains(off, c.off) {
				t.Errorf("enabled %v, off for %q, want %q", f.Enabled, off, c.off)
			}
		})
	}
}

// ids are n IDs from first up, as numbers and as the export's strings.
func ids(first snowflake.ID, n int) (list []snowflake.ID, text []string) {
	for i := range n {
		id := first + snowflake.ID(i)
		list, text = append(list, id), append(text, id.String())
	}
	return list, text
}

// listed are roles or channels named "n<i>", with extra's members.
func listed(text []string, extra carlObj) []carlObj {
	out := make([]carlObj, len(text))
	for i, id := range text {
		out[i] = carlObj{"id": id, "name": fmt.Sprintf("n%d", i)}
		for k, v := range extra {
			out[i][k] = v
		}
	}
	return out
}

// An imported rule never answers where or whom its trigger didn't, without being switched off.
func TestCarlNeverWider(t *testing.T) {
	t.Parallel()
	const cat, empty = snowflake.ID(1215000000000000900), snowflake.ID(1215000000000000901)
	named := func(id snowflake.ID, name string, extra carlObj) carlObj {
		o := carlObj{"id": id.String(), "name": name}
		for k, v := range extra {
			o[k] = v
		}
		return o
	}
	twins := carlObj{
		"guild_roles": []carlObj{named(discordtest.GuildID, "@everyone", nil), named(staffRole, "helper", nil), named(modRole, "Helper", nil), named(exemptRole, "news", nil)},
		"channels": []carlObj{
			named(cat, "Lounge", carlObj{"type": 4, "parent_id": nil}), named(empty, "Attic", carlObj{"type": 4}),
			named(chanA, "news", carlObj{"type": 0, "parent_id": cat.String()}), named(chanB, "News", carlObj{"type": 5, "parent_id": cat.String()}),
			named(hidden, "other", carlObj{"type": 0}),
		},
	}
	with := func(k string, v any) carlObj {
		out := carlObj{k: v}
		for a, b := range twins {
			out[a] = b
		}
		return out
	}
	many, manyText := ids(1215000000000001000, MaxChannels+1)
	big := carlObj{
		"guild_roles": listed(manyText, nil),
		"channels":    append(listed(manyText, carlObj{"type": 0, "parent_id": cat.String()}), named(cat, "Lounge", carlObj{"type": 4})),
	}
	bigIgnored := carlObj{"guild_roles": big["guild_roles"], "channels": big["channels"], "ignored_channels": manyText}
	none := []snowflake.ID{}
	both := []snowflake.ID{chanA, chanB}
	nothing := carlObj{"guild_roles": nil, "channels": nil}
	for _, c := range []struct {
		name                 string
		typ                  int
		response             string
		extra, body          carlObj
		onlyIn, notIn, roles []snowflake.ID
		off, note            string // a part of the reasons and of the notes
	}{
		{"two roles", 1, "{blacklist:HELPER}x", nil, twins, none, none, []snowflake.ID{staffRole, modRole}, "", ""},
		{"two roles, one exactly", 1, "{blacklist:helper}x", nil, twins, none, none, []snowflake.ID{staffRole, modRole}, "", ""},
		{"a role and two channels", 1, "{blacklist:News}x", nil, twins, none, both, []snowflake.ID{exemptRole}, "", `"News" is a role and a channel`},
		{"a role, a channel in another case", 1, "{blacklist:news}x", nil, twins, none, []snowflake.ID{chanA}, []snowflake.ID{exemptRole}, "", `"news" read as the role`},
		{"a category's name", 1, "{blacklist:Lounge}x", nil, twins, none, none, none, `unknown role or channel "Lounge"`, ""},
		{"deny list category", 1, "x", carlObj{"channel_bl": []string{cat.String()}}, twins, none, both, none, "", ""},
		{"allow-list category", 1, "x", carlObj{"channel_wl": []string{cat.String()}}, twins, both, none, none, "", ""},
		{"ignored category", 1, "x", nil, with("ignored_channels", []string{cat.String()}), none, both, none, "", ""},
		{"empty category, deny list", 1, "x", carlObj{"channel_bl": []string{empty.String()}}, twins, none, none, none, "has no channels", ""},
		{"empty category, allow-list", 1, "x", carlObj{"channel_wl": []string{empty.String()}}, twins, none, none, none, "has no channels", ""},
		{"bare ID, nothing listed", 1, "{blacklist:" + staffRole.String() + "}x", nil, nothing, none, none, none, "the file lists no roles and channels", ""},
		{"role mention, nothing listed", 1, "{blacklist:<@&" + staffRole.String() + ">}x", nil, nothing, none, none, []snowflake.ID{staffRole}, "", ""},
		{"channel, nothing listed", 1, "x", carlObj{"channel_bl": []string{chanA.String()}}, nothing, none, none, none, "unknown channel", ""},
		{"everyone", 1, "{blacklist:@everyone,helper}x", nil, twins, none, none, []snowflake.ID{staffRole, modRole}, "@everyone", ""},
		{"everyone in the deny list", 1, "x", carlObj{"roles_bl": []string{discordtest.GuildID.String()}}, twins, none, none, none, "@everyone", ""},
		{"allow-list over the limit", 1, "x", carlObj{"channel_wl": manyText}, big, many[:MaxChannels], none, none, "", "only in: over 25 channels"},
		{"deny list over the limit", 1, "x", carlObj{"channel_bl": manyText}, big, none, many[:MaxChannels], none, "not in: over 25 channels", ""},
		{"category over the limit", 1, "x", carlObj{"channel_bl": []string{cat.String()}}, big, none, many[:MaxChannels], none, "not in: over 25 channels", ""},
		{"ignored over the limit", 1, "x", nil, bigIgnored, none, many[:MaxChannels], none, "not in: over 25 channels", ""},
		{"roles over the limit", 1, "x", carlObj{"roles_bl": manyText}, big, none, none, many[:MaxRoles], "not for roles: over 25 roles", ""},
		{"channel trigger, ignored channel", 3, "x", carlObj{"specific_channel": chanA.String()}, with("ignored_channels", []string{chanA.String()}), []snowflake.ID{chanA}, none, none, "", "ignored on the whole server"},
		{"channel trigger, ignored member", 3, "x", carlObj{"specific_channel": chanA.String()}, with("ignored_channels", []string{memberID.String()}), []snowflake.ID{chanA}, none, none, "ignored on the whole server", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			im := readOne(t, carlFileWith(t, c.body, carlTrig(c.typ, "guide", c.response, c.extra)))
			f, bad := clean(&im.rule, discordtest.GuildID)
			if len(im.skip) != 0 || len(bad) != 0 {
				t.Fatalf("skipped for %q, refused %v", im.skip, bad)
			}
			if !slices.Equal(f.OnlyIn, c.onlyIn) || !slices.Equal(f.NotIn, c.notIn) || !slices.Equal(f.NotForRoles, c.roles) {
				t.Errorf("only in %v, not in %v, not for %v", f.OnlyIn, f.NotIn, f.NotForRoles)
			}
			off, notes := strings.Join(im.off, "; "), strings.Join(im.translated, "; ")
			if f.Enabled != (c.off == "") || f.Enabled != (off == "") || !strings.Contains(off, c.off) || !strings.Contains(notes, c.note) {
				t.Errorf("enabled %v, off for %q, notes %q", f.Enabled, off, notes)
			}
		})
	}
}

func TestCarlEmptyRequire(t *testing.T) {
	t.Parallel()
	im := readOne(t, carlFile(t, carlTrig(1, "guide", "{require:}x", nil)))
	if !slices.Equal(im.off, []string{"{require}: no equivalent"}) {
		t.Errorf("off for %q", im.off)
	}
}

// What a hostile file can make the reader do is bounded.
func TestCarlLimits(t *testing.T) {
	t.Parallel()
	triggers := make([]carlObj, maxTriggers+5)
	for i := range triggers {
		triggers[i] = carlTrig(1, "guide", "x", nil)
	}
	file := carlFile(t, triggers...)
	got, warnings, err := readCarl(t.Context(), file, discordtest.GuildID)
	if err != nil || len(got) != maxTriggers || !slices.Equal(warnings, []string{"5 entries past the first 1000: not read"}) {
		t.Fatalf("%d rules, %q, %v", len(got), warnings, err)
	}
	if last := got[maxTriggers-1].rule.Name; last != fmt.Sprintf("guide %d", maxTriggers) {
		t.Errorf("last name %q", last)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := readCarl(ctx, file, discordtest.GuildID); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled read: %v", err)
	}

	im := readOne(t, carlFile(t, carlTrig(1, "guide", strings.Repeat("{a}", maxTagScript/3+1), nil)))
	if !slices.Equal(im.skip, []string{"response over 25000 characters"}) {
		t.Errorf("long response skipped for %q", im.skip)
	}
	var many strings.Builder
	for i := range maxReasons * 2 {
		fmt.Fprintf(&many, "{x%d}", i)
	}
	if im = readOne(t, carlFile(t, carlTrig(1, "guide", many.String(), nil))); len(im.skip) != maxReasons+1 || im.skip[maxReasons] != "…" {
		t.Errorf("reasons %q", im.skip)
	}
}

// Numbering equal names doesn't try the taken numbers again: names that share a start too.
func TestRuleNamesNumbers(t *testing.T) {
	t.Parallel()
	n := ruleNames{taken: map[string]bool{}, next: map[string]int{}}
	long := strings.Repeat("a", MaxName-1)
	for i := range 500 {
		n.name("guide")
		n.name(long + string(rune('b'+i%20)))
	}
	if len(n.taken) != 1000 {
		t.Errorf("%d names of 1000", len(n.taken))
	}
	if len(n.next) != 2 {
		t.Errorf("numbers kept for %d starts, want 2", len(n.next))
	}
	for stem, next := range n.next {
		if next < 480 || next > 501 {
			t.Errorf("next number of %q is %d", stem, next)
		}
	}
}

func TestCarlResponses(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, in, want string
		reply, del     bool
		skip           string
	}{
		{"placeholders", "{user} {User(name)} {mention} {user(mention)} {channel}", "{user} {user} {mention} {mention} {channel}", false, false, ""},
		{"delete first", "{delete} {mention} hi", "{mention} hi", false, true, ""},
		{"delete on its line", "hi\n{delete}\nthere", "hi\nthere", false, true, ""},
		{"delete starting a line", "hi\r\n{del}  there", "hi\nthere", false, true, ""},
		{"delete inside", "a {delete} b{delete}c {delete}{=():} d", "a bc d", false, true, ""},
		{"delete last", "hi {delete}", "hi", false, true, ""},
		{"untouched white space", "a  b\n\n\nc", "a  b\n\n\nc", false, false, ""},
		{"reply idiom", "{if({user(id)}!={target(id)}):<@{target(id)}>} read this", "read this", true, false, ""},
		{"leading target", "{target(mention)}, read this", "read this", true, false, ""},
		{"override", "{override}hi", "hi", false, false, ""},
		{"braces that are text", "a { b", "a { b", false, false, ""},
		{"condition", "{if({user}==x):a|b}", "", false, false, "{if}: conditional logic"},
		{"random", "{random:a~b} {react:x}", "", false, false, "{random}: random choice; {react}: no equivalent"},
		{"arguments", "you said {1}", "", false, false, "{1}: no equivalent"},
		{"silent", "{silent}x", "", false, false, "{silent}: no equivalent"},
		{"embed block", "{embed(title):x}", "", false, false, "{embed(title)}: no equivalent"},
		{"another member", "hi {target}", "", false, false, "{target}: no equivalent"},
		{"never closed", "{ a {user}", "", false, false, "never closed"},
		{"empty", "", "", false, false, "Response empty."},
		{"nothing left", "{delete}\n{blacklist:Staff}", "", false, false, "Response empty."},
		{"over the limit", strings.Repeat("x", MaxResponse+1), "", false, false, "2,000"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			im := readOne(t, carlFile(t, carlTrig(1, "guide", c.in, nil)))
			f, bad := clean(&im.rule, discordtest.GuildID)
			reasons := strings.Join(im.skip, "; ")
			if reasons == "" && len(bad) > 0 {
				reasons = bad.english()
			}
			if c.skip != "" {
				if !strings.Contains(reasons, c.skip) {
					t.Errorf("skipped for %q, want %q", reasons, c.skip)
				}
				return
			}
			if reasons != "" || f.Response != c.want || f.Reply != c.reply || f.DeleteMessage != c.del || f.Cooldown.String() != defaultCooldown {
				t.Errorf("rule %+v, refused %q; want response %q", f, reasons, c.want)
			}
		})
	}
}

func TestCarlEmbeds(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		embed any
		want  bool
	}{
		{nil, false},
		{"", false},
		{"{}", false},
		{carlObj{}, false},
		{`{"color":123,"title":"","fields":[]}`, false},
		{`{"title":"Guide"}`, true},
		{carlObj{"image": carlObj{"url": "https://example.com/a.png"}}, true},
		{"{broken", true},
	} {
		im := readOne(t, carlFile(t, carlTrig(1, "guide", "x", carlObj{"embed": c.embed})))
		if got := len(im.skip) > 0; got != c.want {
			t.Errorf("embed %v: skipped %v for %q", c.embed, got, im.skip)
		}
	}
}

// A rule's name is the trigger's text, cleaned, cut and unique in the file, the same every time.
func TestCarlNames(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("ab ", 40)
	file := carlFile(t,
		carlTrig(1, " the\n\tguide ", "x", nil), carlTrig(2, "The Guide", "x", nil), carlTrig(1, "the guide 2", "x", nil),
		carlTrig(1, long, "x", nil), carlTrig(2, long, "x", nil), carlTrig(1, "\x00 \u0007", "x", nil), carlTrig(1, "\u0130x", "x", nil), carlTrig(1, "ix", "x", nil))
	names := func() []string {
		got, warnings, err := readCarl(t.Context(), file, discordtest.GuildID)
		if err != nil || !slices.Equal(warnings, []string{"entry 6: no trigger text, skipped"}) {
			t.Fatalf("warnings %q, %v", warnings, err)
		}
		out := make([]string, len(got))
		for i := range got {
			out[i] = got[i].rule.Name
			if n := utf8.RuneCountInString(out[i]); n > MaxName {
				t.Errorf("name %q has %d characters", out[i], n)
			}
		}
		return out
	}
	cut := strings.TrimSpace(long[:MaxName])
	want := []string{"the guide", "The Guide 2", "the guide 2 2", cut, strings.TrimSpace(long[:MaxName-2]) + " 2", "\u0130x", "ix 2"}
	if got := names(); !slices.Equal(got, want) || !slices.Equal(names(), got) {
		t.Errorf("names %q, want %q", got, want)
	}
}

func TestReadCarlFiles(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		file string
		ok   bool
	}{
		"bare body":    {`{"triggers":[{"trigger":"a","response":"b","match_type":1}]}`, true},
		"no triggers":  {`{"endpoints":{"triggers":{"status":200,"body":{}}}}`, false},
		"no endpoint":  {`{"endpoints":{}}`, false},
		"other body":   {`{"tags":[]}`, false},
		"not JSON":     {`x`, false},
		"other status": {`{"endpoints":{"triggers":{"status":403,"body":{"triggers":[]}}}}`, false},
	} {
		if got, _, err := readCarl(t.Context(), []byte(c.file), discordtest.GuildID); (err == nil) != c.ok || c.ok && len(got) != 1 {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	if carl.Removed != "\x00" { // plain takes it out of what a file says
		t.Error("the removed mark could be a file's own text")
	}
}
