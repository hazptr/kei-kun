package tags

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
)

func TestUsesTemplates(t *testing.T) {
	t.Parallel()
	for content, want := range map[string]bool{
		"plain":                             false,
		"{user} {mention} {channel} {args}": false,
		"json {\n}":                         false,
		"{}":                                false,
		"{user(id)}":                        true,
		"{if({args}==x):yes|no}":            true,
		"{{user}}":                          false,
		"{random:a,b}":                      true,
		"hi {User}":                         true,
		"{date}":                            true, // later than the first five
		"{args:x}":                          true,
	} {
		if got := usesTemplates(Body{Content: content}); got != want {
			t.Errorf("usesTemplates(Body{Content: %q}) = %v", content, got)
		}
	}
}

func TestReadFile(t *testing.T) {
	t.Parallel()
	f, warnings, err := ReadFile([]byte(`{"tags":[{"name":"guide","content":"x","aliases":["c"],"owner_id":"1215000000000000020","uses":3,
		"created_at":"2024-03-01T10:00:00Z"}]}`), FormatKei)
	if err != nil || warnings != nil || len(f.Tags) != 1 || f.Tags[0].OwnerID != staffID || f.Tags[0].CreatedAt == nil {
		t.Fatalf("ReadFile = %+v, %q, %v", f, warnings, err)
	}
	if _, _, readErr := ReadFile([]byte(`{"tags":[{"name":"guide","content":"x","bogus":{}}]}`), FormatKei); readErr == nil {
		t.Error("kei format took an unknown field")
	}
	if _, _, readErr := ReadFile([]byte(`{"version":3,"tags":[]}`), FormatKei); readErr == nil {
		t.Error("kei format took an unknown version")
	}
	if _, _, readErr := ReadFile([]byte(`[]`), "yaml"); readErr == nil {
		t.Error("unknown format read")
	}
	carlBody := `{"guild_roles":[],"tags":[{"name":"guide","content":"x {delete}","owner_id":"1215000000000000020","embed":"{}"}]}`
	for _, format := range []string{FormatCarl, FormatAuto} {
		f, _, err = ReadFile([]byte(carlBody), format)
		if err != nil || len(f.Tags) != 1 || f.Tags[0].OwnerID != staffID || !f.Tags[0].DeleteCall || f.Tags[0].Content != "x" {
			t.Errorf("carl (%s) = %+v, %v", format, f, err)
		}
	}
	// A kei-kun export is no Carl body: refused as one, naming the format to use.
	for _, kei := range []string{
		`{"tags":[{"name":"guide","content":"x"}]}`,
		`{"guild_roles":[],"tags":[{"name":"guide","content":"x","allowed_roles":["1"]}]}`,
		`{"guild_roles":[],"tags":[{"name":"guide","content":"x","delete_call":true}]}`,
	} {
		if _, _, err := ReadFile([]byte(kei), FormatCarl); err == nil || !strings.Contains(err.Error(), "format kei") {
			t.Errorf("kei file %s read as carl: %v", kei, err)
		}
	}
}

func TestDetectFormat(t *testing.T) {
	t.Parallel()
	for data, want := range map[string]string{
		`{"endpoints":{}}`:             FormatCarl,
		`{"guild_roles":[],"tags":[]}`: FormatCarl,
		`{"tags":[]}`:                  FormatKei,
		`not json`:                     FormatKei,
	} {
		if got := DetectFormat([]byte(data)); got != want {
			t.Errorf("DetectFormat(%s) = %s", data, got)
		}
	}
}

