package main

import (
	"bytes"
	"encoding/json/jsontext"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/text/language"

	"github.com/hazptr/kei-kun/internal/msgfmt"
)

// fixture is a module with one owner per case: an exported shared namespace used from another
// package (common → internal/i18n), core's own (internal/core: unqualified types, Ref, value
// Duration and Msg arguments, the time import), a feature with grouped parameters, a nested
// select and plural, keyword and snake_case placeholders, a Size and a long Duration (with a
// Size example), settings messages, and same-named fields,
// methods, keys and locals that aren't references (antispam), an owner of settings messages
// only (status), and a web-* namespace with its owner directory. For the catalog checks it has
// limits (x-max, an example, a Quoted example, an x-discord message), Discord markup, and
// translations passing every check: de (a plain int written as a plural, an empty message,
// its own quote marks) and fr ("many", an elision, a doubled apostrophe). Its messages_gen.go
// files are the golden output; I18NGEN_UPDATE=1 rewrites them.
const fixture = "testdata/module"

// gofumpt is the version golangci-lint (GOLANGCI_LINT_VERSION in the Makefile) formats with.
const gofumpt = "mvdan.cc/gofumpt@v0.12.0"

// copyFixture is a writable copy of the fixture module.
func copyFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(fixture)); err != nil {
		t.Fatalf("copy fixture: %v", err)
	}
	return dir
}

// edit replaces from with to in the file rel of the module root, which must contain from.
func edit(t *testing.T, root, rel, from, to string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	if !bytes.Contains(data, []byte(from)) {
		t.Fatalf("%s doesn't contain %q", rel, from)
	}
	if err := os.WriteFile(p, bytes.Replace(data, []byte(from), []byte(to), 1), 0o600); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

// write creates the file rel under root with its directories.
func write(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// golden compares got with the file at p, or writes it with I18NGEN_UPDATE=1.
func golden(t *testing.T, p string, got []byte) {
	t.Helper()
	if os.Getenv("I18NGEN_UPDATE") == "1" {
		if err := os.WriteFile(p, got, 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s differs from the golden file; got:\n%s", p, got)
	}
}

func TestGolden(t *testing.T) {
	t.Parallel()
	g, err := plan(os.DirFS(fixture))
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	want := []string{"internal/antispam/messages_gen.go", "internal/core/messages_gen.go", "internal/i18n/messages_gen.go"}
	if got := sortedKeys(g.files); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("generated files = %v, want %v", got, want)
	}
	for _, rel := range want {
		golden(t, filepath.Join(fixture, filepath.FromSlash(rel)), g.files[rel])
	}
	if err := checkTree(os.DirFS(fixture), io.Discard); err != nil {
		t.Errorf("checkTree(fixture): %v", err)
	}
}

// TestRenderImports is a file importing time, snowflake and core, in gci's three groups, with
// grouped parameters.
func TestRenderImports(t *testing.T) {
	t.Parallel()
	p := func(name, typ string) param { return param{name: name, goName: goParam(name), goType: typ} }
	o := owner{dir: "internal/feat", pkg: "feat", accessors: []accessor{{
		name: "msgMixed", id: "feat.mixed",
		msg: message{key: "mixed", pattern: "{a} {b} {c} {d} {e} {f} {g}", params: []param{
			p("a", "int"), p("b", "int"), p("c", "string"), p("d", "time.Duration"), p("e", "time.Duration"), p("f", "core.Quoted"),
			p("g", "snowflake.ID"),
		}},
	}}}
	src, err := render(o, "example.com/bot")
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "testdata/render/messages_gen.go", src)
	if !bytes.Contains(src, []byte("func msgMixed(a, b int, c string, d, e time.Duration, f core.Quoted, g snowflake.ID) core.Msg")) {
		t.Errorf("parameters not grouped:\n%s", src)
	}
}

// TestGofumpt formats every golden file with gofumpt -extra (group-params), as make lint does.
func TestGofumpt(t *testing.T) {
	t.Parallel()
	files := []string{
		"testdata/render/messages_gen.go",
		fixture + "/internal/antispam/messages_gen.go",
		fixture + "/internal/core/messages_gen.go",
		fixture + "/internal/i18n/messages_gen.go",
	}
	cmd := exec.CommandContext(t.Context(), "go", append([]string{"run", gofumpt, "-extra", "-l"}, files...)...)
	cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod", "GOWORK=off")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil || len(out) > 0 {
		t.Errorf("gofumpt -extra -l: %v; not formatted:\n%s%s", err, out, stderr.String())
	}
}

// TestGoldenCompiles builds the fixture module, generated files included.
func TestGoldenCompiles(t *testing.T) {
	t.Parallel()
	cmd := exec.CommandContext(t.Context(), "go", "build", "./...")
	cmd.Dir = fixture
	cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod", "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build in the fixture: %v\n%s", err, out)
	}
}

