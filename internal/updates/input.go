package updates

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extmatch"
	"github.com/hazptr/kei-kun/internal/reply"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The fields a refusal names, as Input has them on the wire.
const (
	fieldTitle      = "title"
	fieldText       = "text"
	fieldExtensions = "extensions"
	fieldNames      = "names"
	fieldShort      = "short"
)

const (
	// searchLimit is how many rows a search in the picker reads, and offered how many extensions it shows: a
	// repository each has a row.
	searchLimit = 100
	offered     = 25
)

// clean is in as saved, with every refusal of its fields. What had, the update's
// extensions and names as they are, has already stays, also when it is no longer listed, or is by now.
func (m *Module) clean(ctx context.Context, in *Input, had []about) (fields, webapi.Refusals, error) {
	f := fields{
		title: discordfmt.Plain(in.Title), text: strings.Trim(reply.CleanText(in.Text), "\n"),
		short: strings.TrimSpace(reply.CleanText(in.Short)), publish: in.Publish,
	}
	var bad webapi.Refusals
	switch {
	case f.title == "":
		bad.Add(fieldTitle, msgTitleMissing())
	case utf8.RuneCountInString(f.title) > MaxTitle:
		bad.Add(fieldTitle, msgTitleLong(MaxTitle))
	}
	exts, msg, err := m.picked(ctx, in.Extensions, had)
	if err != nil {
		return fields{}, nil, err
	}
	bad.Add(fieldExtensions, msg)
	names, msg, err := m.typed(ctx, in.Names, had)
	if err != nil {
		return fields{}, nil, err
	}
	bad.Add(fieldNames, msg)
	f.names = slices.Concat(exts, names)
	f.keepNames(had)
	if strings.TrimSpace(f.text) == "" {
		bad.Add(fieldText, msgTextMissing())
	} else if over := f.room() - MaxPost; over > 0 {
		bad.Add(fieldText, msgTextLong(over))
	}
	switch {
	case f.short == "" && len(in.Extensions)+len(in.Names) > 0:
		bad.Add(fieldShort, msgShortMissing())
	case utf8.RuneCountInString(f.short) > MaxShort:
		bad.Add(fieldShort, msgShortLong(MaxShort))
	}
	return f, bad, nil
}

// picked are the extensions pkgs, each once, as the index has them, or as had does.
func (m *Module) picked(ctx context.Context, pkgs []string, had []about) ([]about, core.Msg, error) {
	pkgs = unique(pkgs)
	if len(pkgs) > MaxExtensions {
		return nil, msgExtensionsMany(MaxExtensions), nil
	}
	if i := slices.IndexFunc(pkgs, func(p string) bool { return strings.ContainsRune(p, 0) }); i >= 0 { // Postgres refuses it in text
		return nil, msgExtensionUnknown(discordfmt.Plain(pkgs[i])), nil
	}
	found, err := m.extensions(ctx, pkgs)
	if err != nil {
		return nil, core.Msg{}, err
	}
	out := make([]about, 0, len(pkgs))
	for _, pkg := range pkgs {
		i := slices.IndexFunc(had, func(a about) bool { return a.pkg == pkg })
		ext, ok := found[pkg]
		switch {
		case ok:
			a := about{pkg: pkg, name: ext.Name, version: ext.Version}
			if i >= 0 {
				a.version = cmp.Or(ext.Version, had[i].version)
			}
			out = append(out, a)
		case i >= 0:
			out = append(out, had[i])
		default:
			return nil, msgExtensionUnknown(discordfmt.Truncate(discordfmt.Plain(pkg), MaxName)), nil
		}
	}
	return out, core.Msg{}, nil
}

