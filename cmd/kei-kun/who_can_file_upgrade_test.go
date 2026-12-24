package main

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/access"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/github/filing"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// The tests of migration 00068, which made the list "Can file" who files in the mode trusted. They are here
// because who may file is asked of the access service over the real catalog.

const (
	whoCanFileFile = "internal/db/migrations/00068_who_can_file.sql"
	// dropFiles takes 00069 back.
	dropFiles = "DROP TABLE IF EXISTS attachment_files;"
	// forgetWhoCanFile takes its row and 00069's back, so that a later upgrade applies it again.
	forgetWhoCanFile = "DELETE FROM goose_db_version WHERE version_id IN (68, 69);"
)

// whoCanFile is the migration's Up and Down.
func whoCanFile(t *testing.T) (up, down string) {
	t.Helper()
	src, err := os.ReadFile("../../" + whoCanFileFile)
	if err != nil {
		t.Fatal(err)
	}
	up, down, ok := strings.Cut(string(src), "-- +goose Down")
	if !ok {
		t.Fatal("no Down section")
	}
	return up, down
}

// The roles and groups of the servers migrated: 21 is Staff, 22 Moderators, helpers have 23 and 24, testers
// 24 and 25, more staff 21 and 26; the group all has @everyone.
const (
	fileGuild  = `"111111111111111111"`
	fileGroups = `"staff_roles": ["21"], "moderator_roles": ["22"], "groups": [
		{"id": "helpers", "name": "Helpers", "roles": ["23", "24"]}, {"id": "testers", "name": "Testers", "roles": ["24", "25"]},
		{"id": "more", "name": "More staff", "roles": ["21", "26"]}, {"id": "none", "name": "None", "roles": []},
		{"id": "all", "name": "All", "roles": [` + fileGuild + `, "23"]}]`
	fileGuildID = snowflake.ID(111111111111111111)
	otherScope  = `{"scope": "github.hint_exempt", "groups": ["helpers"]}`
)

// fileAccess is an access document with filing_trusted's and filing_only's records ("" none).
func fileAccess(trusted, only string) string {
	records := []string{otherScope}
	if trusted != "" {
		records = append(records, `{"scope": "github.filing_trusted", "groups": `+trusted+`}`)
	}
	if only != "" {
		records = append(records, `{"scope": "github.filing_only", `+only+`}`)
	}
	return `{` + fileGroups + `, "scopes": [` + strings.Join(records, ", ") + `]}`
}

// groupsIn is the list of groups in fields, those of a scope's record.
func groupsIn(t *testing.T, fields string) string {
	t.Helper()
	var r struct{ Groups json.RawMessage }
	if err := json.Unmarshal([]byte("{"+fields+"}"), &r); err != nil {
		t.Fatal(err)
	}
	return string(r.Groups)
}

// filers are the members who may file: by, a member with each set of roles, the owner and an administrator.
// before is the version before the migration, which had the mode trusted for filing_trusted and
// narrowed every mode by filing_only. Both ignore a document that isn't valid.
func filers(t *testing.T, mode, doc string, before bool) map[string]bool {
	t.Helper()
	var values map[string]json.RawMessage
	if err := json.Unmarshal([]byte(doc), &values); err != nil {
		t.Fatal(err)
	}
	stored, problems := settings.Decode(access.SettingsSpec(fileGuildID), values)
	if len(problems) > 0 { // the bot runs on a document that fails its rules
		stored = access.Settings{Scopes: []access.ScopeRecord{{Scope: "test.gone", Groups: []string{"gone"}}}}
	}
	if before { // it dropped the roles
		for i := range stored.Scopes {
			stored.Scopes[i].Roles = nil
		}
	}
	s := access.New(testAccess(t, fileGuildID).Catalog(), core.Fixed(stored), nil, slog.New(slog.DiscardHandler))
	listed := len(s.Catalog().Resolve(stored).Scopes[filing.ScopeOnly].Groups) > 0
	out := map[string]bool{}
	for set := range 1 << 6 {
		m := core.Member{UserID: 9, GuildOwnerID: 1}
		for i := range 6 {
			if set&(1<<i) != 0 {
				m.RoleIDs = append(m.RoleIDs, snowflake.ID(21+i))
			}
		}
		out[fmt.Sprint(m.RoleIDs)] = files(s, mode, &m, before, listed)
	}
	out["owner"] = files(s, mode, &core.Member{UserID: 1, GuildOwnerID: 1}, before, listed)
	out["administrator"] = files(s, mode, &core.Member{UserID: 9, GuildOwnerID: 1, Permissions: discord.PermissionAdministrator}, before, listed)
	return out
}

