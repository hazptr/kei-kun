package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/binding"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/settingscli"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// TestSettingsCommandOffline runs the command lines that fail or finish before the database.
func TestSettingsCommandOffline(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		args     []string
		env      map[string]string
		code     int
		out, err string // err: a prefix
	}{
		{"help", []string{"settings", "help"}, nil, 0, settingscli.Usage, ""},
		{
			"usage",
			[]string{"settings", "set", "antispam"},
			nil, 2, "",
			"kei-kun settings: set: group, then key and value pairs\n" + settingscli.Usage,
		},
		{"no subcommand", []string{"settings"}, nil, 2, "", "kei-kun settings: missing subcommand\nusage:"},
		{
			"no config",
			[]string{"settings", "show"},
			nil, 1, "",
			"kei-kun settings: config: DATABASE_URL is required\n",
		},
		{
			"bad URL",
			[]string{"settings", "show"},
			map[string]string{"DATABASE_URL": "postgres://%"},
			1, "",
			"kei-kun settings: parse DATABASE_URL: ",
		},
		{
			"database down",
			[]string{"settings", "show"},
			map[string]string{"DATABASE_URL": "postgres://x@127.0.0.1:1/x?sslmode=disable"},
			1, "",
			"kei-kun settings: connect to the database: ",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var out, errOut strings.Builder
			code := command(t.Context(), tt.args, env(tt.env), &out, &errOut, time.Now())
			if code != tt.code || out.String() != tt.out || !strings.HasPrefix(errOut.String(), tt.err) ||
				(tt.err == "") != (errOut.Len() == 0) {
				t.Errorf("= %d, out %q, err %q; want %d, %q, %q…", code, out.String(), errOut.String(), tt.code, tt.out, tt.err)
			}
		})
	}
}

// hasRow reports whether out has a show row of the columns cols (regular expressions).
func hasRow(out string, cols ...string) bool {
	return regexp.MustCompile(`(?m)^  ` + strings.Join(cols, `\s+`) + `$`).MatchString(out)
}

