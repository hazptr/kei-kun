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
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// The tests of migration 00063, which made a feature's mode its only switch and moved Logging's
// channels to its group. They are here because the documents are read back through every group.

// oneSwitch is the migration's Up and Down.
func oneSwitch(t *testing.T) (up, down string) {
	t.Helper()
	src, err := os.ReadFile("../../internal/db/migrations/00063_one_switch.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, down, ok := strings.Cut(string(src), "-- +goose Down")
	if !ok {
		t.Fatal("no Down section")
	}
	return up, down
}

// oldDB is a database as before the migration, without any settings.
func oldDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := testdb.Pool(t)
	_, down := oneSwitch(t)
	runSQL(t, pool, down)
	return pool
}

func runSQL(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), sql, args...); err != nil {
		t.Fatalf("%.80s: %v", sql, err)
	}
}

// put stores docs, group to JSON document ("" none), as guild's first versions.
func put(t *testing.T, pool *pgxpool.Pool, guild snowflake.ID, docs map[string]string) {
	t.Helper()
	for grp, doc := range docs {
		if doc == "" {
			continue
		}
		runSQL(t, pool, `WITH g AS (INSERT INTO guild_settings (guild_id, grp, value, version, updated_by) VALUES ($1, $2, $3, 1, 42))
			INSERT INTO guild_settings_audit (guild_id, grp, version, value, actor_id, via) VALUES ($1, $2, 1, $3, 42, 'dashboard')`,
			int64(guild), grp, doc)
	}
}

// storedDocs are guild's documents by group.
func storedDocs(t *testing.T, pool *pgxpool.Pool, guild snowflake.ID) map[string]string {
	t.Helper()
	return queryMap(t, pool, `SELECT grp, value::text FROM guild_settings WHERE guild_id = $1`, guild)
}

// auditRows are guild's history rows, "group version" to "via actor document".
func auditRows(t *testing.T, pool *pgxpool.Pool, guild snowflake.ID) map[string]string {
	t.Helper()
	return queryMap(t, pool, `SELECT grp || ' ' || version, concat_ws(' ', via, coalesce(actor_id, 0), value) FROM guild_settings_audit WHERE guild_id = $1`, guild)
}

func queryMap(t *testing.T, pool *pgxpool.Pool, sql string, guild snowflake.ID) map[string]string {
	t.Helper()
	rows, err := pool.Query(t.Context(), sql, int64(guild))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	var k, v string
	if _, err = pgx.ForEachRow(rows, []any{&k, &v}, func() error { out[k] = v; return nil }); err != nil {
		t.Fatal(err)
	}
	return out
}

// wantDoc checks group's document is want ("": none).
func wantDoc(t *testing.T, when string, docs map[string]string, group, want string) {
	t.Helper()
	got, ok := docs[group]
	if want == "" || !ok {
		if ok || want != "" {
			t.Errorf("%s: %s = %q, want %q", when, group, got, want)
		}
		return
	}
	var a, b any
	if err := json.Unmarshal([]byte(got), &a); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(want), &b); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a, b) {
		t.Errorf("%s: %s = %s, want %s", when, group, got, want)
	}
}

