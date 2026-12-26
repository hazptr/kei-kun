package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/binding"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/levels"
)

// levelsCLI runs `kei-kun levels args…` with get's environment.
func levelsCLI(t *testing.T, get func(string) string, args ...string) (code int, out, errOut string) {
	t.Helper()
	var o, e strings.Builder
	code = command(t.Context(), append([]string{"levels"}, args...), get, &o, &e, time.Now())
	return code, o.String(), e.String()
}

func TestParseResyncArgs(t *testing.T) {
	t.Parallel()
	if m, err := parseResyncArgs([]string{"resync"}); err != nil || m != 0 {
		t.Errorf("all = %d, %v", m, err)
	}
	if m, err := parseResyncArgs([]string{"resync", "--member", "1215000000000000020"}); err != nil || m != 1215000000000000020 {
		t.Errorf("one = %d, %v", m, err)
	}
	for _, bad := range [][]string{
		nil,
		{"import"},
		{"import-amari"},
		{"resync", "extra"},
		{"resync", "--member", "x"},
		{"resync", "--member", "0"},
		{"resync", "--nope"},
	} {
		if _, err := parseResyncArgs(bad); err == nil {
			t.Errorf("parse %q succeeded", bad)
		}
	}
}

func TestLevelsCommandOffline(t *testing.T) {
	t.Parallel()
	get := env(map[string]string{})
	if code, _, errOut := levelsCLI(t, get); code != exitUsage || !strings.Contains(errOut, levelsUsage) {
		t.Errorf("no args: %d %q", code, errOut)
	}
	if code, _, errOut := levelsCLI(t, get, "resync"); code != exitFailed || !strings.HasPrefix(errOut, "kei-kun levels: config: ") {
		t.Errorf("no config: %d %q", code, errOut)
	}
}

// TestLevelsResyncCLI: `kei-kun levels resync` queues the members of the bound server whose XP
// reaches the lowest reward and prints the count; --member queues that member.
func TestLevelsResyncCLI(t *testing.T) {
	t.Parallel()
	pool, get := cliDB(t)
	g := db.ID64(testGuild)
	for _, q := range []string{
		`INSERT INTO guild_settings (guild_id, grp, value, version) VALUES ($1, 'levels', '{"reward_roles": true}', 1)`,
		`INSERT INTO level_roles (guild_id, role_id, level) VALUES ($1, 1215000000000000301, 5)`,
		`INSERT INTO xp (guild_id, user_id, xp) VALUES ($1, 1215000000000000101, 2000), ($1, 1215000000000000102, 10)`,
	} {
		if _, err := pool.Exec(t.Context(), q, g); err != nil {
			t.Fatal(err)
		}
	}
	if code, out, errOut := levelsCLI(t, get, "resync"); code != exitOK || out != "levels resync: 1 members queued\n" {
		t.Errorf("resync: %d %q %q", code, out, errOut)
	}
	if code, out, errOut := levelsCLI(t, get, "resync", "--member", "1215000000000000102"); code != exitOK ||
		out != "levels resync: 1 members queued\n" {
		t.Errorf("resync --member: %d %q %q", code, out, errOut)
	}
	rows, err := pool.Query(t.Context(), `SELECT user_id FROM level_role_syncs WHERE guild_id = $1 AND from_level IS NULL ORDER BY user_id`, g)
	if err != nil {
		t.Fatal(err)
	}
	users, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != 2 || snowflake.ID(users[0]) != 1215000000000000101 || snowflake.ID(users[1]) != 1215000000000000102 {
		t.Errorf("queued = %v, want both members", users)
	}
}

