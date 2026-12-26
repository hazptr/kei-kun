package extindex

import (
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/extmatch"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// The catalog lists each listed package once, in pkg order, with the names of every repository
// that lists it merged (spellings that normalise alike kept once, a v1 "App: Name" by its name);
// names too short to match, an extension with no name left, tombstones and other servers'
// packages are left out, and nothing else: content and language filters don't apply.
func TestCatalogExtensions(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	ctx := t.Context()
	const second, other = "https://mirror.example.org/index.min.json", 7
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if _, err := syncFeeds(ctx, pool, testGuild, []string{testURL, second}); err != nil {
		t.Fatal(err)
	}
	if _, err := syncFeeds(ctx, pool, other, []string{testURL}); err != nil {
		t.Fatal(err)
	}
	store := func(guild snowflake.ID, url string, pkgs ...Package) {
		t.Helper()
		for i := range pkgs {
			pkgs[i].Code, pkgs[i].Version, pkgs[i].Content = 1, "1.4.1", ContentSafe
		}
		if err := storePackages(ctx, pool, guild, url, pkgs, now, nil); err != nil {
			t.Fatal(err)
		}
	}
	src := func(names ...string) []Source {
		out := make([]Source, len(names))
		for i, n := range names {
			out[i] = Source{ID: int64(i + 1), Name: n}
		}
		return out
	}
	store(testGuild, testURL,
		Package{Pkg: "eu.example.scans", Name: "Example Scans", Sources: src("Example Scans", "Example Scans (EN)")},
		Package{Pkg: "eu.example.adult", Name: "Adult Example", Sources: src("Adult Example")},
		Package{Pkg: "eu.example.gone", Name: "Gone Example", Sources: src("Gone Example")},
		Package{Pkg: "eu.example.nameless", Sources: src("Nameless Source", "NS")},
		Package{Pkg: "eu.example.short", Name: "Abc", Sources: src("X Y Z")},
	)
	store(testGuild, second,
		Package{Pkg: "eu.example.scans", Name: "Example App: EXAMPLE SCANS", Sources: src("Example Scans", "Example Mirror")},
		Package{Pkg: "eu.example.app", Name: "Example App: Example Reader", Sources: src("Example Reader")},
	)
	store(other, testURL, Package{Pkg: "eu.example.elsewhere", Name: "Elsewhere", Sources: src("Elsewhere")})
	if _, err := pool.Exec(ctx, `UPDATE extindex_packages SET content = 'nsfw', langs = '{xx}' WHERE pkg = 'eu.example.adult'`); err != nil {
		t.Fatal(err)
	}
	if err := markRemoved(ctx, pool, testGuild, testURL, []string{"eu.example.gone"}, now); err != nil {
		t.Fatal(err)
	}

	got, cut, err := catalogOf(pool, testGuild).Extensions(ctx)
	if err != nil || cut {
		t.Fatal(cut, err)
	}
	// In primary-key order: the mirror's URL sorts first, so its packages and spellings come first.
	want := []extmatch.Extension{
		{Pkg: "eu.example.app", Names: []string{"Example Reader"}},
		{Pkg: "eu.example.scans", Names: []string{"EXAMPLE SCANS", "Example Mirror", "Example Scans (EN)"}},
		{Pkg: "eu.example.adult", Names: []string{"Adult Example"}},
		{Pkg: "eu.example.nameless", Names: []string{"Nameless Source"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Extensions =\n%v\nwant\n%v", got, want)
	}

	empty, cut, err := catalogOf(pool, 99).Extensions(ctx)
	if err != nil || cut || len(empty) != 0 {
		t.Errorf("a server without repositories = %v, %v, %v", empty, cut, err)
	}
}

// seedCatalog stores n packages in url, one name each from name, in one statement.
func seedCatalog(t *testing.T, pool *pgxpool.Pool, url string, n int, name func(i int) string) {
	t.Helper()
	pkgs := make([]Package, n)
	for i := range pkgs {
		pkgs[i] = Package{Pkg: fmt.Sprintf("eu.example.p%06d", i), Name: name(i), Code: 1, Version: "1", Content: ContentSafe}
	}
	if _, err := syncFeeds(t.Context(), pool, testGuild, []string{url}); err != nil {
		t.Fatal(err)
	}
	if err := storePackages(t.Context(), pool, testGuild, url, pkgs, time.Now(), nil); err != nil {
		t.Fatal(err)
	}
}

// The read stops at the bounds: the 20 001st extension, the name whose forms pass 100 000 words
// or whose bytes and forms pass 4 MiB; that name's extension is left out with every later one.
func TestCatalogBounds(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		n    int
		of   func(i int) string
		want int
	}{
		{"extensions", extmatch.MaxCatalog + 5, func(i int) string { return fmt.Sprintf("Name%d", i) }, extmatch.MaxCatalog},
		// 9 words and the joined form: 10 words a name.
		{
			"words", extmatch.MaxCatalogWords/10 + 5, func(i int) string { return fmt.Sprintf("w%06d a b c d e f g h", i) },
			extmatch.MaxCatalogWords / 10,
		},
		// One word of 300 bytes: 600 bytes with its form.
		{
			"bytes", 7000, func(i int) string { return fmt.Sprintf("%06d", i) + strings.Repeat("x", 294) },
			extmatch.MaxCatalogBytes / 600,
		},
		{"none", 100, func(i int) string { return fmt.Sprintf("Name%d", i) }, 100},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			pool := testdb.Pool(t)
			seedCatalog(t, pool, testURL, tt.n, tt.of)
			got, cut, err := catalogOf(pool, testGuild).Extensions(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != tt.want || cut != (tt.want < tt.n) {
				t.Fatalf("kept %d, cut %v; want %d", len(got), cut, tt.want)
			}
			if last := got[len(got)-1]; last.Pkg != fmt.Sprintf("eu.example.p%06d", tt.want-1) || len(last.Names) != 1 {
				t.Errorf("last kept = %v", last)
			}
		})
	}

	// A name past a bound from a second repository leaves out the extension the first kept.
	pool := testdb.Pool(t)
	const second = "https://zz.example.org/index.json" // after testURL
	seedCatalog(t, pool, testURL, 2, func(i int) string { return fmt.Sprintf("Name%d", i) })
	if _, err := syncFeeds(t.Context(), pool, testGuild, []string{testURL, second}); err != nil {
		t.Fatal(err)
	}
	big := Package{Pkg: "eu.example.p000001", Name: strings.Repeat("y", extmatch.MaxCatalogBytes/2), Code: 1, Version: "1", Content: ContentSafe}
	if err := storePackages(t.Context(), pool, testGuild, second, []Package{big}, time.Now(), nil); err != nil {
		t.Fatal(err)
	}
	got, cut, err := catalogOf(pool, testGuild).Extensions(t.Context())
	if err != nil || !cut || len(got) != 1 || got[0].Pkg != "eu.example.p000000" {
		t.Errorf("cut in a held extension = %v, %v, %v", got, cut, err)
	}
}

// catalogOf is guild's index, for its catalog reads only.
func catalogOf(pool *pgxpool.Pool, guild snowflake.ID) *Service {
	return New(nil, nil, pool, guild, nil, time.Now, slog.New(slog.DiscardHandler))
}

// TestCatalogRemoved: the packages removed after a time that no repository lists, with the names of every
// repository that removed them and the latest time.
func TestCatalogRemoved(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	ctx := t.Context()
	const second = "https://mirror.example.org/index.min.json"
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if _, err := syncFeeds(ctx, pool, testGuild, []string{testURL, second}); err != nil {
		t.Fatal(err)
	}
	pkg := func(name string) Package {
		return Package{
			Pkg: "eu.example." + strings.ToLower(name), Name: "Example App: " + name + " Comics", Code: 1, Version: "1", Content: ContentSafe,
			Sources: []Source{{ID: 1, Name: name + " Source"}},
		}
	}
	store := func(url string, pkgs ...Package) {
		t.Helper()
		if err := storePackages(ctx, pool, testGuild, url, pkgs, now, nil); err != nil {
			t.Fatal(err)
		}
	}
	remove := func(url string, ago time.Duration, names ...string) {
		t.Helper()
		for _, n := range names {
			if err := markRemoved(ctx, pool, testGuild, url, []string{pkg(n).Pkg}, now.Add(-ago)); err != nil {
				t.Fatal(err)
			}
		}
	}
	twice := pkg("Twice")
	twice.Name = "Twice Mirror"
	store(testURL, pkg("Listed"), pkg("Gone"), pkg("Old"), pkg("Twice"), pkg("Moved"), pkg("Back"))
	store(second, twice, pkg("Moved"))
	remove(testURL, time.Hour, "Gone", "Moved", "Back")
	remove(testURL, 24*time.Hour, "Old")
	remove(testURL, 3*time.Hour, "Twice")
	remove(second, 2*time.Hour, "Twice")
	store(testURL, pkg("Back"))
	// More than a page of packages.
	many := make([]Package, catalogPage+1)
	for i := range many {
		many[i] = pkg(fmt.Sprintf("Zz%03d", i))
	}
	store(testURL, many...)

	exts, at, err := catalogOf(pool, testGuild).Removed(ctx, now.Add(-24*time.Hour))
	want := []extmatch.Extension{
		{Pkg: "eu.example.twice", Names: []string{"Twice Mirror", "Twice Source", "Twice Comics"}},
		{Pkg: "eu.example.gone", Names: []string{"Gone Comics", "Gone Source"}},
	}
	if err != nil || !reflect.DeepEqual(exts, want) {
		t.Errorf("Removed = %v, %v; want %v", exts, err, want)
	}
	for p, ago := range map[string]time.Duration{"eu.example.twice": 2 * time.Hour, "eu.example.gone": time.Hour} {
		if !at[p].Equal(now.Add(-ago)) {
			t.Errorf("%s removed at %v, want %v ago", p, at[p], ago)
		}
	}
	for i := range many {
		remove(testURL, time.Hour, fmt.Sprintf("Zz%03d", i))
	}
	if exts, _, err = catalogOf(pool, testGuild).Removed(ctx, now.Add(-24*time.Hour)); err != nil || len(exts) != len(many)+2 {
		t.Errorf("over a page: %d, %v; want %d", len(exts), err, len(many)+2)
	}
}
