package dashboard

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/permissions"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// ownRoute is one of the dashboard's own /api routes. Its Cap picks its gate (ownGate):
// webapi.Public the public one, any other the dashboard's, or for sign-out (signOut) the
// session and CSRF only.
type ownRoute struct {
	e       webapi.Endpoint
	signOut bool
}

// ownRoutes are the dashboard's own API routes (ADR 0006 §3, ADR 0018 §1), each with its Cap:
// /api/me and sign-out for any live session, /api/status, /api/audit, /api/binding,
// /api/members (ADR 0013 §3), /api/restart and, with a modules view (Deps.Modules), /api/modules
// (ADR 0020 §4, §5) under their capabilities, the Access page's (Deps.AccessPage), and the public
// routes.
func (d *Dashboard) ownRoutes() []ownRoute {
	read := func(path string, c core.CapID, serve func(http.ResponseWriter, *http.Request) error) ownRoute {
		return ownRoute{e: webapi.Endpoint{Method: http.MethodGet, Path: path, Kind: webapi.KindRead, Cap: c, Serve: serve}}
	}
	routes := []ownRoute{
		read(PathMe, webapi.SessionOnly, d.me),
		read(PathStatus, CapHealth, d.status),
		read(PathAudit, CapAudit, d.auditList),
		read(PathBinding, CapSetup, d.bindingList),
		read(PathMembers, CapUse, d.members),
		{e: webapi.Endpoint{Method: http.MethodPost, Path: PathRestart, Kind: webapi.KindChange, Cap: CapSetup, Serve: d.restartNow}},
		{
			e:       webapi.Endpoint{Method: http.MethodPost, Path: PathLogout, Kind: webapi.KindChange, Cap: webapi.SessionOnly, Serve: d.logout},
			signOut: true,
		},
	}
	if d.modes != nil { // its Cap is the settings section's, declared where the bot has one
		routes = append(routes, read(PathModules, capSettingsView, d.modules))
	}
	if d.page != nil {
		for _, e := range d.page.Endpoints() {
			routes = append(routes, ownRoute{e: e})
		}
	}
	return append(routes, d.publicRoutes()...)
}

// routeSource is a page's API routes served as own routes (the Access page's).
type routeSource interface {
	Endpoints() []webapi.Endpoint
}

// publicRoutes are /api/setup and /api/brand: no session, rate-limited; the setup variant's only
// API routes.
func (d *Dashboard) publicRoutes() []ownRoute {
	return []ownRoute{
		{e: webapi.Endpoint{Method: http.MethodGet, Path: PathSetup, Kind: webapi.KindRead, Cap: webapi.Public, Serve: d.setup}},
		{e: webapi.Endpoint{Method: http.MethodGet, Path: PathBrand, Kind: webapi.KindRead, Cap: webapi.Public, Serve: d.brand}},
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

// me answers GET /api/me: the viewer, their capabilities, the sections they may view, and the
// version of the app the web directory holds.
func (d *Dashboard) me(w http.ResponseWriter, r *http.Request) error {
	v := webapi.ViewerOf(r)
	out := Me{
		User: MeUser{ID: v.UserID, Name: v.Name, Admin: v.Admin}, Caps: make([]string, len(v.Caps)),
		Sections: make([]Section, 0, len(d.sections)), App: d.appVersion(),
	}
	for i, c := range v.Caps {
		out.Caps[i] = string(c)
	}
	if s := stateOf(r).session; s != nil {
		out.User.Avatar = s.staff.Avatar
		out.CSRFToken = csrfToken(s.token)
	}
	p := d.locales.ForRequest(r)
	for _, s := range d.sections {
		if v.Can(s.Cap) {
			out.Sections = append(out.Sections, Section{Name: s.Name, Title: p.Text(s.Title), Cap: string(s.Cap)})
		}
	}
	return writeJSON(w, out)
}

// status answers GET /api/status: the host's health rows and the gateway, as /status shows
// them; for a viewer without dashboard.setup the dashboard's own row leaves out the listen
// address, the web directory and the listen error.
func (d *Dashboard) status(w http.ResponseWriter, r *http.Request) error {
	setup := webapi.ViewerOf(r).Can(CapSetup)
	p := d.locales.ForRequest(r)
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
		if row.Module == d.Name() && !setup {
			d.redact(r.Context(), &row.Health)
		}
		m := ModuleStatus{
			Module: row.Module, Mode: string(row.Mode), State: row.Health.State.String(), Detail: row.Health.Detail,
			Silent: d.silentSwitches(p, row.Health.Silent),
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