// TestLevelsResyncCLIOff: with levels.reward_roles off in the database, stored or by default,
// `kei-kun levels resync` says so, queues nothing and exits 1, for one member too; not with the
// module in Shadow, which logs the syncs, and not once it is on.
func TestLevelsResyncCLIOff(t *testing.T) {
	t.Parallel()
	const off = "kei-kun levels: levels.reward_roles is off, nothing queued\n"
	for _, tt := range []struct {
		name, levels, modules string // stored documents; "" for none
		errOut                string // "": queued
	}{
		{"nothing stored", "", "", off},
		{"off by default", `{"announce": "here"}`, `{"levels": "on"}`, off},
		{"off, module On", `{"reward_roles": false}`, `{"levels": "on"}`, off},
		{"off, module Off", `{"reward_roles": false}`, `{"levels": "off"}`, off},
		{"off, module Shadow", `{"reward_roles": false}`, `{"levels": "shadow"}`, ""},
		{"off, another module in Shadow", `{"reward_roles": false}`, `{"levels": "on", "tags": "shadow"}`, off},
		{"on, module On", `{"reward_roles": true}`, `{"levels": "on"}`, ""},
		{"unreadable", `{"reward_roles": "x"}`, `{"levels": "on"}`, "kei-kun levels: levels settings: "},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			pool, get := cliDB(t)
			g := db.ID64(testGuild)
			for grp, doc := range map[string]string{"levels": tt.levels, "modules": tt.modules} {
				if doc == "" {
					continue
				}
				if _, err := pool.Exec(t.Context(), `INSERT INTO guild_settings (guild_id, grp, value, version) VALUES ($1, $2, $3, 1)`, g, grp, doc); err != nil {
					t.Fatal(err)
				}
			}
			for _, args := range [][]string{{"resync"}, {"resync", "--member", "1215000000000000101"}} {
				code, out, errOut := levelsCLI(t, get, args...)
				if tt.errOut == "" {
					if code != exitOK || errOut != "" {
						t.Errorf("%q: %d %q %q", args, code, out, errOut)
					}
				} else if code != exitFailed || out != "" || !strings.HasPrefix(errOut, tt.errOut) {
					t.Errorf("%q: %d %q %q, want exit 1 and %q", args, code, out, errOut, tt.errOut)
				}
			}
			var n int
			if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM level_role_syncs`).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if want := map[bool]int{true: 1}[tt.errOut == ""]; n != want {
				t.Errorf("%d syncs queued, want %d", n, want)
			}
		})
	}
}

func TestParseImportAmariArgs(t *testing.T) {
	t.Parallel()
	ia, err := parseImportAmariArgs([]string{"--dry-run", "--replace", "--allow-incomplete", "--map", "raw", "--by", "1215000000000000020", "f.json"})
	want := levels.ImportOptions{DryRun: true, Replace: true, AllowIncomplete: true, Map: levels.MapRaw, Actor: 1215000000000000020}
	if err != nil || ia.file != "f.json" || ia.opts != want {
		t.Errorf("all flags = %+v, %v", ia, err)
	}
	if ia, err := parseImportAmariArgs([]string{"f.json"}); err != nil || ia.opts != (levels.ImportOptions{Map: levels.MapLevels}) {
		t.Errorf("defaults = %+v, %v", ia, err)
	}
	for _, bad := range [][]string{
		nil,
		{"a", "b"},
		{"--map", "exp", "f"},
		{"--by", "x", "f"},
		{"--by", "0", "f"},
		{"--by", "", "f"},
		{"--nope", "f"},
	} {
		if _, err := parseImportAmariArgs(bad); err == nil {
			t.Errorf("parse %q succeeded", bad)
		}
	}
}

// amariExport writes a synthetic export of guild into a temporary file: one member per exp, user
// IDs counting up from 1215000000000000700, each at the level Amari's curve gives.
func amariExport(t *testing.T, guild snowflake.ID, exps ...int64) string {
	t.Helper()
	members := make([]string, 0, len(exps))
	for i, exp := range exps {
		members = append(members, fmt.Sprintf(`{"id":"%d","username":"user%d","exp":%d,"level":%d,"weeklyExp":0}`,
			1215000000000000700+i, i, exp, levels.AmariLevel(exp)))
	}
	doc := fmt.Sprintf(`{"guild":"%d","guild_name":"Test","taken_at":"2026-12-22T05:00:00.000Z",`+
		`"rewards":[{"roleID":"1215000000000000301","level":5}],"roles":{"1215000000000000301":{"name":"Regular","color":"#000001"}},`+
		`"leaderboard":{"total_count":%d,"pages_read":1,"pages_available":1,"failed_pages":[],"order_violations":[],"members":[%s]}}`,
		guild, len(exps), strings.Join(members, ","))
	path := filepath.Join(t.TempDir(), "amari.json")
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestLevelsImportAmariCLI: a dry run prints the report and writes nothing; the import writes; a
// second import is refused (exit 1) without --replace and runs with it.
func TestLevelsImportAmariCLI(t *testing.T) {
	t.Parallel()
	pool, get := cliDB(t)
	file := amariExport(t, testGuild, 1655, 40)
	code, out, errOut := levelsCLI(t, get, "import-amari", "--dry-run", file)
	for _, line := range []string{
		fmt.Sprintf("file: server %d (Test), taken 2026-12-22T05:00:00.000Z, 2 members\n", testGuild),
		"export: 1 of 1 pages read, 0 failed, 0 order violations, 2 of 2 members held\n",
		"curve: 0 mismatches\n", "earlier imports: 0 changes\n",
		"map: levels\nmembers: 2 to insert, 0 to change, 0 unchanged\n",
		"     1: 1 / 1 / 0\n", "    10: 1 / 1 / 0\n",
		"   1. 1215000000000000700 user0: amari level 10, 1655 exp; xp 0 -> 4675, level 10\n",
		"  1215000000000000301 Regular: 5 / 0\n",
		"levels import-amari: dry run, nothing written\n",
	} {
		if !strings.Contains(out, line) {
			t.Errorf("dry run lacks %q:\n%s", line, out)
		}
	}
	if code != exitOK || errOut != "" {
		t.Errorf("dry run: %d %q", code, errOut)
	}
	var n int64
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM xp`).Scan(&n); err != nil || n != 0 {
		t.Errorf("dry run wrote %d rows, %v", n, err)
	}
	if code, out, _ := levelsCLI(t, get, "import-amari", "--by", "1215000000000000020", file); code != exitOK ||
		!strings.HasSuffix(out, "levels import-amari: 2 inserted, 0 changed\n") {
		t.Errorf("import: %d %q", code, out)
	}
	if code, out, _ := levelsCLI(t, get, "import-amari", file); code != exitFailed ||
		!strings.HasSuffix(out, "levels import-amari: refused: imported; nothing written\n") {
		t.Errorf("again: %d %q", code, out)
	}
	if code, out, _ := levelsCLI(t, get, "import-amari", "--dry-run", file); code != exitOK ||
		!strings.Contains(out, "earlier imports: 2 changes\n") || !strings.HasSuffix(out, "would refuse: imported\n") {
		t.Errorf("dry run again: %d %q", code, out)
	}
	if code, out, _ := levelsCLI(t, get, "import-amari", "--replace", file); code != exitOK ||
		!strings.HasSuffix(out, "levels import-amari: 0 inserted, 0 changed\n") {
		t.Errorf("replace: %d %q", code, out)
	}
	other := amariExport(t, 1215000000000000002, 100)
	if code, out, _ := levelsCLI(t, get, "import-amari", other); code != exitFailed ||
		!strings.Contains(out, fmt.Sprintf("server: file is 1215000000000000002, bound is %d\n", testGuild)) ||
		!strings.HasSuffix(out, "refused: guild, imported; nothing written\n") {
		t.Errorf("other server: %d %q", code, out)
	}
}

