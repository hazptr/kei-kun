package extrepos

import (
	"context"
	"fmt"
	"slices"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/extmatch"
	"github.com/hazptr/kei-kun/internal/extrepos/internal/queries"
)

// catalogPage is the packages the catalog reads per query: a page holds at most 50 × 500
// source names of 100 runes, ~10 MiB, and a few KiB for real indexes.
const catalogPage = 50

// Catalog lists the stored extensions for the GitHub module's matcher (ADR 0011 §8, the ADR 0010
// amendment there). A reader over this package's tables, built by main without the module, so
// the GitHub module can take it before the module takes the GitHub module.
type Catalog struct {
	pool  *pgxpool.Pool
	guild snowflake.ID
}

// NewCatalog returns the catalog of guild's stored extension repositories.
func NewCatalog(pool *pgxpool.Pool, guild snowflake.ID) *Catalog {
	return &Catalog{pool: pool, guild: guild}
}

// Extensions lists the listed packages of every stored repository once each, read a page at a
// time in primary-key order (repository URL, then pkg) and bounded while read (extmatch's
// MaxCatalog, MaxCatalogWords, MaxCatalogBytes). An extension's names are extmatch.Names of the
// package's name and its sources' names, merged across the repositories that list it, those
// that normalise alike kept once and those too short to match left out; an extension with no
// name left is left out. Display filters (content, languages) don't apply: an NSFW extension's
// issues are still issues. Tombstones are left out.
//
// The read stops at the first package past MaxCatalog or name past a bound: cut is then true,
// and that name's extension is left out whole, with every later one.
func (c *Catalog) Extensions(ctx context.Context) (exts []extmatch.Extension, cut bool, err error) {
	r := catalogReader{budget: extmatch.NewBudget(), at: map[string]int{}, seen: map[string]struct{}{}}
	var afterURL, afterPkg string
	for {
		rows, err := queries.New().CatalogPage(ctx, c.pool, queries.CatalogPageParams{
			GuildID: db.ID64(c.guild), AfterUrl: afterURL, AfterPkg: afterPkg, MaxRows: catalogPage,
		})
		if err != nil {
			return nil, false, fmt.Errorf("list catalog packages: %w", err)
		}
		for i := range rows {
			if !r.add(rows[i].Pkg, extmatch.Names(rows[i].Name, rows[i].SourceNames)) {
				return r.exts, true, nil
			}
		}
		if len(rows) < catalogPage {
			return r.exts, false, nil
		}
		afterURL, afterPkg = rows[len(rows)-1].Url, rows[len(rows)-1].Pkg
	}
}

// catalogReader merges and bounds packages as Extensions reads them.
type catalogReader struct {
	budget *extmatch.Budget
	exts   []extmatch.Extension
	at     map[string]int      // pkg → index in exts
	seen   map[string]struct{} // pkg + NUL + a kept name's key
}

// add merges names into pkg's extension; false when a bound stops the read, pkg's extension
// then removed.
func (r *catalogReader) add(pkg string, names []string) bool {
	i, held := r.at[pkg]
	var kept []string
	for _, n := range names {
		key, words, bytes := r.budget.Cost(n)
		if words == 0 {
			continue
		}
		k := pkg + "\x00" + key
		if _, dup := r.seen[k]; dup {
			continue
		}
		if (!held && len(kept) == 0 && len(r.exts) == extmatch.MaxCatalog) || !r.budget.Charge(words, bytes) {
			if held {
				r.exts = slices.Delete(r.exts, i, i+1)
			}
			return false
		}
		r.seen[k] = struct{}{}
		kept = append(kept, n)
	}
	switch {
	case held:
		r.exts[i].Names = append(r.exts[i].Names, kept...)
	case len(kept) > 0:
		r.at[pkg] = len(r.exts)
		r.exts = append(r.exts, extmatch.Extension{Pkg: pkg, Names: kept})
	}
	return true
}