// TestOneSwitchModes: what each mode with each stored switch becomes, and what Down gives back. A
// server that was silent stays silent, one that posted keeps posting, both ways.
func TestOneSwitchModes(t *testing.T) {
	t.Parallel()
	const channel, both = `"channel": "7"`, `"cooldown": "9s"`
	type sw struct {
		group, doc string // the group's document before ("" none)
		posts      bool   // in a module On
		after      string // its document after, but in a module On, Down's too
		downOn     string // Down's in a module that was On and stays so
	}
	switches := []sw{
		{"tags", `{"shadow": false, ` + both + `}`, true, `{` + both + `}`, `{"shadow": false, ` + both + `}`},
		{"tags", `{"shadow": true, ` + both + `}`, false, `{` + both + `}`, ""},
		{"tags", `{` + both + `}`, false, `{` + both + `}`, ""},
		{"tags", `{"shadow": "no"}`, false, `{}`, ""},
		{"tags", `{"shadow": null}`, false, `{}`, ""},
		{"tags", ``, false, ``, ""},
		{"extannounce", `{"enabled": true, ` + channel + `}`, true, `{` + channel + `}`, `{"enabled": true, ` + channel + `}`},
		{
			"extannounce", `{"enabled": true, "routes": [{"url": "https://a.example/i.json", "channel": "8"}]}`, true,
			`{"routes": [{"url": "https://a.example/i.json", "channel": "8"}]}`,
			`{"enabled": true, "routes": [{"url": "https://a.example/i.json", "channel": "8"}]}`,
		},
		{"extannounce", `{"enabled": false, ` + channel + `}`, false, `{` + channel + `}`, ""},
		{"extannounce", `{` + channel + `}`, false, `{` + channel + `}`, ""},
		{"extannounce", `{"enabled": 1}`, false, `{}`, ""},
		{"extannounce", ``, false, ``, ""},
	}
	type server struct {
		sw
		mode     string // "" not stored, "-" no modules document
		wantMode string
	}
	pool := oldDB(t)
	up, down := oneSwitch(t)
	servers := make([]server, 0, 5*len(switches))
	for _, s := range switches {
		for _, mode := range []string{"off", "shadow", "on", "", "-"} {
			want := mode
			if mode == "on" && !s.posts {
				want = "shadow"
			}
			servers = append(servers, server{sw: s, mode: mode, wantMode: want})
		}
	}
	modesDoc := func(s server, mode string) string {
		switch mode {
		case "-":
			return ""
		case "":
			return `{"antispam": "on"}`
		}
		return fmt.Sprintf(`{"antispam": "on", %q: %q}`, s.group, mode)
	}
	guild := func(i int) snowflake.ID { return snowflake.ID(1000 + i) }
	for i, s := range servers {
		put(t, pool, guild(i), map[string]string{"modules": modesDoc(s, s.mode), s.group: s.doc})
	}
	check := func(when string, i int, docOf func(s server) string) {
		s := servers[i]
		docs := storedDocs(t, pool, guild(i))
		when = fmt.Sprintf("%s, %s %s with %s", when, s.group, s.mode, s.doc)
		wantDoc(t, when, docs, "modules", modesDoc(s, s.wantMode))
		wantDoc(t, when, docs, s.group, docOf(s))
	}
	after := func(s server) string { return s.after }
	runSQL(t, pool, up)
	for i := range servers {
		check("up", i, after)
	}
	runSQL(t, pool, down)
	for i := range servers {
		check("down", i, func(s server) string {
			if s.wantMode == "on" {
				return s.downOn
			}
			return s.after
		})
	}
	runSQL(t, pool, up)
	for i := range servers {
		check("up again", i, after)
	}
}

