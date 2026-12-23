package filing

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/github/issueform"
	"github.com/hazptr/kei-kun/internal/secrets"
)

const (
	// maxFiles and maxFile bound the forms kept of a repository.
	maxFiles = 50
	maxFile  = 64 << 10
)

// Where a target's forms are from (github_filing_targets.forms_source).
const (
	sourceRepo  = "repo"
	sourceOwner = "owner" // the owner's .github repository
)

// ownerRepo is the repository an owner's default files are in.
const ownerRepo = ".github"

// errTooLarge is a form file over maxFile, kept without its text.
var errTooLarge = errors.New("form file too large")

// syncForms reads the forms of the available targets. A target GitHub doesn't answer for keeps its
// last copy, and the others are read; the first such error is returned.
func (s *Service) syncForms(ctx context.Context, a *account) error {
	release, err := hold(ctx, s.reading)
	if err != nil {
		return err
	}
	defer release()
	tok, err := s.token(ctx, a)
	if err != nil {
		return err
	}
	ts, err := listTargets(ctx, s.Pool, s.GuildID)
	if err != nil {
		return err
	}
	var first error
	for i := range ts {
		if ts[i].problem != "" {
			continue
		}
		err := s.syncTarget(ctx, tok, &ts[i])
		if err == nil || isGitHub(err) {
			s.noteRead(ts[i].id, err)
		}
		_, limited := errors.AsType[*limitError](err)
		switch {
		case err == nil:
			continue
		case isRepository(err): // that one's alone, noted above
			s.Log.WarnContext(ctx, "read issue forms", slog.String("repository", ts[i].name), slog.Any("err", err))
		case !isGitHub(err) || limited || ctx.Err() != nil:
			return errors.Join(err, s.parseForms(ctx))
		case first == nil:
			first = err
		}
	}
	return errors.Join(first, s.parseForms(ctx))
}

// noteRead keeps how the last read of target id's forms went.
func (s *Service) noteRead(id int64, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		delete(s.reads, id)
		return
	}
	s.reads[id] = readFailure{err: err, times: s.reads[id].times + 1}
}

// forgetReads drops every failed read: another connection may do better.
func (s *Service) forgetReads() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.reads)
	clear(s.silent)
}

// noteTarget keeps whether GitHub answered for target id; nil: it did.
func (s *Service) noteTarget(id int64, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		delete(s.silent, id)
		return
	}
	s.silent[id] = readFailure{err: err, times: s.silent[id].times + 1, again: s.Now().Add(retryEvery)}
}

// silence is why GitHub didn't answer for target id last time; false when it did.
func (s *Service) silence(id int64) (readFailure, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.silent[id]
	return f, ok
}

// readFailed is why t's forms couldn't be read last time; false when they were, or while t's own
// problem says why they aren't.
func (s *Service) readFailed(t *target) (readFailure, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.reads[t.id]
	return f, ok && t.problem == ""
}

// readMsg says why a target's forms couldn't be read.
func readMsg(err error) core.Msg {
	_, limited := errors.AsType[*limitError](err)
	switch {
	case limited:
		return msgReadLimited()
	case isStatus(err, http.StatusForbidden):
		return msgReadForbidden()
	case errors.Is(err, errResponse):
		return msgReadUnreadable()
	default:
		return msgReadUnavailable()
	}
}

// listing is a template directory as listed.
type listing struct {
	root, source string
	files        []file
	tag          string
	fresh        bool
}

// list lists t's template directory, or its owner's where t has none, as GitHub does.
func (s *Service) list(ctx context.Context, tok secrets.Value, t *target) (listing, error) {
	tag := func(source string) string {
		if t.formsSource == source {
			return t.formsTag
		}
		return ""
	}
	l := listing{root: idPath(t.id), source: sourceRepo}
	var err error
	l.files, l.tag, l.fresh, err = s.Client.templates(ctx, tok, l.root, tag(sourceRepo))
	if err != nil && !isStatus(err, http.StatusNotFound) {
		return listing{}, err
	}
	owner, name, _ := strings.Cut(t.name, "/")
	if (err == nil && (!l.fresh || len(l.files) > 0)) || strings.EqualFold(name, ownerRepo) {
		if err != nil {
			l.fresh = true // no directory: no forms
		}
		return l, nil
	}
	l = listing{root: "/repos/" + owner + "/" + ownerRepo, source: sourceOwner}
	l.files, l.tag, l.fresh, err = s.Client.templates(ctx, tok, l.root, tag(sourceOwner))
	if isStatus(err, http.StatusNotFound, http.StatusMovedPermanently) {
		l.fresh = true
		return l, nil
	}
	return l, err
}

// syncTarget reads t's forms: the files whose hash changed.
func (s *Service) syncTarget(ctx context.Context, tok secrets.Value, t *target) error {
	l, err := s.list(ctx, tok, t)
	if err != nil {
		return err
	}
	if !l.fresh {
		return setTargetForms(ctx, s.Pool, s.GuildID, t.id, l.source, l.tag, s.stamp())
	}
	files := formFiles(l.files)
	changed, err := s.changedForms(ctx, tok, t.id, l.root, files)
	if err != nil {
		return err
	}
	return s.inTx(ctx, func(q db.DBTX) error {
		if ok, err := lockTarget(ctx, q, s.GuildID, t.id); err != nil || !ok {
			return err
		}
		for i := range changed {
			if err := putForm(ctx, q, s.GuildID, &changed[i].formRow, changed[i].body); err != nil {
				return err
			}
		}
		keep := make([]string, len(files))
		for i := range files {
			keep[i] = files[i].Name
		}
		if err := deleteOtherForms(ctx, q, s.GuildID, t.id, keep); err != nil {
			return err
		}
		return setTargetForms(ctx, q, s.GuildID, t.id, l.source, l.tag, s.stamp())
	})
}

