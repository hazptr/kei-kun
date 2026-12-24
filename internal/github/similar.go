package github

import (
	"context"
	"fmt"
	"slices"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/github/filing"
	"github.com/hazptr/kei-kun/internal/github/internal/queries"
)

// Similar finds likely duplicates of an issue in the index, for filing (ADR 0026 §7).
type Similar struct {
	settings core.Source[Settings]
	issues   *extissues.Service
	guild    snowflake.ID
	token    string
}

var _ filing.Index = (*Similar)(nil)

// NewSimilar returns the search over what the module indexes with token ("" indexes nothing) and
// publishes to issues.
func NewSimilar(settings core.Source[Settings], issues *extissues.Service, guild snowflake.ID, token string) *Similar {
	return &Similar{settings: settings, issues: issues, guild: guild, token: token}
}

// indexed is repository id's row, or why its issues can't be searched.
func (s *Similar) indexed(ctx context.Context, q db.DBTX, id int64) (*repoRow, core.Msg, error) {
	if s.token == "" {
		return nil, msgUnsearchedToken(), nil
	}
	rows, err := listRepos(ctx, q, s.guild)
	if err != nil {
		return nil, core.Msg{}, err
	}
	set := s.settings.Current()
	for i := range rows {
		r := &rows[i]
		if r.RepoID != id || !isConfigured(configured(&set), r.Repo) {
			continue
		}
		switch {
		case !inUse(r):
			return nil, msgUnsearchedFailing(), nil
		case r.backfilling():
			return nil, msgUnsearchedIndexing(), nil
		}
		return r, core.Msg{}, nil
	}
	return nil, msgUnsearchedMissing(), nil
}

// Similar implements filing.Index.
func (s *Similar) Similar(ctx context.Context, q db.DBTX, l *filing.Look) (found []filing.Duplicate, searched bool, err error) {
	r, _, err := s.indexed(ctx, q, l.Repo)
	if err != nil || r == nil {
		return nil, false, err
	}
	same, named := s.sameExtension(r.Repo, l)
	rows, err := queries.New().SimilarItems(ctx, q, queries.SimilarItemsParams{
		GuildID: db.ID64(s.guild), Repo: r.Repo, Title: l.Title, ClosedAfter: l.ClosedAfter, Same: same, SameFirst: named, MaxRows: clamp32(l.Limit),
	})
	if err != nil {
		return nil, false, fmt.Errorf("search %s for duplicates: %w", r.Repo, err)
	}
	found = make([]filing.Duplicate, len(rows))
	for i, it := range rows {
		found[i] = filing.Duplicate{Number: int(it.Number), Title: it.Title, Closed: it.State == stateClosed, Reason: it.StateReason}
	}
	return found, true, nil
}

// sameExtension are the open issues of repository repo about the extensions the issue l names, as many as
// a hint takes: in the answer of the repository's form fields (named), else in its title, where an everyday
// word may read as a name. None while the repository's issues aren't tied to extensions.
func (s *Similar) sameExtension(repo string, l *filing.Look) (numbers []int32, named bool) {
	set, snap := s.settings.Current(), s.issues.Current()
	i := slices.IndexFunc(set.Repositories, func(c Repository) bool { return c.Repo == repo && c.Match == MatchOn })
	if i < 0 {
		return nil, false
	}
	pkgs := snap.Find(formValue(l.Body, set.Repositories[i].Labels()))
	named = len(pkgs) > 0 && len(pkgs) <= maxHintExtensions
	if !named {
		if pkgs = snap.Find(l.Title); len(pkgs) > maxHintExtensions {
			return nil, false
		}
	}
	for _, p := range pkgs {
		numbers = append(numbers, snap.Open(p, repo)...)
	}
	return numbers, named
}

// Unsearched implements filing.Index.
func (s *Similar) Unsearched(ctx context.Context, q db.DBTX, repo int64) (core.Msg, error) {
	_, why, err := s.indexed(ctx, q, repo)
	return why, err
}
