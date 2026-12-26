package extindex

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/extindex/internal/queries"
	"github.com/hazptr/kei-kun/internal/extmatch"
)

// catalogPage is the packages the catalog reads per query: a page holds at most 50 × 500
// source names of 100 runes, ~10 MiB, and a few KiB for real indexes.
const catalogPage = 50

// Extensions is the catalog the GitHub module's matcher reads (ADR 0011 §8, ADR 0017 §7): the
// listed packages of every stored repository once each (while the group is invalid too), read a page at a
// time in primary-key order (repository URL, then pkg) and bounded while read (extmatch's
// MaxCatalog, MaxCatalogWords, MaxCatalogBytes). An extension's names are extmatch.Names of the
// package's name and its sources' names, merged across the repositories that list it, those
// that normalise alike kept once and those too short to match left out; an extension with no
// name left is left out. Display filters (content, languages) don't apply: an NSFW extension's
// issues are still issues. Tombstones are left out.
//
// The read stops at the first package past MaxCatalog or name past a bound: cut is then true,
// and that name's extension is left out whole, with every later one.
func (s *Service) Extensions(ctx context.Context) (exts []extmatch.Extension, cut bool, err error) {
	r := catalogReader{budget: extmatch.NewBudget(), at: map[string]int{}, seen: map[string]struct{}{}}
	var afterURL, afterPkg string
	for {
		rows, err := queries.New().CatalogPage(ctx, s.pool, queries.CatalogPageParams{
			GuildID: db.ID64(s.guild), AfterUrl: afterURL, AfterPkg: afterPkg, MaxRows: catalogPage,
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

// Removed are the extensions removed after since that no stored repository lists now, with their names as
// Extensions gives them, and when each was removed: the latest time when several repositories did. The read
// has Extensions' order and bounds, and stops at one without a word.
func (s *Service) Removed(ctx context.Context, since time.Time) (exts []extmatch.Extension, at map[string]time.Time, err error) {
	r := catalogReader{budget: extmatch.NewBudget(), at: map[string]int{}, seen: map[string]struct{}{}}
	at = map[string]time.Time{}
	var afterURL, afterPkg string
	for {
		rows, err := queries.New().RemovedPage(ctx, s.pool, queries.RemovedPageParams{
			GuildID: db.ID64(s.guild), Since: since, AfterUrl: afterURL, AfterPkg: afterPkg, MaxRows: catalogPage,
		})
		if err != nil {
			return nil, nil, fmt.Errorf("list removed packages: %w", err)
		}
		for i := range rows {
			p := &rows[i]
			if !r.add(p.Pkg, extmatch.Names(p.Name, p.SourceNames)) {
				return r.exts, at, nil
			}
			if p.RemovedAt.After(at[p.Pkg]) {
				at[p.Pkg] = p.RemovedAt
			}
		}
		if len(rows) < catalogPage {
			return r.exts, at, nil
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