func TestGoType(t *testing.T) {
	t.Parallel()
	for typ, want := range map[string]string{
		"String":   "string",
		"int":      "int",
		"num":      "float64",
		"Duration": "time.Duration",
		"Size":     "core.Size",
		"Ref":      "core.Ref",
		"Quoted":   "core.Quoted",
		"Msg":      "core.Msg",
		"ID":       "snowflake.ID",
	} {
		if got, ok := goType(typ); !ok || got != want {
			t.Errorf("goType(%q) = %q, %v; want %q", typ, got, ok, want)
		}
	}
	for _, typ := range []string{"", "string", "Int", "Time", "float"} {
		if got, ok := goType(typ); ok {
			t.Errorf("goType(%q) = %q, want unknown", typ, got)
		}
	}
}

// TestKindTypes is the argument types each placeholder kind takes, in core (every type), in a
// feature (no Ref or ID) and in a web-* namespace (no Ref, ID, Duration, Size or Msg either).
func TestKindTypes(t *testing.T) {
	t.Parallel()
	all := []string{"String", "int", "num", "Duration", "Size", "Ref", "Quoted", "Msg", "ID"}
	tests := []struct {
		pattern string
		accepts []string
	}{
		{"{x}", all},
		{"{x, number}", []string{"int", "num"}},
		{"{x, plural, one {#} other {#}}", []string{"int", "num"}},
		{"{x, select, a {A} other {B}}", []string{"String"}},
		{"{x, select, a {{x}} other {B}}", []string{"String"}},
	}
	refused := map[string][]string{
		corePkg: nil, "internal/antispam": {"Ref", "ID"}, "web/src": {"Ref", "ID", "Duration", "Size", "Msg"},
	}
	for _, owner := range slices.Sorted(maps.Keys(refused)) {
		for _, tt := range tests {
			for _, typ := range all {
				_, err := readMessage("k", members(t, tt.pattern, typ), owner, owner == "web/src")
				want := slices.Contains(tt.accepts, typ) && !slices.Contains(refused[owner], typ)
				if (err == nil) != want {
					t.Errorf("%s: %s with type %s: err = %v, want accepted %v", owner, tt.pattern, typ, err, want)
				}
			}
		}
	}
}

// members is a catalog object with the message "k" of pattern, its placeholder x of type typ
// (a Duration with the narrow format).
func members(t *testing.T, pattern, typ string) map[string]jsontext.Value {
	t.Helper()
	format := ""
	if typ == "Duration" {
		format = `, "format": "narrow"`
	}
	return map[string]jsontext.Value{
		"k":  jsontext.Value(`"` + pattern + `"`),
		"@k": jsontext.Value(`{"description": "d", "placeholders": {"x": {"type": "` + typ + `"` + format + `}}}`),
	}
}

func TestCatalogErrors(t *testing.T) {
	t.Parallel()
	const anti, core = "locales/en/antispam.json", "locales/en/core.json"
	const newKey = `"expired": "Expired.",`
	tests := []struct {
		name, file, from, to, want string
	}{
		{"undeclared placeholder", anti, `"Expired."`, `"Expired {when}."`, "expired: placeholder when has no type"},
		{"declared, not used", anti, `"Ping: {ms, number} ms"`, `"Ping"`, "ping: placeholder ms is declared but not used"},
		{"plural of a string", anti, `"copies": { "type": "int" }`, `"copies": { "type": "String" }`, `dup_title: placeholder copies: a plural can't take type "String"`},
		{"select of a number", anti, `"action": { "type": "String" }`, `"action": { "type": "int" }`, `reason: placeholder action: a select can't take type "int"`},
		{"unknown type", anti, `"detail": { "type": "String" }`, `"detail": { "type": "Time" }`, `reason: placeholder detail: unknown type "Time"`},
		{"Ref outside core", anti, `"detail": { "type": "String" }`, `"detail": { "type": "Ref" }`, "reason: placeholder detail: type Ref is only for internal/core's messages"},
		{"ID outside core", anti, `"detail": { "type": "String" }`, `"detail": { "type": "ID" }`, "type ID is only for internal/core's messages"},
		{"doesn't parse", anti, `"Expired."`, `"Expired {"`, "antispam.json: expired: parse:"},
		{"no owner", anti, `"@@x-owner": "internal/antispam",`, ``, "antispam.json: @@x-owner must name"},
		{"owner outside the module", anti, `"internal/antispam"`, `"../antispam"`, "antispam.json: @@x-owner must name"},
		{"owner without Go", anti, `"internal/antispam"`, `"internal/nothing"`, "owner internal/nothing: not a directory"},
		{"same accessor twice", anti, newKey, newKey + ` "dup.title": "Dup", "@dup.title": {"description": "d"},`, "antispam.dup.title and antispam.dup_title both give antispam.msgDupTitle"},
		{"accessor declared by hand", anti, newKey, newKey + ` "helper": "Help", "@helper": {"description": "d"},`, "antispam.helper gives antispam.msgHelper, which internal/antispam already declares"},
		{"accessor shadows a core declaration", core, `"wrapped":`, `"above_zero": "Above 0", "@above_zero": {"description": "d"}, "wrapped":`, "core.above_zero gives core.MsgAboveZero, which internal/core already declares"},
		{"placeholder shadowing a core type", core, `"Error: {inner}"`, `"Error: {Msg}"`, "wrapped: placeholder Msg: name is not [a-z][a-z0-9_]*"},
		{"placeholder shadowing Duration", core, `"Error: {inner}"`, `"Error: {Duration}"`, "wrapped: placeholder Duration: name is not [a-z][a-z0-9_]*"},
		{"upper-case placeholder", anti, `"Expired."`, `"Expired {Count}."`, "expired: placeholder Count: name is not [a-z][a-z0-9_]*"},
		{"underscore placeholder", anti, `"Expired."`, `"Expired {_}."`, "expired: placeholder _: name is not [a-z][a-z0-9_]*"},
		{
			"placeholders giving one parameter", anti, newKey,
			newKey + ` "two": "{a_1} {a1}", "@two": {"description": "d", "placeholders": {"a_1": {"type": "int"}, "a1": {"type": "int"}}},`,
			"two: placeholders a_1 and a1 both give parameter a1",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			root := copyFixture(t)
			edit(t, root, tt.file, tt.from, tt.to)
			_, err := plan(os.DirFS(root))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("plan: %v, want an error containing %q", err, tt.want)
			}
		})
	}
}

