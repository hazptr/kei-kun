package filing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/github/filing/internal/queries"
	"github.com/hazptr/kei-kun/internal/github/issueform"
	"github.com/hazptr/kei-kun/internal/secrets"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// What staff do about a filing (ADR 0026 §10): retry it, close its issue, remove its text. A request
// names a filing only, and the issue is the one stored with it, so none of them reaches an issue the bot
// didn't file.

const (
	// maxFilter bounds a filter's text: the longest a form's name is stored.
	maxFilter = 1000
	// maxFormNames bounds the forms the filter offers.
	maxFormNames = 200
)

// record is a filing with everything the bot keeps of it.
type record struct {
	filing
	repoID  int64
	form    string
	account int64
	// text is the issue's body without the mark; kept: it is still there.
	text      string
	kept      bool
	labels    []string
	mark      issueform.Mark
	finished  *time.Time
	retried   *time.Time
	retriedBy *snowflake.ID
	closed    *time.Time
	closedBy  *snowflake.ID
	comment   CommentState
	removed   *time.Time
	removedBy *snowflake.ID
}

// readFiling is filing number; false when there is none.
func readFiling(ctx context.Context, q db.DBTX, guild snowflake.ID, number int64) (record, bool, error) {
	r, err := queries.New().GetFiling(ctx, q, queries.GetFilingParams{GuildID: db.ID64(guild), Number: number})
	if errors.Is(err, pgx.ErrNoRows) {
		return record{}, false, nil
	}
	if err != nil {
		return record{}, false, fmt.Errorf("read filing: %w", err)
	}
	out := record{
		filing: filingRow(&queries.MemberFilingsRow{
			Number: r.Number, Repo: r.Repo, Title: r.Title, Status: r.Status, Reason: r.Reason, Issue: r.Issue, Dropped: r.Dropped,
			UserID: r.UserID, SubmittedAt: r.SubmittedAt,
		}),
		repoID: r.RepoID, form: r.Form, account: r.AccountID, labels: r.Labels, mark: issueform.Mark(r.Mark), finished: r.FinishedAt,
		retried: r.RetriedAt, retriedBy: idOf(r.RetriedBy), closed: r.ClosedAt, closedBy: idOf(r.ClosedBy), comment: CommentState(r.Comment),
		removed: r.RemovedAt, removedBy: idOf(r.RemovedBy),
	}
	if r.Body != nil {
		_, out.text, _ = strings.Cut(*r.Body, "\n")
		out.kept = true
	}
	return out, true, nil
}

func idOf(id *int64) *snowflake.ID {
	if id == nil {
		return nil
	}
	out := db.FromDB(*id)
	return &out
}

// refusedAction is an action that can't be done on a filing now.
func refusedAction(msg core.Msg) error {
	return &webapi.Error{Status: http.StatusConflict, Code: CodeRefused, Msg: msg}
}

func notFound() error { return &webapi.Error{Status: http.StatusNotFound, Code: webapi.CodeNotFound} }

// numberParam is the filing the path names.
func numberParam(r *http.Request) (int64, error) {
	n, err := strconv.ParseInt(r.PathValue("number"), 10, 64)
	if err != nil || n <= 0 {
		return 0, notFound()
	}
	return n, nil
}

// ownIssue is a filing's issue, just read and found to be the one the bot opened.
type ownIssue struct {
	*record

	token secrets.Value
	name  string // the repository's on GitHub now
	open  bool
}

// onIssue runs act on the issue of filing number, once it is certain that it is the one the account
// connected now opened for it: the repository by its ID, the author, and the mark in its first line. The
// connection can't change meanwhile, nor another action run.
func (s *Service) onIssue(ctx context.Context, number int64, act func(ctx context.Context, i *ownIssue) error) error {
	if s.inShadow {
		return refusedAction(msgShadow())
	}
	release, err := hold(ctx, s.changing)
	if err != nil {
		return err
	}
	defer release()
	f, ok, err := readFiling(ctx, s.Pool, s.GuildID, number)
	switch {
	case err != nil:
		return err
	case !ok:
		return notFound()
	case f.status != statusFiled:
		return refusedAction(msgNoIssue())
	case f.removed != nil:
		return refusedAction(msgRemovedAlready())
	}
	a, tok, err := s.working(ctx)
	if err != nil {
		return err
	}
	i, err := s.ownIssue(ctx, tok, &a, &f)
	if err == nil {
		err = act(ctx, i)
	}
	return s.actionError(ctx, &a, err)
}

