package webapi

// The wire types every section shares: the error envelope and its codes. tygo turns this file
// into web/src/api/gen/webapi.ts (tygo.yaml); it holds only types and constants that go on the
// wire.

// Error codes of the envelope. A section may add its own; these are the ones the dashboard
// and the decoding here use.
const (
	CodeBadRequest         = "bad_request"
	CodeUnauthenticated    = "unauthenticated"
	CodeRevoked            = "revoked"
	CodeForbidden          = "forbidden"
	CodeMissingCapability  = "missing_capability"
	CodeCSRF               = "csrf"
	CodeNotFound           = "not_found"
	CodeMethodNotAllowed   = "method_not_allowed"
	CodeConflict           = "conflict"
	CodeTooLarge           = "too_large"
	CodeValidation         = "validation"
	CodeInternal           = "internal"
	CodeTimeout            = "timeout"
	CodeDiscordUnavailable = "discord_unavailable"
	CodeRateLimited        = "rate_limited"
	CodeBadCursor          = "bad_cursor"
	CodeTooBroad           = "too_broad"
	// CodeTimedOut: the viewer is timed out on the server, so may change nothing meanwhile (403).
	CodeTimedOut = "timed_out"
)

// CodeInvalidValue is the code of a field problem whose message has no ID (text from outside
// the catalog). Any other field problem's code is its message ID ("core.above_zero"): IDs are
// stable, so the app may branch on them (ADR 0007 §6).
const CodeInvalidValue = "invalid_value"

// FieldError is one field's problem on the wire: a stable code and the rendered message.
type FieldError struct {
	Field   string `json:"field"` // "" for the whole group
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Envelope is the body of every failed API response: {"error": {...}}.
type Envelope struct {
	Error ErrorBody `json:"error"`
}

// ErrorBody is the envelope's content: Code is the stable ID, Message the rendered text.
type ErrorBody struct {
	Code    string       `json:"code"`
	Message string       `json:"message"`
	Fields  []FieldError `json:"fields"`
	// RequestID names the request in the server's log; set for internal errors.
	RequestID string `json:"requestId,omitzero" tstype:",optional"`
	// Data is what a section sends with a refusal, typed by the section: the current state on
	// a conflict.
	Data any `json:"data,omitzero" tstype:"unknown,optional"`
}

// MissingCapability is the data of a 403 missing_capability: the capability the request needs
// (ADR 0018), which the app may show or branch on.
type MissingCapability struct {
	Capability string `json:"capability"`
}

// Page is one page of a list, newest first unless the endpoint says otherwise (ADR 0013 §3).
// Next is the cursor of the following page, "" on the last.
type Page[T any] struct {
	Items []T    `json:"items"`
	Next  string `json:"next"`
}
