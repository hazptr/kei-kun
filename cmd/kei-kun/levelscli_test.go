package main

import (
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/db"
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
	pool, get := cliDB(t, nil)
	g := db.ID64(testGuild)
	for _, q := range []string{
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