func files(s *access.Service, mode string, m *core.Member, before, listed bool) bool {
	in := s.In(*m, filing.ScopeOnly)
	if !before {
		return mode == string(filing.ModeOn) || mode == string(filing.ModeTrusted) && in
	}
	if mode == string(filing.ModeOff) || mode == string(filing.ModeTrusted) && !s.In(*m, filing.ScopeTrusted) {
		return false
	}
	return in || !listed
}

// TestWhoCanFileMigration: what each stored pair of lists becomes in each mode, and back. Nobody may file who couldn't
// before, in neither direction, and nobody loses it but where the case says so. Each group changed gets one
// version by the upgrade; a section run twice changes nothing.
func TestWhoCanFileMigration(t *testing.T) {
	t.Parallel()
	const off, trusted, on = "off", "trusted", "on"
	for _, tt := range []struct {
		name                  string
		mode                  string
		trusted, only         string // the stored records: groups, and filing_only's fields
		wantMode, wantOnly    string // "" as before
		downMode, downOnly    string // after Down; "" as after Up, "none" no record
		fewer, fewerAfterDown bool   // some who filed don't any more
	}{
		{name: "off", mode: off, trusted: `["helpers"]`, only: `"groups": ["testers"]`},
		{name: "on, no lists", mode: on},
		{name: "on, nobody in the list", mode: on, only: `"groups": []`},
		{name: "on, a list of @everyone", mode: on, only: `"groups": ["all"]`, downOnly: "none"},
		{name: "on, a list", mode: on, trusted: `["helpers"]`, only: `"groups": ["testers"]`, wantMode: trusted},
		{name: "on, a list of a group without roles", mode: on, only: `"groups": ["none"]`, wantMode: trusted},
		{name: "trusted, defaults", mode: trusted, wantOnly: `"groups": ["staff"], "roles": []`},
		{name: "trusted, a list", mode: trusted, trusted: `["helpers", "testers"]`, wantOnly: `"groups": ["helpers", "testers"], "roles": []`},
		{name: "trusted, nobody", mode: trusted, trusted: `[]`, only: `"groups": []`, wantOnly: `"groups": [], "roles": []`, downMode: off},
		{name: "trusted, a list of @everyone", mode: trusted, trusted: `["all"]`, wantOnly: `"groups": ["staff"], "roles": []`},
		{name: "trusted, only for @everyone", mode: trusted, trusted: `["helpers"]`, only: `"groups": ["all"]`, wantOnly: `"groups": ["helpers"], "roles": []`},
		{
			name: "both, a group in common", mode: trusted, trusted: `["staff", "helpers"]`, only: `"groups": ["helpers", "none"]`,
			wantOnly: `"groups": ["helpers"], "roles": []`,
		},
		{name: "both, the same", mode: trusted, trusted: `["staff"]`, only: `"groups": ["staff"]`, wantOnly: `"groups": ["staff"], "roles": []`},
		{
			name: "both, staff and moderators", mode: trusted, only: `"groups": ["moderators"]`,
			wantOnly: `"groups": ["moderators"], "roles": []`,
		},
		{
			name: "both, staff and moderators in each", mode: trusted, trusted: `["staff", "moderators"]`, only: `"groups": ["moderators", "staff"]`,
			wantOnly: `"groups": ["staff"], "roles": []`,
		},
		{
			name: "both, a role in common", mode: trusted, trusted: `["helpers"]`, only: `"groups": ["testers"]`,
			wantOnly: `"groups": [], "roles": ["24"]`, downMode: off, fewer: true, fewerAfterDown: true, // who has 23 and 25
		},
		{
			name: "both, a group and a role in common", mode: trusted, trusted: `["staff", "helpers"]`, only: `"groups": ["more", "helpers"]`,
			wantOnly: `"groups": ["helpers"], "roles": ["21"]`, fewer: true, fewerAfterDown: true,
		},
		{name: "both, nothing in common", mode: trusted, trusted: `["staff"]`, only: `"groups": ["testers"]`, wantMode: off, fewer: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			pool := testdb.Pool(t)
			up, down := whoCanFile(t)
			runSQL(t, pool, down)
			keep := func(v, old string) string {
				if v == "" {
					return old
				}
				return v
			}
			mode, only := keep(tt.wantMode, tt.mode), keep(tt.wantOnly, tt.only)
			downMode, downOnly := keep(tt.downMode, mode), strings.TrimSuffix(keep(tt.downOnly, only), "none")
			doc := func(mode string) string { return `{"mode": "` + mode + `", "member_daily": 5}` }
			put(t, pool, fileGuildID, map[string]string{"filing": doc(tt.mode), "access": fileAccess(tt.trusted, tt.only), "tags": `{}`})

			downTrusted := tt.trusted
			if downMode == trusted {
				downTrusted = groupsIn(t, only)
			}

			step := func(name, sql, mode, trusted, only string) {
				t.Helper()
				was, rows := storedDocs(t, pool, fileGuildID), auditRows(t, pool, fileGuildID)
				runSQL(t, pool, sql)
				docs, history := storedDocs(t, pool, fileGuildID), auditRows(t, pool, fileGuildID)
				wantDoc(t, name, docs, "filing", doc(mode))
				wantDoc(t, name, docs, "access", fileAccess(trusted, only))
				for grp, d := range docs {
					if d != was[grp] {
						rows[fmt.Sprintf("%s %d", grp, countOf(t, pool, `SELECT version FROM guild_settings WHERE grp = '`+grp+`'`))] = "upgrade 0 " + d
					}
				}
				if !reflect.DeepEqual(history, rows) {
					t.Errorf("%s: history %v, want %v", name, history, rows)
				}
			}
			compare := func(name string, was, now map[string]bool, fewer bool) {
				t.Helper()
				lost := false
				for who, could := range was {
					if now[who] && !could {
						t.Errorf("%s: %s may file now", name, who)
					}
					lost = lost || could && !now[who]
				}
				if lost != fewer {
					t.Errorf("%s: somebody lost it: %v, want %v", name, lost, fewer)
				}
			}
			before := filers(t, tt.mode, fileAccess(tt.trusted, tt.only), true)
			step("up", up, mode, tt.trusted, only)
			after := filers(t, mode, fileAccess(tt.trusted, only), false)
			compare("up", before, after, tt.fewer)
			step("up twice", up, mode, tt.trusted, only)
			step("down", down, downMode, downTrusted, downOnly)
			compare("down", after, filers(t, downMode, fileAccess(downTrusted, downOnly), true), tt.fewerAfterDown)
			step("down twice", down, downMode, downTrusted, downOnly)
		})
	}
}

