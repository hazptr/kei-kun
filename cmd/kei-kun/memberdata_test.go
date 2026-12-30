package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// The members of the deletion tests: one is deleted, the other must keep everything.
const (
	goneMember = snowflake.ID(1215000000000000061)
	keptMember = snowflake.ID(1215000000000000062)
)

// memberRow is a row of a member's in table, and the columns that still name them after a deletion.
type memberRow struct {
	table string
	// sql is what follows INSERT INTO table: {id}, {name} the member, {k} a digit of their own, {g} the
	// server, {file} and {shared} the hashes of a file of theirs and of one both members sent, {own}
	// and {both} their contents.
	sql string
	// stays are the columns left without the moderation history, staysAll those left with it.
	stays, staysAll []string
}

// memberRows are one row or more for every table with something of a member's: theirs, and what they did
// as staff (staffRows).
func memberRows() []memberRow {
	return append([]memberRow{
		{table: "xp", sql: `(guild_id, user_id, xp, background, color) VALUES ({g}, {id}, 50, 'waves', 'teal'), (1, {id}, 5, NULL, NULL)`},
		{table: "level_role_syncs", sql: `(guild_id, user_id, next_at, attempts) VALUES ({g}, {id}, now() + interval '1 day', 0)`},
		{table: "xp_changes", sql: `(guild_id, user_id, via, old_xp, new_xp, reason) VALUES ({g}, {id}, 'dashboard', 0, 50, '{name}')`},
		{table: "message_cache", sql: `(message_id, guild_id, channel_id, author_id, author_tag, author_bot, author_name, content, attachments, created_at)
			VALUES ({k}, {g}, 5, {id}, '{name}', false, '{name}', 'by {name}', '[{"id": "{k}1"}, {"id": "{k}2"}]', now())`},
		{table: "message_log", sql: `(guild_id, kind, message_id, channel_id, author_id, author_name, cached, bulk, content, attachments, sent_at)
			VALUES ({g}, 'deleted', 1{k}, 5, {id}, '{name}', true, false, 'by {name}', '[]', now())`},
		{table: "attachment_files", sql: `(sha256, content) VALUES ('\x{file}', '{own}'), ('\x{shared}', '{both}') ON CONFLICT DO NOTHING`},
		{table: "attachment_copies", sql: `(attachment_id, guild_id, message_id, author_id, filename, state, sha256, size)
			VALUES ({k}1, {g}, {k}, {id}, '{name}.png', 'stored', '\x{file}', 5), ({k}2, {g}, {k}, {id}, 'a.png', 'stored', '\x{shared}', 6),
				({k}3, {g}, {k}, {id}, 'b.png', 'failed', NULL, NULL)`},
		{table: "member_events", sql: `(guild_id, user_id, kind, username, global_name, nick, avatar, names_folded, before, moderator_id, reason, event_at)
			SELECT {g}, {id}, kind, '{name}', '{name}', '{name}', '{name}', '{name}', '{"username": "{name}"}', 7, 'raid', now()
			FROM unnest(ARRAY['joined', 'left', 'renamed', 'kicked', 'banned', 'unbanned']) kind`, stays: []string{"user_id"}},
		{table: "shadow_log", sql: `(guild_id, module, kind, at, private_thread, user_ids, content, detail) VALUES
			({g}, 'antispam', 'ban', now(), false, '{{id}}', '{name}', '{}'), ({g}, 'mod', 'x', now(), false, '{}', '', '{"text": "<@{id}>"}')`},
		{table: "dashboard_sessions", sql: `(token_hash, guild_id, user_id, display_name, username, admin, created_at, seen_at, checked_at, expires_at, role_ids, permissions, owner)
			VALUES ('\x{file}', {g}, {id}, '{name}', '{name}', false, now(), now(), now(), now() + interval '1 day', '{}', 0, false)`},
		{table: "dashboard_audit", sql: `(guild_id, user_id, method, route, status, summary, at) VALUES
			({g}, {id}, 'GET', '/auth/callback', 303, 'Sign-in refused', now()), ({g}, 7, 'POST', '/api/s/mod/members/{user}/ban', 200, 'Case 4: ban {id}.', now())`},
		{table: "github_drafts", sql: `(guild_id, user_id, id, repo_id, file, title, answers, updated_at) VALUES ({g}, {id}, 'd{k}', 1, 'f', '{name}', '{"a": "{name}"}', now())`},
		{table: "github_filings", sql: `(guild_id, number, draft_id, user_id, repo_id, repo, file, form, account_id, title, body, labels, assignees, issue_type,
				mark, repeat_hash, submitted_at, next_at, status, issue, finished_at, fixed_at)
			SELECT {g}, {k} * 10 + n, '{k}' || n, {id}, 1, 'a/b', 'f', 'f', 1, '{name}', 'by {name}', '{}', '{}', '', substr('\x{file}'::bytea, n, 16), '\x{file}', now(), now(),
				status, CASE status WHEN 'filed' THEN {k} END, CASE WHEN status <> 'queued' THEN now() END, CASE status WHEN 'filed' THEN now() END
			FROM (VALUES (1, 'filed'), (2, 'queued'), (3, 'failed')) f (n, status)`},
		{table: "github_filing_blocks", sql: `(guild_id, user_id, reason, blocked_by, blocked_at) VALUES ({g}, {id}, '{name}', 7, now())`, stays: []string{"user_id", "reason"}},
		{table: "github_mentions", sql: `(guild_id, repo, number, channel_id, created_at, mentioned_at, pinged_id) VALUES ({k}, 'a/b', {k}, 5, now(), now(), {id})`},
		{table: "github_asks", sql: `(guild_id, repo, number, channel_id, message_id, hint, asker_id, asked_at) VALUES ({k}, 'a/b', {k}, 5, {k}, false, {id}, now())`},
		{table: "quotes", sql: `(guild_id, message_id, channel_id, author_id, quoted_by, quote_id, state, since, created_at) VALUES
			({g}, {k}1, 5, {id}, 7, {k}2, 'up', now(), now()), ({g}, {k}3, 5, {id}, {id}, {k}4, 'up', now(), now()), ({g}, {k}5, 5, {id}, 7, NULL, 'gone', now(), now()),
			({g}, {k}6, 5, 7, {id}, {k}7, 'up', now(), now())`},
		{table: "starboard_posts", sql: `(guild_id, message_id, channel_id, author_id, post_channel_id, post_id, stars, needed, nonce, blocked) VALUES
			({g}, {k}1, 5, {id}, 6, {k}2, 7, 5, 'a', false), ({g}, {k}3, 5, {id}, 6, NULL, 7, 5, 'b', true)`},
		// A quote of them, which another member made.
		{table: "starboard_posts", sql: `(guild_id, message_id, original_id, channel_id, author_id, post_channel_id, post_id, stars, needed, nonce) VALUES
			({g}, {k}7, {k}8, 5, {id}, 6, {k}9, 7, 5, 'c')`},
		// Without it others could quote them again.
		{table: "quote_optouts", sql: `(guild_id, user_id) VALUES ({g}, {id})`, stays: []string{"user_id"}, staysAll: []string{"user_id"}},
		{table: "honeypot_hits", sql: `(guild_id, user_id, user_tag, content, attachments, action, shadow)
			VALUES ({g}, {id}, '{name}', 'by {name}', '[]', 'ban', false)`, stays: []string{"user_id", "user_tag", "content"}},
		// The temporary ban in force keeps its case and its end, whatever is ticked.
		{
			table: "cases", sql: `(id, guild_id, number, action, target_id, moderator_id, reason, active, expires_at) VALUES
			({k}1, {g}, {k}1, 'warn', {id}, 7, '{name}', false, NULL), ({k}3, {g}, {k}3, 'ban', {id}, 7, 'a later ban', false, NULL), ({k}2, {g}, {k}2, 'tempban', {id}, 7, 'a reason', true, now() + interval '1 day')`,
			stays: []string{"target_id", "reason"}, staysAll: []string{"target_id"},
		},
		{table: "emoji_suggestions", sql: `(guild_id, user_id, name, animated, image, sha256, created_at) VALUES ({g}, {id}, '{name}', false, '{name}', sha256('{name}'), now())`},
		// In a vote that isn't over, which the poll shows.
		{table: "emoji_suggestions", sql: `(guild_id, user_id, name, animated, image, sha256, created_at, vote_id) VALUES ({k}, {id}, 'xy', false, 'x', sha256('x'), now(), {k})`},
		{table: "scheduled_actions", sql: `(guild_id, case_id, action, target_id, run_at, wake_at, state) VALUES
			({g}, {k}2, 'unban', {id}, now() + interval '1 day', now() + interval '1 day', 'pending'),
			({g}, {k}1, 'unban', {id}, now(), now(), 'done')`, stays: []string{"target_id"}, staysAll: []string{"target_id"}},
		{table: "mod_channel_actions", sql: `(guild_id, channel_id, action, moderator_id, source, state, finished_at, details) VALUES
			({g}, 5, 'purge', 7, 'bot', 'done', now(), '{"purge": {"asked": 2, "filters": {"count": 2, "member": "{id}", "contains": "{name}"}}}')`},
	}, staffRows()...)
}

