package webapi

import (
	"errors"
	"net/http"

	"github.com/hazptr/kei-kun/internal/core"
)

// Error is a failure the user sees: Status (4xx, or 502 and 503 for a failure on Discord's side), a stable Code ("conflict", "validation",
// "not_found") the app may branch on, Msg, the message rendered for the viewer when the envelope
// is written (zero: the code's default, webapi.<code>, which only the codes listed in api.go
// have; an error with a code of its own carries its Msg), per-field problems, and Data the
// section sends with it (a conflict's current state; nil for none). A handler returns it
// (wrapped or not); any other error is answered 500 internal and logged. Only Code is wire
// contract: a message may be reworded or get another ID (ADR 0007 §6).
type Error struct {
	Status int
	Code   string
	Msg    core.Msg
	Fields []FieldError
	Data   any
}

// Error is the code and the message in English.
func (e *Error) Error() string { return e.Code + ": " + e.message().English() }

// message is e's message: Msg, or the code's default when Msg is zero.
func (e *Error) message() core.Msg {
	if e.Msg.ID == "" && e.Msg.Pattern == "" {
		if m, ok := codeMsg(e.Code); ok {
			return m
		}
	}
	return e.Msg
}

// codeMsg is the default message of code, one of the codes listed in api.go; false for any other.
//
//nolint:cyclop // one case per listed code, nothing to split
func codeMsg(code string) (core.Msg, bool) {
	switch code {
	case CodeBadRequest:
		return MsgBadRequest(), true
	case CodeUnauthenticated:
		return MsgUnauthenticated(), true
	case CodeRevoked:
		return MsgRevoked(), true
	case CodeForbidden:
		return MsgForbidden(), true
	case CodeMissingCapability:
		return MsgMissingCapability(), true
	case CodeCSRF:
		return MsgCsrf(), true
	case CodeNotFound:
		return MsgNotFound(), true
	case CodeMethodNotAllowed:
		return MsgMethodNotAllowed(), true
	case CodeConflict:
		return MsgConflict(), true
	case CodeTooLarge:
		return MsgTooLarge(), true
	case CodeValidation:
		return MsgValidation(), true
	case CodeInternal:
		return MsgInternal(), true
	case CodeTimeout:
		return MsgTimeout(), true
	case CodeDiscordUnavailable:
		return MsgDiscordUnavailable(), true
	case CodeRateLimited:
		return MsgRateLimited(), true
	case CodeBadCursor:
		return MsgBadCursor(), true
	case CodeTooBroad:
		return MsgTooBroad(), true
	case CodeTimedOut:
		return MsgTimedOut(), true
	}
	return core.Msg{}, false
}

// NotFound is 404 not_found.
func NotFound() error { return &Error{Status: http.StatusNotFound, Code: CodeNotFound} }

// BadRequest is 400 bad_request.
func BadRequest() error { return &Error{Status: http.StatusBadRequest, Code: CodeBadRequest} }

// BadParam is 400 bad_request naming the parameter.
func BadParam(name string) error {
	return &Error{Status: http.StatusBadRequest, Code: CodeBadRequest, Msg: MsgBadParam(name)}
}

// Refusal is one reason a change can't be saved: the request's field it is about ("" for the
// whole change) and the message.
type Refusal struct {
	Field string
	Msg   core.Msg
}

// Refusals is the error of a change with at least one refusal, in the order the viewer reads them.
// Err makes one that may be empty an error.
type Refusals []Refusal

// Error is the first refusal in English.
func (r Refusals) Error() string { return "refused: " + r[0].Msg.English() }

// Err is r as an error, nil when nothing is refused.
func (r Refusals) Err() error {
	if len(r) == 0 {
		return nil
	}
	return r
}

// Add appends the refusal of field by msg; the zero Msg is none.
func (r *Refusals) Add(field string, msg core.Msg) {
	if msg.ID != "" || msg.Pattern != "" {
		*r = append(*r, Refusal{Field: field, Msg: msg})
	}
}

// Answer is 422 validation with the first refusal's message and every refusal as a field problem,
// rendered by p, the request's printer.
func (r Refusals) Answer(p Printer) error {
	e := &Error{Status: http.StatusUnprocessableEntity, Code: CodeValidation, Msg: r[0].Msg, Fields: make([]FieldError, len(r))}
	for i, x := range r {
		e.Fields[i] = FieldError{Field: x.Field, Code: string(x.Msg.ID), Message: p.Text(x.Msg)}
	}
	return e
}

// ErrMissingCapability is the refusal of a viewer without capability c: 403 missing_capability,
// its message naming label (the capability's), its data naming c.
func ErrMissingCapability(c core.CapID, label core.Msg) *Error {
	return &Error{
		Status: http.StatusForbidden, Code: CodeMissingCapability, Msg: MsgNeedsCapability(label),
		Data: MissingCapability{Capability: string(c)},
	}
}

// FieldErrors returns the core.FieldErrors in err, alone or joined with errors.Join (at any
// depth), in order, each with its key, its code (the message ID, "core.above_zero";
// CodeInvalidValue when it has none) and its message: the setting named in a sentence, as the
// section's editor renders it (settings.FormMessage, or a printer's FieldError in the viewer's
// locale). Other errors are skipped.
func FieldErrors(err error, message func(core.FieldError) string) []FieldError {
	var joined interface{ Unwrap() []error }
	if errors.As(err, &joined) {
		errs := joined.Unwrap()
		out := make([]FieldError, 0, len(errs))
		for _, e := range errs {
			out = append(out, FieldErrors(e, message)...)
		}
		return out
	}
	var fe core.FieldError
	if errors.As(err, &fe) {
		code := string(fe.Msg().ID)
		if code == "" {
			code = CodeInvalidValue
		}
		return []FieldError{{Field: fe.Field(), Code: code, Message: message(fe)}}
	}
	return nil
}

// Printer renders a message in a reader's locale (i18n.Printer).
type Printer interface {
	Text(m core.Msg) string
}

// WriteError writes e as the envelope with e.Status, its message rendered by p, the request's
// printer; requestID may be empty.
func WriteError(w http.ResponseWriter, p Printer, e *Error, requestID string) {
	// The envelope always encodes, and a failed write is the client's connection: nothing to do.
	_ = WriteJSON(w, e.Status, Envelope{Error: ErrorBody{
		Code: e.Code, Message: p.Text(e.message()), Fields: e.Fields, RequestID: requestID, Data: e.Data,
	}})
}