// readForm is a form file as read.
type readForm struct {
	formRow
	body string // "" for a file over maxFile
}

// changedForms reads the files whose stored copy has another hash.
func (s *Service) changedForms(ctx context.Context, tok secrets.Value, id int64, root string, files []file) ([]readForm, error) {
	have, err := listForms(ctx, s.Pool, s.GuildID)
	if err != nil {
		return nil, err
	}
	var out []readForm
	for _, f := range files {
		r := readForm{formRow: formRow{repo: id, file: f.Name, sha: f.SHA, size: f.Size}}
		if slices.Contains(have, r.formRow) {
			continue
		}
		if f.Size <= maxFile {
			body, err := s.Client.blob(ctx, tok, root, f.SHA)
			if err != nil {
				return nil, err
			}
			r.body = storable(body)
		}
		out = append(out, r)
	}
	return out, nil
}

// formFiles are the issue forms among files, by name, at most maxFiles.
func formFiles(files []file) []file {
	var out []file
	for _, f := range files {
		if f.Type == "file" && isForm(f.Name) {
			out = append(out, f)
		}
	}
	slices.SortFunc(out, func(a, b file) int { return cmp.Compare(a.Name, b.Name) })
	return out[:min(len(out), maxFiles)]
}

// storable is s as PostgreSQL takes it: valid UTF-8 without NUL.
func storable(s string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\x00", "\uFFFD")
}

// parsed is a stored form, read: its name, or why it can't be offered.
type parsed struct {
	formRow
	url  string
	name string
	err  error // an *issueform.Problem or errTooLarge; nil: it can be offered
}

// parseForms reads the stored forms into memory: names and problems, not their texts. One that is
// there already isn't read again.
func (s *Service) parseForms(ctx context.Context) error {
	ts, err := listTargets(ctx, s.Pool, s.GuildID)
	if err != nil {
		return err
	}
	rows, err := listForms(ctx, s.Pool, s.GuildID)
	if err != nil {
		return err
	}
	have := s.parsedForms()
	out := make([]parsed, 0, len(rows))
	for _, r := range rows {
		i := slices.IndexFunc(ts, func(t target) bool { return t.id == r.repo })
		if i < 0 {
			continue // the target went between the two reads
		}
		p := parsed{formRow: r, url: formURL(&ts[i], r.file)}
		if n := slices.IndexFunc(have, func(h parsed) bool { return h.formRow == r && h.url == p.url }); n >= 0 {
			out = append(out, have[n])
			continue
		}
		body, ok, err := formBody(ctx, s.Pool, s.GuildID, r.repo, r.file)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		p.name, p.err = parseForm(body, p.url, r.size)
		out = append(out, p)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.forms = out
	return nil
}

func (s *Service) parsedForms() []parsed {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.forms // replaced whole, never changed
}

func parseForm(body, page string, size int) (name string, err error) {
	if size > maxFile {
		return "", errTooLarge
	}
	f, err := issueform.Parse(body)
	if err != nil {
		return "", err //nolint:wrapcheck // a *Problem, read by formMsg
	}
	_, err = f.Pages(page)
	return f.Name, err //nolint:wrapcheck // a *Problem, read by formMsg
}

// formURL is a form's page on GitHub.
func formURL(t *target, name string) string {
	repo := t.name
	if t.formsSource == sourceOwner {
		owner, _, _ := strings.Cut(t.name, "/")
		repo = owner + "/" + ownerRepo
	}
	return "https://github.com/" + repo + "/blob/HEAD/.github/ISSUE_TEMPLATE/" + url.PathEscape(name)
}

// formMsg says why a form can't be offered.
func formMsg(err error) core.Msg {
	if errors.Is(err, errTooLarge) {
		return msgFormTooLarge()
	}
	p, ok := errors.AsType[*issueform.Problem](err)
	if !ok {
		return msgFormInvalid()
	}
	switch p.Kind {
	case issueform.UnknownType:
		return msgFormUnknownType(p.Name)
	case issueform.RequiredUpload:
		return msgFormRequiredUpload(p.Name)
	case issueform.OptionsTooLong:
		return msgFormOptionsTooLong(p.Name)
	case issueform.TooManyOptions:
		return msgFormTooManyOptions(issueform.MaxOptions, p.Name)
	case issueform.TextTooLong:
		return msgFormTextTooLong(p.Name)
	case issueform.TooManyElements:
		return msgFormTooManyElements(issueform.MaxElements)
	case issueform.TooManyPages:
		return msgFormTooManyPages(issueform.MaxPages)
	default:
		return msgFormInvalid()
	}
}

// oldestRead is when the target read longest ago was; zero while one never was.
func oldestRead(ts []target) time.Time {
	var oldest time.Time
	for i := range ts {
		if ts[i].problem != "" {
			continue // not read while it is unavailable
		}
		if ts[i].formsRead.IsZero() {
			return time.Time{}
		}
		if oldest.IsZero() || ts[i].formsRead.Before(oldest) {
			oldest = ts[i].formsRead
		}
	}
	return oldest
}