// TestOneSwitchChannels: Logging's channels move with their values, one that isn't stored as null,
// and nothing else in either document changes; Down moves them back.
func TestOneSwitchChannels(t *testing.T) {
	t.Parallel()
	pool := oldDB(t)
	up, down := oneSwitch(t)
	servers := []struct{ shared, modlog, wantShared, wantModlog, downShared, downModlog string }{
		{
			`{"log_messages": "1", "log_members": "2", "log_member_updates": "3", "log_mod": "4", "locale": "en"}`, `{"message_cache_ttl": "2w"}`,
			`{"log_mod": "4", "locale": "en"}`, `{"log_messages": "1", "log_members": "2", "log_member_updates": "3", "message_cache_ttl": "2w"}`,
			`{"log_messages": "1", "log_members": "2", "log_member_updates": "3", "log_mod": "4", "locale": "en"}`, `{"message_cache_ttl": "2w"}`,
		},
		{ // one off, one not stored, no modlog document
			`{"log_messages": "1", "log_members": null}`, ``,
			`{}`, `{"log_messages": "1", "log_members": null, "log_member_updates": null}`,
			`{"log_messages": "1", "log_members": null, "log_member_updates": null}`, `{}`,
		},
		{ // none stored
			`{"log_mod": "4"}`, `{"ignored_channels": ["9"]}`,
			`{"log_mod": "4"}`, `{"log_messages": null, "log_members": null, "log_member_updates": null, "ignored_channels": ["9"]}`,
			`{"log_messages": null, "log_members": null, "log_member_updates": null, "log_mod": "4"}`, `{"ignored_channels": ["9"]}`,
		},
		{ // no shared document: every channel its default, none
			``, `{"ignored_channels": ["9"]}`, ``, `{"ignored_channels": ["9"]}`,
			`{"log_messages": null, "log_members": null, "log_member_updates": null}`, `{"ignored_channels": ["9"]}`,
		},
	}
	for i, s := range servers {
		put(t, pool, snowflake.ID(1+i), map[string]string{"shared": s.shared, "modlog": s.modlog, "levels": `{"voice": true}`})
	}
	runSQL(t, pool, up)
	for i, s := range servers {
		docs := storedDocs(t, pool, snowflake.ID(1+i))
		wantDoc(t, fmt.Sprint("up ", i), docs, "shared", s.wantShared)
		wantDoc(t, fmt.Sprint("up ", i), docs, "modlog", s.wantModlog)
		wantDoc(t, fmt.Sprint("up ", i), docs, "levels", `{"voice": true}`)
	}
	runSQL(t, pool, down)
	for i, s := range servers {
		docs := storedDocs(t, pool, snowflake.ID(1+i))
		wantDoc(t, fmt.Sprint("down ", i), docs, "shared", s.downShared)
		wantDoc(t, fmt.Sprint("down ", i), docs, "modlog", s.downModlog)
	}
}

