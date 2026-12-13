package settings

import (
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// TestSharedSpec checks the spec and pins the stored keys and kinds: changing one needs a
// migration.
func TestSharedSpec(t *testing.T) {
	t.Parallel()
	s := SharedSpec(i18ntest.ShippedLocales[LiteralChoice](t))
	fields, err := Fields(s, i18ntest.English(t))
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(fields))
	for _, i := range fields {
		if (!i.Optional && i.Kind != KindEnum) || i.Shadow {
			t.Errorf("%s: want optional, no shadow", i.Key)
		}
		// Who is staff, where logs go and their language: staff mustn't change them for
		// themselves.
		if !i.AdminOnly {
			t.Errorf("%s: every shared field must be AdminOnly", i.Key)
		}
		got = append(got, i.Key+" "+string(i.Kind)+" "+i.Section.English())
	}
	want := []string{
		"staff_roles roles Staff", "log_messages channel Log channels", "log_members channel Log channels",
		"log_member_updates channel Log channels", "log_mod channel Log channels", "locale enum Language",
	}
	if !slices.Equal(got, want) {
		t.Errorf("fields = %v, want %v", got, want)
	}
	if s.Name != "shared" || s.Module != "core" {
		t.Errorf("group %q of module %q", s.Name, s.Module)
	}
}

func TestSharedDecode(t *testing.T) {
	t.Parallel()
	doc := parseDoc(t, `{"staff_roles": ["10", "11"], "log_messages": "1", "log_members": "2",
		"log_member_updates": "3", "log_mod": "4"}`)
	got, unknown, _, problems := load(SharedSpec(i18ntest.ShippedLocales[LiteralChoice](t)), doc)
	want := core.Shared{
		StaffRoles: []snowflake.ID{10, 11},
		Logs:       core.LogChannels{Messages: 1, Members: 2, MemberUpdates: 3, Mod: 4},
		Locale:     "en",
	}
	if len(unknown) != 0 || len(problems) != 0 || !reflect.DeepEqual(got, want) {
		t.Errorf("load = %+v, %v, %v; want %+v", got, unknown, problems, want)
	}
	if got, _, _, _ := load(SharedSpec(i18ntest.ShippedLocales[LiteralChoice](t)), nil); !reflect.DeepEqual(got, core.Shared{Locale: "en"}) {
		t.Errorf("defaults = %+v, want nothing set, English", got)
	}
}

// TestSharedLocale: shared.locale takes a manifest tag, labelled by the language's own name in
// every locale, and refuses any other; its choices derive no message ID.
func TestSharedLocale(t *testing.T) {
	t.Parallel()
	choices := []LiteralChoice{{Value: "en", Label: "English"}, {Value: "pt-BR", Label: "Português (Brasil)"}}
	s := SharedSpec(choices)
	got, _, _, problems := load(s, parseDoc(t, `{"locale": "pt-BR"}`))
	if len(problems) != 0 || got.Locale != "pt-BR" {
		t.Errorf("load pt-BR = %+v, %v", got, problems)
	}
	_, _, _, problems = load(s, parseDoc(t, `{"locale": "fr"}`))
	if len(problems) != 1 || problems[0].Error() != "locale: must be one of en, pt-BR" {
		t.Errorf("load fr: problems %v", problems)
	}
	english := func(id core.MsgID) (string, bool) {
		if id == "shared.settings.locale.pt-BR" || id == "shared.settings.locale.en" {
			t.Errorf("looked up %s", id)
		}
		return i18ntest.English(t)(id)
	}
	fields, err := Fields(s, english)
	if err != nil {
		t.Fatal(err)
	}
	f := fields[len(fields)-1]
	if f.Key != "locale" || len(f.Choices) != 2 || !reflect.DeepEqual(f.Choices[1].Label, core.Literal("Português (Brasil)")) {
		t.Errorf("locale field = %+v", f)
	}
	ids := MessageIDs(s)
	if want := []core.MsgID{"shared.settings.section.language", "shared.settings.locale.label", "shared.settings.locale.help"}; !slices.Equal(ids[len(ids)-3:], want) {
		t.Errorf("MessageIDs end %v, want %v", ids[len(ids)-3:], want)
	}
}

