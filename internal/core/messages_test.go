package core_test

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/msgfmt"
	"github.com/hazptr/kei-kun/locales"
)

// constructed is one FieldError per message, from its constructor: the arguments callers give.
func constructed() []core.FieldError {
	return []core.FieldError{
		core.TextError("t"), core.ErrText("k", "t"), core.ErrUnset("k"), core.ErrNotBool("k"), core.ErrNotInt("k"),
		core.ErrNotDuration("k"), core.ErrNotString("k"), core.ErrNotIDOrNull("k"), core.ErrNotIDList("k"),
		core.ErrBlank("k"), core.ErrPadded("k"), core.ErrControl("k"), core.ErrTooLong("k", 3),
		core.ErrNotChoice("k", "a", "b"), core.ErrNotID("k", "x"), core.ErrListNotID("k", "x"), core.ErrContainsZero("k"),
		core.ErrListedTwice("k", 1), core.ErrAboveZero("k"), core.ErrAtLeast("k", 1), core.ErrAtLeast("k", time.Second),
		core.ErrBetween("k", 0, 1), core.ErrBetween("k", 0, time.Hour), core.ErrAboveZeroWhen("k", "s", "v"),
		core.ErrNotRecords("k"), core.ErrAtMostItems("k", 3), core.ErrNotAssignment("k", "x"),
		core.ErrNoSuchField("k", "x"), core.ErrSetTwice("k", "x"), core.ErrUnterminatedQuote("k"), core.ErrAfterQuote("k", "x"),
		core.ErrDoubleQuote("k", "x"), core.ErrNeedsQuotes("k", "x"), core.ErrSameKey("k", 1), core.ErrUnknownSetting("k"),
		core.ErrRequiredWhen("k", "s", "v"), core.ErrRequiredWithout("k", "s"), core.ErrUnknownPlaceholder("k", "{x}"),
		core.ErrNotHTTPSURL("k"), core.ErrNotColor("k"), core.ErrNotPageURL("k", "{x}"), core.ErrForbiddenChar("k", "("), core.ErrNotLanguage("k", "x"),
		core.ErrNotGitHubRepo("k"), core.ErrNotIssueForm("k"), core.ErrEmptyEntry("k"), core.ErrEntryTooLong("k", 3), core.ErrEntryTwice("k", "x"),
		core.ErrNotLowercase("k"), core.ErrLeadingChar("k", "-"), core.ErrBuiltinGroup("k", "x"), core.ErrHoldsEveryone("k"),
		core.ErrNotNameList("k"), core.ErrListNotName("k", "x"), core.ErrNameTwice("k", "x"), core.ErrUndefinedGroup("k", "x"),
		core.ErrNotGroupID("k", "x"), core.ErrNotAccessID("k", "x"),
	}
}

// names is one message per catalog message that names a setting's item rather than reporting a
// problem: they are subjects, so they don't start with {field}.
func names() []core.Msg {
	return []core.Msg{
		core.MsgItem(core.Literal("Steps"), 2),
		core.MsgItemField(core.Literal("Steps"), 2, core.Literal("Duration")),
	}
}

// replies is one message per catalog message that answers an interaction (the host's access
// refusals), and those of health: not about a setting.
func replies() []core.Msg {
	return []core.Msg{
		core.MsgNotAllowed(), core.MsgMissingPermission("Ban Members"),
		core.MsgHealthMissingPermissions(), core.MsgHealthMore(2), core.MsgHealthNoStatus(),
		core.MsgHealthCount(2), core.MsgHealthRatio(1, 2), core.MsgHealthNever(),
	}
}

