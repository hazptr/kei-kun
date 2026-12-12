package webapi

import (
	"errors"
	"net/http"

	"github.com/hazptr/kei-kun/internal/core"
)

// Error is a failure the user sees: Status (4xx), a stable Code ("conflict", "validation",
// "not_found") the app may branch on, Msg rendered for the viewer (English until locale
// selection exists; the app shows it as it is), and per-field problems. A handler returns it
// (wrapped or not); any other error is answered 500 internal and logged.
type Error struct {
	Status int
	Code   string
	Msg    string
	Fields []FieldError
}

// Error is the code and the message.
func (e *Error) Error() string { return e.Code + ": " + e.Msg }

// FieldErrors returns the core.FieldErrors in err, alone or joined with errors.Join (at any
// depth), in order; other errors are skipped.
func FieldErrors(err error) []FieldError {
	var joined interface{ Unwrap() []error }
	if errors.As(err, &joined) {
		errs := joined.Unwrap()
		out := make([]FieldError, 0, len(errs))
		for _, e := range errs {
			out = append(out, FieldErrors(e)...)
		}
		return out
	}
	var fe core.FieldError
	if errors.As(err, &fe) {
		return []FieldError{{Field: fe.Field, Code: CodeInvalidValue, Message: fe.Msg()}}
	}
	return nil
}

// WriteError writes e as the envelope with e.Status; requestID may be empty.
func WriteError(w http.ResponseWriter, e *Error, requestID string) {
	// The envelope always encodes, and a failed write is the client's connection: nothing to do.
	_ = WriteJSON(w, e.Status, Envelope{Error: ErrorBody{
		Code: e.Code, Message: e.Msg, Fields: e.Fields, RequestID: requestID,
	}})
}
