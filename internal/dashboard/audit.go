package dashboard

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// auditRequest writes the audit row of a state-changing request once its status is known:
// who (the session's user, or the gate's viewer), how (the web or the CLI), method, route pattern, section, the final
// status (refusals once the session passed CSRF and the rate limit, and failures too; 500 for
// a handler that panicked, 499 when nothing was written because the client went away) and the
// handler's summary, and logs it at info. A request no user can be named for (signed out) has
// no row.
func (d *Dashboard) auditRequest(r *http.Request, section, summary string, completed bool) {
	st := stateOf(r)
	if st.userID == 0 {
		return
	}
	status := http.StatusInternalServerError
	switch {
	case !completed:
	case st.w.status != 0:
		status = st.w.status
	case r.Context().Err() != nil: // nothing written: the client went away or the deadline passed unanswered
		status = statusClientClosed
	default:
		status = http.StatusOK
	}
	d.log.InfoContext(r.Context(), "api change", slog.String("request_id", st.id),
		slog.String("user_id", st.userID.String()), slog.String("method", r.Method), slog.String("route", st.route),
		slog.Int("status", status))
	d.audit(r.Context(), auditEntry{
		userID: st.userID, via: st.via, method: r.Method, route: st.route, section: section, status: status,
		summary: summary, at: d.now(),
	})
}

// serverText renders m in the server's locale: an audit summary, which its row keeps as written
// (ADR 0007 §1).
func (d *Dashboard) serverText(m core.Msg) string { return d.locales.ForServer().Text(m) }

// audit writes e on a short context of its own, after the response is decided. A failed write
// is logged at error and turns the health row Degraded for problemWindow; it never changes the
// response.
func (d *Dashboard) audit(ctx context.Context, e auditEntry) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ownWriteTimeout)
	defer cancel()
	if err := d.store.insertAudit(ctx, e); err != nil {
		d.noteProblem(&d.auditFailedAt)
		d.log.ErrorContext(ctx, "audit write failed", slog.String("user_id", e.userID.String()),
			slog.String("method", e.method), slog.String("route", e.route), slog.Int("status", e.status),
			slog.Any("err", err))
	}
}

// withAudit runs serve for an audited request: it gives the request a summary slot
// (webapi.SetAuditSummary) and writes the row after serve, also when serve panics.
func (d *Dashboard) withAudit(w http.ResponseWriter, r *http.Request, section string,
	serve func(w http.ResponseWriter, r *http.Request),
) {
	ctx, summary := webapi.WithAuditSlot(r.Context())
	r = r.WithContext(ctx)
	completed := false
	defer func() { d.auditRequest(r, section, summary(), completed) }()
	serve(w, r)
	completed = true
}