// TestCatalog: every message of core's namespace (locales/en/core.json) has a constructor, and
// each constructor's message is the catalog's, with exactly its placeholders as arguments, the
// setting as KeyRef(key) in {field}. Every message about a setting starts with "{field}: ", so no
// label has to fit into a sentence, and reads as a terse lowercase phrase.
func TestCatalog(t *testing.T) {
	t.Parallel()
	data, err := locales.FS.ReadFile("en/core.json")
	if err != nil {
		t.Fatal(err)
	}
	var file map[string]jsontext.Value
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	catalog := map[core.MsgID]string{}
	for key, raw := range file {
		if strings.HasPrefix(key, "@") {
			continue
		}
		var pattern string
		if err := json.Unmarshal(raw, &pattern); err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		catalog[core.MsgID("core."+key)] = pattern
	}
	covered := map[core.MsgID]bool{}
	covered[core.ValueRef("k", "a", "b").Msg(nil).ID] = true // core.list joins values
	for _, e := range constructed() {
		m := e.Msg()
		covered[m.ID] = true
		if catalog[m.ID] != m.Pattern {
			t.Errorf("%s: pattern %q, catalog %q", m.ID, m.Pattern, catalog[m.ID])
		}
		parsed, err := msgfmt.Parse(m.Pattern)
		if err != nil {
			t.Errorf("%s: %v", m.ID, err)
			continue
		}
		phs := parsed.Placeholders()
		want, got := make([]string, 0, len(phs)), make([]string, 0, len(m.Args))
		for _, ph := range phs {
			want = append(want, ph.Name)
		}
		for _, a := range m.Args {
			got = append(got, a.Name)
			if a.Name == core.FieldArg && !reflect.DeepEqual(a.Value, core.KeyRef(e.Field())) {
				t.Errorf("%s: field argument %v, want KeyRef(%q)", m.ID, a.Value, e.Field())
			}
		}
		slices.Sort(want)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s: arguments %v, pattern %q wants %v", m.ID, got, m.Pattern, want)
		}
		if m.ID != "core.text" && !strings.HasPrefix(m.Pattern, "{field}: ") {
			t.Errorf("%s: %q doesn't start with {field}:", m.ID, m.Pattern)
		}
		if strings.HasSuffix(m.Pattern, ".") || m.Pattern != strings.ToLower(m.Pattern[:1])+m.Pattern[1:] {
			t.Errorf("%s: %q isn't a lowercase phrase without a final period", m.ID, m.Pattern)
		}
	}
	for _, m := range slices.Concat(names(), replies()) {
		covered[m.ID] = true
		if catalog[m.ID] != m.Pattern {
			t.Errorf("%s: pattern %q, catalog %q", m.ID, m.Pattern, catalog[m.ID])
		}
	}
	for _, id := range slices.Sorted(maps.Keys(catalog)) {
		if !covered[id] {
			t.Errorf("%s: no constructor in constructed()", id)
		}
	}
}

// TestCatalogPseudo: every field error renders from the catalog in en-XA. Settings and values
// are named by catalog messages here (core.text over the key or value, a stand-in for the labels
// i18n-settings adds), joined by core.list as the printer joins them; text from outside the
// catalog is an argument. What's left in English is exactly the durations: value durations,
// written in settings syntax in every locale (a member types them back).
func TestCatalogPseudo(t *testing.T) {
	t.Parallel()
	p := i18ntest.Pseudo(t)
	name := func(key, value string) (core.Msg, bool) {
		if value == "" {
			return core.MsgText(key), true
		}
		return core.MsgText(value), true
	}
	durations := map[string][]string{"core.at_least_duration": {"1s"}, "core.between_duration": {"0", "1h"}}
	for _, e := range constructed() {
		out := p.FieldError(e, name)
		if got, want := i18n.Leftover(out), durations[string(e.Msg().ID)]; !slices.Equal(got, want) {
			t.Errorf("%s: left in English %q, want %q, in %q", e.Msg().ID, got, want, out)
		}
	}
}

// TestCatalogPseudoKeys: with no names (a nil Namer, as the logs' and the CLI's English), the
// keys and values are written as they are and left in English, besides the durations: the key
// "k" of every message about a setting and those below. i18n-settings names them on every
// translated surface and changes this test.
func TestCatalogPseudoKeys(t *testing.T) {
	t.Parallel()
	p := i18ntest.Pseudo(t)
	more := map[core.MsgID][]string{
		"core.text": nil, "core.not_choice": {"k", "a", "b"}, "core.above_zero_when": {"k", "s", "v"},
		"core.required_when": {"k", "s", "v"}, "core.required_without": {"k", "s"},
		"core.at_least_duration": {"k", "1s"}, "core.between_duration": {"k", "0", "1h"},
	}
	for _, e := range constructed() {
		id := e.Msg().ID
		want, ok := more[id]
		if !ok {
			want = []string{"k"}
		}
		if got := i18n.Leftover(p.FieldError(e, nil)); !slices.Equal(got, want) {
			t.Errorf("%s: left in English %q, want %q", id, got, want)
		}
	}
}
