package db_test

import (
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/hazptr/kei-kun/internal/testdb"
)

// testDataMigration runs migration v over the rows of a database at the version before it, takes it back
// and runs it again; check looks at the rows after each run.
func testDataMigration(t *testing.T, v int64, rows string, check func(t *testing.T, pool *pgxpool.Pool)) {
	t.Helper()
	pool, p := migrations(t)
	if _, err := p.UpTo(t.Context(), v-1); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), rows); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := p.UpTo(t.Context(), v); err != nil {
			t.Fatal(err)
		}
		check(t, pool)
		if _, err := p.DownTo(t.Context(), v-1); err != nil {
			t.Fatal(err)
		}
	}
}

// migrations is an empty database and what runs the migrations on it.
func migrations(t *testing.T) (*pgxpool.Pool, *goose.Provider) {
	t.Helper()
	pool := openURL(t, testdb.URL(t))
	sqlDB := stdlib.OpenDBFromPool(pool)
	t.Cleanup(func() { _ = sqlDB.Close() }) // the pool closes the connections
	p, err := goose.NewProvider(goose.DialectPostgres, sqlDB, os.DirFS("migrations"))
	if err != nil {
		t.Fatal(err)
	}
	return pool, p
}

// TestMigrateDraftsUnread (00100, 00099): what is being written outlives the columns nothing reads any more, and
// going back past both.
func TestMigrateDraftsUnread(t *testing.T) {
	t.Parallel()
	pool, p := migrations(t)
	if _, err := p.UpTo(t.Context(), 99); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO github_drafts (guild_id, user_id, id, repo_id, file, title, answers, number, mark, passed, title_kept, updated_at)
		VALUES (1, 10, 'd', 20, 'f.yml', 'Title', '{}', 7, decode(repeat('ab', 16), 'hex'), 'Title', true, now())`); err != nil {
		t.Fatal(err)
	}
	columns := func(want string) {
		t.Helper()
		wantText(t, pool, `SELECT concat_ws(',', (SELECT string_agg(title || number, ',') FROM github_drafts),
			(SELECT string_agg(column_name, ',' ORDER BY column_name) FROM information_schema.columns
			 WHERE table_schema = current_schema() AND table_name = 'github_drafts' AND column_name IN ('passed', 'title_kept')))`, want)
	}
	for range 2 {
		if _, err := p.UpTo(t.Context(), 100); err != nil {
			t.Fatal(err)
		}
		columns("Title7")
		if _, err := p.DownTo(t.Context(), 99); err != nil {
			t.Fatal(err)
		}
		columns("Title7,passed,title_kept")
		if _, err := p.DownTo(t.Context(), 98); err != nil {
			t.Fatal(err)
		}
		columns("Title7,passed")
	}
}

// wantText compares the text query returns.
func wantText(t *testing.T, pool *pgxpool.Pool, query, want string) {
	t.Helper()
	var got string
	if err := pool.QueryRow(t.Context(), query).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("%s = %s, want %s", query, got, want)
	}
}

// TestMigrateMemberEventsNames (00070): a row without folded names gets them, one with them keeps them, and
// none can be without.
func TestMigrateMemberEventsNames(t *testing.T) {
	t.Parallel()
	testDataMigration(t, 70, `
		INSERT INTO member_events (guild_id, user_id, kind, username, global_name, nick, names_folded, event_at) VALUES
			(1, 10, 'joined', 'Anna', NULL, 'Bee', NULL, now()),
			(1, 11, 'joined', 'Carl', NULL, NULL, 'folded', now())`,
		func(t *testing.T, pool *pgxpool.Pool) {
			t.Helper()
			wantText(t, pool, `SELECT string_agg(names_folded, ',' ORDER BY user_id) FROM member_events`, "anna bee,folded")
			wantText(t, pool, `SELECT is_nullable FROM information_schema.columns
				WHERE table_schema = current_schema() AND table_name = 'member_events' AND column_name = 'names_folded'`, "NO")
		})
}

// TestMigrateFilingReason (00071): a filing waiting as untrusted waits as not_allowed; other reasons stay.
func TestMigrateFilingReason(t *testing.T) {
	t.Parallel()
	testDataMigration(t, 71, `
		INSERT INTO github_filings (guild_id, number, draft_id, user_id, repo_id, repo, file, form, account_id, title, body,
			labels, assignees, issue_type, mark, repeat_hash, reason, submitted_at, next_at)
		SELECT 1, n, 'd' || n, 10, 20, 'o/r', 'f.yml', 'Form', 30, 'Title', 'Body', '{}', '{}', '', decode(lpad(n::text, 32, '0'), 'hex'), '',
			reason, now(), now()
		FROM (VALUES (1, 'untrusted'), (2, 'offline'), (3, '')) AS f (n, reason)`,
		func(t *testing.T, pool *pgxpool.Pool) {
			t.Helper()
			wantText(t, pool, `SELECT string_agg(reason, ',' ORDER BY number) FROM github_filings`, "not_allowed,offline,")
		})
}

// TestMigrateModlogNames (00072): a message cached without its author's name gets the tag; another keeps its name.
func TestMigrateModlogNames(t *testing.T) {
	t.Parallel()
	testDataMigration(t, 72, `
		INSERT INTO message_cache (message_id, guild_id, channel_id, author_id, author_tag, author_name, author_bot, content, created_at) VALUES
			(1, 1, 2, 3, 'anna', '', false, 'a', now()),
			(2, 1, 2, 3, 'anna', 'Anna', false, 'b', now())`,
		func(t *testing.T, pool *pgxpool.Pool) {
			t.Helper()
			wantText(t, pool, `SELECT string_agg(author_name, ',' ORDER BY message_id) FROM message_cache`, "anna,Anna")
		})
}

// TestMigrateHintDismissals (00084): the table goes with its rows; taken back, it is there again.
func TestMigrateHintDismissals(t *testing.T) {
	t.Parallel()
	testDataMigration(t, 84, `INSERT INTO github_hint_dismissals (guild_id, thread_id, dismissed_at, dismissed_by) VALUES (1, 5, now(), 9)`,
		func(t *testing.T, pool *pgxpool.Pool) {
			t.Helper()
			wantText(t, pool, `SELECT coalesce(to_regclass('github_hint_dismissals')::text, 'none')`, "none")
		})
}

// TestMigrateRetiredSettings (00079): a group loses its retired keys in one revision by upgrade; a key of the
// same name in another group stays, and a group without a retired key gets no revision.
func TestMigrateRetiredSettings(t *testing.T) {
	t.Parallel()
	testDataMigration(t, 79, `
		INSERT INTO guild_settings (guild_id, grp, value, version, updated_by) VALUES
			(1, 'antispam', '{"exempt_roles": ["5"], "shadow": true, "window": "10s"}', 3, 9),
			(1, 'levels', '{"min_xp": 15}', 2, 9),
			(1, 'modlog', '{"shadow": true}', 1, NULL),
			(2, 'shared', '{"staff_roles": ["5"]}', 1, NULL);
		INSERT INTO guild_settings_audit (guild_id, grp, version, value, actor_id, via) VALUES
			(1, 'antispam', 3, '{"exempt_roles": ["5"], "shadow": true, "window": "10s"}', 9, 'dashboard')`,
		func(t *testing.T, pool *pgxpool.Pool) {
			t.Helper()
			wantText(t, pool, `SELECT string_agg(concat_ws(' ', guild_id, grp, version, value, updated_by), '; ' ORDER BY guild_id, grp)
				FROM guild_settings`,
				`1 antispam 4 {"window": "10s"}; 1 levels 2 {"min_xp": 15} 9; 1 modlog 1 {"shadow": true}; 2 shared 2 {}`)
			wantText(t, pool, `SELECT string_agg(concat_ws(' ', guild_id, grp, version, value, actor_id, via), '; ' ORDER BY guild_id, grp, version)
				FROM guild_settings_audit`,
				`1 antispam 3 {"shadow": true, "window": "10s", "exempt_roles": ["5"]} 9 dashboard; `+
					`1 antispam 4 {"window": "10s"} upgrade; 2 shared 2 {} upgrade`)
		})
}

// TestMigrateReadImages (00095): a rule goes on reading images where its channels for them were its channels
// for text, in any order; one that would read them in more or other channels stops. None reads logs. Taken
// back, the channels for images are those for text.
func TestMigrateReadImages(t *testing.T) {
	t.Parallel()
	insert := func(values string) string {
		return `INSERT INTO autoresponses (guild_id, name, match_type, pattern, case_insensitive, response_text, reply, delete_trigger,
			cooldown_seconds, enabled, created_by, allow_channel_ids, image_channel_ids)
			SELECT 1, name, 'contains', 'some error', true, 'x', true, false, 0, true, 9, text_in::bigint[], images_in::bigint[]
			FROM (VALUES ` + values + `) AS v (name, text_in, images_in)`
	}
	first := true
	testDataMigration(t, 95, insert(`('a none', '{5}', '{}'), ('b same', '{5}', '{5}'), ('c order', '{5,6}', '{6,5}'),
		('d every', '{}', '{5}'), ('e fewer', '{5,6}', '{5}'), ('f more', '{5}', '{5,6}'), ('g other', '{5}', '{6}'), ('h neither', '{}', '{}')`),
		func(t *testing.T, pool *pgxpool.Pool) {
			t.Helper()
			wantText(t, pool, `SELECT string_agg(left(name, 1) || CASE WHEN read_images THEN ' images' ELSE '' END ||
				CASE WHEN read_logs THEN ' logs' ELSE '' END, ', ' ORDER BY name) FROM autoresponses`,
				"a, b images, c images, d, e, f, g, h")
			if first {
				first = false
				return
			}
			// A rule for every channel that reads images reads none in an older version, whose list means none.
			if _, err := pool.Exec(t.Context(), `UPDATE autoresponses SET read_images = true, read_logs = true WHERE name = 'h neither'`); err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile("migrations/00095_autoresp_files.sql")
			if err != nil {
				t.Fatal(err)
			}
			_, down, _ := strings.Cut(string(b), "-- +goose Down")
			tx, err := pool.Begin(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(t.Context()) }() // the caller takes it back itself
			if _, err := tx.Exec(t.Context(), down); err != nil {
				t.Fatal(err)
			}
			var got string
			if err := tx.QueryRow(t.Context(), `SELECT string_agg(left(name, 1) || image_channel_ids::text, ' ' ORDER BY name) FROM autoresponses`).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if want := "a{} b{5} c{5,6} d{} e{} f{} g{} h{}"; got != want {
				t.Errorf("taken back: %s, want %s", got, want)
			}
		})
}

// TestMigrateStarboardQuotes (00096): posts of before are of no quote, and a message and its quote can't both be there.
// Taken back, a quote's row is any other message's.
func TestMigrateStarboardQuotes(t *testing.T) {
	t.Parallel()
	const insert = `INSERT INTO starboard_posts (guild_id, message_id, channel_id, author_id, post_channel_id, post_id, stars, needed, nonce, shown`
	want := "10 - 99, 20 - 0"
	testDataMigration(t, 96, insert+`) VALUES (1, 10, 5, 7, 6, 11, 5, 5, 'a', 99), (1, 20, 5, NULL, 6, NULL, 0, 5, 'b', 0)`, func(t *testing.T, pool *pgxpool.Pool) {
		t.Helper()
		wantText(t, pool, `SELECT string_agg(message_id || ' ' || coalesce(original_id::text, '-') || ' ' || shown, ', ' ORDER BY message_id)
			FROM starboard_posts`, want)
		want += ", 30 - 0"
		if _, err := pool.Exec(t.Context(), `DELETE FROM starboard_posts WHERE message_id = 30`); err != nil { // the first run's
			t.Fatal(err)
		}
		tag, err := pool.Exec(t.Context(), insert+`, original_id) VALUES (1, 30, 5, 7, 6, 31, 5, 5, 'c', 0, 29), (1, 12, 5, 7, 6, 13, 5, 5, 'd', 0, 10),
			(1, 29, 5, 7, 6, 28, 5, 5, 'e', 0, NULL) ON CONFLICT DO NOTHING`)
		if err != nil {
			t.Fatal(err)
		}
		if n := tag.RowsAffected(); n != 1 {
			t.Errorf("%d rows went in, want the quote alone: not one of a message that is up, nor its original", n)
		}
		wantText(t, pool, `SELECT string_agg(message_id::text, ',' ORDER BY message_id) FROM starboard_posts`, "10,20,30")
	})
}
