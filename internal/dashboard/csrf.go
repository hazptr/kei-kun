package dashboard

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"log/slog"
	"mime"
	"net/http"

	"github.com/hazptr/kei-kun/internal/webapi"
)

// csrfLabel separates the CSRF token's hash from any other use of the session token.
const csrfLabel = "kei-kun dashboard csrf v1\x00"

// csrfToken is the session's CSRF token (ADR 0006 §4): the SHA-256 of a fixed label and the
// session token, base64url. Derived, so nothing is stored, and it reveals nothing about the
// session token.
func csrfToken(token []byte) string {
	h := sha256.New()
	h.Write([]byte(csrfLabel))
	h.Write(token)
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

// checkCSRF applies the three checks of ADR 0006 §11 to an unsafe request: Go's
// CrossOriginProtection (Sec-Fetch-Site, else Origin against Host), Content-Type
// application/json (or multipart/form-data on a route that takes it, webapi.RawOpts.Multipart),
// and the X-CSRF-Token header equal to the session's token (constant time).
// A failure is 403 csrf, logged at info with the check that failed, at most once per user in
// the rate limit's window (a flood of forged requests can't flood the log).
func (d *Dashboard) checkCSRF(r *http.Request, s *session) *webapi.Error {
	var failed string
	switch {
	case d.crossOrigin.Check(r) != nil:
		failed = "cross_origin"
	case !bodyType(r.Header.Get("Content-Type"), stateOf(r).multipart):
		failed = "content_type"
	case subtle.ConstantTimeCompare([]byte(r.Header.Get(CSRFHeader)), []byte(csrfToken(s.token))) != 1:
		failed = "token"
	default:
		return nil
	}
	if !d.limiter.firstCSRF(s.row.userID, d.now()) {
		return errCSRF()
	}
	d.log.InfoContext(r.Context(), "csrf check failed", slog.String("request_id", stateOf(r).id),
		slog.String("user_id", s.row.userID.String()), slog.String("route", stateOf(r).route),
		slog.String("check", failed))
	return errCSRF()
}

// errCSRF is the 403 csrf refusal.
func errCSRF() *webapi.Error {
	return &webapi.Error{Status: http.StatusForbidden, Code: webapi.CodeCSRF}
}

// bodyType reports whether a Content-Type header names application/json, or with multipart
// multipart/form-data (parameters allowed).
func bodyType(contentType string, multipart bool) bool {
	mt, _, err := mime.ParseMediaType(contentType)
	return err == nil && (mt == "application/json" || multipart && mt == "multipart/form-data")
}
