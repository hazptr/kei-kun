package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/levels"
	"github.com/hazptr/kei-kun/internal/tags"
)

// refused runs args with stdin and checks that they fail with code and say want.
func (k kk) refused(code int, want, stdin string, args ...string) {
	k.t.Helper()
	if got, out, errOut := k.run(stdin, args...); got != code || !strings.Contains(errOut, want) {
		k.t.Errorf("%q = %d, %.300s%s; want %d, %s", args, got, out, errOut, code, want)
	}
}

// file runs args with stdin and returns the output of a command that must work.
func (k kk) file(stdin string, args ...string) string {
	k.t.Helper()
	code, out, errOut := k.run(stdin, args...)
	if code != 0 || errOut != "" {
		k.t.Fatalf("%q = %d, %.300s%s", args, code, out, errOut)
	}
	return out
}

// count is a query's one number.
func (s *shadowHost) count(t *testing.T, query string) int {
	t.Helper()
	var n int
	if err := s.pool.QueryRow(t.Context(), query).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestCLITagsImport: a dry run writes nothing and needs no --yes; an imported tag answers without a restart;
// what the import leaves out fails the command; an export is the import's file, whatever its size.
func TestCLITagsImport(t *testing.T) {
	t.Parallel()
	get := socketEnv(t)
	s := startSocketHost(t, get)
	k := kk{t, get}
	const (
		file   = `{"version": 2, "tags": [{"name": "guide", "content": "Read ä \"it\"", "aliases": ["howto"], "embed": {"title": "Guide"}}]}`
		other  = `{"version": 2, "tags": [{"name": "guide", "content": "New", "aliases": ["howto"]}, {"name": "", "content": "x"}]}`
		stored = `SELECT count(*) FROM tags`
	)
	if out := k.file(file, "tags", "import", "--dry-run"); !strings.Contains(out, "dryRun: true\n") || !strings.Contains(out, "\ncreated: 1\n") || s.count(t, stored) != 0 {
		t.Errorf("dry run, %d tags:\n%s", s.count(t, stored), out)
	}
	k.refused(2, "tags import needs --yes", file, "tags", "import")
	k.refused(2, "no whole JSON file", file[:len(file)-1], "tags", "import", "--yes")
	k.refused(1, "refused: File unreadable", `{"version": 2, "tag": []}`, "tags", "import", "--yes")
	k.refused(1, "refused: File unreadable", file, "tags", "import", "--yes", "--format", "carl")
	k.refused(1, "refused: ", file, "tags", "import", "--yes", "--format", "yaml")
	k.refused(1, "refused: File unreadable", "{}", "tags", "import", "--yes")
	k.refused(1, "refused: File unreadable", "null", "tags", "import", "--yes")
	k.file(`{"version": 2, "tags": []}`, "tags", "import", "--yes") // the export of a server without tags
	if n := s.count(t, stored); n != 0 {
		t.Errorf("%d tags after refused imports", n)
	}
	k.file(file, "tags", "import", "--yes")
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	s.say(at, "!howto")
	if !waitUpTo(5*time.Second, func() bool { return s.answers(`Read ä "it"`) == 1 }) { // the index's own check comes every 30 s
		t.Error("the imported tag doesn't answer")
	}
	if n := s.count(t, `SELECT count(*) FROM dashboard_audit WHERE via = 'cli' AND route = '/api/m/tags/tags/import' AND status = 200`); n != 3 {
		t.Errorf("%d audit rows, want the dry run's, the empty one's and the import's", n)
	}

	was := k.stored("tags", "show", "guide")
	k.refused(1, "left out: conflicts: 1; skipped: 1", other, "tags", "import", "--yes")
	k.file(other, "tags", "import", "--dry-run", "--replace")
	k.refused(2, "needs --yes", other, "tags", "import", "--replace")
	if got := differ(was, k.stored("tags", "show", "guide")); got != nil {
		t.Errorf("without --replace --yes it changed %q", got)
	}
	k.refused(1, "left out: skipped: 1", other, "tags", "import", "--replace", "--yes")
	if got := k.stored("tags", "show", "guide"); got["content"] != `"New"` || got["embed"] != "null" {
		t.Errorf("replaced: %v", got)
	}
	k.refused(1, "left out: noAliases: 1", `{"version": 2, "tags": [{"name": "b", "content": "x", "aliases": ["guide"]}]}`, "tags", "import", "--yes")

	// A thousand tags with embeds, out and in again.
	big := tags.File{Version: 2}
	for i := range tags.MaxTags - 2 {
		big.Tags = append(big.Tags, tags.FileTag{
			Name: fmt.Sprintf("big%04d", i), Content: strings.Repeat("ö", 1900),
			Embed: &tags.Embed{Title: "T", Description: strings.Repeat("<&>", 1300)}, Aliases: []string{fmt.Sprintf("b%d", i)},
		})
	}
	data, err := json.Marshal(big)
	if err != nil {
		t.Fatal(err)
	}
	k.file(string(data), "tags", "import", "--yes")
	export := k.ok("tags", "export")
	if n := s.count(t, stored); n != tags.MaxTags || len(export) < 7<<20 {
		t.Errorf("%d tags, an export of %d bytes", n, len(export))
	}
	if out := k.file(export, "tags", "import", "--yes", "--replace"); !strings.Contains(out, fmt.Sprintf("\ncreated: 0\nreplaced: 0\nunchanged: %d\n", tags.MaxTags)) {
		t.Errorf("the export back:\n%s", out[max(0, len(out)-300):])
	}
	if again := k.ok("tags", "export"); again != export {
		t.Error("the export changed")
	}
	k.refused(1, "Unknown parameter: q", "", "tags", "export", "--q", "big")
	k.refused(1, "standard input over 33 MiB", strings.Repeat(" ", 1)+string(data)+strings.Repeat(" ", 33<<20), "tags", "import", "--yes")
	k.refused(1, "refused: File over 32 MiB.", string(data)+strings.Repeat(" ", 32<<20-len(data)+1), "tags", "import", "--yes")
	if errs := errorTexts(s.logs); len(errs) != 0 {
		t.Errorf("error records: %q", errs)
	}
}

// TestCLIAutorespImport: the triggers become rules that answer at once, and nothing for a dry run.
func TestCLIAutorespImport(t *testing.T) {
	t.Parallel()
	get := socketEnv(t)
	s := startSocketHost(t, get)
	k := kk{t, get}
	const (
		file   = `{"triggers": [{"trigger": "hi", "response": "Hello", "match_type": 4}], "guild_roles": [], "channels": []}`
		stored = `SELECT count(*) FROM autoresponses`
	)
	if out := k.file(file, "autoresp", "import", "--dry-run"); !strings.Contains(out, "\ncreated: 1\n") || s.count(t, stored) != 0 {
		t.Errorf("dry run:\n%s", out)
	}
	k.refused(2, "autoresp import needs --yes", file, "autoresp", "import")
	k.refused(2, "autoresp import needs --yes", file, "autoresp", "import", "--replace")
	k.file(file, "autoresp", "import", "--yes")
	s.say(time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), "hi")
	if !waitUpTo(5*time.Second, func() bool { return s.answers("Hello") == 1 }) {
		t.Error("the imported rule doesn't answer")
	}
	changed := strings.Replace(file, "Hello", "Bye", 1)
	k.refused(1, "left out: conflicts: 1", changed, "autoresp", "import", "--yes")
	k.file(changed, "autoresp", "import", "--yes", "--replace")
	if got := k.stored("autoresp", "show", "hi")["response"]; got != `"Bye"` || s.count(t, stored) != 1 {
		t.Errorf("replaced: %s", got)
	}
}