// TestKeyNames: keys are [a-z][a-z0-9_]* parts joined by dots (ADR 0007 §5).
func TestKeyNames(t *testing.T) {
	t.Parallel()
	const newKey = `"expired": "Expired.",`
	for _, key := range []string{"dup-title", "über", "", "Foo", "2fa", "a..b", "a.", "alert.Title"} {
		t.Run(key, func(t *testing.T) {
			t.Parallel()
			root := copyFixture(t)
			edit(t, root, "locales/en/antispam.json", newKey, newKey+` "`+key+`": "x", "@`+key+`": {"description": "d"},`)
			want := "locales/en/antispam.json: \"" + key + "\": key is not [a-z][a-z0-9_]* parts joined by dots"
			if _, err := plan(os.DirFS(root)); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("plan: %v, want %q", err, want)
			}
		})
	}
}

// TestImportShadowed: an owner declaring the name of a package its generated file imports.
func TestImportShadowed(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ rel, decl, want string }{
		{"internal/core/core.go", "\nvar time = 0\n", "internal/core declares time"},
		{"internal/antispam/antispam.go", "\nvar core = 0\n", "internal/antispam declares core"},
	} {
		root := copyFixture(t)
		p := filepath.Join(root, filepath.FromSlash(tt.rel))
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		// The file's own import of the name goes, so the declaration is the only one.
		data = bytes.Replace(data, []byte("import \"time\"\n"), nil, 1)
		data = bytes.Replace(data, []byte("import \"example.com/bot/internal/core\"\n"), nil, 1)
		if err := os.WriteFile(p, append(data, tt.decl...), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := plan(os.DirFS(root)); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: plan: %v, want %q", tt.rel, err, tt.want)
		}
	}
}

// TestCheck is generate-check's part: drift in the generated files, then the scan.
func TestCheck(t *testing.T) {
	t.Parallel()
	gen := "internal/antispam/messages_gen.go"
	const code = "internal/antispam/antispam.go"
	tests := []struct {
		name     string
		rel      string
		from, to string
		remove   []string // files to delete instead
		want     string
		drift    bool // make generate fixes it
	}{
		{name: "generated file edited", rel: gen, from: `"Expired."`, to: `"Expired!"`, want: gen + ": stale", drift: true},
		{name: "catalog changed", rel: "locales/en/antispam.json", from: `"Expired."`, to: `"Too old."`, want: gen + ": stale", drift: true},
		{name: "generated file deleted", remove: []string{gen}, want: gen + ": missing", drift: true},
		{name: "namespace deleted", remove: []string{"locales/en/common.json", "locales/de/common.json"}, want: "internal/i18n/messages_gen.go: no catalog produces it", drift: true},
		{name: "unused accessor", rel: code, from: "msgDupTitle(3),", want: "antispam.msgDupTitle (antispam.dup_title) is unused"},
		{name: "a field of the name isn't a use", rel: code, from: "msgPing(1.5),", want: "antispam.msgPing (antispam.ping) is unused"},
		{name: "a local of the name isn't a use", rel: code, from: `msgRange("x", 1, 2, 3),`, want: "antispam.msgRange (antispam.range) is unused"},
		{name: "a method or an excluded file isn't a use", rel: code, from: `msgRefused("x"),`, want: "antispam.msgRefused (antispam.refused) is unused"},
		{name: "a test isn't a use", rel: code, from: "return msgExpired()", to: "return core.Msg{}", want: "antispam.msgExpired (antispam.expired) is unused"},
		{name: "unused exported accessor", rel: "internal/other/other.go", from: `tr.MsgQuoted("x")`, to: "0", want: "internal/i18n: i18n.MsgQuoted (common.quoted) is unused"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			root := copyFixture(t)
			for _, rel := range tt.remove {
				if err := os.Remove(filepath.Join(root, rel)); err != nil {
					t.Fatal(err)
				}
			}
			if tt.remove == nil {
				edit(t, root, tt.rel, tt.from, tt.to)
			}
			err := checkTree(os.DirFS(root), io.Discard)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("checkTree: %v, want an error containing %q", err, tt.want)
			}
			if !tt.drift {
				return // a scan finding: make generate doesn't fix it
			}
			r, err := os.OpenRoot(root)
			if err != nil {
				t.Fatal(err)
			}
			err = generate(r)
			if cerr := r.Close(); err != nil || cerr != nil {
				t.Fatalf("generate: %v, close: %v", err, cerr)
			}
			if err := checkTree(os.DirFS(root), io.Discard); err != nil {
				t.Errorf("checkTree after generate: %v", err)
			}
		})
	}
}

