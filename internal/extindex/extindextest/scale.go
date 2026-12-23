package extindextest

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extindex/internal/search"
)

// ScaleURL is the URL of the r-th repository of a scale seed.
func ScaleURL(r int) string { return fmt.Sprintf("https://repo-%d.example.org/index.json", r) }

// scaleURLs stores a seeded feed per repository of a scale seed and returns their URLs.
func scaleURLs(tb testing.TB, pool *pgxpool.Pool, guild snowflake.ID, repos int) []string {
	tb.Helper()
	urls := make([]string, repos)
	for r := range urls {
		urls[r] = ScaleURL(r)
	}
	Feeds(tb, pool, guild, urls...)
	return urls
}

// SeedCatalog stores, in each of repos repositories, n packages of sources sources each, source
// s of package p named by name(r, p, s), through COPY, and returns the repositories' URLs.
func SeedCatalog(tb testing.TB, pool *pgxpool.Pool, guild snowflake.ID, repos, n, sources int,
	name func(r, p, s int) string,
) []string {
	tb.Helper()
	urls := scaleURLs(tb, pool, guild, repos)
	now := time.Now()
	cols := []string{
		"guild_id", "url", "pkg", "name", "code", "top_code", "version", "langs", "content", "apk", "sources", "source_ids", "updated_at",
		"name_key", "keys", "search",
	}
	seedPackages(tb, pool, cols, repos*n, func(i int) []any {
		r, p := i/n, i%n
		src := make([]source, sources)
		ids := make([]int64, sources)
		names := make([]string, sources)
		for s := range src {
			ids[s], names[s] = int64(p*sources+s+1), name(r, p, s)
			src[s] = source{ID: ids[s], Name: names[s], Lang: "en"}
		}
		pkg := fmt.Sprintf("eu.example.p%06d", p)
		c := search.NewCols(names[0], pkg, names)
		raw, err := json.Marshal(src)
		if err != nil {
			tb.Fatal(err)
		}
		return []any{
			db.ID64(guild), urls[r], pkg, names[0], int64(1), int64(1), "1.4.1",
			[]string{"en"},
			"safe", "", raw, ids, now,
			c.NameKey, c.Keys, c.Search,
		}
	})
	return urls
}

// Bounds of SeedExt (ADR 0010's scale).
const (
	ScaleRepos      = 10
	ScalePackages   = 20_000
	ScaleCommonName = "Example Common"
)

// ScaleWord is the i-th made-up word of a 4 000-word vocabulary: a consonant-vowel syllable
// pattern, so words share prefixes as real names do.
func ScaleWord(i int) string {
	const cons, vows = "bdfgklmnprstvz", "aeiou"
	i %= 4000
	w := []byte{cons[i%14] - 32, vows[(i/14)%5], cons[(i/70)%14], vows[(i/980)%5]}
	if i%3 == 0 {
		w = append(w, 'n')
	}
	return string(w)
}

// SeedExt stores ScaleRepos repositories of ScalePackages packages through COPY, each with a
// one- to three-word name from the vocabulary, one to four sources (one named as the package,
// one per language, a mirror with a word of its own), a pkg built from the name, a language and
// a content warning; every 10th package of each repository is named ScaleCommonName, so a
// free-text answer finds 20 000 exact matches, and every 50th (from the 2nd) is removed. It
// returns the repositories' URLs.
func SeedExt(tb testing.TB, pool *pgxpool.Pool, guild snowflake.ID) []string {
	tb.Helper()
	urls := scaleURLs(tb, pool, guild, ScaleRepos)
	langs := []string{"en", "es", "pt-br", "fr", "id", "ru", "all", "ja", "de", "it"}
	contents := []extindex.Content{
		extindex.ContentSafe, extindex.ContentSafe, extindex.ContentSafe, extindex.ContentSafe, extindex.ContentSafe,
		extindex.ContentSafe, extindex.ContentSafe, extindex.ContentSafe, extindex.ContentMixed, extindex.ContentNSFW,
	}
	now := time.Now()
	cols := []string{
		"guild_id", "url", "pkg", "name", "code", "top_code", "version", "langs", "content", "apk", "sources", "source_ids",
		"updated_at", "removed_at", "name_key", "keys", "search",
	}
	seedPackages(tb, pool, cols, ScaleRepos*ScalePackages, func(i int) []any {
		r, p := i/ScalePackages, i%ScalePackages
		h := p*7919 + r*104729
		words := make([]string, 1, 3)
		words[0] = ScaleWord(h)
		for k := range h % 3 {
			words = append(words, ScaleWord(h/(k+2)+k*977))
		}
		name := strings.Join(words, " ")
		if p%10 == 0 {
			name = ScaleCommonName
		}
		lang := langs[h%len(langs)]
		pkg := fmt.Sprintf("eu.kanade.tachiyomi.extension.%s.%s%d", strings.ReplaceAll(lang, "-", ""),
			strings.ToLower(strings.Join(words, "")), p)
		src := make([]source, 1, 4)
		src[0] = source{ID: int64(i*4 + 1), Name: name, Lang: lang, URL: "https://site.example.org"}
		for k := range h % 4 {
			src = append(src, source{ID: int64(i*4 + 2 + k), Name: name + " " + ScaleWord(h+k), Lang: langs[k]})
		}
		ids := make([]int64, len(src))
		names := make([]string, len(src))
		for k := range src {
			ids[k], names[k] = src[k].ID, src[k].Name
		}
		raw, err := json.Marshal(src)
		if err != nil {
			tb.Fatal(err)
		}
		var removed *time.Time
		if p%50 == 1 {
			removed = &now
		}
		c := search.NewCols(name, pkg, names)
		return []any{
			db.ID64(guild), urls[r], pkg, name, int64(h % 100), int64(h % 100), "1.4." + strconv.Itoa(h%100),
			[]string{lang},
			string(contents[h%len(contents)]), "https://repo.example.org/apk/" + pkg + ".apk", raw, ids, now, removed,
			c.NameKey, c.Keys, c.Search,
		}
	})
	if _, err := pool.Exec(tb.Context(), "VACUUM ANALYZE extindex_packages"); err != nil {
		tb.Fatal(err)
	}
	return urls
}

// seedPackages copies n package rows through COPY, row(i) giving row i's values in the order of
// columns, then analyzes the table (as testdb.Seed does for a feature's own tables).
func seedPackages(tb testing.TB, pool *pgxpool.Pool, columns []string, n int, row func(i int) []any) {
	tb.Helper()
	i := 0
	src := pgx.CopyFromFunc(func() ([]any, error) {
		if i == n {
			return nil, nil
		}
		v := row(i)
		i++
		return v, nil
	})
	got, err := pool.CopyFrom(tb.Context(), pgx.Identifier{"extindex_packages"}, columns, src)
	if err != nil || got != int64(n) {
		tb.Fatalf("seed extindex_packages: %d of %d rows: %v", got, n, err)
	}
	if _, err := pool.Exec(tb.Context(), "ANALYZE extindex_packages"); err != nil {
		tb.Fatal(err)
	}
}