// staffRows are what a member did as staff: all of it stays.
func staffRows() []memberRow {
	staff := func(table, sql string, cols ...string) memberRow {
		return memberRow{table: table, sql: sql, stays: cols, staysAll: cols}
	}
	return []memberRow{
		staff("cases", `(id, guild_id, number, action, target_id, moderator_id, reason_edited_by, reason_edited_at) VALUES ({k}5, {g}, {k}5, 'warn', 7, {id}, {id}, now())`,
			"moderator_id", "reason_edited_by"),
		staff("xp_changes", `(guild_id, user_id, actor_id, via, old_xp, new_xp) VALUES ({g}, 7, {id}, 'dashboard', 0, 50)`, "actor_id"),
		staff("member_events", `(guild_id, user_id, kind, username, names_folded, moderator_id, event_at) VALUES ({g}, 7, 'kicked', 'x', 'x', {id}, now())`, "moderator_id"),
		staff("mod_channel_actions", `(guild_id, channel_id, action, moderator_id, source, state, finished_at) VALUES ({g}, 5, 'lock', {id}, 'bot', 'done', now())`, "moderator_id"),
		staff("dashboard_audit", `(guild_id, user_id, method, route, status, summary, at) VALUES ({g}, {id}, 'PATCH', '/api/s/settings/{group}', 200, 'saved', now())`, "user_id"),
		staff("attachment_removed", `(sha256, guild_id, removed_by) VALUES (sha256('{k}'), {g}, {id})`, "removed_by"),
		staff("tags", `(id, guild_id, content, owner_id, updated_by) VALUES ({k}, {g}, 'x', {id}, {id})`, "owner_id", "updated_by"),
		staff("tag_names", `(guild_id, name, tag_id, is_primary, created_by) VALUES ({g}, 't{k}', {k}, true, {id})`, "created_by"),
		staff("autoresponses", `(guild_id, name, match_type, pattern, response_text, created_by, updated_by) VALUES ({g}, 'a{k}', 'word', 'x', 'x', {id}, {id})`, "created_by", "updated_by"),
		staff("stickies", `(guild_id, channel_id, content, created_by, updated_by) VALUES ({g}, {k}, 'x', {id}, {id})`, "created_by", "updated_by"),
		staff("bot_messages", `(id, guild_id, channel_id, content, created_by, updated_by) VALUES ('00000000-0000-4000-8000-00000000000{k}', {g}, 5, 'x', {id}, {id})`,
			"created_by", "updated_by"),
		staff("status_updates", `(id, guild_id, state, title, content, publish, created_by, created_at, edited_by, ended_by, updated_at) VALUES
			('00000000-0000-4000-8000-00000000000{k}', {g}, 'ended', 'x', 'x', false, {id}, now(), {id}, {id}, now())`, "created_by", "edited_by", "ended_by"),
		staff("secrets", `(guild_id, name, key_id, nonce, ciphertext, set_by) VALUES ({g}, 's{k}', '\x0011223344556677', '\x001122334455667788990011', '\x00', {id})`, "set_by"),
		staff("github_filing_account", `(guild_id, account_id, login, avatar, state, connected_by, connected_at, checked_at) VALUES ({k}, 1, 'l', '', 'ok', {id}, now(), now())`, "connected_by"),
		staff("github_filing_blocks", `(guild_id, user_id, reason, blocked_by, blocked_at) VALUES ({g}, 7{k}, '', {id}, now())`, "blocked_by"),
		staff("guild_settings", `(guild_id, grp, value, version, updated_by) VALUES ({k}, 'tags', '{}', 1, {id})`, "updated_by"),
		staff("guild_settings_audit", `(guild_id, grp, version, value, actor_id, via) VALUES ({k}, 'tags', 1, '{}', {id}, 'dashboard')`, "actor_id"),
	}
}

