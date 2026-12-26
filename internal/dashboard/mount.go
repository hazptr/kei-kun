package dashboard

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// sectionPrefix is where a section's endpoints mount: /api/m/<name><path>.
const sectionPrefix = webapi.SectionPrefix

// mountAPI builds an /api dispatcher with the dashboard's own routes (own), each behind the gate ownGate
// gives it, and the sections', behind section; missing answers a path none of them has. It fails for a bad or
// repeated path, two handlers for one method and path, a registration outside API or outside
// Need, a capability nobody declared (a section's, a route's, or an own route's that is neither
// a capability nor a marker), and a pattern http.ServeMux refuses or finds in conflict.
func (d *Dashboard) mountAPI(own []ownRoute, secs []*webapi.Section, ownGate func(ownRoute) func() gate,
	section func() gate, missing http.HandlerFunc,
) (http.Handler, error) {
	paths := map[string]*pathRoutes{}
	var order []string
	var errs []error
	add := func(pattern string, s *webapi.Section, e webapi.Endpoint, g func() gate) {
		p, ok := paths[pattern]
		if !ok {
			p = &pathRoutes{byMethod: map[string]http.Handler{}, refuse: d.writeAPIError}
			paths[pattern] = p
			order = append(order, pattern)
		}
		p.byMethod[e.Method] = d.endpoint(s, e, g)
	}
	for i := range own {
		o := &own[i]
		if err := d.checkOwnCap(o.e); err != nil {
			errs = append(errs, err)
		}
		add(o.e.Path, nil, o.e, ownGate(*o))
	}
	for _, s := range secs {
		errs = append(errs, d.checkSection(s))
		for _, e := range s.Endpoints {
			add(sectionPrefix+s.Name+e.Path, s, e, section)
		}
	}
	mux := http.NewServeMux()
	for _, pattern := range order {
		p := paths[pattern]
		// HEAD is a GET without the body, as http.ServeMux treats a GET pattern; net/http
		// drops the body it writes.
		if get, ok := p.byMethod[http.MethodGet]; ok && p.byMethod[http.MethodHead] == nil {
			p.byMethod[http.MethodHead] = get
		}
		p.allow = strings.Join(slices.Sorted(maps.Keys(p.byMethod)), ", ")
		errs = append(errs, register(mux, pattern, p))
	}
	if err := errors.Join(errs...); err != nil {
		return nil, fmt.Errorf("mount: %w", err)
	}
	return &apiDispatcher{mux: mux, missing: missing}, nil
}

// collectSections collects each provider's section, in order; a name twice fails.
func collectSections(providers []webapi.Provider) ([]*webapi.Section, error) {
	secs := make([]*webapi.Section, 0, len(providers))
	for _, p := range providers {
		s, err := webapi.Collect(p)
		if err != nil {
			return nil, fmt.Errorf("mount: %w", err)
		}
		if slices.ContainsFunc(secs, func(o *webapi.Section) bool { return o.Name == s.Name }) {
			return nil, fmt.Errorf("mount: section %q twice", s.Name)
		}
		secs = append(secs, s)
	}
	return secs, nil
}

// checkSection fails a section with a registration problem (a provider's API may have
// registered on another section's kept router) or a capability nobody declared.
func (d *Dashboard) checkSection(s *webapi.Section) error {
	errs := []error{s.Err()}
	if !d.declared(s.Cap) {
		errs = append(errs, fmt.Errorf("section %q: Cap %s: nobody declared it", s.Name, s.Cap))
	}
	for _, e := range s.Endpoints {
		if !d.declared(e.Cap) {
			errs = append(errs, fmt.Errorf("section %q: %s %s: Need(%s): nobody declared it", s.Name, e.Method, e.Path, e.Cap))
		}
	}
	return errors.Join(errs...)
}

// RouteGate is one dashboard route and what it needs: its section's capability ("" for the
// dashboard's own routes and sign-in) and its own, a capability or webapi.Public or
// webapi.SessionOnly.
type RouteGate struct {
	Method, Path string
	Section, Cap core.CapID
}

