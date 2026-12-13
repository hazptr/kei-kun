// Package extindextest writes extension index rows for the tests of the index's consumers
// (/ext's answers need packages of exact shapes, which a poll of a served index can't always
// give). It writes through extindex's own queries and search columns; tests only.
package extindextest

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extindex/internal/queries"
	"github.com/hazptr/kei-kun/internal/extindex/internal/search"
)

// Feeds stores a seeded feed for each URL (normalised already), seeded_at the database's clock.
func Feeds(tb testing.TB, pool *pgxpool.Pool, guild snowflake.ID, urls ...string) {
	tb.Helper()
	if err := queries.New().AddFeeds(tb.Context(), pool, queries.AddFeedsParams{GuildID: db.ID64(guild), Urls: urls}); err != nil {
		tb.Fatal(err)
	}
	if _, err := pool.Exec(tb.Context(), `UPDATE extindex_feeds SET seeded_at = now() WHERE guild_id = $1 AND url = ANY($2)`,
		db.ID64(guild), urls); err != nil {
		tb.Fatal(err)
	}
}

// RepoName sets url's index name.
func RepoName(tb testing.TB, pool *pgxpool.Pool, guild snowflake.ID, url, name string) {
	tb.Helper()
	if _, err := pool.Exec(tb.Context(), `UPDATE extindex_feeds SET repo_name = $3 WHERE guild_id = $1 AND url = $2`,
		db.ID64(guild), url, name); err != nil {
		tb.Fatal(err)
	}
}

type source struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Lang string `json:"lang,omitempty"`
	URL  string `json:"url,omitempty"`
}

type row struct {
	Pkg       string           `json:"pkg"`
	Name      string           `json:"name"`
	Code      int64            `json:"code"`
	Version   string           `json:"version"`
	Langs     []string         `json:"langs"`
	Content   extindex.Content `json:"content"`
	APK       string           `json:"apk"`
	Icon      *string          `json:"icon"`
	Lib       *string          `json:"lib"`
	Sources   []source         `json:"sources"`
	SourceIDs []int64          `json:"source_ids"`
	search.Cols
}

func orNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// Store stores pkgs as listed in url's repository at now, with their search columns; versionAt
// is a new row's version_at (nil: as from the seed).
func Store(tb testing.TB, pool *pgxpool.Pool, guild snowflake.ID, url string, now time.Time, versionAt *time.Time,
	pkgs ...extindex.Package,
) {
	tb.Helper()
	rows := make([]row, len(pkgs))
	for i := range pkgs {
		p := &pkgs[i]
		r := row{
			Pkg: p.Pkg, Name: p.Name, Code: p.Code, Version: p.Version, Langs: p.Langs, Content: p.Content, APK: p.APK,
			Icon: orNil(p.Icon), Lib: orNil(p.Lib), Sources: make([]source, len(p.Sources)), SourceIDs: make([]int64, len(p.Sources)),
		}
		if r.Langs == nil {
			r.Langs = []string{}
		}
		names := make([]string, len(p.Sources))
		for j, s := range p.Sources {
			r.Sources[j], r.SourceIDs[j], names[j] = source(s), s.ID, s.Name
		}
		r.Cols = search.NewCols(p.Name, p.Pkg, names)
		rows[i] = r
	}
	raw, err := json.Marshal(rows)
	if err != nil {
		tb.Fatal(err)
	}
	err = queries.New().StorePackages(tb.Context(), pool, queries.StorePackagesParams{
		GuildID: db.ID64(guild), Url: url, At: now, VersionAt: versionAt, Packages: raw,
	})
	if err != nil {
		tb.Fatal(err)
	}
}

// Remove marks pkgs of url's repository removed at at.
func Remove(tb testing.TB, pool *pgxpool.Pool, guild snowflake.ID, url string, at time.Time, pkgs ...string) {
	tb.Helper()
	err := queries.New().MarkRemoved(tb.Context(), pool, queries.MarkRemovedParams{GuildID: db.ID64(guild), Url: url, Pkgs: pkgs, At: at})
	if err != nil {
		tb.Fatal(err)
	}
}

// ID is the row id of pkg in url's repository.
func ID(tb testing.TB, pool *pgxpool.Pool, guild snowflake.ID, url, pkg string) int64 {
	tb.Helper()
	var id int64
	if err := pool.QueryRow(tb.Context(), `SELECT id FROM extindex_packages WHERE guild_id = $1 AND url = $2 AND pkg = $3`,
		db.ID64(guild), url, pkg).Scan(&id); err != nil {
		tb.Fatal(err)
	}
	return id
}

// Feed is a feed's poll state, for Failing.
type Feed struct {
	Failures   int
	LastError  string
	NextAt     time.Time
	RepoName   string
	BadEntries string // the bad_entries JSON
}

// Failing stores url as a seeded feed whose last poll found an invalid index, with f's state.
func Failing(tb testing.TB, pool *pgxpool.Pool, guild snowflake.ID, url string, f Feed) {
	tb.Helper()
	if _, err := pool.Exec(tb.Context(), `INSERT INTO extindex_feeds
		(guild_id, url, state, seeded_at, failures, last_error, next_at, repo_name, bad_entries)
		VALUES ($1, $2, 'invalid', now(), $3, $4, $5, $6, $7)`,
		db.ID64(guild), url, f.Failures, f.LastError, f.NextAt, f.RepoName, f.BadEntries); err != nil {
		tb.Fatal(err)
	}
}