// amariFile is an export of members of the test server, each with XP of their own.
func amariFile(members int) string {
	var rows strings.Builder
	for i := range members {
		exp := int64(40 + i)
		fmt.Fprintf(&rows, `,{"id":"%d","username":"user%d","avatar":%q,"exp":%d,"level":%d,"weeklyExp":0}`,
			1215000000000100000+i, i, strings.Repeat("a", 80), exp, levels.AmariLevel(exp))
	}
	return fmt.Sprintf(`{"guild":"%d","guild_name":"Test","taken_at":"2026-12-22T05:00:00.000Z","rewards":[],"roles":{},`+
		`"leaderboard":{"total_count":%d,"pages_read":1,"pages_available":1,"failed_pages":[],"order_violations":[],"members":[%s]}}`,
		discordtest.GuildID, members, rows.String()[1:])
}

// TestCLIAmariImport: 13,000 members in one go; a dry run writes nothing, a refused import fails, and one
// that is refused while it is sent says why.
func TestCLIAmariImport(t *testing.T) {
	t.Parallel()
	get := socketEnv(t)
	s := startSocketHost(t, get)
	k := kk{t, get}
	const (
		members = 13_000
		rows    = `SELECT count(*) FROM xp`
	)
	file := amariFile(members)
	if out := k.file(file, "levels", "import", "dry-run"); !strings.Contains(out, "\nwritten: false\n") || !strings.Contains(out, "\ninsert: 13000\n") || s.count(t, rows) != 0 {
		t.Errorf("dry run, %d rows:\n%s", s.count(t, rows), out)
	}
	k.refused(2, "levels import set needs --yes", file, "levels", "import", "set")
	k.refused(2, "unknown flag --dry-run", file, "levels", "import", "set", "--dry-run")
	k.refused(2, "no whole JSON file", file[:len(file)/2], "levels", "import", "set", "--yes")
	k.refused(1, "standard input over 20 MiB", file+strings.Repeat(" ", levels.MaxImportFile), "levels", "import", "set", "--yes")
	for range 2 { // answered while most of the file is still to be sent
		k.refused(1, "bad_request", file, "levels", "import", "set", "--yes", "--map", "exp")
		k.refused(1, "forbidden", file, "levels", "import", "set", "--yes", "--by", "1215000000000000555")
	}
	k.refused(1, "bad_request: Not an Amari leaderboard export", `[`+file+`]`, "levels", "import", "set", "--yes")
	other := strings.Replace(file, discordtest.GuildID.String(), "1215000000000000999", 1)
	k.refused(1, "nothing done: refusals: guild", other, "levels", "import", "set", "--yes")
	if n := s.count(t, rows); n != 0 {
		t.Errorf("%d rows after refused imports", n)
	}
	k.file(file, "levels", "import", "set", "--yes")
	sum := s.count(t, `SELECT sum(xp) FROM xp`)
	if n := s.count(t, rows); n != members {
		t.Errorf("%d rows", n)
	}
	k.refused(1, "nothing done: refusals: imported", file, "levels", "import", "set", "--yes", "--map", "raw")
	k.file(file, "levels", "import", "dry-run") // it would be refused, and says so
	if got := s.count(t, `SELECT sum(xp) FROM xp`); got != sum {
		t.Errorf("a refused import changed the sum of %d to %d", sum, got)
	}
	k.file(file, "levels", "import", "set", "--yes", "--map", "raw", "--replace")
	if got := s.count(t, `SELECT min(xp) FROM xp`); got != 40 {
		t.Errorf("the least XP is %d", got)
	}
	if out := k.ok("levels", "import", "show"); !strings.Contains(out, "last.change: ") {
		t.Errorf("state:\n%s", out)
	}
	if errs := errorTexts(s.logs); len(errs) != 0 {
		t.Errorf("error records: %q", errs)
	}
}