// memberFiles are the bodies of the file only member sent and of the one both did.
func memberFiles(member snowflake.ID) (own, shared string) { return "of " + member.String(), "of both" }

func hashOf(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])
}

func memberName(member snowflake.ID) string { return "marker" + member.String()[17:] }

// fillMember writes memberRows for member, together: Logging's jobs run meanwhile.
func fillMember(t *testing.T, pool *pgxpool.Pool, member snowflake.ID) {
	t.Helper()
	own, shared := memberFiles(member)
	in := strings.NewReplacer("{id}", member.String(), "{name}", memberName(member), "{k}", member.String()[18:], "{g}", discordtest.GuildID.String(),
		"{file}", hashOf(own), "{shared}", hashOf(shared), "{own}", own, "{both}", shared)
	repo := memberRow{table: "github_repos", sql: `(guild_id, repo) VALUES ({k}, 'a/b')`}                                                                                                          // the mentions' and asks'
	vote := memberRow{table: "emoji_votes", sql: `(id, guild_id, channel_id, message_id, started_at, ends_at) OVERRIDING SYSTEM VALUE VALUES ({k}, {k}, 5, {k}, now(), now() + interval '1 day')`} // a suggestion's
	if err := db.InTx(t.Context(), pool, func(tx pgx.Tx) error {
		for _, r := range append([]memberRow{repo, vote}, memberRows()...) {
			if _, err := tx.Exec(t.Context(), "INSERT INTO "+r.table+" "+in.Replace(r.sql)); err != nil {
				return fmt.Errorf("%s: %w", r.table, err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// database is every row of every table, as JSON, by table.
func database(t *testing.T, pool *pgxpool.Pool) map[string][]map[string]any {
	t.Helper()
	rows, err := pool.Query(t.Context(), `SELECT table_name FROM information_schema.tables WHERE table_schema = current_schema()`)
	if err != nil {
		t.Fatal(err)
	}
	tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]map[string]any{}
	for _, table := range tables {
		rows, err := pool.Query(t.Context(), `SELECT to_jsonb(r)::text FROM `+pgx.Identifier{table}.Sanitize()+` r ORDER BY 1`)
		if err != nil {
			t.Fatal(err)
		}
		texts, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		out[table] = make([]map[string]any, len(texts))
		for i, text := range texts {
			d := json.NewDecoder(strings.NewReader(text))
			d.UseNumber()
			if err := d.Decode(&out[table][i]); err != nil {
				t.Fatal(err)
			}
		}
	}
	return out
}

// naming are the columns of tables whose value holds member's ID or name, and rows those rows as text.
func naming(t *testing.T, tables map[string][]map[string]any, member snowflake.ID) (cols, rows []string) {
	t.Helper()
	found := map[string]bool{}
	for table, rs := range tables {
		for _, r := range rs {
			named := false
			for col, v := range r {
				b, err := json.Marshal(v)
				if err != nil {
					t.Fatal(err)
				}
				if s := string(b); strings.Contains(s, member.String()) || strings.Contains(s, memberName(member)) {
					found[table+"."+col], named = true, true
				}
			}
			if named {
				b, err := json.Marshal(r)
				if err != nil {
					t.Fatal(err)
				}
				rows = append(rows, table+" "+string(b))
			}
		}
	}
	slices.Sort(rows)
	return slices.Sorted(maps.Keys(found)), rows
}

// TestDeleteMemberData: over a database where every table with members' data has rows of two members, a
// deletion leaves of the one only what memberRows says, and the other's rows and files as they were:
// with every feature On, in Shadow and Off, with and without the moderation history. A second one changes
// nothing more.
func TestDeleteMemberData(t *testing.T) {
	t.Parallel()
	for _, mode := range []core.Mode{core.ModeOn, core.ModeShadow, core.ModeOff} {
		for _, moderation := range []bool{false, true} {
			name := string(mode)
			if moderation {
				name += " with moderation history"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				data, pool := memberDataHost(t, mode)
				fillMember(t, pool, goneMember)
				fillMember(t, pool, keptMember)
				_, kept := naming(t, database(t, pool), keptMember)

				var want []string
				for _, r := range memberRows() {
					stays := r.stays
					if moderation {
						stays = r.staysAll
					}
					for _, col := range stays {
						want = append(want, r.table+"."+col)
					}
				}
				slices.Sort(want)
				want = slices.Compact(want)
				for range 2 {
					if err := data.Delete(t.Context(), goneMember, moderation); err != nil {
						t.Fatal(err)
					}
					after := database(t, pool)
					if got, rows := naming(t, after, goneMember); !slices.Equal(got, want) {
						t.Errorf("columns still naming the member:\n%v, want\n%v\n%s", got, want, strings.Join(rows, "\n"))
					}
					if _, got := naming(t, after, keptMember); !slices.Equal(got, kept) {
						t.Errorf("the other member's rows:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(kept, "\n"))
					}
				}
				checkFiles(t, pool)
				checkBanStands(t, pool)
				checkEvents(t, pool, moderation)
			})
		}
	}
}

// memberDataHost is the deletion of the host main builds with every feature in mode, started.
func memberDataHost(t *testing.T, mode core.Mode) (*memberData, *pgxpool.Pool) {
	t.Helper()
	cfg := dashboardConfig(t)
	pool := testdb.Pool(t)
	if _, err := pool.Exec(t.Context(), `INSERT INTO attachment_files VALUES (sha256('x'), 'x')`); err != nil {
		t.Fatal(err)
	}
	built, err := buildHost(t.Context(), cfg, discordtest.GuildID, registeredSettings(t, pool, mode), pool, i18ntest.Catalog(t),
		discordtest.Client(&discordtest.Rest{}), readyGateway{}, boundGuard(t, discordtest.GuildID), nil, slog.New(slog.DiscardHandler), testOps())
	if err != nil {
		t.Fatal(err)
	}
	if err := built.host.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stopHost(t, built.host, built.posts) })
	settle := 1
	if mode != core.ModeOff {
		settle = 2
	}
	if len(built.data.settle) != settle {
		t.Errorf("%s: %d modules settle", mode, len(built.data.settle))
	}
	if mode != core.ModeOff { // its start's purge would take the members' rows, which are old: it takes the file above last
		if !waitUpTo(10*time.Second, func() bool {
			var n int
			return pool.QueryRow(t.Context(), `SELECT count(*) FROM attachment_files`).Scan(&n) == nil && n == 0
		}) {
			t.Fatal("no purge at the start")
		}
	}
	return built.data, pool
}

// checkFiles fails t unless the member's own file is gone, and the one both sent and the other's are there.
func checkFiles(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	gone, shared := memberFiles(goneMember)
	kept, _ := memberFiles(keptMember)
	for body, want := range map[string]bool{gone: false, shared: true, kept: true} {
		var there bool
		if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM attachment_files WHERE content = $1)`, []byte(body)).Scan(&there); err != nil || there != want {
			t.Errorf("file %q: %v, %v, want it there: %v", body, there, err, want)
		}
	}
}

// checkEvents fails t unless the member's kicks and bans are left, with why and by whom, but with the
// moderation history.
func checkEvents(t *testing.T, pool *pgxpool.Pool, moderation bool) {
	t.Helper()
	var got string
	if err := pool.QueryRow(t.Context(), `SELECT coalesce(string_agg(kind || ' ' || reason || ' ' || moderator_id, ', ' ORDER BY kind), '')
		FROM member_events WHERE user_id = $1`, int64(goneMember)).Scan(&got); err != nil {
		t.Fatal(err)
	}
	want := "banned raid 7, kicked raid 7, unbanned raid 7"
	if moderation {
		want = ""
	}
	if got != want {
		t.Errorf("member events left %q, want %q", got, want)
	}
}

// checkBanStands fails t unless the member's temporary ban still has its end and an open case, and a later
// ban, which makes it permanent, its own.
func checkBanStands(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM scheduled_actions s JOIN cases c ON c.id = s.case_id
		WHERE s.target_id = $1 AND s.state = 'pending' AND c.active AND c.target_id = s.target_id`, int64(goneMember)).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("%d pending ends with an open case, want 1", n)
	}
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM cases WHERE target_id = $1 AND action = 'ban'`, int64(goneMember)).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("%d later bans, want 1", n)
	}
}

// TestMemberDataCoversSchema: every table is in memberRows or in notPersonal. A failure: a new table
// needs a decision on what a member's deletion does to it.
func TestMemberDataCoversSchema(t *testing.T) {
	t.Parallel()
	known := map[string]bool{}
	for _, r := range memberRows() {
		known[r.table] = true
	}
	none := notPersonal()
	none["github_items"] = "public issues"
	for table := range none {
		if known[table] {
			t.Errorf("%s: both with and without members' data", table)
		}
		known[table] = true
	}
	tables := database(t, testdb.Pool(t))
	for table := range tables {
		if !known[table] {
			t.Errorf("%s: a new table: say in memberRows or notPersonal what deleting a member's data does to it", table)
		}
	}
	for table := range known {
		if tables[table] == nil {
			t.Errorf("%s: no such table", table)
		}
	}
}