// TestWhoCanFileOtherShapes: a document that isn't as the bot writes it doesn't stop the upgrade, and nobody files by
// what becomes of it.
func TestWhoCanFileOtherShapes(t *testing.T) {
	t.Parallel()
	const trustedMode = `{"mode": "trusted"}`
	for name, tt := range map[string]struct{ filing, access, down string }{
		"no filing":           {"", fileAccess("", ""), ""},
		"no mode":             {`{"member_daily": 5}`, fileAccess("", `"groups": ["helpers"]`), `{"member_daily": 5}`},
		"a mode unknown":      {`{"mode": "x"}`, fileAccess("", `"groups": ["helpers"]`), `{"mode": "x"}`},
		"a mode of a number":  {`{"mode": 5}`, fileAccess("", ""), `{"mode": 5}`},
		"no access":           {trustedMode, "", `{"mode": "off"}`},
		"scopes no list":      {trustedMode, `{"scopes": {"scope": "github.filing_only"}}`, `{"mode": "off"}`},
		"staff no list":       {trustedMode, `{"staff_roles": "21"}`, `{"mode": "off"}`},
		"moderators no list":  {trustedMode, `{"moderator_roles": 21, "scopes": []}`, `{"mode": "off"}`},
		"groups no list":      {trustedMode, `{"groups": "helpers", "scopes": []}`, `{"mode": "off"}`},
		"scopes and on, null": {`{"mode": "on"}`, `{"scopes": null, "groups": null}`, `{"mode": "on"}`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pool := testdb.Pool(t)
			up, down := whoCanFile(t)
			runSQL(t, pool, down)
			put(t, pool, fileGuildID, map[string]string{"filing": tt.filing, "access": tt.access})
			for _, step := range []struct{ name, sql, filing string }{{"up", up, tt.filing}, {"down", down, tt.down}, {"up again", up, tt.down}} {
				runSQL(t, pool, step.sql)
				docs := storedDocs(t, pool, fileGuildID)
				wantDoc(t, step.name, docs, "filing", step.filing)
				wantDoc(t, step.name, docs, "access", tt.access)
			}
		})
	}
	// Records and groups that are none are passed over, and kept.
	pool := testdb.Pool(t)
	up, down := whoCanFile(t)
	runSQL(t, pool, down)
	put(t, pool, fileGuildID, map[string]string{"filing": trustedMode, "access": `{"groups": [5, null, {"id": "a"}, {"id": "b", "roles": "x"}], "scopes": [5, null, "x", {}, {"scope": "github.filing_trusted"}, {"scope": "github.filing_only", "groups": "a"}]}`})
	runSQL(t, pool, up)
	wantDoc(t, "odd items", storedDocs(t, pool, fileGuildID), "access", `{"groups": [5, null, {"id": "a"}, {"id": "b", "roles": "x"}],
		"scopes": [5, null, "x", {}, {"scope": "github.filing_trusted"}, {"scope": "github.filing_only", "groups": ["staff"], "roles": []}]}`)
	runSQL(t, pool, down)
	wantDoc(t, "odd items, down", storedDocs(t, pool, fileGuildID), "filing", `{"mode": "off"}`)
}