// An export imports back unchanged under the default format, options and all.
func TestExportImportsBackDetected(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.createWith("guide", "Read the guide", Options{AllowedRoles: []snowflake.ID{mgrRole}, DeleteCall: true}, "howto")
	body, _, err := e.m.export(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	f, _, err := ReadFile(body, FormatAuto)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := Import(t.Context(), e.pool, discordtest.GuildID, &f, ImportOptions{})
	if err != nil || !slices.Equal(lines(rep), []string{"unchanged guide"}) {
		t.Errorf("re-import %q, %v", lines(rep), err)
	}
}

func lines(r Report) []string {
	out := make([]string, len(r.Lines))
	for i, l := range r.Lines {
		out[i] = l.Action + " " + l.Name
		if l.Review {
			out[i] += " (review)"
		}
	}
	return out
}

func TestImport(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := t.Context()
	g := discordtest.GuildID
	e.create("existing", "same body", "ex")
	e.create("differs", "old")
	at := time.Date(2024, 3, 1, 10, 0, 0, 0, time.UTC)
	file := &File{Tags: []FileTag{
		{Name: "cf", Content: "Cloudflare", Aliases: []string{"cloudflare", "existing", "c f", "CF"}, OwnerID: modID, Uses: 12, CreatedAt: &at},
		{Name: "script", Content: "{if({args}):yes|no}"},
		{Name: "existing", Content: "same body", Aliases: []string{"existing2"}},
		{Name: "differs", Content: "new"},
		{Name: "CF", Content: "duplicate in the file"},
		{Name: "EX", Content: "an alias's name"},
		{Name: "bad name", Content: "x"},
		{Name: "blank", Content: "  "},
	}}
	before := e.version()
	dry, err := Import(ctx, e.pool, g, file, ImportOptions{DryRun: true, Owner: ownerID})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"created cf", "alias cloudflare", "alias skipped existing", "alias skipped c f",
		"created script (review)",
		"unchanged existing", "alias existing2",
		"conflict differs",
		"skipped CF",
		"conflict EX",
		"skipped bad name",
		"skipped blank",
	}
	if got := lines(dry); !slices.Equal(got, want) {
		t.Fatalf("dry run report:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if e.version() != before {
		t.Error("the dry run moved the version")
	}
	if e.m.index.load(ctx) != nil || e.m.index.get().tags != 2 {
		t.Fatal("the dry run wrote tags")
	}
	got, err := Import(ctx, e.pool, g, file, ImportOptions{Owner: ownerID})
	if err != nil || !slices.Equal(lines(got), want) {
		t.Fatalf("import = %q, %v", lines(got), err)
	}
	if e.version() != before+1 {
		t.Errorf("version %d, want %d", e.version(), before+1)
	}
	if err = e.m.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	snap := e.m.index.get()
	cf, ok := snap.lookup("cloudflare")
	if !ok || cf.content != "Cloudflare" {
		t.Fatalf("cf not imported: %+v", cf)
	}
	tag, _ := e.tag(cf.id)
	if tag.OwnerID != modID || tag.Uses != 12 || !tag.CreatedAt.Equal(at) || tag.Review {
		t.Errorf("cf stored %+v", tag)
	}
	script, _ := snap.lookup("script")
	if tag, _ := e.tag(script.id); tag.OwnerID != ownerID || !tag.Review || tag.Content != "{if({args}):yes|no}" {
		t.Errorf("script stored %+v", tag)
	}
	if d, _ := snap.lookup("differs"); d.content != "old" {
		t.Error("a conflict was overwritten")
	}

	// A second run writes nothing.
	again, err := Import(ctx, e.pool, g, file, ImportOptions{Owner: ownerID})
	if err != nil {
		t.Fatal(err)
	}
	if again.Count(ActCreated)+again.Count(ActAlias)+again.Count(ActReplaced) != 0 || again.Count(ActUnchanged) != 3 {
		t.Errorf("second run %q", lines(again))
	}
	if e.version() != before+1 {
		t.Error("a second run moved the version")
	}

	// --replace takes the file's body, flagged by its own TagScript.
	rep, err := Import(ctx, e.pool, g, &File{Tags: []FileTag{{Name: "DIFFERS", Content: "new {x}"}}}, ImportOptions{Replace: true})
	if err != nil || !slices.Equal(lines(rep), []string{"replaced DIFFERS (review)"}) {
		t.Fatalf("replace = %q, %v", lines(rep), err)
	}
	if err := e.m.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	d, _ := e.m.index.get().lookup("differs")
	if tag, _ := e.tag(d.id); tag.Content != "new {x}" || !tag.Review || tag.Name != "differs" {
		t.Errorf("replaced %+v", tag)
	}
}

func TestImportOwnerAndLimits(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := t.Context()
	g := discordtest.GuildID
	rep, err := Import(ctx, e.pool, g, &File{Tags: []FileTag{{Name: "orphan", Content: "x"}}}, ImportOptions{})
	if err != nil || rep.Lines[0].Action != ActSkipped || !strings.Contains(rep.Lines[0].Detail, "no owner") {
		t.Errorf("no owner: %+v, %v", rep, err)
	}
	aliases := make([]string, MaxAliases+1)
	for i := range aliases {
		aliases[i] = "a" + string(rune('a'+i))
	}
	rep, err = Import(ctx, e.pool, g, &File{Tags: []FileTag{{Name: "many", Content: "x", Aliases: aliases}}}, ImportOptions{Owner: ownerID})
	if err != nil || rep.Count(ActAlias) != MaxAliases || rep.Lines[len(rep.Lines)-1].Action != ActNoAlias {
		t.Errorf("alias cap: %q, %v", lines(rep), err)
	}
	e.bulk(MaxTags - 2)
	rep, err = Import(ctx, e.pool, g, &File{Tags: []FileTag{{Name: "one", Content: "x"}, {Name: "two", Content: "x"}}}, ImportOptions{Owner: ownerID})
	if err != nil || !slices.Equal(lines(rep), []string{"created one", "skipped two"}) {
		t.Errorf("tag cap: %q, %v", lines(rep), err)
	}
}

func TestExportImportsBack(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.create("cf", "Cloudflare", "cloudflare")
	var rows []stored
	if err := e.m.read(t.Context(), func(q db.DBTX) error {
		var err error
		rows, err = allTags(t.Context(), q, discordtest.GuildID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	body, err := exportJSON(rows)
	if err != nil {
		t.Fatal(err)
	}
	f, _, err := ReadFile(body, FormatKei)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := Import(t.Context(), e.pool, discordtest.GuildID, &f, ImportOptions{})
	if err != nil || !slices.Equal(lines(rep), []string{"unchanged cf"}) {
		t.Errorf("re-import %q, %v", lines(rep), err)
	}
}

func TestImportRefusesBadAliases(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	f := &File{Tags: []FileTag{
		{Name: "cf", Content: "x", Aliases: []string{"nul\x00", ".", "..", "ok"}},
		{Name: "..", Content: "x"},
		{Name: "next", Content: "y"},
	}}
	rep, err := Import(t.Context(), e.pool, discordtest.GuildID, f, ImportOptions{Owner: ownerID})
	want := []string{"created cf", "alias skipped nul\x00", "alias skipped .", "alias skipped ..", "alias ok", "skipped ..", "created next"}
	if err != nil || !slices.Equal(lines(rep), want) {
		t.Fatalf("import %q, %v", lines(rep), err)
	}
	if d := rep.Lines[1].Detail; d != msgNameChars().English() {
		t.Errorf("NUL alias detail %q", d)
	}
	if d := rep.Lines[2].Detail; d != msgNameDots().English() {
		t.Errorf("dot alias detail %q", d)
	}
	if got, _ := e.tag(tagIDByName(t, e, "cf")); !slices.Equal(got.Aliases, []string{"ok"}) {
		t.Errorf("aliases %q", got.Aliases)
	}
}

// TestImportReviewDiffers: the same body flagged for review on one side only is no "unchanged",
// as the bot sends its placeholders as text or fills them by that flag.
func TestImportReviewDiffers(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	in := func(version int, o ImportOptions) string {
		t.Helper()
		f := &File{Version: version, Tags: []FileTag{{Name: "t", Content: "{date} {if(x):y}"}}}
		o.Owner = ownerID
		rep, err := Import(t.Context(), e.pool, discordtest.GuildID, f, o)
		if err != nil || len(rep.Lines) != 1 {
			t.Fatal(rep, err)
		}
		return strings.TrimSpace(lines(rep)[0] + " " + rep.Lines[0].Detail)
	}
	replace := ImportOptions{Replace: true}
	for i, c := range []struct {
		version int
		o       ImportOptions
		want    string
		review  bool
	}{
		{0, ImportOptions{}, "created t (review)", true},
		{0, replace, "unchanged t (review)", true},
		{fileVersion, ImportOptions{}, "conflict t review differs", true},
		{fileVersion, replace, "replaced t review differs", false},
		{fileVersion, ImportOptions{}, "unchanged t", false},
		{0, ImportOptions{}, "conflict t (review) review differs", false},
	} {
		if got := in(c.version, c.o); got != c.want {
			t.Errorf("%d: %q, want %q", i, got, c.want)
		}
		if tg, _ := e.tag(tagIDByName(t, e, "t")); tg.Review != c.review {
			t.Errorf("%d: review %v", i, tg.Review)
		}
	}
}

// tagIDByName is the ID of the tag stored under name.
func tagIDByName(t *testing.T, e *env, name string) int64 {
	t.Helper()
	var id int64
	if err := e.pool.QueryRow(t.Context(), `SELECT tag_id FROM tag_names WHERE guild_id = $1 AND name = $2`,
		int64(discordtest.GuildID), name).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestExportKeepsHTMLCharacters(t *testing.T) {
	t.Parallel()
	body, err := exportJSON([]stored{{ID: 1, Name: "html", Content: "<b>a & b</b>", OwnerID: ownerID}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"content": "<b>a & b</b>"`) {
		t.Errorf("export escaped HTML:\n%s", body)
	}
}