// TestWalkSkips: vendor and nested modules are outside the module's code: their generated-looking
// files aren't stale and their references aren't uses.
func TestWalkSkips(t *testing.T) {
	t.Parallel()
	root := copyFixture(t)
	stray := genHeader + "\n\npackage x\n"
	write(t, root, "vendor/example.com/x/messages_gen.go", stray)
	write(t, root, "tools/go.mod", "module example.com/tools\n\ngo 1.27.5\n")
	write(t, root, "tools/messages_gen.go", stray)
	write(t, root, "tools/use.go", "package tools\n\nimport tr \"example.com/bot/internal/i18n\"\n\nvar _ = tr.MsgQuoted(\"x\")\n")
	write(t, root, "vendor/example.com/x/use.go", "package x\n\nimport tr \"example.com/bot/internal/i18n\"\n\nvar _ = tr.MsgQuoted(\"x\")\n")
	if err := checkTree(os.DirFS(root), io.Discard); err != nil {
		t.Fatalf("checkTree with vendor and a nested module: %v", err)
	}
	edit(t, root, "internal/other/other.go", `tr.MsgQuoted("x")`, "0")
	err := checkTree(os.DirFS(root), io.Discard)
	want := "internal/i18n: i18n.MsgQuoted (common.quoted) is unused"
	if err == nil || err.Error() != want {
		t.Errorf("checkTree = %v, want only %q", err, want)
	}
}

// TestScanIgnoresSettings: settings messages, web-* namespaces and owners with no accessor get
// no accessor and no finding.
func TestScanIgnoresSettings(t *testing.T) {
	t.Parallel()
	g, err := plan(os.DirFS(fixture))
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range g.owners {
		for _, a := range o.accessors {
			if strings.Contains(a.id, ".settings.") || strings.HasPrefix(a.id, "web-") {
				t.Errorf("%s got accessor %s", a.id, a.name)
			}
		}
	}
	if _, ok := g.files["internal/status/messages_gen.go"]; ok {
		t.Error("status, with only settings messages, got a generated file")
	}
	if err := scan(os.DirFS(fixture), g); err != nil {
		t.Errorf("scan: %v", err)
	}
}

// TestPackageName: a file a build constraint excludes doesn't name the package.
func TestPackageName(t *testing.T) {
	t.Parallel()
	pkg, decls, err := readPackage(os.DirFS(fixture), "internal/antispam")
	if err != nil || pkg != "antispam" {
		t.Errorf("readPackage = %q, %v; want antispam", pkg, err)
	}
	if !decls["msgHelper"] || decls["msgRefused"] || !decls["holder"] {
		t.Errorf("declared = %v; want msgHelper and holder, not the method msgRefused", decls)
	}
}

func TestRun(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		args   []string
		edit   bool
		code   int
		stderr string
	}{
		{"clean", []string{"-root", fixture, "-check"}, false, 0, ""},
		{"finding", nil, true, 1, "i18ngen: internal/antispam: antispam.msgPing (antispam.ping) is unused"},
		{"positional argument", []string{"-check", "extra"}, false, 2, `i18ngen: unexpected argument "extra"`},
		{"unknown flag", []string{"-bogus"}, false, 2, "flag provided but not defined"},
		{"help", []string{"-h"}, false, 0, "-check"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			args := tt.args
			if tt.edit {
				root := copyFixture(t)
				edit(t, root, "internal/antispam/antispam.go", "msgPing(1.5),", "")
				args = []string{"-root", root, "-check"}
			}
			var stderr bytes.Buffer
			if code := run(args, io.Discard, &stderr); code != tt.code || !strings.Contains(stderr.String(), tt.stderr) {
				t.Errorf("run %v = %d, stderr %q; want %d with %q", args, code, stderr.String(), tt.code, tt.stderr)
			}
		})
	}
}