// TestWhoCanFileDown: what an administrator may have saved since: going back, everyone who files in the mode
// Everyone still does whatever the list holds, and a list the older version can't tell nobody from
// everyone by turns filing off. The mode Selected members stays, its groups in the list for the limits too: the older
// version files for who is in both.
func TestWhoCanFileDown(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct{ mode, only, wantMode, wantTrusted, wantOnly string }{
		"everyone, a list":            {"on", `"groups": ["helpers"], "roles": ["25"]`, "on", "", ""},
		"everyone, a role":            {"on", `"groups": [], "roles": ["25"]`, "on", "", `"groups": [], "roles": ["25"]`},
		"selected, a role":            {"trusted", `"groups": [], "roles": ["25"]`, "off", "", `"groups": [], "roles": ["25"]`},
		"selected, a group and role":  {"trusted", `"groups": ["helpers"], "roles": ["25"]`, "trusted", `["helpers"]`, `"groups": ["helpers"], "roles": ["25"]`},
		"selected, a role @everyone":  {"trusted", `"groups": ["helpers"], "roles": [` + fileGuild + `]`, "off", "", `"groups": ["helpers"], "roles": [` + fileGuild + `]`},
		"selected, a group @everyone": {"trusted", `"groups": ["helpers", "all"], "roles": []`, "off", "", `"groups": ["helpers", "all"], "roles": []`},
		"selected, no record":         {"trusted", "", "off", "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pool := testdb.Pool(t)
			_, down := whoCanFile(t)
			doc := fileAccess("", tt.only)
			put(t, pool, fileGuildID, map[string]string{"filing": `{"mode": "` + tt.mode + `"}`, "access": doc})
			runSQL(t, pool, down)
			docs := storedDocs(t, pool, fileGuildID)
			wantDoc(t, "down", docs, "filing", `{"mode": "`+tt.wantMode+`"}`)
			wantDoc(t, "down", docs, "access", fileAccess(tt.wantTrusted, tt.wantOnly))
			was, now := filers(t, tt.mode, doc, false), filers(t, tt.wantMode, fileAccess(tt.wantTrusted, tt.wantOnly), true)
			for who, may := range now {
				if may && !was[who] {
					t.Errorf("%s may file now", who)
				}
			}
		})
	}
}