// FeedCount is the number of stored feeds.
func FeedCount(tb testing.TB, pool *pgxpool.Pool, guild snowflake.ID) int {
	tb.Helper()
	return count(tb, pool, `SELECT count(*) FROM extindex_feeds WHERE guild_id = $1`, guild)
}

// NextFetch is the latest next fetch of the stored feeds; nil without any.
func NextFetch(tb testing.TB, pool *pgxpool.Pool, guild snowflake.ID) *time.Time {
	tb.Helper()
	var next *time.Time
	if err := pool.QueryRow(tb.Context(), `SELECT max(next_at) FROM extindex_feeds WHERE guild_id = $1`,
		db.ID64(guild)).Scan(&next); err != nil {
		tb.Fatal(err)
	}
	return next
}

// AgeSeeds moves every feed's seeded_at to d before the database's clock.
func AgeSeeds(tb testing.TB, pool *pgxpool.Pool, guild snowflake.ID, d time.Duration) {
	tb.Helper()
	exec(tb, pool, `UPDATE extindex_feeds SET seeded_at = now() - make_interval(secs => $2) WHERE guild_id = $1`,
		guild, d.Seconds())
}

// Change is a change log row's ID and time.
type Change struct {
	ID int64
	At time.Time
}

// Changes are the change log's rows, oldest first.
func Changes(tb testing.TB, pool *pgxpool.Pool, guild snowflake.ID) []Change {
	tb.Helper()
	rows, err := pool.Query(tb.Context(), `SELECT id, created_at FROM extindex_changes WHERE guild_id = $1 ORDER BY id`,
		db.ID64(guild))
	if err != nil {
		tb.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Change])
	if err != nil {
		tb.Fatal(err)
	}
	return out
}

// AgeChanges moves every change log row's time to d before the database's clock.
func AgeChanges(tb testing.TB, pool *pgxpool.Pool, guild snowflake.ID, d time.Duration) {
	tb.Helper()
	exec(tb, pool, `UPDATE extindex_changes SET created_at = now() - make_interval(secs => $2) WHERE guild_id = $1`,
		guild, d.Seconds())
}

// Listed is a listed package of a repository, with the fields a Filter reads.
type Listed struct {
	URL     string
	Package extindex.Package
}

// ListedOf are the listed packages of urls.
func ListedOf(tb testing.TB, pool *pgxpool.Pool, guild snowflake.ID, urls ...string) []Listed {
	tb.Helper()
	rows, err := pool.Query(tb.Context(), `SELECT url, pkg, content, langs FROM extindex_packages
		WHERE guild_id = $1 AND url = ANY($2) AND removed_at IS NULL`, db.ID64(guild), urls)
	if err != nil {
		tb.Fatal(err)
	}
	defer rows.Close()
	var out []Listed
	for rows.Next() {
		var l Listed
		if err := rows.Scan(&l.URL, &l.Package.Pkg, &l.Package.Content, &l.Package.Langs); err != nil {
			tb.Fatal(err)
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		tb.Fatal(err)
	}
	return out
}

// SetArt sets the icon and library of pkg in url's repository.
func SetArt(tb testing.TB, pool *pgxpool.Pool, guild snowflake.ID, url, pkg, icon, lib string) {
	tb.Helper()
	exec(tb, pool, `UPDATE extindex_packages SET icon = $4, lib = $5 WHERE guild_id = $1 AND url = $2 AND pkg = $3`,
		guild, url, pkg, icon, lib)
}

// ListedPkgs are the first n distinct listed package names of every repository, sorted.
func ListedPkgs(tb testing.TB, pool *pgxpool.Pool, guild snowflake.ID, n int) []string {
	tb.Helper()
	rows, err := pool.Query(tb.Context(), `SELECT DISTINCT pkg FROM extindex_packages
		WHERE guild_id = $1 AND removed_at IS NULL ORDER BY pkg LIMIT $2`, db.ID64(guild), n)
	if err != nil {
		tb.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		tb.Fatal(err)
	}
	return out
}

// FirstIDs are, for each of pkgs listed (in), the lowest row id among its listed rows; or (not
// in) the lowest row id of the listed rows of every other package.
func FirstIDs(tb testing.TB, pool *pgxpool.Pool, guild snowflake.ID, pkgs []string, in bool) []int64 {
	tb.Helper()
	sql := `SELECT min(id) FROM extindex_packages WHERE guild_id = $1 AND removed_at IS NULL AND pkg = ANY($2) GROUP BY pkg`
	if !in {
		sql = `SELECT min(id) FROM extindex_packages WHERE guild_id = $1 AND removed_at IS NULL AND pkg <> ALL($2)`
	}
	rows, err := pool.Query(tb.Context(), sql, db.ID64(guild), pkgs)
	if err != nil {
		tb.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		tb.Fatal(err)
	}
	return out
}

func exec(tb testing.TB, pool *pgxpool.Pool, sql string, guild snowflake.ID, args ...any) {
	tb.Helper()
	if _, err := pool.Exec(tb.Context(), sql, append([]any{db.ID64(guild)}, args...)...); err != nil {
		tb.Fatal(err)
	}
}

func count(tb testing.TB, pool *pgxpool.Pool, sql string, guild snowflake.ID) int {
	tb.Helper()
	var n int
	if err := pool.QueryRow(tb.Context(), sql, db.ID64(guild)).Scan(&n); err != nil {
		tb.Fatal(err)
	}
	return n
}