func TestNames(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		key      string
		exported bool
		want     string
	}{
		{"dup_title", false, "msgDupTitle"},
		{"alert.title", false, "msgAlertTitle"},
		{"level_2.up", false, "msgLevel2Up"},
		{"quoted", true, "MsgQuoted"},
		{"not_id_or_null", true, "MsgNotIDOrNull"},
		{"list_not_id", true, "MsgListNotID"},
		{"id.url_api", false, "msgIDURLAPI"},
		{"idle", false, "msgIdle"},
	} {
		if got := accessorName(tt.key, tt.exported); got != tt.want {
			t.Errorf("accessorName(%q, %v) = %q, want %q", tt.key, tt.exported, got, tt.want)
		}
	}
	for name, want := range map[string]string{
		"copies": "copies", "max_len": "maxLen", "type": "type_", "core": "core_", "time": "time_", "func": "func_",
		"snowflake": "snowflake_", "id": "id", "user_id": "userID", "id_list": "idList", "role_ids": "roleIDs",
	} {
		if got := goParam(name); got != want {
			t.Errorf("goParam(%q) = %q, want %q", name, got, want)
		}
	}
}

// TestCatalogChecks has a failing fixture for each catalog check of ADR 0007 §9 beyond
// generation's: the fixture with one edit (or one file added) and the finding it gives, or none
// for an edit the checks accept.
func TestCatalogChecks(t *testing.T) {
	t.Parallel()
	const en, de, fr, web = "locales/en/antispam.json", "locales/de/antispam.json", "locales/fr/antispam.json", "locales/en/web-shell.json"
	tests := []struct {
		name, file, from, to, want string
		add                        string // a file to write with to as its content, instead of an edit
	}{
		// The loader.
		{name: "English doesn't parse", file: en, from: `"Expired."`, to: `"Expired {"`, want: "locales: en/antispam.json: expired: "},
		{name: "translation doesn't parse", file: de, from: `"Abgelaufen."`, to: `"Abgelaufen {"`, want: "locales: de/antispam.json: expired: "},
		{name: "locale not in the manifest", add: "locales/es/antispam.json", to: `{"expired": "Caducado."}`, want: "locales/es: not in locales/locales.json"},
		// English.
		{name: "no description", file: en, from: `"description": "Reply: the interaction is too old.", `, to: ``, want: en + ": expired: no description"},
		{name: "empty description", file: en, from: `"Reply: the interaction is too old."`, to: `" "`, want: en + ": expired: no description"},
		{name: "settings message: undeclared placeholder", file: en, from: `"Anti-spam"`, to: `"Anti-spam {n}"`, want: en + ": settings.title: placeholder n has no type"},
		{name: "web message: declared, not used", file: web, from: `{ "description": "Button." }`, to: `{ "description": "Button.", "placeholders": { "n": { "type": "int" } } }`, want: web + ": sign_in: placeholder n is declared but not used"},
		{name: "web owner missing", file: web, from: `"web/src/app"`, to: `"web/src/gone"`, want: web + ": owner web/src/gone: not a directory"},
		{name: "English apostrophe before a placeholder", file: en, from: `"Refused: {input}"`, to: `"Refused: l'{input}"`, want: en + `: refused: the apostrophe in "l'{" starts quoted text`},
		{name: "English plural category", file: en, from: `one {# copy} other {# copies}`, to: `one {# copy} few {# copies} other {# copies}`, want: en + ": dup_title: plural copies: few is not a plural category of en"},
		{name: "markup across cases", file: en, from: `"Expired."`, to: "\"`{n, plural, one {# day} other {# days}}` old\"", want: en + ": expired: markup crosses a plural's or select's cases"},
		{name: "x-max not positive", file: en, from: `"x-max": 32`, to: `"x-max": 0`, want: en + ": expired: x-max must be a positive integer"},
		{name: "x-discord unknown", file: en, from: `"x-discord": "description"`, to: `"x-discord": "name"`, want: en + `: command.ping: x-discord must be "description" or "choice"`},
		{name: "x-discord over Discord's limit", file: en, from: `"x-discord": "description"`, to: `"x-discord": "choice", "x-max": 200`, want: en + ": command.ping: x-max 200 is over Discord's 100 for a choice"},
		{name: "no example", file: en, from: `"x-max": 40,
    "example": { "copies": 3 }`, to: `"x-max": 40`, want: en + ": dup_title: a message with placeholders and a limit needs an example"},
		{name: "example of the wrong type", file: en, from: `{ "copies": 3 }`, to: `{ "copies": "three" }`, want: en + ": dup_title: example: copies: want an integer for int"},
		{name: "example of no placeholder", file: en, from: `{ "copies": 3 }`, to: `{ "copies": 3, "extra": 1 }`, want: en + ": dup_title: example: extra is not a placeholder"},
		{name: "English over x-max", file: en, from: `"Expired."`, to: `"Expired: the interaction is too old."`, want: en + ": expired: renders 36 characters, over the limit of 32"},
		{name: "Duration without a format", file: en, from: `"took": { "type": "Duration", "format": "long" }`, to: `"took": { "type": "Duration" }`, want: "slow: placeholder took: a Duration needs a format (value, narrow, long)"},
		{name: "Duration of an unknown format", file: en, from: `"format": "long"`, to: `"format": "short"`, want: `slow: placeholder took: unknown format "short" (value, narrow, long)`},
		{name: "format of a Size", file: en, from: `"size": { "type": "Size" }`, to: `"size": { "type": "Size", "format": "narrow" }`, want: "slow: placeholder size: format is only for a Duration"},
		{name: "Size as a number", file: en, from: `"Queue: {size}, {took}"`, to: `"Queue: {size, number}, {took}"`, want: `slow: placeholder size: a number can't take type "Size"`},
		{name: "Size as a plural", file: en, from: `"Queue: {size}, {took}"`, to: `"Queue: {size, plural, one {# byte} other {# bytes}}, {took}"`, want: `slow: placeholder size: a plural can't take type "Size"`},
		{name: "Size example not an integer", file: en, from: `"size": 2458`, to: `"size": 2.5`, want: en + ": slow: example: size: want an integer for Size"},
		{name: "Size example over x-max as English writes it", file: en, from: `"x-max": 24`, to: `"x-max": 20`, want: en + `: slow: renders 21 characters, over the limit of 20: "Queue: 2.4 KiB, 1 day"`},
		{name: "web message: Duration", file: web, from: `"Sign in",
  "@sign_in": { "description": "Button." }`, to: `"Sign in {n}",
  "@sign_in": { "description": "Button.", "placeholders": { "n": { "type": "Duration", "format": "narrow" } } }`, want: web + ": sign_in: placeholder n: type Duration is only for the bot's messages"},
		// Translations.
		{name: "key not in English", file: de, from: `"nested": ""`, to: `"nested": "", "gone": "Weg."`, want: de + ": gone: not in English"},
		{name: "namespace not in English", add: "locales/de/gone.json", to: `{"x": "y"}`, want: "locales/de/gone.json: no English namespace gone"},
		{name: "placeholder missing", file: de, from: `}: {detail}"`, to: `}"`, want: de + ": reason: placeholder detail is missing"},
		{name: "placeholder not in English", file: de, from: `"Abgelaufen."`, to: `"Abgelaufen {x}."`, want: de + ": expired: placeholder x is not in English"},
		{name: "select made plain", file: de, from: `{action, select, ban {Gebannt} other {Stummgeschaltet}}`, to: `{action}`, want: de + ": reason: placeholder action is a plain placeholder; English has a select"},
		{name: "plural made plain", file: de, from: `{copies, plural, one {# Kopie} other {# Kopien}}`, to: `{copies}`, want: de + ": dup_title: placeholder copies is a plain placeholder; English has a plural"},
		{name: "plain string made plural", file: de, from: `"{name}: {low}`, to: `"{name, plural, other {x}}: {low}`, want: de + ": range: placeholder name is a plural; English has a plain placeholder"},
		{name: "select cases changed", file: de, from: `ban {Gebannt}`, to: `kick {Gekickt}`, want: de + ": reason: select action has cases kick other; English has ban other"},
		{name: "plural category the locale lacks", file: de, from: `one {# Kopie} other`, to: `one {# Kopie} few {# Kopien} other`, want: de + ": dup_title: plural copies: few is not a plural category of de"},
		{name: "many outside fr, es, pt, it", file: de, from: `one {# Kopie} other`, to: `one {# Kopie} many {# Kopien} other`, want: de + ": dup_title: plural copies: many is not a plural category of de"},
		{name: "markup added", file: de, from: `verwarnt:`, to: `verwarnt @everyone:`, want: de + ": warned: markup @everyone is not in English"},
		{name: "markup changed", file: de, from: "`/rules`", to: "`/regeln`", want: de + ": warned: markup `/regeln` is not in English"},
		{name: "link dropped", file: de, from: ` unter https://example.com/rules`, to: ``, want: de + ": warned: markup https://example.com/rules of English is missing"},
		{name: "link before other punctuation is the same link", file: de, from: `unter https://example.com/rules.`, to: `unter https://example.com/rules!`, want: ""},
		{name: "mention of another placeholder", file: de, from: `<@{user}>`, to: `<@{user}> <#{user}>`, want: de + ": warned: markup <#{user}> is not in English"},
		{name: "translation apostrophe before a placeholder", file: fr, from: `l''{input}`, to: `l'{input}`, want: fr + `: refused: the apostrophe in "l'{" starts quoted text`},
		{name: "argument-free over x-max", file: de, from: `"Abgelaufen."`, to: `"Abgelaufen, bitte den Befehl erneut senden."`, want: de + ": expired: renders 43 characters, over the limit of 32"},
		{name: "example over x-max", file: de, from: `"Doppelter Spam:`, to: `"Doppelter Spam in mehreren Kanälen:`, want: de + `: dup_title: renders 44 characters, over the limit of 40: "Doppelter Spam in mehreren Kanälen: 3 Kopien"`},
		{name: "Quoted example through the locale's quotes", file: de, from: `"Abgelehnt: {input}"`, to: `"Eingabe abgelehnt, weil: {input}"`, want: de + `: refused: renders 31 characters, over the limit of 30: "Eingabe abgelehnt, weil: „spam“"`},
		{name: "x-discord over Discord's limit", file: de, from: `"Zeigt die Latenz des Bots."`, to: `"` + strings.Repeat("Latenz ", 15) + `"`, want: de + ": command.ping: renders 105 characters, over the limit of 100"},
		// Every alternative of the markup pattern (i18n.Markup).
		{name: "markup: user mention", file: de, from: `verwarnt:`, to: `verwarnt <@123>:`, want: de + ": warned: markup <@123> is not in English"},
		{name: "markup: nickname mention", file: de, from: `verwarnt:`, to: `verwarnt <@!123>:`, want: de + ": warned: markup <@!123> is not in English"},
		{name: "markup: role mention", file: de, from: `verwarnt:`, to: `verwarnt <@&123>:`, want: de + ": warned: markup <@&123> is not in English"},
		{name: "markup: channel mention", file: de, from: `verwarnt:`, to: `verwarnt <#123>:`, want: de + ": warned: markup <#123> is not in English"},
		{name: "markup: timestamp", file: de, from: `verwarnt:`, to: `verwarnt <t:1:R>:`, want: de + ": warned: markup <t:1:R> is not in English"},
		{name: "markup: @here", file: de, from: `verwarnt:`, to: `verwarnt @here:`, want: de + ": warned: markup @here is not in English"},
		{name: "markup: code block", file: de, from: `verwarnt:`, to: "verwarnt ```code```:", want: de + ": warned: markup ```code``` is not in English"},
		{name: "markup: command mention", file: de, from: `verwarnt:`, to: `verwarnt </ban:1>:`, want: de + ": warned: markup </ban:1> is not in English"},
		{name: "markup: custom emoji", file: de, from: `verwarnt:`, to: `verwarnt <:spam:1>:`, want: de + ": warned: markup <:spam:1> is not in English"},
		{name: "markup: animated emoji", file: de, from: `verwarnt:`, to: `verwarnt <a:spam:1>:`, want: de + ": warned: markup <a:spam:1> is not in English"},
		{name: "link before U+202F and !", file: de, from: `https://example.com/rules.`, to: "https://example.com/rules\u202f!", want: ""},
		{name: "link in « » with U+00A0", file: de, from: `https://example.com/rules.`, to: "«\u00a0https://example.com/rules\u00a0»", want: ""},
		{name: "link before U+3000", file: de, from: `https://example.com/rules.`, to: "https://example.com/rules\u3000。", want: ""},
		{name: "link in bold", file: de, from: `https://example.com/rules.`, to: "**https://example.com/rules**", want: ""},
		{name: "mention dropped from one plural case", file: de, from: `other {<@{user}> # Mal`, to: `other {# Mal`, want: de + ": warned_count: a case has markup none, as no case of English has"},
		{name: "@here added to a case English keeps clean", file: de, from: `other {<@{user}> # Mal`, to: `other {@here <@{user}> # Mal`, want: de + ": warned_count: English has a case with markup <@{user}>, as no case here has"},
		// Limits.
		{name: "English renders empty", file: en, from: `"Expired."`, to: `""`, want: en + `: expired: renders blank: ""`},
		{name: "x-discord translation blank", file: de, from: `"Zeigt die Latenz des Bots."`, to: `" "`, want: de + `: command.ping: renders blank: " "`},
		{name: "exactly at the limit", file: de, from: `"Abgelaufen."`, to: `"Abgelaufen, bitte neu ausführen."`, want: ""},
		{name: "one over the limit", file: de, from: `"Abgelaufen."`, to: `"Abgelaufen, bitte neu ausführen.!"`, want: de + ": expired: renders 33 characters, over the limit of 32"},
		{name: "Quoted example escaped", file: en, from: `{ "input": "spam" }`, to: `{ "input": "012345678901234567\"" }`, want: en + ": refused: renders 31 characters, over the limit of 30"},
		// Examples.
		{name: "example: no value", file: en, from: `{ "copies": 3 }`, to: `{ }`, want: en + ": dup_title: example: no value for copies"},
		{name: "example not an object", file: en, from: `{ "copies": 3 }`, to: `3`, want: en + ": dup_title: example must be an object"},
		{name: "example: num not a number", file: en, from: `{ "ms": 12.5 }`, to: `{ "ms": "fast" }`, want: en + ": ping: example: ms: want a number for num"},
		// Apostrophes: each syntax character, and one that doubling doesn't change.
		{name: "apostrophe before }", file: en, from: `"Refused: {input}"`, to: `"Refused: {input} l'}"`, want: en + `: refused: the apostrophe in "l'}" starts quoted text`},
		{name: "apostrophe before <", file: de, from: `"Abgelehnt: {input}"`, to: `"Abgelehnt: {input} l'<b"`, want: de + `: refused: the apostrophe in "l'<" starts quoted text`},
		{name: "apostrophe before >", file: de, from: `"Abgelehnt: {input}"`, to: `"Abgelehnt: {input} l'>b"`, want: de + `: refused: the apostrophe in "l'>" starts quoted text`},
		{name: "apostrophe before # in a plural", file: de, from: `one {# Kopie}`, to: `one {l'#' Kopie}`, want: de + `: dup_title: the apostrophe in "{l'#" starts quoted text`},
		{name: "apostrophe before # the loader refuses", file: fr, from: `one {# copie}`, to: `one {l'# copie}`, want: fr + `: dup_title: the apostrophe in "{l'#" starts quoted text`},
		{name: "apostrophe before # outside a plural", file: fr, from: `"L'interaction a expiré."`, to: `"L'interaction l'# expirée."`, want: ""},
		// Kinds.
		{name: "plain int as a number", file: de, from: `{low} bis`, to: `{low, number} bis`, want: ""},
		{name: "num number as a plural", file: de, from: `{ms, number} ms`, to: `{ms, plural, one {# ms} other {# ms}}`, want: ""},
		{name: "num number as plain", file: de, from: `{ms, number} ms`, to: `{ms} ms`, want: ""},
		{name: "plain int made a select", file: de, from: `{low} bis`, to: `{low, select, other {x}} bis`, want: de + ": range: placeholder low is a select; English has a plain placeholder"},
		// Owners and metadata.
		{name: "web owner is a file", file: web, from: `"web/src/app"`, to: `"web/src/app/strings.ts"`, want: web + ": owner web/src/app/strings.ts: not a directory"},
		{name: "unknown metadata", file: en, from: `"x-max": 32`, to: `"x-maxx": 32`, want: en + `: expired: unknown metadata "x-maxx"`},
		{name: "metadata of no message", file: en, from: `"@expired":`, to: `"@gone": {"description": "d"}, "@expired":`, want: en + ": @gone: metadata of no message"},
		{name: "metadata in a translation", file: de, from: `"nested": ""`, to: `"nested": "", "@expired": {"description": "d"}`, want: de + ": @expired: metadata in a translation"},
		{name: "owner in a translation", file: de, from: `"nested": ""`, to: `"nested": "", "@@x-owner": "internal/antispam"`, want: de + ": @@x-owner: metadata in a translation"},
		{name: "too many case combinations", file: en, from: `"Expired."`, to: `"{a, select, x {x} other {y}}{b, select, x {x} other {y}}{c, select, x {x} other {y}}{d, select, x {x} other {y}}{e, select, x {x} other {y}}{f, select, x {x} other {y}}{g, select, x {x} other {y}}{h, select, x {x} other {y}}{i, select, x {x} other {y}}{j, select, x {x} other {y}}{k, select, x {x} other {y}}"`, want: en + ": expired: more than 1024 combinations of cases"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			root := copyFixture(t)
			if tt.add != "" {
				write(t, root, tt.add, tt.to)
			} else {
				edit(t, root, tt.file, tt.from, tt.to)
			}
			err := checkTree(os.DirFS(root), io.Discard)
			switch {
			case tt.want == "" && err != nil:
				t.Errorf("checkTree: %v, want no finding", err)
			case tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)):
				t.Errorf("checkTree: %v, want an error containing %q", err, tt.want)
			}
		})
	}
}