// Routes are the gates of every route the web server has, sign-in first, then the dashboard's own /api
// routes and each section's, in mount order: what the registration test walks.
func (d *Dashboard) Routes() []RouteGate {
	out := []RouteGate{
		{Method: http.MethodGet, Path: loginRoute, Cap: webapi.Public},
		{Method: http.MethodGet, Path: callbackRoute, Cap: CapUse}, // admitSignIn
		{Method: http.MethodGet, Path: privacyRoute, Cap: webapi.Public},
	}
	own := d.ownRoutes()
	for i := range own {
		out = append(out, RouteGate{Method: own[i].e.Method, Path: own[i].e.Path, Cap: own[i].e.Cap})
	}
	for _, s := range d.sections {
		for _, e := range s.Endpoints {
			out = append(out, RouteGate{Method: e.Method, Path: sectionPrefix + s.Name + e.Path, Section: s.Cap, Cap: e.Cap})
		}
	}
	return out
}

// currentGate is the gate as it is when a request comes (tests replace it after New).
func (d *Dashboard) currentGate() gate { return d.gate }

// declared reports whether c is a capability the access service knows; none is on the setup
// variant, which has no access service.
func (d *Dashboard) declared(c core.CapID) bool {
	return d.caps != nil && c != "" && d.caps.Declared(c)
}

// checkOwnCap fails an own route whose Cap is empty, core.Public, or a capability nobody declared.
func (d *Dashboard) checkOwnCap(e webapi.Endpoint) error {
	if e.Cap == webapi.Public || e.Cap == webapi.SessionOnly || d.declared(e.Cap) {
		return nil
	}
	return fmt.Errorf("%s %s: Cap %q: want a declared capability, webapi.Public or webapi.SessionOnly",
		e.Method, e.Path, e.Cap)
}

// ownGate is the gate of an own route, by its Cap: Public, the public gate (no session); a
// sign-out, the session and CSRF only; any other, the dashboard's gate.
func (d *Dashboard) ownGate(o ownRoute) func() gate {
	switch {
	case o.e.Cap == webapi.Public:
		return func() gate { return d.public }
	case o.signOut:
		return func() gate { return d.sessionOnly }
	default:
		return d.currentGate
	}
}

// need is the refusal for a viewer who lacks c: 403 missing_capability naming its label; nil
// when the viewer holds it, or c is a marker (the gate already decided).
func (d *Dashboard) need(v webapi.Viewer, c core.CapID) *webapi.Error {
	if c == webapi.Public || c == webapi.SessionOnly || v.Can(c) {
		return nil
	}
	label, ok := d.caps.Label(c)
	if !ok { // mountAPI checked every capability is declared
		label = core.Literal(string(c))
	}
	return webapi.ErrMissingCapability(c, label)
}

// endpoint wraps e, a route of section s (nil for an own route), in the rules every /api route
// gets, in order: its body limit and timeout, for a change the audit row around the rest, the
// gate g returns (session, CSRF, the per-user rate limit, access), the section's capability and
// then the route's (403 missing_capability), then the handler with the error envelope. A 401
// also clears a session cookie no live session backs; a 429 carries Retry-After.
func (d *Dashboard) endpoint(s *webapi.Section, e webapi.Endpoint, g func() gate) http.Handler {
	section, caps := "", []core.CapID{e.Cap}
	if s != nil {
		section, caps = s.Name, []core.CapID{s.Cap, e.Cap}
	}
	limit := e.BodyLimit
	if limit == 0 {
		limit = defaultBodyLimit
	}
	serve := func(w http.ResponseWriter, r *http.Request) {
		v, refused := g()(r, e.Kind)
		if refused != nil {
			d.writeRefusal(w, r, refused)
			return
		}
		if st := stateOf(r); st.userID == 0 {
			st.userID = v.UserID
		}
		for _, c := range caps {
			if refused := d.need(v, c); refused != nil {
				d.writeAPIError(w, r, refused)
				return
			}
		}
		r = r.WithContext(webapi.WithViewer(r.Context(), v))
		d.answer(w, r, section, e.Serve(w, r))
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength > limit {
			d.writeAPIError(w, r, &webapi.Error{Status: http.StatusRequestEntityTooLarge, Code: webapi.CodeTooLarge})
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		ctx, cancel := d.withTimeout(r.Context(), w, e.Timeout)
		defer cancel()
		r = r.WithContext(ctx)
		st := stateOf(r)
		st.section, st.files, st.multipart = section, e.Files, e.Multipart
		if e.Kind == webapi.KindChange {
			d.withAudit(w, r, section, serve)
			return
		}
		serve(w, r)
	})
}

