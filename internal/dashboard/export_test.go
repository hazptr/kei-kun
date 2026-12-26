package dashboard

import (
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/webapi"
)

// SetGate replaces the access gate (until sign-in exists, every /api route is refused), so
// tests reach the routes behind it. Call it before serving.
func SetGate(d *Dashboard, g func(r *http.Request, k webapi.Kind) (webapi.Viewer, *webapi.Error)) {
	d.gate = g
}

// SetDiscord points sign-in at a fake Discord at base (its /oauth2/authorize,
// /api/oauth2/token and /api/v10/users/@me). Call it before serving.
func SetDiscord(d *Dashboard, base string) { d.endpoints = discordEndpoints(base) }

// SetSelfTimeout shortens the self job's fetch timeout.
func SetSelfTimeout(d *Dashboard, t time.Duration) { d.selfTimeout = t }

// FetchSelf runs the self job once.
func FetchSelf(ctx context.Context, d *Dashboard) error { return d.fetchSelf(ctx) }

// Handler is the server's handler, middleware included.
func Handler(d *Dashboard) http.Handler { return d.handler }

// Changed is closed once the serve job next listens or fails.
func Changed(d *Dashboard) <-chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.changed
}

// Addr is the address served on; nil while not serving.
func Addr(d *Dashboard) net.Addr {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.addr
}

// Sections are the mounted sections' names, in order.
func Sections(d *Dashboard) []string {
	out := make([]string, 0, len(d.sections))
	for _, s := range d.sections {
		out = append(out, s.Name)
	}
	return out
}

// SetShutdownTimeout replaces the 5 s requests in flight get at shutdown. Call it before
// serving.
func SetShutdownTimeout(d *Dashboard, t time.Duration) { d.shutdownTimeout = t }

// Server is the http.Server the serve job builds on ctx.
func Server(ctx context.Context, d *Dashboard) *http.Server { return d.newServer(ctx, d.handler) }

// SignIn starts a session for userID as st, as the OAuth callback does; old is a session
// cookie the browser still sends (nil: none). It returns the new session cookie.
func SignIn(ctx context.Context, d *Dashboard, old *http.Cookie, userID snowflake.ID, st Staff,
) (*http.Cookie, error) {
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, callbackRoute, nil)
	if old != nil {
		r.AddCookie(old)
	}
	rec := httptest.NewRecorder()
	if err := d.signIn(ctx, rec, r, userID, st); err != nil {
		return nil, err
	}
	cks := rec.Result().Cookies()
	if len(cks) != 1 {
		return nil, fmt.Errorf("sign-in set %d cookies", len(cks))
	}
	return cks[0], nil
}

// SignInRefused records a refused sign-in, as the OAuth callback does.
func SignInRefused(ctx context.Context, d *Dashboard, userID snowflake.ID) {
	d.signInRefused(ctx, userID)
}

// Sweep runs the sweep job once.
func Sweep(ctx context.Context, d *Dashboard) error { return d.sweep(ctx) }

// CSRFToken is the CSRF token of the session ck holds.
func CSRFToken(ck *http.Cookie) string {
	b, err := base64.RawURLEncoding.DecodeString(ck.Value)
	if err != nil {
		return ""
	}
	return csrfToken(b)
}

// TokenHash is the key the session ck holds is stored under.
func TokenHash(ck *http.Cookie) []byte {
	b, err := base64.RawURLEncoding.DecodeString(ck.Value)
	if err != nil {
		return nil
	}
	return tokenHash(b)
}

// WaitServing waits until the serve job has an address, through failed listens, or ctx ends.
func WaitServing(ctx context.Context, d *Dashboard) (net.Addr, error) {
	for {
		d.mu.Lock()
		addr, changed := d.addr, d.changed
		d.mu.Unlock()
		if addr != nil {
			return addr, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-changed:
		}
	}
}

// WaitLocal waits until the CLI's socket is served, or ctx ends.
func WaitLocal(ctx context.Context, d *Dashboard) error {
	for {
		d.mu.Lock()
		on, changed := d.localOn, d.changed
		d.mu.Unlock()
		if on {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}

// InternalError answers r as a handler's panic does, with id as the request ID.
func InternalError(d *Dashboard, w http.ResponseWriter, r *http.Request, id string) {
	d.internalError(w, r, id)
}
