package dashboard

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"slices"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/permissions"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// ownRoute is one of the dashboard's own /api routes and the gate it goes through.
type ownRoute struct {
	e    webapi.Endpoint
	gate func() gate
}

// ownRoutes are the dashboard's own API routes (ADR 0006 §3): /api/me, /api/status and
// /api/audit and /api/members (ADR 0013 §3) for staff, /api/binding for Admins, sign-out,
// which needs only the session and CSRF, and the public routes.
func (d *Dashboard) ownRoutes() []ownRoute {
	return append([]ownRoute{
		{webapi.Endpoint{Method: http.MethodGet, Path: PathMe, Kind: webapi.KindRead, Serve: d.me}, d.currentGate},
		{webapi.Endpoint{Method: http.MethodGet, Path: PathStatus, Kind: webapi.KindRead, Serve: d.status}, d.currentGate},
		{webapi.Endpoint{Method: http.MethodGet, Path: PathAudit, Kind: webapi.KindRead, Serve: d.auditList}, d.currentGate},
		{
			webapi.Endpoint{Method: http.MethodGet, Path: PathBinding, Kind: webapi.KindRead, Admin: true, Serve: d.bindingList},
			d.currentGate,
		},
		{webapi.Endpoint{Method: http.MethodGet, Path: PathMembers, Kind: webapi.KindRead, Serve: d.members}, d.currentGate},
		{
			webapi.Endpoint{Method: http.MethodPost, Path: PathLogout, Kind: webapi.KindChange, Serve: d.logout},
			func() gate { return d.sessionOnly },
		},
	}, d.publicRoutes()...)
}

// publicRoutes are /api/setup and /api/brand: no session, rate-limited; the setup variant's only
// API routes.
func (d *Dashboard) publicRoutes() []ownRoute {
	return []ownRoute{
		{webapi.Endpoint{Method: http.MethodGet, Path: PathSetup, Kind: webapi.KindRead, Serve: d.setup}, func() gate { return d.public }},
		{webapi.Endpoint{Method: http.MethodGet, Path: PathBrand, Kind: webapi.KindRead, Serve: d.brand}, func() gate { return d.public }},
	}
}

// unauthenticated answers every other /api path on the setup variant: 401 unauthenticated (no
// session can exist), clearing a session cookie the browser still sends.
func (d *Dashboard) unauthenticated(w http.ResponseWriter, r *http.Request) {
	d.clearSessionCookie(w, r)
	d.writeAPIError(w, r, notSignedIn())
}

// toRoot answers /auth/login and /auth/callback on the setup variant: the login cookie cleared,
// 303 to /.
func (d *Dashboard) toRoot(w http.ResponseWriter, r *http.Request) {
	if err := setCookie(w, d.cfg.cookie(loginCookie, "", 0)); err != nil {
		d.log.ErrorContext(r.Context(), "clear login cookie", slog.Any("err", err))
	}
	seeOther(w, "/")
}

// public is the gate of the public routes: no session, no viewer. Each handler applies the rate
// limit, which needs the response for Retry-After.
func (d *Dashboard) public(*http.Request, webapi.Kind) (webapi.Viewer, *webapi.Error) {
	return webapi.Viewer{}, nil
}

// setup answers GET /api/setup (ADR 0012 §4). Unbound (the setup variant): the binding's state,
// and the setup link only while known and the bot is private. Bound: whether the bot is in the
// server, from the caches (not known before READY), and the invite link only while it isn't;
// without a permissions report the bot counts as in the server. Over the per-address limit:
// 429 rate_limited with Retry-After.
func (d *Dashboard) setup(w http.ResponseWriter, r *http.Request) error {
	if ok, wait := d.takeSetup(d.clientOf(r).key); !ok {
		return rateLimited(w, wait)
	}
	if d.setupMode() {
		known, public := d.unbound.SetupState()
		out := Setup{Known: known, PublicBot: public}
		if known && !public {
			out.InviteURL = d.setupInvite
		}
		return writeJSON(w, out)
	}
	out := Setup{Known: true, Bound: true, InServer: true}
	if d.perms != nil {
		p := d.perms.Report()
		switch p.Server {
		case permissions.MembershipUnknown:
			out = Setup{Bound: true}
		case permissions.MembershipOut:
			out = Setup{Known: true, Bound: true, InviteURL: p.InviteURL}
		case permissions.MembershipIn:
		}
	}
	return writeJSON(w, out)
}

// me answers GET /api/me.
func (d *Dashboard) me(w http.ResponseWriter, r *http.Request) error {
	v := webapi.ViewerOf(r)
	out := Me{User: MeUser{ID: v.UserID, Name: v.Name, Admin: v.Admin}, Sections: make([]Section, 0, len(d.sections))}
	if s := stateOf(r).session; s != nil {
		out.User.Avatar = s.staff.Avatar
		out.CSRFToken = csrfToken(s.token)
	}
	p := d.locales.ForRequest(r)
	for _, s := range d.sections {
		out.Sections = append(out.Sections, Section{
			Name: s.Name, Title: p.Text(s.Title),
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
		// Without a report the bot counts as in the server, as /api/setup has it.
		Permissions: PermissionsStatus{InServer: true},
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
				QueuedBytes: row.Host.QueuedBytes, Dropped: row.Host.Dropped, DroppedProtected: row.Host.DroppedProtected,
				Discarded: row.Host.Discarded, JobRestarts: row.Host.JobRestarts,
			},
		}
		for _, f := range row.Health.Fields {
			// The invite link goes as permissions.inviteUrl only, never as a row's text.
			if f.Name != permissions.FieldInvite {
				m.Fields = append(m.Fields, HealthField{Name: f.Name, Value: f.Value})
			}
		}
		out.Modules = append(out.Modules, m)
	}
	if d.perms != nil {
		p := d.perms.Report()
		out.Permissions = PermissionsStatus{
			InServer: p.Server != permissions.MembershipOut, Checked: p.Checked, Missing: p.Missing, InviteURL: p.InviteURL,
		}
	}
	if d.cmds != nil {
		out.Commands.Pending, out.Commands.Refused = d.cmds.CommandsState()
	}
	return writeJSON(w, out)
}

// logout answers POST /api/logout: the session deleted, its cookie cleared, audited.
func (d *Dashboard) logout(w http.ResponseWriter, r *http.Request) error {
	s := stateOf(r).session
	if s == nil { // only a test gate lets a request through without one
		return &webapi.Error{Status: http.StatusUnauthorized, Code: webapi.CodeUnauthenticated}
	}
	if err := d.signOut(r.Context(), w, s); err != nil {
		return err
	}
	webapi.SetAuditSummary(r, d.serverText(msgAuditSignedOut()))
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