// migratedDB is a migrated test database with nothing bound, and its URL.
func migratedDB(t *testing.T) (*pgxpool.Pool, string) {
	t.Helper()
	dsn := testdb.URL(t)
	pool := openPool(t, dsn)
	if err := db.Migrate(t.Context(), pool, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	return pool, dsn
}

// openPool opens the database at dsn until the test ends.
func openPool(t *testing.T, dsn string) *pgxpool.Pool {
	t.Helper()
	pool, err := db.Open(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// cliDB is a migrated test database for the CLI bound to testGuild, with its environment;
// no settings group is stored yet (load does what the bot's start does).
func cliDB(t *testing.T) (*pgxpool.Pool, func(string) string) {
	t.Helper()
	pool, dsn := migratedDB(t)
	if _, _, err := binding.NewStore(pool).Bind(t.Context(), testGuild); err != nil {
		t.Fatal(err)
	}
	return pool, env(map[string]string{"DATABASE_URL": dsn, "CLI_SOCKET": filepath.Join(t.TempDir(), "s", "cli.sock")})
}

// cli runs `kei-kun settings args…` with get's environment.
func cli(t *testing.T, get func(string) string, args ...string) (code int, out, errOut string) {
	t.Helper()
	var o, e strings.Builder
	code = command(t.Context(), append([]string{"settings"}, args...), get, &o, &e, time.Now())
	return code, o.String(), e.String()
}

// stored loads group's stored document.
func stored(t *testing.T, pool *pgxpool.Pool, group string) settings.Doc {
	t.Helper()
	g, ok := cliGroup(t, pool, group)
	if !ok {
		t.Fatalf("no group %s", group)
	}
	doc, err := g.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func cliGroup(t *testing.T, pool *pgxpool.Pool, group string) (*settings.Group, bool) {
	t.Helper()
	reg := settings.NewRegistry(pool, testGuild, i18ntest.English(t), slog.New(slog.DiscardHandler))
	if _, err := describeGroups(reg, i18ntest.ShippedLocales[settings.LiteralChoice](t)); err != nil {
		t.Fatal(err)
	}
	return reg.Group(group)
}

// TestCLIForms: forms stored before they had closed duplicates have 0 and no search, and setting one's
// keeps the others.
func TestCLIForms(t *testing.T) {
	t.Parallel()
	pool, get := cliDB(t)
	load(t, pool)
	setStored(t, pool, "filing", `{"forms": [{"form": "example/app/bug.yml"}, {"form": "example/app/idea.yml", "closed_within": "90d"}]}`)
	code, out, errOut := cli(t, get, "show", "filing")
	if code != 0 || !strings.Contains(out, `"'example/app/bug.yml' closed_within=0 extension_search=false; 'example/app/idea.yml' closed_within=90d extension_search=false"`) {
		t.Errorf("show = %d, %q:\n%s", code, errOut, out)
	}
	code, out, errOut = cli(t, get, "set", "filing", "forms", "example/app/bug.yml closed_within=7d; example/app/idea.yml closed_within=90d extension_search=true")
	if code != 0 {
		t.Fatalf("set = %d, %q, %q", code, out, errOut)
	}
	want := `[{"form": "example/app/bug.yml", "closed_within": "1w", "extension_search": false}, {"form": "example/app/idea.yml", "closed_within": "90d", "extension_search": true}]`
	if got := string(stored(t, pool, "filing").Values["forms"]); strings.ReplaceAll(got, " ", "") != strings.ReplaceAll(want, " ", "") {
		t.Errorf("stored %s, want %s", got, want)
	}
	code, _, errOut = cli(t, get, "set", "filing", "forms", "example/app/bug.yml closed_within=366d")
	if code == 0 || !strings.Contains(errOut, "forms.1.closed_within: must be between 0 and 365d") {
		t.Errorf("366d = %d, %q", code, errOut)
	}
}

// TestCLIHoneypotDM: the honeypot's DM, on by default, is turned off from the CLI.
func TestCLIHoneypotDM(t *testing.T) {
	t.Parallel()
	pool, get := cliDB(t)
	load(t, pool)
	if code, out, errOut := cli(t, get, "set", "antispam", "honeypot_dm", "false"); code != 0 {
		t.Fatalf("set = %d, %q, %q", code, out, errOut)
	}
	if got := string(stored(t, pool, "antispam").Values["honeypot_dm"]); got != "false" {
		t.Errorf("stored %s, want false", got)
	}
}

// TestCLIShowSetResetHistory goes through the commands against the database: what set and reset
// store, what show and history print about it.
func TestCLIShowSetResetHistory(t *testing.T) {
	t.Parallel()
	pool, get := cliDB(t)
	load(t, pool)

	code, out, errOut := cli(t, get, "show")
	if code != 0 || errOut != "" {
		t.Fatalf("show = %d, %q", code, errOut)
	}
	for _, want := range []string{
		"shared (General): revision 1, seed at ", "\n\nantispam (Anti-spam): revision 1, seed at ", "\n\nmodlog (Logging): revision 1, seed at ",
		"\n\nextensions (Extension list): revision 1, seed at ",
		"\n\nextannounce (Extension announcements): revision 1, seed at ", "\n\ngithub (GitHub): revision 1, seed at ",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("show lacks %q:\n%s", want, out)
		}
	}
	for _, row := range [][]string{{"honeypot_channel", `''`, "channel"}, {"staff_roles", `''`, "roles"}} {
		if !hasRow(out, row...) {
			t.Errorf("show lacks the row %q:\n%s", row, out)
		}
	}

	code, out, errOut = cli(t, get, "set", "--by", "42", "antispam", "honeypot_action", "softban", "duplicate_window", "60m")
	want := "antispam saved: revision 2\n  honeypot_action = softban\n  duplicate_window = 1h\n" + settingscli.RestartHint + "\n"
	if code != 0 || out != want || errOut != "" {
		t.Fatalf("set = %d, %q, %q; want %q", code, out, errOut, want)
	}
	if doc := stored(t, pool, "antispam"); doc.Version != 2 || string(doc.Values["honeypot_action"]) != `"softban"` || doc.UpdatedBy != 42 {
		t.Errorf("stored %+v", doc)
	}

	// The same value again writes nothing.
	if code, out, _ = cli(t, get, "set", "antispam", "honeypot_action", "softban"); code != 0 || out != "antispam unchanged (revision 2)\n"+settingscli.RestartHint+"\n" {
		t.Errorf("set again = %d, %q", code, out)
	}

	code, out, _ = cli(t, get, "reset", "antispam", "duplicate_window", "honeypot_action")
	want = "antispam saved: revision 3\n  honeypot_action = ban (default)\n  duplicate_window = 2m (default)\n" +
		settingscli.RestartHint + "\n"
	if code != 0 || out != want {
		t.Errorf("reset = %d, %q; want %q", code, out, want)
	}
	if doc := stored(t, pool, "antispam"); doc.Version != 3 || doc.Values["duplicate_window"] != nil || doc.UpdatedBy != 0 {
		t.Errorf("stored %+v", doc)
	}

	code, out, _ = cli(t, get, "set", "access", "staff_roles", "1, 2", "moderator_roles", "9")
	if code != 0 || !strings.Contains(out, "  staff_roles = 1,2\n  moderator_roles = 9\n") {
		t.Errorf("set access = %d, %q", code, out)
	}
	if code, out, _ = cli(t, get, "set", "access", "staff_roles", ""); code != 0 || !strings.Contains(out, "  staff_roles = ''\n") {
		t.Errorf("unset staff_roles = %d, %q", code, out)
	}

	code, out, _ = cli(t, get, "history", "antispam")
	stamp := ` at \d{4}-\d\d-\d\d \d\d:\d\d:\d\d UTC\n`
	re := regexp.MustCompile(`^revision 3, cli` + stamp +
		`  honeypot_action: softban -> \(default\)\n  duplicate_window: 1h -> \(default\)\n` +
		`revision 2, cli by 42` + stamp +
		`  honeypot_action: ban -> softban\n  duplicate_window: 2m -> 1h\n` +
		`revision 1, seed` + stamp +
		`(  \w+ = .*\n)+$`)
	if code != 0 || !re.MatchString(out) || !strings.Contains(out, "  honeypot_channel = ''\n") {
		t.Errorf("history = %d:\n%s", code, out)
	}

	code, out, _ = cli(t, get, "show", "antispam")
	if code != 0 || !regexp.MustCompile(`^antispam \(Anti-spam\): revision 3, cli`+stamp).MatchString(out) ||
		!hasRow(out, "honeypot_action", "ban", `ban\|softban`, "default") {
		t.Errorf("show antispam = %d:\n%s", code, out)
	}

	// reset records --by too.
	if code, _, errOut := cli(t, get, "reset", "--by", "43", "antispam", "duplicate_channels"); code != 0 || errOut != "" {
		t.Fatalf("reset --by = %d, %q", code, errOut)
	}
	if doc := stored(t, pool, "antispam"); doc.Version != 4 || doc.UpdatedBy != 43 || doc.Values["duplicate_channels"] != nil {
		t.Errorf("after reset --by: %+v", doc)
	}
}

// TestCLIRefused: values that don't parse or validate, and unknown keys, are refused with every
// problem listed, and the database is left as it was.
func TestCLIRefused(t *testing.T) {
	t.Parallel()
	pool, get := cliDB(t)
	load(t, pool)
	tests := []struct {
		name string
		args []string
		err  string
	}{
		{
			"one good value, one bad",
			[]string{"set", "antispam", "honeypot_action", "softban", "duplicate_channels", "x"},
			"kei-kun settings: refused, antispam unchanged:\n  duplicate_channels: must be a whole number\n",
		},
		{
			"one good value, one invalid",
			[]string{"set", "antispam", "honeypot_action", "softban", "duplicate_channels", "1"},
			"kei-kun settings: refused, antispam unchanged:\n  duplicate_channels: must be at least 2\n",
		},
		{
			"does not parse",
			[]string{"set", "antispam", "duplicate_min_text_length", "maybe", "alert_role", "x"},
			"kei-kun settings: refused, antispam unchanged:\n  duplicate_min_text_length: must be a whole number\n  alert_role: must be an ID, not \"x\"\n",
		},
		{
			"unknown key",
			[]string{"set", "antispam", "shadw", "false"},
			"kei-kun settings: refused, antispam unchanged:\n  unknown setting \"shadw\" (keys: honeypot_channel, " +
				"honeypot_action, honeypot_delete_messages, honeypot_dm, honeypot_notice, honeypot_notice_heading, honeypot_notice_text, " +
				"honeypot_notice_image, honeypot_notice_color, honeypot_notice_counter, honeypot_notice_count_start, duplicate_channels, duplicate_copies, " +
				"duplicate_window, duplicate_min_text_length, duplicate_timeout, alert_role)\n",
		},
		{
			"does not validate",
			[]string{"set", "antispam", "duplicate_channels", "1", "honeypot_action", "softban", "honeypot_delete_messages", "0s"},
			"kei-kun settings: refused, antispam unchanged:\n  honeypot_delete_messages: must be above 0 when honeypot_action is softban\n" +
				"  duplicate_channels: must be at least 2\n",
		},
		{
			"reset unknown key",
			[]string{"reset", "modlog", "nope"},
			"kei-kun settings: refused, modlog unchanged:\n  unknown setting \"nope\"\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			code, out, errOut := cli(t, get, tt.args...)
			if code != 1 || out != "" || errOut != tt.err {
				t.Errorf("= %d, %q, %q; want 1, %q", code, out, errOut, tt.err)
			}
		})
	}
	for _, g := range []string{"antispam", "modlog"} {
		if doc := stored(t, pool, g); doc.Version != 1 {
			t.Errorf("%s at version %d after refused writes", g, doc.Version)
		}
	}
	if doc := stored(t, pool, "antispam"); string(doc.Values["honeypot_action"]) != `"ban"` {
		t.Errorf("honeypot_action = %s after refused writes", doc.Values["honeypot_action"])
	}
}

// racingEditor is a group another editor changes between the CLI's Load and its Write.
type racingEditor struct {
	*settings.Group
	t *testing.T
}

func (r racingEditor) Load(ctx context.Context) (settings.Doc, error) {
	doc, err := r.Group.Load(ctx)
	if err != nil {
		return doc, err
	}
	if _, err := r.Write(ctx, settings.Actor{Via: settings.ViaDashboard, UserID: 5},
		settings.Patch{BaseVersion: doc.Version, Values: map[string]json.RawMessage{"duplicate_channels": json.RawMessage("5")}}); err != nil {
		r.t.Errorf("racing write: %v", err)
	}
	return doc, nil
}

// TestCLIConflict: a change saved between the CLI's read and its write wins; the CLI writes
// nothing and says so.
func TestCLIConflict(t *testing.T) {
	t.Parallel()
	pool, _ := cliDB(t)
	load(t, pool)
	g, _ := cliGroup(t, pool, "antispam")
	var out, errOut strings.Builder
	open := func(context.Context) ([]settingscli.Editor, func(), error) {
		return []settingscli.Editor{racingEditor{Group: g, t: t}}, func() {}, nil
	}
	noBot := func(context.Context, string) (bool, error) { return false, nil }
	code := settingscli.Run(t.Context(), []string{"set", "antispam", "honeypot_channel", "40"}, open, noBot, &out, &errOut)
	want := "kei-kun settings: conflict: antispam is now revision 2; nothing written\n"
	if code != 1 || out.String() != "" || errOut.String() != want {
		t.Errorf("= %d, %q, %q; want %q", code, out.String(), errOut.String(), want)
	}
	if doc := stored(t, pool, "antispam"); doc.Version != 2 || doc.UpdatedBy != 5 || string(doc.Values["honeypot_channel"]) != "null" {
		t.Errorf("stored %+v", doc)
	}
}

// TestCLINotStored: a bound server's group with no row yet shows the defaults and refuses
// writes; with no binding, or before the migrations, every command fails.
func TestCLINotStored(t *testing.T) {
	t.Parallel()
	_, get := cliDB(t)
	code, out, _ := cli(t, get, "show", "modlog")
	if code != 0 || !strings.HasPrefix(out, "modlog (Logging): not stored; defaults:\n") ||
		!hasRow(out, "message_cache_ttl", "1w", "duration", "default") {
		t.Errorf("show = %d:\n%s", code, out)
	}
	notStored := "kei-kun settings: settings group modlog: not stored (bot not started yet)\n"
	for _, args := range [][]string{{"set", "modlog", "message_cache_ttl", "1h"}, {"reset", "modlog", "message_cache_ttl"}} {
		if code, out, errOut := cli(t, get, args...); code != 1 || out != "" || errOut != notStored {
			t.Errorf("%v = %d, %q, %q", args, code, out, errOut)
		}
	}
	if code, out, _ := cli(t, get, "history", "modlog"); code != 0 || out != "modlog (Logging): not stored\n" {
		t.Errorf("history = %d, %q", code, out)
	}

	_, unbound := migratedDB(t)
	for _, tt := range []struct {
		name, url, want string
	}{
		{"no tables", testdb.URL(t), "kei-kun settings: no binding table (bot not started yet)\n"},
		{"unbound", unbound, "kei-kun settings: not bound (bot not added yet)\n"},
	} {
		get := env(map[string]string{"DATABASE_URL": tt.url})
		for _, args := range [][]string{{"show"}, {"set", "modlog", "message_cache_ttl", "1h"}, {"history", "modlog"}} {
			if code, out, errOut := cli(t, get, args...); code != 1 || out != "" || errOut != tt.want {
				t.Errorf("%s, %v = %d, %q, %q", tt.name, args, code, out, errOut)
			}
		}
	}
}

// TestCLIConnection: an unknown group is a usage error once the groups are known; a refused
// login fails at once with the server's reason.
func TestCLIConnection(t *testing.T) {
	t.Parallel()
	pool, get := cliDB(t)
	load(t, pool)
	if code, _, errOut := cli(t, get, "show", "nosuch"); code != 2 ||
		!strings.HasPrefix(errOut, "kei-kun settings: unknown group \"nosuch\" (groups: shared, access, modules, antispam, modlog, extensions, extannounce, extlookup, github, filing, tags, welcome, levels, mod, emoji, reports, quotes, starboard, updates)\nusage:") {
		t.Errorf("unknown group = %d, %q", code, errOut)
	}
	u, err := url.Parse(get("DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	u.User = url.UserPassword(u.User.Username(), "wrong")
	wrong := env(map[string]string{"DATABASE_URL": u.String()})
	start := time.Now()
	code, out, errOut := cli(t, wrong, "show")
	if code != 1 || out != "" || !strings.HasPrefix(errOut, "kei-kun settings: connect to the database: ") ||
		!strings.Contains(errOut, "password authentication failed") || time.Since(start) > cliConnectTimeout {
		t.Errorf("wrong password = %d, %q, %q after %v", code, out, errOut, time.Since(start))
	}
}

// TestCLIFixesInvalidGroup: show lists an invalid stored group's problems, a set that fixes
// only some of them is refused, and one that fixes all of them is stored.
func TestCLIFixesInvalidGroup(t *testing.T) {
	t.Parallel()
	pool, get := cliDB(t)
	load(t, pool)
	setStored(t, pool, "antispam", `{"duplicate_channels": 1, "honeypot_action": "kick", "legacy": true}`)

	code, out, _ := cli(t, get, "show", "antispam")
	if !hasRow(out, "honeypot_action", `"kick"`, `ban\|softban`, "invalid") || !hasRow(out, "legacy", "true", "unknown key") {
		t.Errorf("show:\n%s", out)
	}
	for _, want := range []string{
		"\n  invalid: dependent modules down until fixed and restarted\n" +
			"    honeypot_action: must be one of ban, softban\n    duplicate_channels: must be at least 2\n",
	} {
		if code != 0 || !strings.Contains(out, want) {
			t.Errorf("show = %d, lacks %q:\n%s", code, want, out)
		}
	}

	code, _, errOut := cli(t, get, "set", "antispam", "duplicate_channels", "2")
	if code != 1 || errOut != "kei-kun settings: refused, antispam unchanged:\n  honeypot_action: must be one of ban, softban\n" {
		t.Errorf("partial fix = %d, %q", code, errOut)
	}
	if code, out, errOut = cli(t, get, "set", "antispam", "duplicate_channels", "2", "honeypot_action", "softban"); code != 0 {
		t.Fatalf("fix = %d, %q, %q", code, out, errOut)
	}
	if code, out, _ = cli(t, get, "reset", "antispam", "legacy"); code != 0 || !strings.Contains(out, "  legacy removed\n") {
		t.Errorf("reset legacy = %d, %q", code, out)
	}
	doc := stored(t, pool, "antispam")
	if len(doc.Problems) != 0 || doc.Version != 3 || doc.Values["legacy"] != nil {
		t.Errorf("stored %+v", doc)
	}
	if _, out, _ = cli(t, get, "show", "antispam"); strings.Contains(out, "invalid") {
		t.Errorf("show after the fix:\n%s", out)
	}
}

// TestCLIMovedSettings: the CLI knows the moved settings where they are now, refuses the ones that are
// gone and names the upgrade in the history.
func TestCLIMovedSettings(t *testing.T) {
	t.Parallel()
	pool, get := cliDB(t)
	put(t, pool, testGuild, map[string]string{"tags": `{"shadow": true}`, "extannounce": `{}`, "shared": `{}`, "modlog": `{}`})
	upgraded(t, pool, testGuild, "tags", `{}`)
	upgraded(t, pool, testGuild, "modlog", `{"log_messages": "1"}`)
	for _, args := range [][]string{{"tags", "shadow", "false"}, {"extannounce", "enabled", "true"}, {"shared", "log_messages", "5"}} {
		if code, out, errOut := cli(t, get, append([]string{"set"}, args...)...); code == 0 || !strings.Contains(out+errOut, args[1]) {
			t.Errorf("set %v = %d, %q, %q", args, code, out, errOut)
		}
	}
	if code, out, errOut := cli(t, get, "show", "modlog"); code != 0 || !strings.Contains(out, "revision 2, upgrade at ") || !hasRow(out, "log_messages", "1", "channel") {
		t.Errorf("show = %d, %s%s", code, out, errOut)
	}
	if code, out, errOut := cli(t, get, "history", "tags"); code != 0 || !strings.Contains(out, "revision 2, upgrade at ") || !strings.Contains(out, "shadow") {
		t.Errorf("history = %d, %s%s", code, out, errOut)
	}
	if code, out, errOut := cli(t, get, "set", "modlog", "log_members", "6"); code != 0 {
		t.Errorf("set modlog = %d, %s%s", code, out, errOut)
	}
}