// typed are the other names, each once. Refused is one a listed extension has, and one messages can't be
// searched for.
func (m *Module) typed(ctx context.Context, names []string, had []about) ([]about, core.Msg, error) {
	var out []about
	seen := map[string]bool{}
	budget := extmatch.NewBudget()
	for _, n := range names {
		n = discordfmt.Plain(n)
		key := nameKey(n)
		if n == "" || key != "" && seen[key] {
			continue
		}
		seen[key] = true
		if utf8.RuneCountInString(n) > MaxName {
			return nil, msgNameLong(MaxName), nil
		}
		if _, words, _ := budget.Cost(n); words == 0 {
			return nil, msgNameShort(n), nil
		}
		out = append(out, about{name: n})
	}
	if len(out) > MaxNames {
		return nil, msgNamesMany(MaxNames), nil
	}
	fresh := make([]string, 0, len(out))
	for _, a := range out {
		if !slices.ContainsFunc(had, func(h about) bool { return h.pkg == "" && h.name == a.name }) {
			fresh = append(fresh, a.name)
		}
	}
	listed, err := m.listedNames(ctx, fresh)
	if err != nil {
		return nil, core.Msg{}, err
	}
	if len(listed) > 0 {
		return nil, msgNameListed(listed[0]), nil
	}
	return out, core.Msg{}, nil
}

// unique is s without repeats and empty ones, in its order.
func unique(s []string) []string {
	out := make([]string, 0, len(s))
	for _, v := range s {
		if v != "" && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// nameKey tells names apart as messages are searched for them: folded, its words joined.
func nameKey(name string) string { return strings.ReplaceAll(extmatch.Normalize(name), " ", "") }

// extensions are those of pkgs that are listed, by package.
func (m *Module) extensions(ctx context.Context, pkgs []string) (map[string]Extension, error) {
	out := make(map[string]Extension, len(pkgs))
	if len(pkgs) == 0 {
		return out, nil
	}
	listed, err := m.index.Listed(ctx, m.pool, pkgs)
	if err != nil {
		return nil, fmt.Errorf("look up extensions: %w", err)
	}
	for _, pkg := range pkgs {
		if len(listed[pkg]) == 0 {
			continue
		}
		name, version := listed[pkg][0].Name, agreed(listed[pkg])
		out[pkg] = Extension{
			Pkg: pkg, Name: name, Lang: listed[pkg][0].Lang, Version: version, Listed: true, Shown: shown(name, version), Room: roomOf(name),
		}
	}
	return out, nil
}

// listedNames are those of names that a listed extension has: its own or one of its sources'.
func (m *Module) listedNames(ctx context.Context, names []string) ([]string, error) {
	out := []string{}
	if len(names) == 0 {
		return out, nil
	}
	exts, _, err := m.index.Extensions(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the listed names: %w", err)
	}
	listed := map[string]bool{}
	for i := range exts {
		for _, n := range exts[i].Names {
			listed[nameKey(n)] = true
		}
	}
	for _, n := range names {
		if listed[nameKey(n)] {
			out = append(out, n)
		}
	}
	return out, nil
}

// search are the listed extensions text matches, each once.
func (m *Module) search(ctx context.Context, q db.DBTX, text string) ([]Extension, error) {
	found, err := m.index.Search(ctx, q, extindex.SearchQuery{Text: text, Limit: searchLimit})
	if err != nil {
		return nil, fmt.Errorf("search extensions: %w", err)
	}
	out := []Extension{}
	at := map[string]int{}
	for i := range found {
		p := &found[i].Package
		if j, ok := at[p.Pkg]; ok {
			if out[j].Version != p.Version {
				out[j].Version, out[j].Shown = "", ""
			}
			continue
		}
		if len(out) == offered {
			continue
		}
		name := extindex.ShownName(p)
		at[p.Pkg] = len(out)
		out = append(out, Extension{
			Pkg: p.Pkg, Name: name, Lang: extindex.ShownLang(p.Langs), Version: p.Version, Listed: true,
			Shown: shown(name, p.Version), Room: roomOf(name),
		})
	}
	return out, nil
}
