package i18n

import (
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/disgoorg/disgo/discord"
	"golang.org/x/text/language"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/msgfmt"
	"github.com/hazptr/kei-kun/locales"
)

func file(s string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(s)} }

// fixture is a catalog with English complete, German partial, Polish and Brazilian Portuguese
// with one message each, and an unlisted French directory.
func fixture() fstest.MapFS {
	return fstest.MapFS{
		"locales.json": file(`[{"tag": "en", "name": "English"}, {"tag": "de", "name": "Deutsch"},
			{"tag": "pl", "name": "Polski"}, {"tag": "pt-BR", "name": "Português (Brasil)"}]`),
		"en/host.json": file(`{
			"@@locale": "en",
			"@@x-owner": "internal/host",
			"expired": "Expired.",
			"@expired": {"description": "Reply: the interaction is too old."},
			"refused": "Refused: {input}",
			"denied": "Denied: {input}",
			"error": "Error. Logged."
		}`),
		"en/antispam.json": file(`{
			"dup_title": "Duplicate spam: {copies, plural, one {# copy} other {# copies}}",
			"@dup_title": {"description": "Alert title.", "placeholders": {"copies": {"type": "int"}}},
			"alert.reason": "Posted in {channels}"
		}`),
		"de/antispam.json": file(`{"dup_title": "Doppelter Spam: {copies, plural, one {# Kopie} other {# Kopien}}"}`),
		"de/host.json":     file(`{"expired": "Abgelaufen.", "refused": "Abgelehnt: {input}"}`),
		"de/common.json":   file(`{"quoted": "„{text}“"}`),
		"pl/antispam.json": file(`{"dup_title": "Zduplikowany spam: {copies, plural, one {# kopia} few {# kopie} many {# kopii} other {# kopii}}"}`),
		"pt-BR/host.json":  file(`{"expired": "Expirou."}`),
		"fr/host.json":     file(`{"expired": "Expiré."}`),
	}
}

func load(t *testing.T) *Catalog {
	t.Helper()
	c, err := Load(fixture())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return c
}

func TestLoad(t *testing.T) {
	t.Parallel()
	c := load(t)
	shipped := c.Locales()
	tags := make([]string, 0, len(shipped))
	for _, l := range shipped {
		tags = append(tags, l.Tag.String()+"="+l.Name)
	}
	if got := strings.Join(tags, ","); got != "en=English,de=Deutsch,pl=Polski,pt-BR=Português (Brasil)" {
		t.Fatalf("Locales() = %s", got)
	}
	if _, ok := c.byTag["fr"]; ok {
		t.Fatal("loaded fr, which the manifest doesn't list")
	}
	en := c.byTag["en"].byID
	for _, id := range []string{"host.expired", "host.error", "host.refused", "host.denied", "antispam.dup_title", "antispam.alert.reason"} {
		if en[id] == nil {
			t.Errorf("en has no %s", id)
		}
	}
	if len(en) != 6 {
		t.Errorf("en has %d messages, want 6 (metadata skipped)", len(en))
	}
}

func TestLoadErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		edit  func(fstest.MapFS)
		wants []string
	}{
		{"no manifest", func(f fstest.MapFS) { delete(f, "locales.json") }, []string{"read locale manifest"}},
		{"manifest not a list", func(f fstest.MapFS) { f["locales.json"] = file(`{"en": "English"}`) }, []string{"locales.json"}},
		{"manifest unknown member", func(f fstest.MapFS) {
			f["locales.json"] = file(`[{"tag": "en", "name": "English", "rtl": false}]`)
		}, []string{"locales.json"}},
		{"no en", func(f fstest.MapFS) { f["locales.json"] = file(`[{"tag": "de", "name": "Deutsch"}]`) }, []string{"en is not listed"}},
		{"bad tag", func(f fstest.MapFS) {
			f["locales.json"] = file(`[{"tag": "en", "name": "English"}, {"tag": "pt_br", "name": "x"}]`)
		}, []string{`"pt_br" is not a canonical`}},
		{"non-canonical tag", func(f fstest.MapFS) {
			f["locales.json"] = file(`[{"tag": "en", "name": "English"}, {"tag": "pt-br", "name": "x"}]`)
		}, []string{`"pt-br" is not a canonical`}},
		{"duplicate tag", func(f fstest.MapFS) {
			f["locales.json"] = file(`[{"tag": "en", "name": "English"}, {"tag": "en", "name": "English"}]`)
		}, []string{"en listed twice"}},
		{"no name", func(f fstest.MapFS) { f["locales.json"] = file(`[{"tag": "en", "name": ""}]`) }, []string{"en has no name"}},
		{"pseudo-locale", func(f fstest.MapFS) {
			f["locales.json"] = file(`[{"tag": "en", "name": "English"}, {"tag": "en-XA", "name": "x"}]`)
		}, []string{"pseudo-locale"}},
		{"listed without files", func(f fstest.MapFS) { delete(f, "pt-BR/host.json") }, []string{"locale pt-BR: no catalog files"}},
		{"bad json", func(f fstest.MapFS) { f["de/host.json"] = file(`{"expired": `) }, []string{"de/host.json"}},
		{"duplicate key", func(f fstest.MapFS) {
			f["de/host.json"] = file(`{"expired": "a", "expired": "b"}`)
		}, []string{"de/host.json"}},
		{"not a string", func(f fstest.MapFS) { f["de/host.json"] = file(`{"expired": 1}`) }, []string{"de/host.json: expired: not a string"}},
		{"bad key", func(f fstest.MapFS) { f["de/host.json"] = file(`{"Expired": "x"}`) }, []string{`key "Expired"`}},
		{"empty key part", func(f fstest.MapFS) { f["de/host.json"] = file(`{"a..b": "x"}`) }, []string{`key "a..b"`}},
		{"bad namespace", func(f fstest.MapFS) { f["de/Host.json"] = file(`{}`) }, []string{`namespace "Host"`}},
		{"every manifest problem", func(f fstest.MapFS) {
			f["locales.json"] = file(`[{"tag": "pt_br", "name": "x"}, {"tag": "de", "name": ""}, {"tag": "de", "name": "Deutsch"}]`)
		}, []string{`"pt_br" is not a canonical`, "de has no name", "de listed twice", "en is not listed"}},
		{"@@locale of another locale", func(f fstest.MapFS) {
			f["de/host.json"] = file(`{"@@locale": "en", "expired": "x"}`)
		}, []string{`de/host.json: @@locale is "en" in the directory of de`}},
		{"@@ attribute not a string", func(f fstest.MapFS) {
			f["en/host.json"] = file(`{"@@x-owner": ["internal/host"], "expired": "x"}`)
		}, []string{"en/host.json: @@x-owner: not a string"}},
		{"metadata not an object", func(f fstest.MapFS) {
			f["en/host.json"] = file(`{"expired": "x", "@expired": "Reply."}`)
		}, []string{"en/host.json: @expired"}},
		{"description not a string", func(f fstest.MapFS) {
			f["en/host.json"] = file(`{"expired": "x", "@expired": {"description": 1}}`)
		}, []string{"en/host.json: @expired"}},
		{"x-discord not a string", func(f fstest.MapFS) {
			f["en/host.json"] = file(`{"expired": "x", "@expired": {"description": "d", "x-discord": true}}`)
		}, []string{"en/host.json: @expired"}},
		{"placeholder type not a string", func(f fstest.MapFS) {
			f["en/host.json"] = file(`{"expired": "{n}", "@expired": {"description": "d", "placeholders": {"n": {"type": 1}}}}`)
		}, []string{"en/host.json: @expired"}},
		{"every parse error", func(f fstest.MapFS) {
			f["de/host.json"] = file(`{"expired": "{x", "error": "{n, plural, one {x}}"}`)
			f["pl/antispam.json"] = file(`{"dup_title": "{n, date}"}`)
		}, []string{"de/host.json: expired: msgfmt: at byte 2", "de/host.json: error: msgfmt: at byte 0: missing case other", "pl/antispam.json: dup_title"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fsys := fixture()
			tt.edit(fsys)
			c, err := Load(fsys)
			if err == nil || c != nil {
				t.Fatalf("Load = %v, %v; want an error", c, err)
			}
			for _, want := range tt.wants {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q lacks %q", err, want)
				}
			}
		})
	}
}

