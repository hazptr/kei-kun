package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/access"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/mod"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/settingsapi"
	"github.com/hazptr/kei-kun/internal/testdb"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The tests of migration 00067, which made the saved timeouts saved commands, and of who may change
// them. They are here because the documents are read back through the mod group.

const (
	savedCommandsFile = "internal/db/migrations/00067_saved_commands.sql"
	// forgetSavedCommands takes the migration's row back, so that a later upgrade applies it again.
	forgetSavedCommands = "DELETE FROM goose_db_version WHERE version_id IN (67);"
)

// savedCommandsMigration is the migration's Up and Down.
func savedCommandsMigration(t *testing.T) (up, down string) {
	t.Helper()
	src, err := os.ReadFile("../../" + savedCommandsFile)
	if err != nil {
		t.Fatal(err)
	}
	up, down, ok := strings.Cut(string(src), "-- +goose Down")
	if !ok {
		t.Fatal("no Down section")
	}
	return up, down
}

// calmTimeout and calmCommand are a saved timeout before and after the migration.
const (
	calmTimeout = `{"name": "calm", "duration": "1h", "reason": "See <#5>", "roles": ["7", "8"]}`
	calmCommand = `{"name": "calm", "command": "timeout", "duration": "1h", "reason": "See <#5>", "roles": ["7", "8"]}`
)

