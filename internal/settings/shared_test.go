package settings

import (
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"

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
		// Where logs go and their language: staff mustn't change them for themselves.
		if !i.Protected {
			t.Errorf("%s: every shared field must be Protected", i.Key)
		}
		got = append(got, i.Key+" "+string(i.Kind)+" "+i.Section.English())
	}
	want := []string{
		"log_messages channel Log channels", "log_members channel Log channels",
		"log_member_updates channel Log channels", "log_mod channel Log channels", "locale enum Language",
		"bot_status_type enum Bot profile", "bot_status_text string Bot profile", "bot_presence enum Bot profile",
		"bot_description string Bot profile",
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
	doc := parseDoc(t, `{"log_messages": "1", "log_members": "2",
		"log_member_updates": "3", "log_mod": "4"}`)
	got, unknown, _, problems := load(SharedSpec(i18ntest.ShippedLocales[LiteralChoice](t)), doc)
	want := core.Shared{
		Logs:   core.LogChannels{Messages: 1, Members: 2, MemberUpdates: 3, Mod: 4},
		Locale: "en",
		Bot:    core.BotProfile{StatusType: core.BotStatusNone, Presence: core.BotOnline},
	}
	if len(unknown) != 0 || len(problems) != 0 || !reflect.DeepEqual(got, want) {
		t.Errorf("load = %+v, %v, %v; want %+v", got, unknown, problems, want)
	}
	if got, _, _, _ := load(SharedSpec(i18ntest.ShippedLocales[LiteralChoice](t)), nil); !reflect.DeepEqual(got, core.Shared{Locale: "en", Bot: want.Bot}) {
		t.Errorf("defaults = %+v, want nothing set, English, online without a status", got)
	}
}

// TestSharedBotProfile: the bot's profile keeps Discord's bounds, counted in characters, a status
// needs its text, and a type Discord doesn't have is refused.
func TestSharedBotProfile(t *testing.T) {
	t.Parallel()
	s := SharedSpec(i18ntest.ShippedLocales[LiteralChoice](t))
	long := func(n int) string { return strings.Repeat("é", n) }
	for _, tt := range []struct{ name, doc, want string }{
		{"longest", `{"bot_status_type": "custom", "bot_status_text": "` + long(128) + `", "bot_presence": "dnd", "bot_description": "` + long(400) + `"}`, ""},
		{"several lines", `{"bot_description": "one\ntwo"}`, ""},
		{"text without a status", `{"bot_status_text": "x"}`, ""},
		{"status too long", `{"bot_status_text": "` + long(129) + `"}`, "bot_status_text: must be at most 128 characters"},
		{"description too long", `{"bot_description": "` + long(401) + `"}`, "bot_description: must be at most 400 characters"},
		{"status without text", `{"bot_status_type": "playing"}`, "bot_status_text: must be set when bot_status_type is playing"},
		{"unknown type", `{"bot_status_type": "streaming"}`, "bot_status_type: must be one of none, custom, playing, watching, listening, competing"},
		{"unknown presence", `{"bot_presence": "invisible"}`, "bot_presence: must be one of online, idle, dnd"},
	} {
		_, _, _, problems := load(s, parseDoc(t, tt.doc))
		got := make([]string, 0, len(problems))
		for _, p := range problems {
			got = append(got, p.Error())
		}
		if strings.Join(got, "; ") != tt.want {
			t.Errorf("%s: problems %q, want %q", tt.name, got, tt.want)
		}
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
	f := fields[slices.IndexFunc(fields, func(f FieldInfo) bool { return f.Key == "locale" })]
	if len(f.Choices) != 2 || !reflect.DeepEqual(f.Choices[1].Label, core.Literal("Português (Brasil)")) {
		t.Errorf("locale field = %+v", f)
	}
	localeIDs := slices.DeleteFunc(MessageIDs(s), func(id core.MsgID) bool {
		return id != "shared.settings.section.language" && !strings.HasPrefix(string(id), "shared.settings.locale.")
	})
	if want := []core.MsgID{"shared.settings.section.language", "shared.settings.locale.label", "shared.settings.locale.help"}; !slices.Equal(localeIDs, want) {
		t.Errorf("MessageIDs = %v, want %v", localeIDs, want)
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
	d, err := g.Set(ctx, a, Patch{BaseVersion: 1, Values: values("log_mod", `"5"`)})
	if err != nil || d.Version != 2 || string(d.Values["locale"]) != `"de"` || live.Current().Locale != "en" {
		t.Errorf("Set log_mod: %+v, %v; live %+v", d, err, live.Current())
	}
	if d, err := g.Set(ctx, a, Patch{BaseVersion: 2, Values: values("locale", `"en"`)}); err != nil || d.Version != 3 {
		t.Errorf("Set en: %+v, %v", d, err)
	}
	if strings.Count(logs.String(), "no longer a choice") != 1 {
		t.Errorf("warned again: %s", logs.String())
	}
}