// TestSharedValidateKeys: Validate's errors land on the spec's staff_roles field.
func TestSharedValidateKeys(t *testing.T) {
	t.Parallel()
	_, _, _, problems := load(SharedSpec(i18ntest.ShippedLocales[LiteralChoice](t)), parseDoc(t, `{"staff_roles": ["5", "5"]}`))
	if len(problems) != 1 || problems[0].Error() != "staff_roles: lists 5 twice" {
		t.Errorf("problems = %v, want staff_roles: lists 5 twice", problems)
	}
	// A zero role can't come from a document (decode refuses it) but can from a value.
	got := fieldErrors(SharedSpec(i18ntest.ShippedLocales[LiteralChoice](t)), core.Shared{}, core.Shared{StaffRoles: []snowflake.ID{0}}.Validate())
	if want := []core.FieldError{core.ErrText("staff_roles", "contains 0")}; !sameProblems(got, want) {
		t.Errorf("fieldErrors = %v, want %v", got, want)
	}
}

// TestSharedLocaleStale: a stored locale no longer shipped (here de, with only en shipped) reads
// as English and leaves shared valid, logged once at Register; the document keeps it through
// other writes, and a write or Check setting it is refused.
func TestSharedLocaleStale(t *testing.T) {
	t.Parallel()
	en := []LiteralChoice{{Value: "en", Label: "English"}}
	enDE := append(slices.Clone(en), LiteralChoice{Value: "de", Label: "Deutsch"})
	// Without a database: the lenient read forgives it, the strict one doesn't.
	doc := parseDoc(t, `{"locale": "de"}`)
	got, _, _, stale, problems := loadAs(SharedSpec(en), doc, true)
	want := []core.FieldError{core.ErrNotChoice("locale", "en")}
	if got.Locale != "en" || problems != nil || !sameProblems(stale, want) {
		t.Errorf("lenient: %+v, stale %v, problems %v", got, stale, problems)
	}
	if _, _, _, problems := load(SharedSpec(en), doc); !sameProblems(problems, want) {
		t.Errorf("strict: problems %v", problems)
	}

	pool := testdb.Pool(t)
	ctx := t.Context()
	_, _, err := Register(ctx, newRegistry(t, pool, guild), SharedSpec(enDE), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `UPDATE guild_settings SET value = '{"locale": "de"}' WHERE guild_id = $1 AND grp = 'shared'`,
		int64(guild)); err != nil {
		t.Fatal(err)
	}
	var logs strings.Builder
	r := NewRegistry(pool, guild, testEnglish(t), slog.New(slog.NewTextHandler(&logs, nil)))
	live, rep, err := Register(ctx, r, SharedSpec(en), nil)
	if err != nil || live == nil || rep.Problems != nil || live.Current().Locale != "en" {
		t.Fatalf("Register: live %v, %+v, %v", live, rep, err)
	}
	if n := strings.Count(logs.String(), "no longer a choice"); n != 1 || !strings.Contains(logs.String(), `key=locale value="\"de\""`) {
		t.Errorf("%d warnings: %s", n, logs.String())
	}
	g, _ := r.Group("shared")
	a := Actor{UserID: 1, Via: ViaDashboard}
	var ve ValidationError
	if _, err = g.Set(ctx, a, Patch{BaseVersion: 1, Values: values("locale", `"de"`)}); !errors.As(err, &ve) || !sameProblems(ve.Fields, want) {
		t.Errorf("Set de: %v", err)
	}
	if got := g.Check(Patch{Values: values("locale", `"de"`)}); !sameProblems(got, want) {
		t.Errorf("Check de = %v", got)
	}
	d, err := g.Set(ctx, a, Patch{BaseVersion: 1, Values: values("staff_roles", `["5"]`)})
	if err != nil || d.Version != 2 || string(d.Values["locale"]) != `"de"` || live.Current().Locale != "en" {
		t.Errorf("Set staff_roles: %+v, %v; live %+v", d, err, live.Current())
	}
	if d, err := g.Set(ctx, a, Patch{BaseVersion: 2, Values: values("locale", `"en"`)}); err != nil || d.Version != 3 {
		t.Errorf("Set en: %+v, %v", d, err)
	}
	if strings.Count(logs.String(), "no longer a choice") != 1 {
		t.Errorf("warned again: %s", logs.String())
	}
}
