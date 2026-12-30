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
	"github.com/hazptr/kei-kun/internal/extmatch"
	"github.com/hazptr/kei-kun/internal/extstatus"
	"github.com/hazptr/kei-kun/internal/imagetext"
	"github.com/hazptr/kei-kun/internal/reply"
)

// What stands under an answer about the extension a message names: with Show extension a line with its name,
// its version and the open issue updated last (ADR 0028 §6), and its status update (ADR 0044 §4).

const (
	// tellAgain is how long a member told of an update, by a hint or here, isn't told again under an answer. The
	// hints' own wait is a setting of theirs; this is its default.
	tellAgain     = 6 * time.Hour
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

// about is the one extension a message or an image names; zero for none or several: none is picked as the
// likelier one.
type about struct {
	pkg    string // a listed one
	name   string // as shown
	update string // the status update about it, "" for none
}

// typedAbout is what a message with content is about.
func (m *Module) typedAbout(content string) about {
	updates := m.updates.Current()
	return only(updates, updates.Find(m.issues.Current(), extmatch.SkipText(content)), content)
}

// screenAbout is what an image of lines is about, posted with content.
func (m *Module) screenAbout(content string, lines []imagetext.Line) about {
	updates := m.updates.Current()
	return only(updates, updates.Screen(m.issues.Current(), lineTexts(lines)), content)
}

// only is the one of named. A message with content that links to the status channel is told of no update.
func only(updates *extstatus.Snapshot, named []extstatus.Named, content string) about {
	if len(named) != 1 {
		return about{}
	}
	n := &named[0]
	of := about{name: n.Name}
	if n.Listed {
		of.pkg = n.Pkgs[0]
	}
	if n.Update != nil && !updates.PointedAt(content) {
		of.update = n.Update.ID
	}
	return of
}

// updateText is the end of an answer about of: the short answer of its status update and the link to it, while
// that is up. Links show no preview.
func (m *Module) updateText(of about) string {
	u, ok := m.updates.Current().Get(of.update)
	if !ok {
		return ""
	}
	text := m.locales.ForServer().Text
	return "**" + text(extstatus.Title(inline(of.name, maxExtName))) + "**\n" + reply.WrapLinks(u.Text(text))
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
