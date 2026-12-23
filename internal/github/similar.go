package github

import (
	"context"
	"fmt"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/github/filing"
	"github.com/hazptr/kei-kun/internal/github/internal/queries"
)

// Similar finds likely duplicates of an issue in the index, for filing (ADR 0026 §7).
type Similar struct {
	settings core.Source[Settings]
	guild    snowflake.ID
	token    string
}

var _ filing.Index = (*Similar)(nil)

// NewSimilar returns the search over what the module indexes with token ("" indexes nothing).
func NewSimilar(settings core.Source[Settings], guild snowflake.ID, token string) *Similar {
	return &Similar{settings: settings, guild: guild, token: token}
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
func (s *Similar) Similar(ctx context.Context, q db.DBTX, repo int64, title string, closedAfter time.Time, limit int,
) (found []filing.Duplicate, searched bool, err error) {
	r, _, err := s.indexed(ctx, q, repo)
	if err != nil || r == nil {
		return nil, false, err
	}
	rows, err := queries.New().SimilarItems(ctx, q, queries.SimilarItemsParams{
		GuildID: db.ID64(s.guild), Repo: r.Repo, Title: title, ClosedAfter: closedAfter, MaxRows: clamp32(limit),
	})
	if err != nil {
		return nil, false, fmt.Errorf("search %s for duplicates: %w", r.Repo, err)
	}
	found = make([]filing.Duplicate, len(rows))
	for i, it := range rows {
		found[i] = filing.Duplicate{Number: int(it.Number), Title: it.Title, Closed: it.State == stateClosed}
	}
	return found, true, nil
}

// Unsearched implements filing.Index.
func (s *Similar) Unsearched(ctx context.Context, q db.DBTX, repo int64) (core.Msg, error) {
	_, why, err := s.indexed(ctx, q, repo)
	return why, err
}