// writeRefusal answers a gate's refusal: nothing when the client went away, the session cookie
// cleared on a 401, Retry-After on a 429.
func (d *Dashboard) writeRefusal(w http.ResponseWriter, r *http.Request, refused *webapi.Error) {
	switch refused.Status {
	case statusClientClosed: // the client went away: nothing to send
		return
	case http.StatusUnauthorized:
		d.clearSessionCookie(w, r)
	case http.StatusTooManyRequests:
		setRetryAfter(w, stateOf(r).retryAfter)
	}
	d.writeError(w, r, refused, requestIDFor(r, refused))
}

// requestIDFor is the request ID a refusal carries: set for a 500 only.
func requestIDFor(r *http.Request, e *webapi.Error) string {
	if e.Status >= http.StatusInternalServerError && e.Code == webapi.CodeInternal {
		return stateOf(r).id
	}
	return ""
}

// writeGrace is how long past a route's own timeout its connection may still write, so the
// timeout's envelope gets out.
const writeGrace = 5 * time.Second

// withTimeout returns ctx, the request's context, bounded by the route's timeout (requestTimeout when 0). A
// route with its own timeout also moves the connection's read and write deadlines, which
// otherwise end a long download or upload at the server's limits.
func (d *Dashboard) withTimeout(ctx context.Context, w http.ResponseWriter, timeout time.Duration,
) (context.Context, context.CancelFunc) {
	if timeout == 0 {
		timeout = requestTimeout
	} else {
		rc := http.NewResponseController(w)
		now := d.now()
		// Unsupported only off a real connection (tests); the server's limits then stand.
		_ = rc.SetReadDeadline(now.Add(timeout))
		_ = rc.SetWriteDeadline(now.Add(timeout + writeGrace))
	}
	return context.WithTimeout(ctx, timeout)
}

// answer writes the envelope for an endpoint's error: a refusal as it is, a failure on Discord's
// side too, logged at warn; a query past db.ReadTimeout 422 too_broad, logged at info; a timeout, or
// work the bot's shutdown ended, 503 timeout, logged at warn; a client that went away nothing (debug
// log); anything else 500 internal with the request ID, logged with its cause. Nothing is written
// when the endpoint already wrote (its response failed half-way).
func (d *Dashboard) answer(w http.ResponseWriter, r *http.Request, section string, err error) {
	if err == nil {
		return
	}
	st := stateOf(r)
	attrs := []slog.Attr{
		slog.String("request_id", st.id), slog.String("method", r.Method), slog.String("route", st.route),
		slog.String("section", section), slog.Any("err", err),
	}
	ae, _ := errors.AsType[*webapi.Error](err) // nil for any other error
	wrote := st.w != nil && st.w.status != 0
	left, ended := errors.Is(r.Context().Err(), context.Canceled), errors.Is(err, context.Canceled)
	switch {
	case left && (ended || wrote):
		d.log.LogAttrs(r.Context(), slog.LevelDebug, "api request cancelled", attrs...)
	case wrote:
		d.log.LogAttrs(r.Context(), slog.LevelWarn, "api response failed", attrs...)
	case errors.Is(err, db.ErrReadTimeout):
		d.log.LogAttrs(r.Context(), slog.LevelInfo, "api request too broad", attrs...)
		d.writeAPIError(w, r, webapi.ErrTooBroad)
	case ended || errors.Is(err, context.DeadlineExceeded):
		d.log.LogAttrs(r.Context(), slog.LevelWarn, "api request timed out", attrs...)
		d.writeError(w, r, &webapi.Error{Status: http.StatusServiceUnavailable, Code: webapi.CodeTimeout}, st.id)
	case isRefusal(ae):
		d.writeAPIError(w, r, ae)
	case isOutage(ae):
		d.log.LogAttrs(r.Context(), slog.LevelWarn, "api request failed on Discord", attrs...)
		d.writeAPIError(w, r, ae)
	default:
		d.log.LogAttrs(r.Context(), slog.LevelError, "api request failed", attrs...)
		d.writeError(w, r, &webapi.Error{Status: http.StatusInternalServerError, Code: webapi.CodeInternal}, st.id)
	}
}

// isRefusal reports whether e is an answer rather than a failure: a 4xx, or a 503 with a section's
// own code (busy, paused), which logs what is behind it itself.
func isRefusal(e *webapi.Error) bool {
	return e != nil && (e.Status >= 400 && e.Status < 500 ||
		e.Status == http.StatusServiceUnavailable && e.Code != webapi.CodeDiscordUnavailable)
}

// isOutage reports whether e is a failure on Discord's side.
func isOutage(e *webapi.Error) bool {
	return e != nil && (e.Status == http.StatusBadGateway || e.Status == http.StatusServiceUnavailable)
}