// TestSavedCommandsMigration: what each stored value becomes, and back. Both directions change nothing
// the second time, and every change is a version of its own by the upgrade.
func TestSavedCommandsMigration(t *testing.T) {
	t.Parallel()
	up, down := savedCommandsMigration(t)
	const (
		quiet  = `{"name": "Quiet", "duration": "10m", "reason": "", "roles": []}`
		quietC = `{"name": "Quiet", "command": "timeout", "duration": "10m", "reason": "", "roles": []}`
		cases  = `"native_cases": false`
	)
	for _, tt := range []struct{ name, before, up, down string }{
		{"stored", `{` + cases + `, "saved_timeouts": [` + calmTimeout + `, ` + quiet + `]}`, `{` + cases + `, "saved_commands": [` + calmCommand + `, ` + quietC + `]}`, "same"},
		{"empty", `{"saved_timeouts": []}`, `{"saved_commands": []}`, "same"},
		{"missing", `{` + cases + `}`, "", ""},
		{"no document", "", "", ""},
		{"no list", `{"saved_timeouts": {"name": "calm"}}`, `{"saved_commands": {"name": "calm"}}`, "same"},
		{"null", `{"saved_timeouts": null}`, `{"saved_commands": null}`, "same"},
		{"items that are no objects", `{"saved_timeouts": ["x", ` + calmTimeout + `, 5, null, ["y"]]}`, `{"saved_commands": ["x", ` + calmCommand + `, 5, null, ["y"]]}`, `{"saved_timeouts": [` + calmTimeout + `]}`},
		{"an item without a name", `{"saved_timeouts": [{}]}`, `{"saved_commands": [{"command": "timeout"}]}`, "same"},
		{"both keys", `{"saved_timeouts": [` + quiet + `], "saved_commands": [` + calmCommand + `]}`, "", `{"saved_timeouts": [` + calmTimeout + `]}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			pool := testdb.Pool(t)
			put(t, pool, testGuild, map[string]string{"mod": tt.before, "tags": `{"prefix": "?"}`})
			after, back := tt.up, tt.down
			if after == "" {
				after = tt.before
			}
			switch back {
			case "same":
				back = tt.before
			case "":
				back = after
			}
			again := after // what a later upgrade makes of it
			if strings.Contains(tt.name, "no objects") || tt.name == "both keys" {
				again = `{"saved_commands": [` + calmCommand + `]}`
			}
			for _, step := range []struct{ name, sql, want string }{
				{"up", up, after},
				{"up twice", up, after},
				{"down", down, back},
				{"down twice", down, back},
				{"up again", up, again},
			} {
				was, rows := storedDocs(t, pool, testGuild), auditRows(t, pool, testGuild)
				runSQL(t, pool, step.sql)
				docs, history := storedDocs(t, pool, testGuild), auditRows(t, pool, testGuild)
				wantDoc(t, step.name, docs, "mod", step.want)
				wantDoc(t, step.name, docs, "tags", `{"prefix": "?"}`)
				changed := 0
				if !reflect.DeepEqual(was, docs) {
					changed = 1
				}
				if len(history) != len(rows)+changed {
					t.Errorf("%s: %d history rows after %d, want %d more", step.name, len(history), len(rows), changed)
				}
				if changed == 1 && history[fmt.Sprintf("mod %d", len(history)-1)] != "upgrade 0 "+docs["mod"] {
					t.Errorf("%s: history %v", step.name, history)
				}
			}
		})
	}
}

// TestSavedCommandsDown: Down gives back the timeouts, in order, and drops the warnings and kicks. The
// history by the upgrade is taken by the constraint.
func TestSavedCommandsDown(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	_, down := savedCommandsMigration(t)
	put(t, pool, testGuild, map[string]string{"mod": `{"saved_reasons": [], "saved_commands": [
		{"name": "spam", "command": "warn", "duration": "0", "reason": "x", "roles": []}, ` + calmCommand + `,
		{"name": "bye", "command": "kick", "duration": "1h", "reason": "", "roles": ["7"]}, {"name": "old", "duration": "1h"}, 5]}`})
	runSQL(t, pool, down)
	wantDoc(t, "down", storedDocs(t, pool, testGuild), "mod", `{"saved_reasons": [], "saved_timeouts": [`+calmTimeout+`]}`)
}

// TestSavedCommandsUpgraded: after the upgrade the bot has the timeouts as commands, valid, and no tag
// answers to their names.
func TestSavedCommandsUpgraded(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	up, _ := savedCommandsMigration(t)
	put(t, pool, testGuild, map[string]string{"mod": `{"saved_timeouts": [` + calmTimeout + `]}`})
	runSQL(t, pool, up)
	set, _ := load(t, pool, map[string]string{})
	if set.mod.src == nil {
		t.Fatalf("mod down: %v", set.mod.problems)
	}
	if got := set.mod.src.Current().SavedCommands; len(got) != 1 || got[0].Name != "calm" || got[0].Command != mod.ActionTimeout || len(got[0].Roles) != 2 {
		t.Errorf("commands %+v", got)
	}
	if got := set.savedCommandNames()(); !slices.Equal(got, []string{"calm"}) {
		t.Errorf("names %q", got)
	}
}

// TestSavedCommandsRollback: the block of docs/operations.md for a version that has 00066 (and so neither 00068): Down and the
// version's row in one transaction, twice, give the old document back, and the next upgrade migrates again. Down of 00063 after
// it leaves nothing the version before that doesn't know; upgrading from there is TestOneSwitchRollback.
func TestSavedCommandsRollback(t *testing.T) {
	t.Parallel()
	doc, err := os.ReadFile("../../docs/operations.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"for m in 00069_attachment_files 00068_who_can_file 00067_saved_commands; do", "IN (67, 68, 69)"} {
		if !strings.Contains(string(doc), want) {
			t.Errorf("operations.md lacks %s", want)
		}
	}
	pool, _ := migratedDB(t)
	up, down := savedCommandsMigration(t)
	log := slog.New(slog.DiscardHandler)
	_, filingDown := whoCanFile(t)
	block := "BEGIN;" + dropFiles + filingDown + down + forgetSavedCommands + forgetWhoCanFile + "COMMIT;"
	const old, upgraded = `{"saved_timeouts": [` + calmTimeout + `]}`, `{"saved_commands": [` + calmCommand + `]}`
	put(t, pool, testGuild, map[string]string{"mod": old, "tags": `{"prefix": "?"}`, "modules": `{"tags": "on"}`})
	runSQL(t, pool, up)
	migrate := func(when string) {
		t.Helper()
		if err := db.Migrate(t.Context(), pool, log); err != nil {
			t.Fatalf("%s: %v", when, err)
		}
		wantDoc(t, when, storedDocs(t, pool, testGuild), "mod", upgraded)
	}
	for _, when := range []string{"rolled back", "rolled back twice"} {
		runSQL(t, pool, block)
		wantDoc(t, when, storedDocs(t, pool, testGuild), "mod", old)
	}
	migrate("upgraded again")

	_, switchDown := oneSwitch(t)
	runSQL(t, pool, block)
	runSQL(t, pool, switchDown)
	if n := countOf(t, pool, `SELECT count(*) FROM guild_settings_audit WHERE via = 'upgrade'`); n != 0 {
		t.Errorf("%d upgrade rows, which that version doesn't know", n)
	}
	docs := storedDocs(t, pool, testGuild)
	wantDoc(t, "rolled back past both", docs, "mod", old)
	wantDoc(t, "rolled back past both", docs, "tags", `{"prefix": "?", "shadow": false}`)
}

// modAPI is the dashboard's settings section over what pool stores, and the group mod.
func modAPI(t *testing.T, pool *pgxpool.Pool) (*settingsapi.API, *settings.Group) {
	t.Helper()
	set := registeredSettings(t, pool, core.ModeOn)
	cat, err := accessCatalog(i18ntest.Catalog(t), discordtest.GuildID)
	if err != nil {
		t.Fatal(err)
	}
	acc := access.New(cat, core.Fixed(access.Settings{}), nil, slog.New(slog.DiscardHandler))
	api, err := settingsSection(discordtest.GuildID, set, i18n.NewLocales(i18ntest.Catalog(t), core.Fixed(settings.DefaultShared())), discordtest.Caches(), acc, noPeople{}, nil,
		func(context.Context) (string, error) { return "", nil })
	if err != nil {
		t.Fatal(err)
	}
	return api, set.groups[slices.IndexFunc(set.groups, func(g *settings.Group) bool { return g.Name() == "mod" })]
}

// callMod sends a request about the group mod to api as a viewer with caps; a refusal is the error.
func callMod(t *testing.T, api *settingsapi.API, caps []core.CapID, method, path, revision, body string) ([]byte, *webapi.Error) {
	t.Helper()
	s, err := webapi.Collect(api)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(s.Endpoints, func(e webapi.Endpoint) bool { return e.Method == method && e.Path == path })
	caps = slices.Sorted(slices.Values(caps))
	r := httptest.NewRequestWithContext(webapi.WithViewer(t.Context(), webapi.Viewer{UserID: 502, Name: "staff", Caps: caps}), method, "/x", strings.NewReader(body))
	r.SetPathValue("group", "mod")
	r.SetPathValue("revision", revision)
	rec := httptest.NewRecorder()
	if err := s.Endpoints[i].Serve(rec, r); err != nil {
		var refused *webapi.Error
		if !errors.As(err, &refused) {
			t.Fatal(err)
		}
		return nil, refused
	}
	return rec.Body.Bytes(), nil
}

// TestSavedCommandsCapabilities: a change of the saved commands takes all five capabilities, a reset and
// a restore too, whatever it changes: a warning to a kick, or a warning's reason. The refusal names the first one
// missing.
func TestSavedCommandsCapabilities(t *testing.T) {
	t.Parallel()
	const (
		stored = `{"name": "spam", "command": "warn", "duration": "0", "reason": "x", "roles": []}`
		kick   = `{"name": "spam", "command": "kick", "duration": "0", "reason": "x", "roles": []}`
		reason = `{"name": "spam", "command": "warn", "duration": "0", "reason": "y", "roles": []}`
	)
	all := []core.CapID{settingsapi.CapGroup("mod"), settingsapi.CapProtected, mod.CapWarn, mod.CapTimeout, mod.CapKick}
	pool := testdb.Pool(t)
	put(t, pool, discordtest.GuildID, map[string]string{"mod": `{"saved_commands": [` + stored + `]}`})
	api, group := modAPI(t, pool)
	version := group.Snapshot().Version
	changes := map[string]string{
		"warn to kick": fmt.Sprintf(`{"baseVersion": %d, "values": {"saved_commands": [%s]}}`, version, kick),
		"a reason":     fmt.Sprintf(`{"baseVersion": %d, "values": {"saved_commands": [%s]}}`, version, reason),
		"reset":        fmt.Sprintf(`{"baseVersion": %d, "reset": ["saved_commands"]}`, version),
		"restore":      fmt.Sprintf(`{"baseVersion": %d, "values": {"native_cases": false}, "reset": ["saved_commands"]}`, version),
	}
	for i, missing := range all {
		caps := slices.Concat(all[:i], all[i+1:], []core.CapID{settingsapi.CapView})
		for what, body := range changes {
			_, err := callMod(t, api, caps, http.MethodPatch, settingsapi.PathGroup, "", body)
			var data webapi.MissingCapability
			if err != nil {
				data, _ = err.Data.(webapi.MissingCapability)
			}
			if err == nil || err.Status != http.StatusForbidden || data.Capability != string(missing) {
				t.Errorf("%s without %s: %v", what, missing, err)
			}
		}
	}
	if got := group.Snapshot().Version; got != version {
		t.Fatalf("version %d, want %d still", got, version)
	}
	if _, err := callMod(t, api, append(all, settingsapi.CapView), http.MethodPatch, settingsapi.PathGroup, "", changes["warn to kick"]); err != nil {
		t.Errorf("with all five: %v", err)
	}
	// Staff keep the group's other settings.
	body := fmt.Sprintf(`{"baseVersion": %d, "values": {"native_cases": false}}`, group.Snapshot().Version)
	if _, err := callMod(t, api, []core.CapID{settingsapi.CapView, settingsapi.CapGroup("mod")}, http.MethodPatch, settingsapi.PathGroup, "", body); err != nil {
		t.Errorf("another setting: %v", err)
	}
}

// TestSavedCommandsRestore: a revision from before the upgrade leaves a moved list as it is and names the
// old key as gone; on a server without one the list follows its default, empty.
func TestSavedCommandsRestore(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, before string
		lost         []string
	}{
		{"moved", `{"native_cases": false, "saved_timeouts": [` + calmTimeout + `]}`, []string{"saved_commands", "saved_timeouts"}},
		{"never saved", `{"native_cases": false}`, []string{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			pool := testdb.Pool(t)
			up, _ := savedCommandsMigration(t)
			put(t, pool, discordtest.GuildID, map[string]string{"mod": tt.before})
			runSQL(t, pool, up)
			api, _ := modAPI(t, pool)
			body, refused := callMod(t, api, []core.CapID{settingsapi.CapView}, http.MethodGet, settingsapi.PathRevision, "1", "")
			if refused != nil {
				t.Fatal(refused)
			}
			var got settingsapi.Revision
			if err := json.Unmarshal(body, &got); err != nil {
				t.Fatal(err)
			}
			_, held := got.Values["saved_commands"]
			if !slices.Equal(got.Lost, tt.lost) || held || string(got.Values["native_cases"]) != "false" {
				t.Errorf("revision %+v, want lost %q", got, tt.lost)
			}
		})
	}
}

// TestCLISavedCommands: the CLI knows the setting by its new name only.
func TestCLISavedCommands(t *testing.T) {
	t.Parallel()
	_, get := cliDB(t, map[string]string{})
	if code, out, errOut := cli(t, get, "set", "mod", "saved_timeouts", "name=calm duration=1h"); code == 0 || !strings.Contains(out+errOut, "saved_timeouts") {
		t.Errorf("set saved_timeouts = %d, %q, %q", code, out, errOut)
	}
	if code, out, errOut := cli(t, get, "set", "mod", "saved_commands", "name=spam command=warn duration=0 reason='No spam' roles=''"); code != 0 {
		t.Errorf("set saved_commands = %d, %q, %q", code, out, errOut)
	}
}
