package autoresp

import (
	"context"
	"log/slog"
	"slices"
	"strconv"
	"time"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extissues"
)

// The line about the extension a message names (ADR 0028 §6), under the answer of a rule with Show
// extension: its name, its version and the open issue updated last.

const (
	maxExtName    = extissues.MaxName // characters of the extension's name
	maxExtVersion = 30                // characters of its version
	maxExtTitle   = 60                // characters of the issue's title
	maxIssueURL   = 200               // bytes of the issue's link; a longer one isn't linked
	// maxListings is how many index rows are read for one package: every repository's and room for
	// packages whose name is another's ID.
	maxListings = 50
	// lineTimeout is how long an answer waits for its line, well inside the time a send has.
	lineTimeout = 3 * time.Second
)

// issueSource is the open issues by extension and the matcher over their names (extissues.Service);
// empty without the GitHub module.
type issueSource interface {
	Current() *extissues.Snapshot
}

// extensionIndex is the listed extensions (extindex.Service).
type extensionIndex interface {
	Filter() extindex.Filter
	Exact(ctx context.Context, q db.DBTX, in extindex.ExactQuery) ([]extindex.Found, error)
}

// only is the one package of pkgs, "" for none or several: none is picked as the likelier one.
func only(pkgs []string) string {
	if len(pkgs) != 1 {
		return ""
	}
	return pkgs[0]
}

// extensionLine is the line about pkg; "" for no package, one the server hides or that was removed,
// and a failed or slow read, which is logged. It reads the database.
func (m *Module) extensionLine(ctx context.Context, pkg string) string {
	if pkg == "" {
		return ""
	}
	snap := m.issues.Current()
	ext, ok := snap.Extension(pkg)
	if !ok {
		return ""
	}
	var found []extindex.Found
	rctx, cancel := context.WithTimeout(ctx, lineTimeout)
	defer cancel()
	if err := m.reader(rctx, func(q db.DBTX) error {
		var err error
		found, err = m.index.Exact(rctx, q, extindex.ExactQuery{Text: pkg, Filter: m.index.Filter(), Limit: maxListings})
		return err //nolint:wrapcheck // logged below
	}); err != nil {
		m.log.WarnContext(ctx, "read extension for auto response", slog.String("extension", pkg), slog.Any("err", err))
		return ""
	}
	found = slices.DeleteFunc(found, func(f extindex.Found) bool { return f.Package.Pkg != pkg || f.RemovedAt != nil })
	if len(found) == 0 {
		return ""
	}
	version := found[0].Package.Version
	if slices.ContainsFunc(found, func(f extindex.Found) bool { return f.Package.Version != version }) {
		version = "" // the repositories disagree
	}
	line := "**" + inline(ext.Name, maxExtName) + "**"
	if version != "" {
		line += " " + inline(version, maxExtVersion)
	}
	if !snap.Indexed() || len(ext.Issues.Top) == 0 {
		return line
	}
	it := &ext.Issues.Top[0]
	number := "#" + strconv.Itoa(it.Number)
	if u := discordfmt.SafeLink(it.URL, "https://github.com/", maxIssueURL); u != "" {
		number = "[" + number + "](<" + u + ">)" // <>: no preview
	}
	line += " · " + number + " " + inline(it.Title, maxExtTitle)
	if more := ext.Issues.Count - 1; more > 0 {
		line += " · " + m.locales.ForServer().Text(msgMoreIssues(more))
	}
	return line
}

// inline is outside text cut to n characters for the middle of a line.
func inline(s string, n int) string {
	return discordfmt.Inline(discordfmt.Truncate(discordfmt.Plain(s), n))
}