// TestOneSwitchHistory: each group the upgrade changes gets one more version, by the upgrade and
// nobody; the versions before stay as written, and an unchanged group gets none.
func TestOneSwitchHistory(t *testing.T) {
	t.Parallel()
	pool := oldDB(t)
	up, down := oneSwitch(t)
	docs := map[string]string{
		"modules": `{"tags": "on"}`, "tags": `{"shadow": true}`, "extannounce": `{"channel": "7"}`,
		"shared": `{"log_messages": "1"}`, "modlog": `{}`, "levels": `{"voice": true}`,
	}
	put(t, pool, testGuild, docs)
	before := auditRows(t, pool, testGuild)
	runSQL(t, pool, up)
	got := auditRows(t, pool, testGuild)
	for k, v := range before {
		if got[k] != v {
			t.Errorf("%s = %q, was %q", k, got[k], v)
		}
		delete(got, k)
	}
	want := map[string]string{
		"modules 2": `upgrade 0 {"tags": "shadow"}`, "tags 2": `upgrade 0 {}`, "shared 2": `upgrade 0 {}`,
		"modlog 2": `upgrade 0 {"log_members": null, "log_messages": "1", "log_member_updates": null}`,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("new rows %v, want %v", got, want)
	}
	// Each current document is its latest version, with nobody as its author.
	if n := countOf(t, pool, `SELECT count(*) FROM guild_settings g JOIN guild_settings_audit a USING (guild_id, grp, version)
		WHERE a.via = 'upgrade' AND a.value = g.value AND a.at = g.updated_at AND g.updated_by IS NULL`); n != len(want) {
		t.Errorf("%d current documents are the upgrade's, want %d", n, len(want))
	}
	// The version before knows no 'upgrade'.
	runSQL(t, pool, down)
	if n := countOf(t, pool, `SELECT count(*) FROM guild_settings_audit WHERE via = 'upgrade'`); n != 0 {
		t.Errorf("%d upgrade rows after Down", n)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE guild_settings_audit SET via = 'upgrade'`); err == nil {
		t.Error("Down leaves the via check open")
	}
}

func countOf(t *testing.T, pool *pgxpool.Pool, sql string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), sql).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestOneSwitchLive: a server with tags answering, announcements and Logging Off and two log
// channels set runs after the upgrade as before it: the same modes, the channels kept, every group
// valid.
func TestOneSwitchLive(t *testing.T) {
	t.Parallel()
	pool := oldDB(t)
	up, _ := oneSwitch(t)
	put(t, pool, testGuild, map[string]string{
		"modules": `{"tags": "on", "modlog": "off", "extannounce": "off", "antispam": "on"}`,
		"tags":    `{"shadow": false, "prefix": "!"}`, "extannounce": `{"enabled": false}`,
		"shared": `{"log_messages": "11", "log_members": "12", "log_mod": "14", "locale": "en"}`, "modlog": `{"message_cache_ttl": "24h"}`,
	})
	runSQL(t, pool, up)
	set, _ := load(t, pool, map[string]string{})
	sh, _, ml := current(t, set)
	if sh.Logs.Mod != 14 || ml.LogMessages != 11 || ml.LogMembers != 12 || ml.LogMemberUpdates != 0 {
		t.Errorf("channels: %+v, %+v", sh.Logs, ml)
	}
	if set.tags.src == nil || set.extannounce.src == nil {
		t.Errorf("down: %v %v", set.tags.problems, set.extannounce.problems)
	}
	for module, want := range map[string]core.Mode{
		"tags": core.ModeOn, "extannounce": core.ModeOff, "modlog": core.ModeOff, "antispam": core.ModeOn,
	} {
		if got := set.modes[module]; got != want {
			t.Errorf("%s runs %s, want %s", module, got, want)
		}
	}
	if got := set.logChannels()(); !slices.Equal(got, []snowflake.ID{14, 11, 12}) {
		t.Errorf("log channels %v", got)
	}
	if rows := auditRows(t, pool, testGuild); rows["modules 2"] != "" {
		t.Errorf("modes rewritten: %s", rows["modules 2"])
	}
}

// TestLogChannelsLive: the log channels are read as set now, with Logging Off, and with a setting
// beside them that doesn't read.
func TestLogChannelsLive(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	load(t, pool, map[string]string{"LOG_CHANNEL_MESSAGES": "11", "LOG_CHANNEL_MOD": "14"})
	set, _ := load(t, pool, map[string]string{})
	logs := set.logChannels()
	if got := logs(); !slices.Equal(got, []snowflake.ID{14, 11}) {
		t.Errorf("log channels %v, want 14 and 11", got)
	}
	i := slices.IndexFunc(set.groups, func(g *settings.Group) bool { return g.Name() == "modlog" })
	if _, err := set.groups[i].Set(t.Context(), settings.Actor{Via: settings.ViaDashboard, UserID: 1}, settings.Patch{
		BaseVersion: 1, Values: map[string]json.RawMessage{"log_messages": json.RawMessage(`null`), "log_member_updates": json.RawMessage(`"13"`)},
	}); err != nil {
		t.Fatal(err)
	}
	if got := logs(); !slices.Equal(got, []snowflake.ID{14, 13}) {
		t.Errorf("log channels %v after a change, want 14 and 13", got)
	}
	setStored(t, pool, "modlog", `{"log_members": "12", "message_cache_ttl": "never"}`)
	set, _ = load(t, pool, map[string]string{})
	if set.modlog.src != nil {
		t.Fatal("modlog valid")
	}
	if got := set.logChannels()(); !slices.Equal(got, []snowflake.ID{14, 12}) {
		t.Errorf("log channels %v with Logging down, want 14 and 12", got)
	}
}

// TestCLIOneSwitch: the CLI knows the moved settings where they are now, refuses the ones that are
// gone and names the upgrade in the history.
func TestCLIOneSwitch(t *testing.T) {
	t.Parallel()
	pool, get := cliDB(t, nil)
	up, down := oneSwitch(t)
	runSQL(t, pool, down)
	put(t, pool, testGuild, map[string]string{
		"modules": `{"tags": "on"}`, "tags": `{"shadow": true}`, "extannounce": `{"enabled": false}`, "shared": `{"log_messages": "1"}`, "modlog": `{}`,
	})
	runSQL(t, pool, up)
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

// TestLogChannelsThroughHost: on the host main builds, with Logging Off, its channels are kept clear
// of what other features do in a channel: no purge, no honeypot notice.
func TestLogChannelsThroughHost(t *testing.T) {
	t.Parallel()
	const honeypot = snowflake.ID(1215000000000000046)
	set, _ := load(t, testdb.Pool(t), map[string]string{
		"LOG_CHANNEL_MESSAGES": shadowChat.String(), "LOG_CHANNEL_MEMBERS": honeypot.String(), "HONEYPOT_CHANNEL_ID": honeypot.String(),
	})
	s := startModesHost(t, map[string]core.Mode{"mod": core.ModeOn, "antispam": core.ModeOn}, set, func(c *bot.Client) {
		joinGuild(c.Caches, discordtest.GuildID, requiredPermissions())
		c.Caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: discordtest.GuildID, OwnerID: shadowMember}})
		c.Caches.AddMember(discord.Member{User: discord.User{ID: shadowMember}, GuildID: discordtest.GuildID})
		for _, id := range []snowflake.ID{honeypot, shadowChat} {
			var ch discord.UnmarshalChannel
			if err := json.Unmarshal(fmt.Appendf(nil, `{"id":"%d","type":0,"guild_id":"%d","name":"log"}`, id, discordtest.GuildID), &ch); err != nil {
				t.Fatal(err)
			}
			text, ok := ch.Channel.(discord.GuildChannel)
			if !ok {
				t.Fatalf("%T", ch.Channel)
			}
			c.Caches.AddChannel(text)
		}
	})
	ev, got := discordtest.Slash(s.client, fmt.Sprintf(`{"type":2,"id":"%[1]d","application_id":"2","token":"t","guild_id":"%[2]d","channel_id":"%[3]d",
		"channel":{"id":"%[3]d","type":0,"guild_id":"%[2]d","name":"log","permissions":"8"},"member":{"user":{"id":"%[4]d","username":"x"},"roles":[],"permissions":"8"},
		"data":{"type":1,"id":"4","name":"purge","options":[{"type":4,"name":"count","value":1}]}}`,
		snowflake.New(time.Now()), discordtest.GuildID, shadowChat, shadowMember))
	s.h.OnEvent(ev)
	answered := func() bool {
		edits := s.rest.Edits()
		return len(edits) > 0 && edits[0].Content != nil && *edits[0].Content == "Log channel."
	}
	if !waitUpTo(30*time.Second, answered) {
		t.Errorf("/purge in a log channel: %+v %+v, want Log channel.", got.All(), s.rest.Edits())
	}
	refused := func() bool {
		for _, row := range s.h.Health(t.Context()) {
			if row.Module == "antispam" {
				return strings.Contains(healthtest.Text(&row.Health), "Honeypot is a log channel")
			}
		}
		return false
	}
	if !waitUpTo(30*time.Second, refused) {
		t.Error("the honeypot notice doesn't see its channel is a log channel")
	}
	stopHost(t, s.h, s.posts)
	for _, w := range s.writes() {
		if w.Method != discordtest.MethodUpdateInteractionResponse { // /purge's answer
			t.Errorf("Discord write: %+v", w)
		}
	}
}

// TestOneSwitchDownNoChannel: announcements On without a channel, which only the version after the
// upgrade takes, stay off in the one before: On there needs a channel.
func TestOneSwitchDownNoChannel(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	_, down := oneSwitch(t)
	docs := []string{`{}`, `{"channel": null, "routes": []}`, `{"channel": null, "routes": null}`}
	for i, doc := range docs {
		put(t, pool, snowflake.ID(1+i), map[string]string{"modules": `{"extannounce": "on"}`, "extannounce": doc})
	}
	runSQL(t, pool, down)
	for i, doc := range docs {
		wantDoc(t, "down", storedDocs(t, pool, snowflake.ID(1+i)), "extannounce", doc)
	}
}

// TestOneSwitchRepeated: a section run again, or without the other between, changes nothing.
func TestOneSwitchRepeated(t *testing.T) {
	t.Parallel()
	pool := oldDB(t)
	up, down := oneSwitch(t)
	put(t, pool, testGuild, map[string]string{
		"modules": `{"tags": "on", "extannounce": "on"}`, "tags": `{"shadow": false}`, "extannounce": `{"enabled": true, "channel": "7"}`,
		"shared": `{"log_messages": "11", "log_members": "12"}`, "modlog": `{}`,
	})
	for _, step := range []struct{ name, sql string }{
		{"down before up", down}, {"up", up}, {"up twice", up}, {"down", down}, {"down twice", down}, {"up again", up}, {"up again, twice", up},
	} {
		docs, history := storedDocs(t, pool, testGuild), auditRows(t, pool, testGuild)
		runSQL(t, pool, step.sql)
		same := reflect.DeepEqual(docs, storedDocs(t, pool, testGuild)) && reflect.DeepEqual(history, auditRows(t, pool, testGuild))
		if want := step.name != "up" && step.name != "down" && step.name != "up again"; same != want {
			t.Errorf("%s: unchanged %v, want %v", step.name, same, want)
		}
	}
	docs := storedDocs(t, pool, testGuild)
	wantDoc(t, "end", docs, "modules", `{"tags": "on", "extannounce": "on"}`)
	wantDoc(t, "end", docs, "modlog", `{"log_messages": "11", "log_members": "12", "log_member_updates": null}`)
}

// TestOneSwitchRollback: the block of docs/operations.md: Down and the version's row in one
// transaction, twice, give the old documents back; the next upgrade migrates again. With the row
// gone and Down never run, the upgrade changes nothing.
func TestOneSwitchRollback(t *testing.T) {
	t.Parallel()
	doc, err := os.ReadFile("../../docs/operations.md")
	if err != nil {
		t.Fatal(err)
	}
	const forget = "DELETE FROM goose_db_version WHERE version_id IN (63, 64, 65, 66, 67, 68);"
	for _, want := range []string{
		"for m in 00068_who_can_file 00067_saved_commands 00066_levels_imports 00063_one_switch; do", "sed '1,/^-- +goose Down/d' \"internal/db/migrations/$m.sql\"", "echo '" + forget + "'", "psql -U keikun -d keikun -1 -v ON_ERROR_STOP=1",
		"**To a version from before [attachment copies]", "**Unsetting `MODLOG_ATTACHMENT_DIR`**",
	} {
		if !strings.Contains(string(doc), want) {
			t.Errorf("operations.md lacks %s", want)
		}
	}
	pool, _ := migratedDB(t)
	_, down := oneSwitch(t)
	later, err := os.ReadFile("../../internal/db/migrations/00066_levels_imports.sql")
	if err != nil {
		t.Fatal(err)
	}
	_, laterDown, _ := strings.Cut(string(later), "-- +goose Down\n")
	log := slog.New(slog.DiscardHandler)
	_, savedDown := savedCommandsMigration(t)
	_, filingDown := whoCanFile(t)
	block := "BEGIN;" + filingDown + savedDown + laterDown + down + forget + "COMMIT;"
	runSQL(t, pool, block)
	put(t, pool, testGuild, map[string]string{
		"modules": `{"tags": "on"}`, "tags": `{"shadow": false}`, "shared": `{"log_messages": "11"}`, "modlog": `{}`,
	})
	if err := db.Migrate(t.Context(), pool, log); err != nil {
		t.Fatal(err)
	}
	upgraded := storedDocs(t, pool, testGuild)
	wantDoc(t, "upgraded", upgraded, "tags", `{}`)
	runSQL(t, pool, "DROP TABLE levels_imports;"+forget)
	if err := db.Migrate(t.Context(), pool, log); err != nil {
		t.Fatal(err)
	}
	if got := storedDocs(t, pool, testGuild); !reflect.DeepEqual(got, upgraded) {
		t.Errorf("upgraded twice: %v, want %v", got, upgraded)
	}
	for _, when := range []string{"rolled back", "rolled back twice"} {
		runSQL(t, pool, block)
		docs := storedDocs(t, pool, testGuild)
		wantDoc(t, when, docs, "tags", `{"shadow": false}`)
		wantDoc(t, when, docs, "shared", `{"log_messages": "11", "log_members": null, "log_member_updates": null}`)
	}
	if err := db.Migrate(t.Context(), pool, log); err != nil {
		t.Fatal(err)
	}
	docs := storedDocs(t, pool, testGuild)
	wantDoc(t, "upgraded again", docs, "modules", `{"tags": "on"}`)
	wantDoc(t, "upgraded again", docs, "modlog", `{"log_messages": "11", "log_members": null, "log_member_updates": null}`)
}
