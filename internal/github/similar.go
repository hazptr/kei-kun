package github

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/extmatch"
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
	r, _, err := s.configured(ctx, q, id)
	switch {
	case err != nil:
		return nil, core.Msg{}, err
	case r == nil:
		return nil, msgUnsearchedMissing(), nil
	case !r.inUse():
		return nil, msgUnsearchedFailing(), nil
	case r.backfilling():
		return nil, msgUnsearchedIndexing(), nil
	}
	return r, core.Msg{}, nil
}

// configured is repository id's row and record; nil for one not in the settings.
func (s *Similar) configured(ctx context.Context, q db.DBTX, id int64) (*repoRow, Repository, error) {
	rows, err := listRepos(ctx, q, s.guild)
	if err != nil {
		return nil, Repository{}, err
	}
	set := s.settings.Current()
	for i := range rows {
		if conf, ok := set.repository(rows[i].Repo); ok && rows[i].RepoID == id {
			return &rows[i], conf, nil
		}
	}
	return nil, Repository{}, nil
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
// a hint takes: the one given, those in the answer of the repository's form fields (named), else in its title, where an everyday
// word may read as a name. None while the repository's issues aren't tied to extensions.
func (s *Similar) sameExtension(repo string, l *filing.Look) (numbers []int32, named bool) {
	snap := s.issues.Current()
	pkgs, tied := s.answered(snap, repo, l.Body)
	if !tied {
		return nil, false
	}
	if l.Pkg != "" {
		return snap.Open(l.Pkg, repo), true
	}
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

// answered are the extensions of snap that body names in the answer of repository repo's form fields. tied is
// false while the repository's issues aren't tied to extensions.
func (s *Similar) answered(snap *extissues.Snapshot, repo, body string) (pkgs []string, tied bool) {
	set := s.settings.Current()
	conf, ok := set.repository(repo)
	if !ok || conf.Match != MatchOn {
		return nil, false
	}
	return snap.Find(formValue(body, conf.Labels())), true
}

// Extension implements filing.Index. Packages of one display name count as one extension. A name too short
// for the matcher is seen in a title that starts with it; one longer than a snapshot keeps isn't given.
func (s *Similar) Extension(ctx context.Context, q db.DBTX, l *filing.Look) (string, error) {
	r, _, err := s.indexed(ctx, q, l.Repo)
	if err != nil || r == nil {
		return "", err
	}
	snap := s.issues.Current()
	pkgs, _ := s.answered(snap, r.Repo, l.Body)
	if len(pkgs) == 0 {
		return "", nil
	}
	name, _ := snap.Name(pkgs[0])
	key, title := extmatch.Normalize(name), extmatch.Normalize(l.Title)
	same := func(pkg string) bool {
		n, _ := snap.Name(pkg)
		return extmatch.Normalize(n) == key
	}
	for _, p := range pkgs[1:] {
		if !same(p) {
			return "", nil
		}
	}
	if slices.ContainsFunc(snap.Find(l.Title), same) || strings.HasPrefix(title+" ", key+" ") {
		return "", nil
	}
	if utf8.RuneCountInString(name) > extissues.MaxName {
		return "", nil
	}
	return name, nil
}

// Fields implements filing.Index.
func (s *Similar) Fields(ctx context.Context, q db.DBTX, repo int64, headings []string) (extension, language int, err error) {
	r, conf, err := s.configured(ctx, q, repo)
	if err != nil || r == nil || conf.Match != MatchOn {
		return -1, -1, err
	}
	return fieldAmong(headings, conf.Labels()), fieldAmong(headings, conf.LanguageLabels()), nil
}

// Unsearched implements filing.Index.
func (s *Similar) Unsearched(ctx context.Context, q db.DBTX, repo int64) (core.Msg, error) {
	_, why, err := s.indexed(ctx, q, repo)
	return why, err
}