// ownIssue reads f's issue and refuses one that isn't, or can't be told to be, the bot's.
func (s *Service) ownIssue(ctx context.Context, tok secrets.Value, a *account, f *record) (*ownIssue, error) {
	if f.account != a.id {
		return nil, refusedAction(msgOtherAccount())
	}
	t, ok, err := s.targetOf(ctx, s.Pool, f.repoID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, refusedAction(msgOtherRepository())
	}
	got, err := s.inspectOne(ctx, tok, wanted{name: t.name, id: t.id})
	if err != nil {
		return nil, err
	}
	if got.problem != "" {
		return nil, refusedAction(got.problem.msg())
	}
	w, err := s.Client.issue(ctx, tok, got.name, f.issue)
	if isStatus(err, http.StatusMovedPermanently, http.StatusNotFound, http.StatusGone) {
		return nil, refusedAction(msgIssueGone())
	}
	if err != nil {
		return nil, err
	}
	if !w.is(&sought{account: f.account, mark: f.mark}) || w.Number != int64(f.issue) {
		return nil, refusedAction(msgIssueChanged())
	}
	return &ownIssue{record: f, token: tok, name: got.name, open: w.State != issueClosed}, nil
}

// actionError turns GitHub's refusals of an action into the viewer's.
func (s *Service) actionError(ctx context.Context, a *account, err error) error {
	if err == nil {
		return nil
	}
	if se, ok := errors.AsType[*statusError](err); ok && se.code >= http.StatusMultipleChoices && se.code < http.StatusInternalServerError &&
		se.code != http.StatusRequestTimeout {
		s.Log.WarnContext(ctx, "github refused to change an issue", slog.Any("err", err))
		return refusedAction(msgIssueRefused())
	}
	return s.refusedToken(ctx, a, err)
}

// closeIssue closes filing number's issue as not planned, then posts comment. The issue is closed first,
// and the comment is stored as unclear before it is sent: whatever becomes of it, it is never sent twice.
func (s *Service) closeIssue(ctx context.Context, by snowflake.ID, number int64, comment string) error {
	body, err := issueform.Comment(number, comment)
	if err != nil {
		return badRequest(webapi.MsgBadText(MaxComment))
	}
	return s.onIssue(ctx, number, func(ctx context.Context, i *ownIssue) error {
		if i.closed != nil {
			return refusedAction(msgClosedAlready())
		}
		if i.open {
			err := s.Client.edit(ctx, i.token, i.name, i.issue, &issueEdit{State: issueClosed, Reason: issueNotPlanned})
			if err != nil {
				return err
			}
		}
		state := CommentStateNone
		if body != "" {
			state = CommentStateUnclear
		}
		_, err := queries.New().CloseFiling(ctx, s.Pool, queries.CloseFilingParams{
			GuildID: db.ID64(s.GuildID), Number: number, Comment: string(state), Now: s.stamp(), ClosedBy: db.ID64(by),
		})
		if err != nil {
			return fmt.Errorf("store closed issue: %w", err)
		}
		if body == "" {
			return nil
		}
		return s.sendComment(ctx, i, body)
	})
}

// sendComment posts body under i and stores whether it arrived. The issue is closed by then, so what
// goes wrong is the comment's state and no error.
func (s *Service) sendComment(ctx context.Context, i *ownIssue, body string) error {
	err := s.Client.comment(ctx, i.token, i.name, i.issue, body)
	state := CommentStateSent
	if err != nil {
		s.Log.WarnContext(ctx, "comment on a closed issue", slog.Int64("filing", i.number), slog.Any("err", err))
		se, answered := errors.AsType[*statusError](err)
		_, limited := errors.AsType[*limitError](err)
		if !limited && !errors.Is(err, errRejected) && (!answered || se.code >= http.StatusInternalServerError || se.code == http.StatusRequestTimeout) {
			return nil // unclear, as stored
		}
		state = CommentStateFailed
	}
	err = queries.New().SetComment(ctx, s.Pool, queries.SetCommentParams{GuildID: db.ID64(s.GuildID), Number: i.number, Comment: string(state)})
	if err != nil {
		return fmt.Errorf("store comment's state: %w", err)
	}
	return nil
}

// removeText replaces filing number's issue on GitHub, closed with it, and drops its text here.
func (s *Service) removeText(ctx context.Context, by snowflake.ID, number int64) error {
	return s.onIssue(ctx, number, func(ctx context.Context, i *ownIssue) error {
		blank := issueform.Removed(number, i.mark)
		in := &issueEdit{Title: blank.Title, Body: blank.Body}
		if i.open {
			in.State, in.Reason = issueClosed, issueNotPlanned
		}
		if err := s.Client.edit(ctx, i.token, i.name, i.issue, in); err != nil {
			return err
		}
		_, err := queries.New().RemoveFiling(ctx, s.Pool, queries.RemoveFilingParams{
			GuildID: db.ID64(s.GuildID), Number: number, Title: blank.Title, Now: s.stamp(), RemovedBy: db.ID64(by),
		})
		if err != nil {
			return fmt.Errorf("store removed text: %w", err)
		}
		return nil
	})
}