// TestLoadErrorOrder: problems are reported in file and key order, whatever the JSON's order.
func TestLoadErrorOrder(t *testing.T) {
	t.Parallel()
	fsys := fixture()
	fsys["de/host.json"] = file(`{"zz": "{", "aa": "{", "mm": "{"}`)
	fsys["de/antispam.json"] = file(`{"b": "{", "a": "{"}`)
	_, err := Load(fsys)
	if err == nil {
		t.Fatal("Load succeeded")
	}
	wants := []string{"antispam.json: a:", "antispam.json: b:", "host.json: aa:", "host.json: mm:", "host.json: zz:"}
	at := make([]int, 0, len(wants))
	for _, want := range wants {
		at = append(at, strings.Index(err.Error(), want))
	}
	if !slices.IsSorted(at) || at[0] < 0 {
		t.Fatalf("errors out of order: %v", err)
	}
}

// TestLoadEmpty: an empty translation is one not made yet; an empty English message is text.
func TestLoadEmpty(t *testing.T) {
	t.Parallel()
	fsys := fixture()
	fsys["de/host.json"] = file(`{"@@locale": "de", "expired": "", "error": ""}`)
	fsys["en/host.json"] = file(`{"@@locale": "en", "expired": "Expired.", "error": ""}`)
	c, err := Load(fsys)
	if err != nil {
		t.Fatal(err)
	}
	p := c.Printer(language.German)
	if got := p.Render("host.expired", "", nil); got != "Expired." {
		t.Errorf("empty German message = %q, want the English", got)
	}
	if got := p.Render("host.error", "fallback", nil); got != "" {
		t.Errorf("empty English message = %q, want empty", got)
	}
}

// TestLoadShipped loads the repository's own catalogs.
func TestLoadShipped(t *testing.T) {
	t.Parallel()
	c, err := Load(locales.FS)
	if err != nil {
		t.Fatalf("Load(locales.FS): %v", err)
	}
	if got := c.Printer().Render("common.quoted", "", []msgfmt.Arg{{Name: "text", Value: "spam"}}); got != `"spam"` {
		t.Errorf("common.quoted = %s", got)
	}
}

func TestDiscordTag(t *testing.T) {
	t.Parallel()
	want := map[discord.Locale]string{
		"id": "id", "da": "da", "de": "de", "en-GB": "en", "en-US": "en", "es-ES": "es", "es-419": "es",
		"fr": "fr", "hr": "hr", "it": "it", "lt": "lt", "hu": "hu", "nl": "nl", "no": "nb", "pl": "pl",
		"pt-BR": "pt-BR", "ro": "ro", "fi": "fi", "sv-SE": "sv", "vi": "vi", "tr": "tr", "cs": "cs",
		"el": "el", "bg": "bg", "ru": "ru", "uk": "uk", "hi": "hi", "th": "th", "zh-CN": "zh-Hans",
		"ja": "ja", "zh-TW": "zh-Hant", "ko": "ko",
	}
	if len(want) != 32 {
		t.Fatalf("table under test has %d codes, want Discord's 32", len(want))
	}
	// Every locale disgo knows is in the table, so a new Discord locale fails here.
	for l := range discord.Locales {
		if l == discord.LocaleUnknown {
			continue
		}
		if _, ok := want[l]; !ok {
			t.Errorf("disgo locale %q is not in the table", l)
		}
	}
	for l, tag := range want {
		got, ok := DiscordTag(l)
		if !ok || got.String() != tag {
			t.Errorf("DiscordTag(%q) = %v, %v; want %s", l, got, ok, tag)
		}
	}
	for _, l := range []discord.Locale{discord.LocaleUnknown, "en", "pt", "xx", "zh"} {
		if got, ok := DiscordTag(l); ok {
			t.Errorf("DiscordTag(%q) = %v, want none", l, got)
		}
	}
}