// TestCoverage: missing and empty translations are coverage, printed per locale and namespace
// (only the number when none is translated), not findings.
func TestCoverage(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	if err := checkTree(os.DirFS(fixture), &out); err != nil {
		t.Fatalf("checkTree: %v", err)
	}
	for _, want := range []string{
		"i18ngen: coverage: de/antispam.json: 9 of 14 translated; missing: alert.title, nested, settings.dup_window.label, settings.title, slow\n",
		"i18ngen: coverage: de/core.json: none of 3 translated\n",
		"i18ngen: coverage: fr/common.json: none of 1 translated\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("coverage output lacks %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "de/common.json") {
		t.Errorf("de/common.json is complete, yet reported:\n%s", out.String())
	}
}

// TestPluralForms: the categories a plural may use per locale, x/text's and "many" for fr, es,
// pt and it.
func TestPluralForms(t *testing.T) {
	t.Parallel()
	for tag, want := range map[string]string{
		"en": "one other", "de": "one other", "ja": "other", "fr": "many one other", "es": "many one other",
		"pt": "many one other", "pt-BR": "many one other", "it": "many one other", "pl": "few many one other",
		"ar": "few many one other two zero", "ru": "few many one other",
	} {
		got := slices.Sorted(maps.Keys(pluralForms(language.Make(tag))))
		if strings.Join(got, " ") != want {
			t.Errorf("pluralForms(%s) = %v, want %s", tag, got, want)
		}
	}
}

// TestQuoteFallback: a Quoted example renders escaped through the nearest locale's
// common.quoted: pt-BR falls back to pt, then English.
func TestQuoteFallback(t *testing.T) {
	t.Parallel()
	parse := func(p string) *msgfmt.Message {
		m, err := msgfmt.Parse(p)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	c := &checker{byTag: map[string]map[string]*msgfmt.Message{
		"en": {"common.quoted": parse(`"{text}"`)},
		"pt": {"common.quoted": parse(`«{text}»`)},
	}}
	for tag, want := range map[string]string{"pt-BR": `«a\"b»`, "pt": `«a\"b»`, "de-AT": `"a\"b"`} {
		if got := c.quote(tag, quotedValue{text: `a"b`, quoted: true}); got != want {
			t.Errorf("quote(%s) = %s, want %s", tag, got, want)
		}
	}
}
