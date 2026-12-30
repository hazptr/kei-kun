package main

import (
	"context"
	"encoding/json"
	"io/fs"
	"log/slog"
	"maps"
	"net"
	"path"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/settingsapi"
	"github.com/hazptr/kei-kun/locales"
)

// unusedSettingsMessages are the settings messages (keys under "settings.") of the English files
// in fsys that named lacks, by ID, sorted.
func unusedSettingsMessages(fsys fs.FS, named map[core.MsgID]bool) ([]core.MsgID, error) {
	files, err := fs.Glob(fsys, "en/*.json")
	if err != nil {
		return nil, err
	}
	var unused []core.MsgID
	for _, file := range files {
		data, err := fs.ReadFile(fsys, file)
		if err != nil {
			return nil, err
		}
		var members map[string]json.RawMessage
		if err := json.Unmarshal(data, &members); err != nil {
			return nil, err
		}
		ns := strings.TrimSuffix(path.Base(file), ".json")
		for key := range members {
			id := core.MsgID(ns + "." + key)
			if strings.HasPrefix(key, "settings.") && !named[id] {
				unused = append(unused, id)
			}
		}
	}
	slices.Sort(unused)
	return unused, nil
}

// TestSettingsMessagesUsed: every settings message of the shipped English names a title,
// section, field, record field or choice of a group in settingsList (settings.MessageIDs), the
// reverse of CheckSpec's check. The settings namespace holds that package's own: no group names one.
func TestSettingsMessagesUsed(t *testing.T) {
	t.Parallel()
	named := map[core.MsgID]bool{}
	for _, g := range settingsList(&botSettings{}, i18ntest.ShippedLocales[settings.LiteralChoice](t), testGuild) {
		texts, ok := g.(interface{ messageIDs() []core.MsgID })
		if !ok {
			t.Fatalf("%T has no messageIDs", g)
		}
		for _, id := range texts.messageIDs() {
			named[id] = true
		}
	}
	unused, err := unusedSettingsMessages(locales.FS, named)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range unused {
		t.Errorf("settings message %s: no group of settingsList has it", id)
	}
	for id := range named {
		if ns, _, _ := strings.Cut(string(id), "."); ns == "settings" {
			t.Errorf("settings namespace message %s: a group's", id)
		}
	}
}

// TestUnusedSettingsMessages: the reverse check's fixture: a settings message no spec names is
// reported, other messages and metadata aren't.
func TestUnusedSettingsMessages(t *testing.T) {
	t.Parallel()
	fsys := fstest.MapFS{
		"locales.json": {Data: []byte(`[{"tag": "en", "name": "English"}]`)},
		"en/things.json": {Data: []byte(`{"@@locale": "en", "@@x-owner": "internal/things",
			"settings.title": "Things", "@settings.title": {"description": "d"},
			"settings.gone.label": "Gone", "@settings.gone.label": {"description": "d"},
			"reply": "Done.", "@reply": {"description": "d"}}`)},
	}
	got, err := unusedSettingsMessages(fsys, map[core.MsgID]bool{"things.settings.title": true})
	if err != nil {
		t.Fatal(err)
	}
	if want := []core.MsgID{"things.settings.gone.label"}; !slices.Equal(got, want) {
		t.Errorf("unused = %v, want %v", got, want)
	}
}