// TestLevelsImportAmariCLIRefused: a file that can't be read, and another import holding the lock,
// exit 1 with nothing written.
func TestLevelsImportAmariCLIRefused(t *testing.T) {
	t.Parallel()
	const guild = snowflake.ID(1215000000000000003) // the lock is the database's: a server of this test's own
	pool, dsn := migratedDB(t)
	if _, _, err := binding.NewStore(pool).Bind(t.Context(), guild); err != nil {
		t.Fatal(err)
	}
	get := env(map[string]string{"DATABASE_URL": dsn})
	dir := t.TempDir()
	notJSON, big := filepath.Join(dir, "x.json"), filepath.Join(dir, "big.json")
	if err := os.WriteFile(notJSON, []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(big, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(big, levels.MaxImportFile+1); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ file, want string }{
		{filepath.Join(dir, "missing.json"), "kei-kun levels: open: "},
		{notJSON, "kei-kun levels: read " + notJSON + ": not an Amari leaderboard export: "},
		{big, "kei-kun levels: file over 20 MiB\n"},
	} {
		if code, _, errOut := levelsCLI(t, get, "import-amari", c.file); code != exitFailed || !strings.HasPrefix(errOut, c.want) {
			t.Errorf("%s: %d %q", c.file, code, errOut)
		}
	}
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }() // holds the lock; nothing to keep
	if _, err := tx.Exec(t.Context(), `SELECT pg_advisory_xact_lock(hashtextextended('levels_import', $1))`, db.ID64(guild)); err != nil {
		t.Fatal(err)
	}
	file := amariExport(t, guild, 100)
	for _, args := range [][]string{{"--dry-run", file}, {file}} {
		if code, out, errOut := levelsCLI(t, get, append([]string{"import-amari"}, args...)...); code != exitFailed ||
			errOut != "kei-kun levels: import running\n" || out != "" {
			t.Errorf("%q while running: %d %q %q", args, code, out, errOut)
		}
	}
}