// retry has the failed filing number sent again, by the account connected now. One whose issue may exist
// is looked for first, as after a request without a clear answer.
func (s *Service) retry(ctx context.Context, by snowflake.ID, number int64) error {
	if s.inShadow {
		return refusedAction(msgShadow())
	}
	err := s.inTx(ctx, func(q db.DBTX) error {
		if err := lockFilings(ctx, q, s.GuildID); err != nil {
			return err
		}
		a, err := s.retries(ctx, q, number)
		if err != nil {
			return err
		}
		_, err = queries.New().RetryFiling(ctx, q, queries.RetryFilingParams{
			GuildID: db.ID64(s.GuildID), Number: number, AccountID: a.id, Now: s.stamp(), RetriedBy: db.ID64(by),
		})
		if err != nil {
			return fmt.Errorf("retry filing: %w", err)
		}
		return nil
	})
	if err == nil {
		s.kickSend()
	}
	return err
}

// retries is the account that would send filing number again, or why it can't be.
func (s *Service) retries(ctx context.Context, q db.DBTX, number int64) (account, error) {
	f, ok, err := readFiling(ctx, q, s.GuildID, number)
	switch {
	case err != nil:
		return account{}, err
	case !ok:
		return account{}, notFound()
	case f.status != statusFailed:
		return account{}, refusedAction(msgNotFailed())
	case !f.kept:
		return account{}, refusedAction(msgTextGone())
	}
	again, err := queries.New().SameTextFiled(ctx, q, queries.SameTextFiledParams{
		GuildID: db.ID64(s.GuildID), Number: number, Since: s.stamp().Add(-repeatFor),
	})
	if err != nil {
		return account{}, fmt.Errorf("look for the same text: %w", err)
	}
	if again {
		return account{}, refusedAction(msgFiledAgain())
	}
	waits, err := countOpen(ctx, q, s.GuildID)
	if err != nil {
		return account{}, err
	}
	if waits.count >= maxWaiting {
		return account{}, refusedAction(msgFull())
	}
	a, ok, err := readAccount(ctx, q, s.GuildID)
	if err == nil && !ok {
		err = errNotConnected
	}
	return a, err
}

func (s *Service) postRetry(r *http.Request, _ struct{}) (Filing, error) {
	n, err := numberParam(r)
	if err != nil {
		return Filing{}, err
	}
	if err := s.retry(r.Context(), webapi.ViewerOf(r).UserID, n); err != nil {
		return Filing{}, s.viewerError(r, err)
	}
	s.audit(r, msgAuditRetry(filingName(n)))
	return s.wireFiling(r, n)
}

func (s *Service) postClose(w http.ResponseWriter, r *http.Request) {
	var in CloseFiling
	if err := webapi.Decode(r.Body, &in); err != nil {
		s.writeError(w, r, err)
		return
	}
	if utf8.RuneCountInString(in.Comment) > MaxComment {
		s.writeError(w, r, badRequest(webapi.MsgBadText(MaxComment)))
		return
	}
	s.act(w, r, msgAuditClose, func(ctx context.Context, by snowflake.ID, n int64) error { return s.closeIssue(ctx, by, n, in.Comment) })
}

func (s *Service) postRemove(w http.ResponseWriter, r *http.Request) {
	var in struct{}
	if err := webapi.Decode(r.Body, &in); err != nil {
		s.writeError(w, r, err)
		return
	}
	s.act(w, r, msgAuditRemove, s.removeText)
}

// act answers an action on the filing the path names. A page closed halfway doesn't cut it short: what
// GitHub did has to be stored.
func (s *Service) act(w http.ResponseWriter, r *http.Request, summary func(filing string) core.Msg,
	do func(ctx context.Context, by snowflake.ID, number int64) error,
) {
	n, err := numberParam(r)
	if err == nil {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), askTimeout)
		defer cancel()
		err = do(ctx, webapi.ViewerOf(r).UserID, n)
	}
	if err == nil {
		s.audit(r, summary(filingName(n)))
	}
	s.answer(w, r, func() (any, error) {
		if err != nil {
			return nil, err
		}
		return s.wireFiling(r, n)
	})
}