func TestMatch(t *testing.T) {
	t.Parallel()
	c := load(t)
	tests := []struct{ tag, want string }{
		{"en", "en"},
		{"de", "de"},
		{"de-AT", "de"},
		{"de-CH-1996", "de"},
		{"de-Latn", ""}, // a script is never dropped
		{"en-US", "en"},
		{"en-GB", "en"},
		{"en-US-u-ca-gregory", "en"},
		{"de-x-private", "de"},
		{"pt-BR", "pt-BR"},
		{"pt-BR-u-nu-latn", "pt-BR"},
		{"pt-PT", ""},
		{"pt", ""},
		{"fr", ""}, // unlisted
		{"zh-Hant", ""},
		{"und", ""},
		{"und-Latn", ""},
	}
	for _, tt := range tests {
		got, ok := c.Match(language.MustParse(tt.tag))
		if tt.want == "" {
			if ok {
				t.Errorf("Match(%s) = %v, want none", tt.tag, got)
			}
			continue
		}
		if !ok || got.String() != tt.want {
			t.Errorf("Match(%s) = %v, %v; want %s", tt.tag, got, ok, tt.want)
		}
	}
}

// TestMatchAliases: Accept-Language tags and Discord locales through the aliases, subtags
// dropped one at a time, scripts kept.
func TestMatchAliases(t *testing.T) {
	t.Parallel()
	catalog := func(t *testing.T, tags ...string) *Catalog {
		t.Helper()
		fsys := fstest.MapFS{}
		all := append([]string{"en"}, tags...)
		manifest := make([]string, 0, len(all))
		for _, tag := range all {
			manifest = append(manifest, `{"tag": "`+tag+`", "name": "`+tag+`"}`)
			fsys[tag+"/host.json"] = file(`{"expired": "` + tag + `"}`)
		}
		fsys["locales.json"] = file("[" + strings.Join(manifest, ",") + "]")
		c, err := Load(fsys)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	tests := []struct {
		name    string
		shipped []string
		want    map[string]string // tag → match, "" for none
	}{
		{"traditional and bare zh", []string{"pt", "zh", "zh-Hant", "nb"}, map[string]string{
			"zh-TW": "zh-Hant", "zh-HK": "zh-Hant", "zh-MO": "zh-Hant", "zh-Hant-TW": "zh-Hant",
			"zh-Hant": "zh-Hant", "zh": "zh", "zh-CN": "", "zh-SG": "", "zh-Hans": "", "zh-Hans-CN": "",
			"no": "nb", "no-NO": "nb", "nb-NO": "nb", "nn": "", "pt-BR": "pt", "pt-PT": "pt",
		}},
		{"bare zh only", []string{"zh"}, map[string]string{
			"zh": "zh", "zh-TW": "", "zh-CN": "", "zh-Hant": "", "zh-Hans": "", "zh-Hans-CN": "",
		}},
		{"simplified", []string{"zh-Hans", "no"}, map[string]string{
			"zh-CN": "zh-Hans", "zh-SG": "zh-Hans", "zh-Hans-CN": "zh-Hans", "zh-Hans": "zh-Hans",
			"zh": "", "zh-TW": "", "no": "no", "no-NO": "no", "nb": "",
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := catalog(t, tt.shipped...)
			for tag, want := range tt.want {
				got, ok := c.Match(language.MustParse(tag))
				if ok != (want != "") || (ok && got.String() != want) {
					t.Errorf("Match(%s) = %v, %v; want %q", tag, got, ok, want)
				}
			}
		})
	}
	c := catalog(t, "pt", "zh-Hant")
	for l, want := range map[discord.Locale]string{"pt-BR": "pt", "zh-TW": "zh-Hant", "zh-CN": "", "en-US": "en", "es-419": ""} {
		got, ok := c.MatchDiscord(l)
		if ok != (want != "") || (ok && got.String() != want) {
			t.Errorf("MatchDiscord(%q) = %v, %v; want %q", l, got, ok, want)
		}
	}
}

func TestMatchDiscord(t *testing.T) {
	t.Parallel()
	c := load(t)
	tests := []struct {
		l    discord.Locale
		want string
	}{
		{discord.LocaleEnglishGB, "en"},
		{discord.LocaleGerman, "de"},
		{discord.LocalePortugueseBR, "pt-BR"},
		{discord.LocalePolish, "pl"},
		{discord.LocaleFrench, ""}, // not shipped
		{discord.LocaleChineseTW, ""},
		{discord.LocaleUnknown, ""},
	}
	for _, tt := range tests {
		got, ok := c.MatchDiscord(tt.l)
		if tt.want == "" {
			if ok {
				t.Errorf("MatchDiscord(%q) = %v, want none", tt.l, got)
			}
			continue
		}
		if !ok || got.String() != tt.want {
			t.Errorf("MatchDiscord(%q) = %v, %v; want %s", tt.l, got, ok, tt.want)
		}
	}
}

func TestPrinter(t *testing.T) {
	t.Parallel()
	c := load(t)
	de, pl, en := language.German, language.Polish, language.English
	copies := func(n int) []msgfmt.Arg { return []msgfmt.Arg{{Name: "copies", Value: n}} }
	quoted := func(s string) []msgfmt.Arg { return []msgfmt.Arg{{Name: "input", Value: core.Quoted(s)}} }
	tests := []struct {
		name          string
		tags          []language.Tag
		id, pattern   string
		args          []msgfmt.Arg
		want, wantTag string
	}{
		{"own locale", []language.Tag{de}, "host.expired", "Expired.", nil, "Abgelaufen.", "de"},
		{"own locale by base", []language.Tag{language.MustParse("de-AT")}, "host.expired", "", nil, "Abgelaufen.", "de"},
		{"missing falls back to English", []language.Tag{de}, "host.error", "", nil, "Error. Logged.", "de"},
		{"plural in German", []language.Tag{de}, "antispam.dup_title", "", copies(1), "Doppelter Spam: 1 Kopie", "de"},
		{"German numbers", []language.Tag{de}, "antispam.dup_title", "", copies(1500), "Doppelter Spam: 1.500 Kopien", "de"},
		{"Polish few", []language.Tag{pl}, "antispam.dup_title", "", copies(3), "Zduplikowany spam: 3 kopie", "pl"},
		{"Polish many", []language.Tag{pl}, "antispam.dup_title", "", copies(5), "Zduplikowany spam: 5 kopii", "pl"},
		{"reader then server", []language.Tag{pl, de}, "host.expired", "", nil, "Abgelaufen.", "pl"},
		{"reader not shipped: server", []language.Tag{language.French, de}, "host.expired", "", nil, "Abgelaufen.", "de"},
		{"nothing shipped: English", []language.Tag{language.Japanese}, "host.expired", "", nil, "Expired.", "en"},
		{"no tags: English", nil, "antispam.dup_title", "", copies(2), "Duplicate spam: 2 copies", "en"},
		{"English reader, German server", []language.Tag{en, de}, "host.expired", "", nil, "Expired.", "en"},
		{"English rules in the fallback", []language.Tag{de}, "antispam.alert.reason", "", []msgfmt.Arg{{Name: "channels", Value: "<#1>, <#2>"}}, "Posted in <#1>, <#2>", "de"},
		{"no catalog has it: pattern", []language.Tag{de}, "status.ping", "Ping: {n, number} ms", []msgfmt.Arg{{Name: "n", Value: 1200}}, "Ping: 1,200 ms", "de"},
		{"pattern doesn't parse", []language.Tag{de}, "status.ping", "Ping: {n", nil, "Ping: {n", "de"},
		{"nothing at all: the ID", []language.Tag{de}, "status.ping", "", nil, "status.ping", "de"},
		{"missing argument", []language.Tag{de}, "antispam.dup_title", "", nil, "Doppelter Spam: {copies} Kopien", "de"},
		{"Quoted in the outer message's locale", []language.Tag{de}, "host.refused", "", quoted("x{y}"), "Abgelehnt: „x{y}“", "de"},
		{"Quoted escaped as the CLI", []language.Tag{de}, "host.refused", "", quoted(`a"b`), "Abgelehnt: „a\\\"b“", "de"},
		{"Quoted in English, byte-identical to core", nil, "host.refused", "", quoted(`a"b`), "Refused: " + core.Msg{ID: "x.q", Pattern: "{q}", Args: []core.Arg{{Name: "q", Value: core.Quoted(`a"b`)}}}.English(), "en"},
		{"outer falls back to English: Quoted in English too", []language.Tag{de}, "host.denied", "", quoted("x"), `Denied: "x"`, "de"},
		{"outer from the pattern: Quoted in English", []language.Tag{de}, "status.bad", "Not an ID: {input}", quoted("x"), `Not an ID: "x"`, "de"},
		{"outer in the server's locale: its quotes", []language.Tag{pl, de}, "host.refused", "", quoted("x"), "Abgelehnt: „x“", "pl"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := c.Printer(tt.tags...)
			if got := p.Tag().String(); got != tt.wantTag {
				t.Errorf("Tag() = %s, want %s", got, tt.wantTag)
			}
			if got := p.Render(tt.id, tt.pattern, tt.args); got != tt.want {
				t.Errorf("Render(%s) = %q, want %q", tt.id, got, tt.want)
			}
		})
	}
}

