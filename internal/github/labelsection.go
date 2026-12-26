package github

import (
	"net/http"
	"strings"

	"golang.org/x/text/cases"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// maxOfferedLabels is the labels GET /labels lists of a repository.
const maxOfferedLabels = 200

// listLabels answers GET /labels.
func (m *Module) listLabels(r *http.Request) (Labels, error) {
	if err := webapi.Params(r); err != nil {
		return Labels{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	ctx := r.Context()
	out := Labels{Repositories: []RepositoryLabels{}}
	err := db.Read(ctx, m.pool, func(q db.DBTX) error {
		rows, err := listRepos(ctx, q, m.guild)
		if err != nil {
			return err
		}
		for i := range rows {
			labels, err := issueLabels(ctx, q, m.guild, rows[i].Repo)
			if err != nil {
				return err
			}
			out.Repositories = append(out.Repositories, RepositoryLabels{Repo: rows[i].Repo, Labels: offeredLabels(labels)})
		}
		return nil
	})
	return out, err
}

// offeredLabels are those of labels a label setting can hold, each spelling folded alike once, the first
// maxOfferedLabels.
func offeredLabels(labels []string) []string {
	out := make([]string, 0, min(len(labels), maxOfferedLabels))
	caser, seen := cases.Fold(), map[string]bool{}
	for _, l := range labels {
		if len(out) == maxOfferedLabels {
			break
		}
		l = strings.TrimSpace(l)
		if folded := foldLabel(caser, l); l != "" && !seen[folded] && checkLabels(fieldSkipLabels, l, 1, maxIssueLabel) == nil {
			seen[folded] = true
			out = append(out, l)
		}
	}
	return out
}