// TestWhoCanFileDownUnusable: while the bot can't use the access document nobody files, and in the older version at most
// the owner and administrators, its staff by default, whatever is wrong with it.
func TestWhoCanFileDownUnusable(t *testing.T) {
	t.Parallel()
	const only = `{"scope": "github.filing_only", "groups": ["staff"], "roles": []}`
	record := func(r string) string { return `{` + fileGroups + `, "scopes": [` + r + `, ` + only + `]}` }
	twice := strings.Replace(fileGroups, `{"id": "testers"`, `{"id": "helpers"`, 1)
	for name, tt := range map[string]struct{ access, mode string }{
		"a list of a group that is gone":       {record(`{"scope": "github.hint_exempt", "groups": ["gone"], "roles": []}`), "off"},
		"the limits' list with one":            {record(`{"scope": "github.filing_trusted", "groups": ["gone"], "roles": []}`), "off"},
		"a permission with one":                {`{` + fileGroups + `, "grants": [{"capability": "mod.warn", "groups": ["gone"], "roles": [], "hand": false}], "scopes": [` + only + `]}`, "off"},
		"grants no list":                       {`{` + fileGroups + `, "grants": "x", "scopes": [` + only + `]}`, "off"},
		"a list whose groups are none":         {record(`{"scope": "github.hint_exempt", "groups": "x"}`), "off"},
		"a mistake only the bot sees: twice":   {`{` + twice + `, "scopes": [` + only + `]}`, "trusted"},
		"a mistake only the bot sees: a role":  {record(`{"scope": "github.hint_exempt", "groups": [], "roles": ["x"]}`), "trusted"},
		"a mistake only the bot sees: no name": {`{` + strings.Replace(fileGroups, `"More staff"`, `""`, 1) + `, "scopes": [` + only + `]}`, "trusted"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pool := testdb.Pool(t)
			_, down := whoCanFile(t)
			put(t, pool, fileGuildID, map[string]string{"filing": `{"mode": "trusted"}`, "access": tt.access})
			runSQL(t, pool, down)
			docs := storedDocs(t, pool, fileGuildID)
			wantDoc(t, "down", docs, "filing", `{"mode": "`+tt.mode+`"}`)
			was, now := filers(t, "trusted", tt.access, false), filers(t, tt.mode, docs["access"], true)
			for who, may := range was {
				if may {
					t.Errorf("%s files on a document that isn't in use", who)
				}
				if now[who] && who != "owner" && who != "administrator" {
					t.Errorf("%s may file now", who)
				}
			}
		})
	}
}

// TestWhoCanFileManyRoles: a list takes 25 roles. With more in both lists the rest of them lose it, and nobody gains.
func TestWhoCanFileManyRoles(t *testing.T) {
	t.Parallel()
	roles := make([]string, 30)
	for i := range roles {
		roles[i] = fmt.Sprintf("%q", fmt.Sprint(100+i))
	}
	first, rest := strings.Join(roles[:25], ", "), strings.Join(roles[25:], ", ")
	doc := func(only string) string {
		groups := make([]string, 0, 4)
		for id, r := range map[string]string{"a": first, "b": rest, "c": first, "d": rest} {
			groups = append(groups, `{"id": "`+id+`", "name": "`+id+`", "roles": [`+r+`]}`)
		}
		slices.Sort(groups)
		return `{"groups": [` + strings.Join(groups, ", ") + `], "scopes": [
			{"scope": "github.filing_trusted", "groups": ["a", "b"]}, {"scope": "github.filing_only", ` + only + `}]}`
	}
	pool := testdb.Pool(t)
	up, down := whoCanFile(t)
	runSQL(t, pool, down)
	put(t, pool, fileGuildID, map[string]string{"filing": `{"mode": "trusted"}`, "access": doc(`"groups": ["c", "d"]`)})
	runSQL(t, pool, up)
	docs := storedDocs(t, pool, fileGuildID)
	wantDoc(t, "up", docs, "filing", `{"mode": "trusted"}`)
	wantDoc(t, "up", docs, "access", doc(`"groups": [], "roles": [`+first+`]`))
}

// TestWhoCanFileRollback: the block of docs/operations.md for a version that has 00067, twice, and the upgrade
// after it, which migrates again.
func TestWhoCanFileRollback(t *testing.T) {
	t.Parallel()
	pool, _ := migratedDB(t)
	_, down := whoCanFile(t)
	block := "BEGIN;" + dropFiles + down + forgetWhoCanFile + "COMMIT;"
	runSQL(t, pool, block)
	put(t, pool, fileGuildID, map[string]string{"filing": `{"mode": "trusted"}`, "access": fileAccess(`["helpers"]`, "")})
	for _, step := range []struct{ name, sql, mode string }{{"upgraded", "", "trusted"}, {"rolled back", block, "trusted"}, {"rolled back twice", block, "trusted"}, {"upgraded again", "", "trusted"}} {
		if step.sql != "" {
			runSQL(t, pool, step.sql)
		} else if err := db.Migrate(t.Context(), pool, slog.New(slog.DiscardHandler)); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		docs := storedDocs(t, pool, fileGuildID)
		wantDoc(t, step.name, docs, "filing", `{"mode": "`+step.mode+`"}`)
		wantDoc(t, step.name, docs, "access", fileAccess(`["helpers"]`, `"groups": ["helpers"], "roles": []`))
	}
}