// TestCatalogEnglish: English gives an English message's pattern as its file writes it, ICU
// quoting included, while the printer renders it unquoted; other locales' messages and unknown
// IDs aren't English's.
func TestCatalogEnglish(t *testing.T) {
	t.Parallel()
	c, err := Load(fstest.MapFS{
		"locales.json": file(`[{"tag": "en", "name": "English"}, {"tag": "de", "name": "Deutsch"}]`),
		"en/things.json": file(`{"@@locale": "en", "@@x-owner": "internal/things",
			"settings.page.help": "https URL with '{pkg}' for the package name.",
			"@settings.page.help": {"description": "d"},
			"plain": "It's here.", "@plain": {"description": "d"}}`),
		"de/things.json": file(`{"@@locale": "de", "only_de": "Nur hier."}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	const quoted = "https URL with '{pkg}' for the package name."
	if got, ok := c.English("things.settings.page.help"); !ok || got != quoted {
		t.Errorf("English(help) = %q, %v; want %q", got, ok, quoted)
	}
	if got := c.Printer().Text(core.Msg{ID: "things.settings.page.help", Pattern: quoted}); got != "https URL with {pkg} for the package name." {
		t.Errorf("Text(help) = %q, want the braces unquoted", got)
	}
	if got, ok := c.English("things.plain"); !ok || got != "It's here." {
		t.Errorf("English(plain) = %q, %v", got, ok)
	}
	for _, id := range []core.MsgID{"things.only_de", "things.gone", ""} {
		if got, ok := c.English(id); ok {
			t.Errorf("English(%q) = %q, true; want not English's", id, got)
		}
	}
	// The shipped catalog: extensions' page_url help is quoted in the file, unquoted on screen.
	shipped, err := Load(locales.FS)
	if err != nil {
		t.Fatal(err)
	}
	const id = "extensions.settings.repositories.page_url.help"
	raw, ok := shipped.English(id)
	if !ok || !strings.Contains(raw, "'{pkg}'") {
		t.Fatalf("English(%s) = %q, %v; want the quoted placeholder", id, raw, ok)
	}
	if got := shipped.Printer().Text(core.Msg{ID: id, Pattern: raw}); got != "https URL with {pkg} for the package name, for the page link." {
		t.Errorf("Text(%s) = %q", id, got)
	}
}
