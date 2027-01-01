package filing

import (
	"fmt"
	"net/http"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/github/filing/internal/queries"
	"github.com/hazptr/kei-kun/internal/githubapi/ghhttp"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The Issues page's reads (ADR 0026 §13).

// statusesOf are the statuses that st shows; nil for none.
func statusesOf(st Stage) []string {
	switch st {
	case StageWaiting:
		return []string{string(statusQueued), string(statusSending), string(statusUnclear)}
	case StageFiled:
		return []string{string(statusFiled)}
	case StageFailed:
		return []string{string(statusFailed), string(statusExpired), string(statusRejected)}
	}
	return nil
}

// wireRow is f in the list; closed and removed are staff's.
func wireRow(pr *i18n.Printer, f *filing, form string, closed, removed bool) Entry {
	out := Entry{
		Number: f.number, UserID: f.user, Repo: f.repo, Form: form, Title: f.title, SubmittedAt: f.submitted, Closed: closed, Removed: removed,
	}
	switch {
	case f.status == statusFiled:
		out.State, out.Issue, out.URL = StageFiled, &f.issue, ghhttp.IssueURL(f.repo, f.issue)
		return out
	case f.status.ended():
		out.State = StageFailed
	default:
		out.State = StageWaiting
	}
	out.Problem = pr.Text(outcome(f))
	return out
}

// outcome says where f is, which isn't filed, as staff read it.
func outcome(f *filing) core.Msg {
	switch {
	case f.status == statusExpired:
		return msgResultExpired()
	case f.status.ended():
		return msgResultFailed(f.reason.msg())
	case f.status == statusUnclear:
		return msgResultWaiting(reasonChecking.msg())
	case f.status == statusQueued && f.reason != "":
		return msgResultWaiting(f.reason.msg())
	}
	return msgResultSending()
}

// filingFilter reads the list's filters.
func filingFilter(r *http.Request, ask *queries.FilingPageParams) error {
	st, ok, err := filter(r, "state")
	if err != nil {
		return err
	}
	if ok {
		if ask.Statuses = statusesOf(Stage(st)); ask.Statuses == nil {
			return webapi.BadParam("state")
		}
	}
	if ask.UserID, err = idFilter(r, "member"); err != nil {
		return err
	}
	form, ok, err := filter(r, "form")
	if ok {
		ask.Form = &form
	}
	return err
}

func (s *Service) getFilings(r *http.Request) (Filings, error) {
	out := Filings{Items: []Entry{}}
	if err := webapi.Params(r, "state", "member", "form", "before", "limit"); err != nil {
		return out, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	limit, err := webapi.Limit(r)
	if err != nil {
		return out, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	ask := queries.FilingPageParams{GuildID: db.ID64(s.GuildID), MaxRows: int32(limit) + 1} //nolint:gosec // at most webapi.MaxLimit
	if ferr := filingFilter(r, &ask); ferr != nil {
		return out, ferr
	}
	if c := r.URL.Query().Get("before"); c != "" {
		var at int64
		if derr := webapi.DecodeCursor(c, &at); derr != nil {
			return out, derr //nolint:wrapcheck // a *webapi.Error for the viewer
		}
		ask.Before = &at
	}
	var rows []queries.FilingPageRow
	ctx := r.Context()
	err = db.Read(ctx, s.Pool, func(q db.DBTX) error {
		var rerr error
		if rows, rerr = queries.New().FilingPage(ctx, q, ask); rerr != nil {
			return fmt.Errorf("list filings: %w", rerr)
		}
		out.Forms, rerr = queries.New().FilingForms(ctx, q, queries.FilingFormsParams{GuildID: ask.GuildID, MaxRows: maxFormNames})
		if rerr != nil {
			return fmt.Errorf("list filings' forms: %w", rerr)
		}
		return nil
	})
	if err != nil {
		return out, err
	}
	if len(rows) > limit {
		rows = rows[:limit]
		out.Next = webapi.Cursor(rows[limit-1].Number)
	}
	pr := s.Locales.ForRequest(r)
	ids := make([]snowflake.ID, len(rows))
	for i := range rows {
		f := &rows[i]
		row := filingRow(&queries.MemberFilingsRow{
			Number: f.Number, Repo: f.Repo, Title: f.Title, Status: f.Status, Reason: f.Reason, Issue: f.Issue, UserID: f.UserID, SubmittedAt: f.SubmittedAt,
		})
		out.Items = append(out.Items, wireRow(pr, &row, f.Form, f.ClosedAt != nil, f.RemovedAt != nil))
		ids[i] = row.user
	}
	out.Forms = some(out.Forms)
	out.People = s.People.Resolve(ctx, ids, nil)
	return out, nil
}

func (s *Service) getFiling(r *http.Request) (Filing, error) {
	n, err := webapi.PathNumber(r, "number")
	if err != nil {
		return Filing{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	return s.wireFiling(r, n)
}

// wireFiling is filing number for the viewer of r.
func (s *Service) wireFiling(r *http.Request, number int64) (Filing, error) {
	f, ok, err := readFiling(r.Context(), s.Pool, s.GuildID, number)
	if err != nil {
		return Filing{}, err
	}
	if !ok {
		return Filing{}, webapi.NotFound()
	}
	out := Filing{
		Entry: wireRow(s.Locales.ForRequest(r), &f.filing, f.form, f.closed != nil, f.removed != nil),
		Text:  f.text, Labels: f.labels, Unlabelled: f.dropped, FinishedAt: f.finished, RetriedAt: f.retried, RetriedBy: f.retriedBy,
		ClosedAt: f.closed, ClosedBy: f.closedBy, Comment: f.comment, RemovedAt: f.removed, RemovedBy: f.removedBy,
		Actions: s.actions(&f),
	}
	ids := []snowflake.ID{f.user}
	for _, id := range []*snowflake.ID{f.retriedBy, f.closedBy, f.removedBy} {
		if id != nil {
			ids = append(ids, *id)
		}
	}
	out.People = s.People.Resolve(r.Context(), ids, nil)
	return out, nil
}

// actions are what staff can do with f.
func (s *Service) actions(f *record) []string {
	out := []string{}
	if s.inShadow {
		return out
	}
	if f.status == statusFailed && f.kept {
		out = append(out, ActionRetry)
	}
	if f.status == statusFiled && f.closed == nil {
		out = append(out, ActionClose)
	}
	if f.status == statusFiled && f.removed == nil {
		out = append(out, ActionRemove)
	}
	return out
}