// TestCLIResync: refused with the reward roles off; then every member at a reward, or the one named, never a
// role or a channel.
func TestCLIResync(t *testing.T) {
	t.Parallel()
	get := socketEnv(t)
	s := startSocketHost(t, get)
	k := kk{t, get}
	const member = "1215000000000000102"
	if _, err := s.pool.Exec(t.Context(), `INSERT INTO level_roles (guild_id, role_id, level) VALUES ($1, 1215000000000000301, 5)`, int64(discordtest.GuildID)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(t.Context(), `INSERT INTO xp (guild_id, user_id, xp) VALUES ($1, 1215000000000000101, 2000), ($1, 1215000000000000102, 10)`, int64(discordtest.GuildID)); err != nil {
		t.Fatal(err)
	}
	k.refused(2, "needs --yes", "", "levels", "resync", "set") // everybody
	k.refused(1, "Give reward roles: off.", "", "levels", "resync", "set", "--yes")
	if code, _, errOut := cli(t, get, "set", "levels", "reward_roles", "true"); code != 0 {
		t.Fatal(errOut)
	}
	k.refused(2, "is a role, not a member", "", "levels", "resync", "set", "--yes", "--member", cliRole.String())
	k.refused(2, "is a channel, not a member", "", "levels", "resync", "set", "--yes", "--member", shadowChat.String())
	k.refused(2, "is no ID", "", "levels", "resync", "set", "--yes", "--member", "channel:chat")
	k.refused(2, "give the ID", "", "levels", "resync", "set", "--yes", "--member", "member:ann")
	k.refused(2, "is no ID", "", "levels", "resync", "set", "--yes", "--member", "")
	k.refused(2, "unexpected", "", "levels", "resync", "set", "--yes", "") // never all of them
	k.refused(2, "--member: no value", "", "levels", "resync", "set", "--yes", "--member")
	k.refused(2, "unexpected", "", "levels", "resync", "set", "--yes", member) // so that a forgotten one isn't everybody
	if n := s.count(t, `SELECT count(*) FROM dashboard_audit WHERE status = 200`); n != 0 {
		t.Errorf("%d changes", n)
	}
	if out := k.ok("levels", "resync", "show"); !strings.HasPrefix(out, "members: 1\n") {
		t.Errorf("count: %s", out)
	}
	if out := k.ok("levels", "resync", "set", "--yes"); !strings.HasPrefix(out, "queued: 1\n") {
		t.Errorf("all: %s", out)
	}
	if out := k.ok("levels", "resync", "set", "--yes", "--member", member); !strings.HasPrefix(out, "member: "+member+" (") || !strings.Contains(out, ")\nqueued: 1\n") {
		t.Errorf("one: %s", out)
	}
	if n := s.count(t, `SELECT count(*) FROM dashboard_audit WHERE via = 'cli' AND summary LIKE '%`+member+`%'`); n != 1 {
		t.Errorf("%d audit rows name the member", n)
	}
}
