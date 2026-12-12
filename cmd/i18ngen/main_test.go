package main

import (
	"bytes"
	"encoding/json/jsontext"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fixture is a module with one owner per case: an exported shared namespace used from another
// package (common → internal/i18n), core's own (internal/core: unqualified types, Ref, Duration
// and Msg arguments, the time import), a feature with grouped parameters, a nested select and
// plural, keyword and snake_case placeholders, settings messages, and same-named fields,
// methods, keys and locals that aren't references (antispam), an owner of settings messages
// only (status), and a web-* namespace. Its messages_gen.go files are the golden output;
// I18NGEN_UPDATE=1 rewrites them.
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
	if err := checkTree(os.DirFS(fixture)); err != nil {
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

// TestKindTypes is the argument types each placeholder kind takes, in core (every type) and in
// a feature (no Msg, Ref, Duration or ID yet).
func TestKindTypes(t *testing.T) {
	t.Parallel()
	all := []string{"String", "int", "num", "Duration", "Ref", "Quoted", "Msg", "ID"}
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
	for _, owner := range []string{corePkg, "internal/antispam"} {
		for _, tt := range tests {
			for _, typ := range all {
				_, err := readMessage("k", members(t, tt.pattern, typ), owner)
				want := strings.Contains(" "+strings.Join(tt.accepts, " ")+" ", " "+typ+" ")
				if owner != corePkg && (typ == "Msg" || typ == "Ref" || typ == "Duration" || typ == "ID") {
					want = false
				}
				if (err == nil) != want {
					t.Errorf("%s: %s with type %s: err = %v, want accepted %v", owner, tt.pattern, typ, err, want)
				}
			}
		}
	}
}

// members is a catalog object with the message "k" of pattern, its placeholder x of type typ.
func members(t *testing.T, pattern, typ string) map[string]jsontext.Value {
	t.Helper()
	return map[string]jsontext.Value{
		"k":  jsontext.Value(`"` + pattern + `"`),
		"@k": jsontext.Value(`{"description": "d", "placeholders": {"x": {"type": "` + typ + `"}}}`),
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
		{"Msg outside core", anti, `"detail": { "type": "String" }`, `"detail": { "type": "Msg" }`, "type Msg is only for internal/core's messages"},
		{"Duration outside core", anti, `"detail": { "type": "String" }`, `"detail": { "type": "Duration" }`, "type Duration is only for internal/core's messages"},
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
		remove   string // a file to delete instead
		want     string
		drift    bool // make generate fixes it
	}{
		{name: "generated file edited", rel: gen, from: `"Expired."`, to: `"Expired!"`, want: gen + ": stale", drift: true},
		{name: "catalog changed", rel: "locales/en/antispam.json", from: `"Expired."`, to: `"Too old."`, want: gen + ": stale", drift: true},
		{name: "generated file deleted", remove: gen, want: gen + ": missing", drift: true},
		{name: "namespace deleted", remove: "locales/en/common.json", want: "internal/i18n/messages_gen.go: no catalog produces it", drift: true},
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
			if tt.remove != "" {
				if err := os.Remove(filepath.Join(root, tt.remove)); err != nil {
					t.Fatal(err)
				}
			} else {
				edit(t, root, tt.rel, tt.from, tt.to)
			}
			err := checkTree(os.DirFS(root))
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
			if err := checkTree(os.DirFS(root)); err != nil {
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
	if err := checkTree(os.DirFS(root)); err != nil {
		t.Fatalf("checkTree with vendor and a nested module: %v", err)
	}
	edit(t, root, "internal/other/other.go", `tr.MsgQuoted("x")`, "0")
	err := checkTree(os.DirFS(root))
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
			if code := run(args, &stderr); code != tt.code || !strings.Contains(stderr.String(), tt.stderr) {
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
