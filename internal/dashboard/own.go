package dashboard

import (
	"context"
	"fmt"
	"net/http"
	"slices"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// ownRoute is one of the dashboard's own /api routes and the gate it goes through.
type ownRoute struct {
	e    webapi.Endpoint
	gate func() gate
}

// ownRoutes are the dashboard's own API routes (ADR 0006 §3): /api/me and /api/status for
// staff, and sign-out, which needs only the session and CSRF.
func (d *Dashboard) ownRoutes() []ownRoute {
	return []ownRoute{
		{webapi.Endpoint{Method: http.MethodGet, Path: PathMe, Kind: webapi.KindRead, Serve: d.me}, d.currentGate},
		{webapi.Endpoint{Method: http.MethodGet, Path: PathStatus, Kind: webapi.KindRead, Serve: d.status}, d.currentGate},
		{
			webapi.Endpoint{Method: http.MethodPost, Path: PathLogout, Kind: webapi.KindChange, Serve: d.logout},
			func() gate { return d.sessionOnly },
		},
	}
}

// me answers GET /api/me.
func (d *Dashboard) me(w http.ResponseWriter, r *http.Request) error {
	v := webapi.ViewerOf(r)
	out := Me{User: MeUser{ID: v.UserID, Name: v.Name, Admin: v.Admin}, Sections: make([]Section, 0, len(d.sections))}
	if s := stateOf(r).session; s != nil {
		out.User.Avatar = s.staff.Avatar
		out.CSRFToken = csrfToken(s.token)
	}
	for _, s := range d.sections {
		out.Sections = append(out.Sections, Section{
			Name: s.Name, Title: s.Title,
			AdminOnly: len(s.Endpoints) > 0 && !slices.ContainsFunc(s.Endpoints, func(e webapi.Endpoint) bool { return !e.Admin }),
		})
	}
	return writeJSON(w, out)
}

// status answers GET /api/status: the host's health rows and the gateway, as /status shows
// them; for staff who aren't Administrators the dashboard's own row leaves out the listen
// address, the web directory and the listen error.
func (d *Dashboard) status(w http.ResponseWriter, r *http.Request) error {
	admin := webapi.ViewerOf(r).Admin
	rows := d.health.Health(r.Context())
	out := Status{
		Version: d.version, StartedAt: d.started,
		Gateway: GatewayStatus{State: d.gateway.Status().String(), LatencyMs: d.gateway.Latency().Milliseconds()},
		Modules: make([]ModuleStatus, 0, len(rows)),
	}
	for i := range rows {
		row := &rows[i]
		if row.Module == d.Name() && !admin {
			d.redact(r.Context(), &row.Health)
		}
		m := ModuleStatus{
			Module: row.Module, State: row.Health.State.String(), Detail: row.Health.Detail,
			Shadow: row.Health.Shadow,
			Fields: make([]HealthField, 0, len(row.Health.Fields)),
			Host: HostStats{
				Handled: row.Host.Handled, Errors: row.Host.Errors, Panics: row.Host.Panics, Queued: row.Host.Queued,
				Dropped: row.Host.Dropped, Discarded: row.Host.Discarded, JobRestarts: row.Host.JobRestarts,
			},
		}
		for _, f := range row.Health.Fields {
			m.Fields = append(m.Fields, HealthField{Name: f.Name, Value: f.Value})
		}
		out.Modules = append(out.Modules, m)
	}
	if d.perms != nil {
		p := d.perms.Report()
		out.Permissions = PermissionsStatus{Checked: p.Checked, Missing: p.Missing, InviteURL: p.InviteURL}
	}
	return writeJSON(w, out)
}

// logout answers POST /api/logout: the session deleted, its cookie cleared, audited.
func (d *Dashboard) logout(w http.ResponseWriter, r *http.Request) error {
	s := stateOf(r).session
	if s == nil { // only a test gate lets a request through without one
		return &webapi.Error{Status: http.StatusUnauthorized, Code: webapi.CodeUnauthenticated, Msg: msgNotSignedIn}
	}
	if err := d.signOut(r.Context(), w, s); err != nil {
		return err
	}
	webapi.SetAuditSummary(r, auditSignedOut)
	return writeJSON(w, struct{}{})
}

// writeJSON answers 200 with v.
func writeJSON(w http.ResponseWriter, v any) error {
	if err := webapi.WriteJSON(w, http.StatusOK, v); err != nil {
		return fmt.Errorf("answer: %w", err)
	}
	return nil
}

// redact replaces the dashboard's own report in its host row h with the one for non-Admin
// staff, keeping the fields the host added and a state the host raised.
func (d *Dashboard) redact(ctx context.Context, h *core.Health) {
	short := d.healthReport(ctx, false)
	fields := short.Fields
	for _, f := range h.Fields {
		if f.Name != healthFieldListen && f.Name != healthFieldWebDir && f.Name != healthFieldSessions {
			fields = append(fields, f)
		}
	}
	h.Fields, h.Detail, h.State = fields, short.Detail, max(h.State, short.State)
}