// TestSettingsCommandBrokenCatalog: a catalog that doesn't load fails the command (exit 1, the
// file and key named) before the database is reached; usage needs no catalog.
func TestSettingsCommandBrokenCatalog(t *testing.T) {
	t.Parallel()
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	connects := make(chan struct{}, 1)
	go func() { // ends when the listener closes
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			connects <- struct{}{}
			_ = c.Close()
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	broken := fstest.MapFS{
		"locales.json":   {Data: []byte(`[{"tag": "en", "name": "English"}]`)},
		"en/shared.json": {Data: []byte(`{"settings.title": "Shared {", "@settings.title": {"description": "d"}}`)},
	}
	get := env(map[string]string{"DATABASE_URL": "postgres://x@" + ln.Addr().String() + "/x?sslmode=disable"})
	var out, errOut strings.Builder
	code := settingsCommand(t.Context(), []string{"show"}, get, broken, &out, &errOut)
	if want := "kei-kun settings: load message catalogs: en/shared.json: settings.title: "; code != exitFailed ||
		out.Len() != 0 || !strings.HasPrefix(errOut.String(), want) {
		t.Errorf("= %d, out %q, err %q; want %d, err %q…", code, out.String(), errOut.String(), exitFailed, want)
	}
	out.Reset()
	errOut.Reset()
	if code := settingsCommand(t.Context(), []string{"--help"}, get, broken, &out, &errOut); code != exitOK || out.Len() == 0 {
		t.Errorf("--help with a broken catalog = %d, out %q, err %q", code, out.String(), errOut.String())
	}
	select {
	case <-connects:
		t.Error("the database was reached")
	case <-time.After(50 * time.Millisecond):
	}
}

// problemGroup is a described group whose snapshot carries problems.
type problemGroup struct {
	*settings.Group
	problems []core.FieldError
}

func (g problemGroup) Snapshot() settings.Doc {
	d := g.Group.Snapshot()
	d.Problems = g.problems
	return d
}

// pseudoSection is the settings section over every group of settingsList, each with a problem
// that names labels and choice labels, rendered by p.
func pseudoSection(t *testing.T, p *i18n.Printer) *settingsapi.API {
	t.Helper()
	reg := settings.NewRegistry(nil, discordtest.GuildID, i18ntest.English(t), slog.New(slog.DiscardHandler))
	if _, err := describeGroups(reg, i18ntest.ShippedLocales[settings.LiteralChoice](t)); err != nil {
		t.Fatal(err)
	}
	problems := map[string][]core.FieldError{
		"shared":   {core.ErrBetween("log_mod", 1, 2)},
		"access":   {core.ErrListedTwice("staff_roles", 5)},
		"modules":  {core.ErrNotString("antispam")},
		"antispam": {core.ErrAboveZeroWhen("honeypot_delete_messages", "honeypot_action", "softban")},
		// Not a duration: durations render as duration.Format writes them until they are messages.
		"modlog":      {core.ErrBetween("attachment_max_size", 1, 25)},
		"extensions":  {core.ErrRequiredWhen(core.ItemField("repositories", 1, "page_url"), core.ItemField("repositories", 1, "link"), "page")},
		"extannounce": {core.ErrListedTwice("routes", 5)},
		"extlookup":   {core.ErrNotString("answers")},
		"github":      {core.ErrRequiredWhen("hint_channels", "hints", "trial")},
		"filing":      {core.ErrNotIssueForm(core.ItemField("forms", 1, "form"))},
		"tags":        {core.ErrAtMostItems("prefix", 5)},
		"welcome":     {core.ErrNotString("tag")},
		"levels":      {core.ErrAtLeast("xp_max", 15)},
		"mod":         {core.ErrNotBool("native_cases")},
		"emoji":       {core.ErrNotBool("seventv")},
		"reports":     {core.ErrNotString("channel")},
		"quotes":      {core.ErrAtMostItems("exempt_channels", 25)},
		"starboard":   {core.ErrBetween("stars_needed", 1, 50)},
		"updates":     {core.ErrNotString("channel")},
	}
	groups := reg.Groups()
	if names := slices.Sorted(maps.Keys(problems)); len(names) != len(groups) {
		t.Fatalf("problems for %v, groups %d", names, len(groups))
	}
	eds := make([]settingsapi.Editor, len(groups))
	for i, g := range groups {
		eds[i] = problemGroup{Group: g, problems: problems[g.Name()]}
	}
	api, err := settingsapi.New(settingsapi.Deps{
		Groups: eds, Cache: discordtest.Caches(), GuildID: discordtest.GuildID,
		Scopes:    noScopes{},
		Revisions: reg, People: noPeople{},
		Locales:     i18ntest.Fixed{Printer: p},
		Description: func(context.Context) (string, error) { return "", nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	return api
}

// groupTexts are the rendered texts of an index: titles, sections, labels, help, choice labels
// (but shared.locale's, literals) and problems.
func groupTexts(idx settingsapi.Index) []string {
	var out []string
	choices := func(cs []settingsapi.Choice) {
		for _, c := range cs {
			out = append(out, c.Label)
		}
	}
	for i := range idx.Groups {
		g := &idx.Groups[i]
		out = append(out, g.Title)
		for _, p := range g.Problems {
			out = append(out, p.Message)
		}
		for j := range g.Sections {
			s := &g.Sections[j]
			out = append(out, s.Title)
			for k := range s.Fields {
				f := &s.Fields[k]
				out = append(out, f.Label, f.Help)
				if g.Name != "shared" || f.Key != "locale" { // each language's own name, the same in every locale
					choices(f.Choices)
				}
				for n := range f.Items {
					it := &f.Items[n]
					out = append(out, it.Label, it.Help)
					choices(it.Choices)
				}
			}
		}
	}
	return out
}

// TestGroupsPseudo: GET /groups in en-XA, field errors included, has every text from the
// catalog; the same section in English renders the field errors with labels and choice labels.
func TestGroupsPseudo(t *testing.T) {
	t.Parallel()
	var idx settingsapi.Index
	if err := json.Unmarshal(serveGroups(t, pseudoSection(t, i18ntest.Pseudo(t)), ""), &idx); err != nil {
		t.Fatal(err)
	}
	texts := groupTexts(idx)
	if len(texts) < 100 {
		t.Fatalf("%d texts, want every group's", len(texts))
	}
	for _, text := range texts {
		if !strings.ContainsRune(text, '⟦') {
			t.Errorf("en-XA: %q not rendered by the pseudo-locale", text)
		}
	}
	i18ntest.NoEnglish(t, texts...)

	if err := json.Unmarshal(serveGroups(t, pseudoSection(t, i18ntest.Catalog(t).Printer()), ""), &idx); err != nil {
		t.Fatal(err)
	}
	var got []string
	for i := range idx.Groups {
		for _, p := range idx.Groups[i].Problems {
			got = append(got, p.Message)
		}
	}
	want := []string{
		"Mod log: must be between 1 and 2.",
		"Anti-spam: must be a string.",
		"Delete messages: must be above 0 when Honeypot action is Softban.",
		"Largest file: must be between 1 and 25.",
		"Repositories 1: Page URL: must be set when Repositories 1: Link is Page.",
		"Channel per repository: lists 5 twice.",
		"Answers: must be a string.",
		"Issue hint channels: must be set when Issue hints is Shadow.",
		"Forms 1: Form: must be an issue form as owner/name/file.yml.",
		"Prefixes: must have at most 5 items.",
		"Tag: must be a string.",
		"Maximum XP: must be at least 15.",
		"Cases from Discord: must be true or false.",
		"7TV: must be true or false.",
		"Channel: must be a string.",
		"Ignored channels: must have at most 25 items.",
		"Stars needed: must be between 1 and 50.",
		"Channel: must be a string.",
	}
	if !slices.Equal(got, want) {
		t.Errorf("English field errors =\n%q\nwant\n%q", got, want)
	}
}

// noScopes knows no scope: the groups' scope lines show nothing.
type noScopes struct{}

func (noScopes) Label(core.CapID) (core.Msg, bool) { return core.Msg{}, false }

func (noScopes) ScopeLabel(core.ScopeID) (core.Msg, bool) { return core.Msg{}, false }

// noPeople names nobody.
type noPeople struct{}

func (noPeople) Resolve(context.Context, []snowflake.ID, map[snowflake.ID]people.Person) map[snowflake.ID]people.Person {
	return map[snowflake.ID]people.Person{}
}

// messageIDs are the IDs of the group's text.
func (e *entry[T]) messageIDs() []core.MsgID { return settings.MessageIDs(e.spec) }
