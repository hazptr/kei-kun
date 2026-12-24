package discorderr

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"syscall"
	"testing"

	"github.com/disgoorg/disgo/rest"
)

// typedNil is a nil *rest.Error as an error: the programmer error ADR 0014's G15 reads as Other.
func typedNil() error {
	var re *rest.Error
	return re
}

func restErr(status int, code rest.JSONErrorCode) *rest.Error {
	return &rest.Error{Response: &http.Response{StatusCode: status, Status: http.StatusText(status)}, Code: code}
}

// TestClassify covers every row of anti-spam's TestRefused and every classifySend case in
// extannounce, then wrapped errors, a *rest.Error without a response and a typed-nil one.
func TestClassify(t *testing.T) {
	t.Parallel()
	opErr := &net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNRESET}
	tests := []struct {
		name string
		err  error
		want Failure
	}{
		{"nil", nil, Failure{}},

		// anti-spam's TestRefused
		{"403", fmt.Errorf("ban: %w", restErr(http.StatusForbidden, 0)), Failure{Kind: Refused, Status: 403}},
		{"404 unknown member", restErr(http.StatusNotFound, rest.JSONErrorCodeUnknownMember), Failure{Kind: Refused, Status: 404, Code: rest.JSONErrorCodeUnknownMember}},
		{"429", restErr(http.StatusTooManyRequests, 0), Failure{Kind: RateLimited, Status: 429}},
		{"503", restErr(http.StatusServiceUnavailable, 0), Failure{Kind: ServerError, Status: 503}},
		{"deadline", fmt.Errorf("error locking bucket in rest client: %w", context.DeadlineExceeded), Failure{Kind: Timeout}},
		{"cancelled", context.Canceled, Failure{Kind: Cancelled}},
		{"client closed", fmt.Errorf("error locking bucket in rest client: %w", rest.ErrRateLimiterClosed), Failure{Kind: Cancelled}},
		{"eof", fmt.Errorf("error doing request in rest client: %w", io.ErrUnexpectedEOF), Failure{Kind: Network}},
		{"reset text", errors.New("read: connection reset by peer"), Failure{Kind: Other}},

		// extannounce's classifySend cases
		{"send timeout", fmt.Errorf("send: %w", context.DeadlineExceeded), Failure{Kind: Timeout}},
		{"connection text", errors.New("connection reset"), Failure{Kind: Other}},
		{"unknown channel", restErr(http.StatusNotFound, rest.JSONErrorCodeUnknownChannel), Failure{Kind: Refused, Status: 404, Code: rest.JSONErrorCodeUnknownChannel}},
		{"missing access", restErr(http.StatusForbidden, rest.JSONErrorCodeMissingAccess), Failure{Kind: Refused, Status: 403, Code: rest.JSONErrorCodeMissingAccess}},
		{"invalid form", restErr(http.StatusBadRequest, rest.JSONErrorCodeInvalidFormBody), Failure{Kind: Refused, Status: 400, Code: rest.JSONErrorCodeInvalidFormBody}},
		{"other 400", restErr(http.StatusBadRequest, 50006), Failure{Kind: Refused, Status: 400, Code: 50006}},
		{"400", restErr(http.StatusBadRequest, 0), Failure{Kind: Refused, Status: 400}},
		{"other code", restErr(http.StatusForbidden, 20001), Failure{Kind: Refused, Status: 403, Code: 20001}},
		{"5xx with a code", restErr(http.StatusInternalServerError, rest.JSONErrorCodeInvalidFormBody), Failure{Kind: ServerError, Status: 500, Code: rest.JSONErrorCodeInvalidFormBody}},

		// statuses outside 4xx and 5xx
		{"3xx", restErr(http.StatusNotModified, 0), Failure{Kind: Other, Status: 304}},
		{"above 599", restErr(600, 0), Failure{Kind: ServerError, Status: 600}},

		// a *rest.Error without a response
		{"no response", &rest.Error{}, Failure{Kind: Other}},
		{"no response with a code", &rest.Error{Code: rest.JSONErrorCodeUnknownGuild}, Failure{Kind: Other, Code: rest.JSONErrorCodeUnknownGuild}},

		// wrapped errors, read through errors.As and errors.Is
		{"rest error wrapped twice", fmt.Errorf("a: %w", fmt.Errorf("b: %w", restErr(http.StatusNotFound, 10003))), Failure{Kind: Refused, Status: 404, Code: 10003}},
		{"rest error joined with a deadline", errors.Join(context.DeadlineExceeded, restErr(http.StatusForbidden, 0)), Failure{Kind: Refused, Status: 403}},
		{"cancelled before deadline", errors.Join(context.DeadlineExceeded, context.Canceled), Failure{Kind: Cancelled}},
		{"url error with a deadline", &url.Error{Op: "Post", URL: "https://discord.com", Err: context.DeadlineExceeded}, Failure{Kind: Timeout}},
		{"url error cancelled", fmt.Errorf("x: %w", &url.Error{Op: "Post", URL: "https://discord.com", Err: context.Canceled}), Failure{Kind: Cancelled}},
		{"net op error", fmt.Errorf("error doing request in rest client: %w", &url.Error{Op: "Post", URL: "https://discord.com", Err: opErr}), Failure{Kind: Network}},
		{"read body eof", fmt.Errorf("error reading response body in rest client: %w", io.EOF), Failure{Kind: Network}},
		{"dns", &net.DNSError{Err: "no such host", Name: "discord.com"}, Failure{Kind: Network}},

		// a typed-nil *rest.Error reads as an empty one (G15)
		{"typed nil", typedNil(), Failure{Kind: Other}},
		{"typed nil wrapped", fmt.Errorf("ban: %w", typedNil()), Failure{Kind: Other}},
		{"typed nil joined with a deadline", errors.Join(typedNil(), context.DeadlineExceeded), Failure{Kind: Other}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := Classify(tt.err); got != tt.want {
				t.Errorf("Classify(%v) = %+v, want %+v", tt.err, got, tt.want)
			}
		})
	}
}

// typedNils are a typed-nil *rest.Error bare, wrapped with %w and joined with a deadline.
func typedNils() map[string]error {
	return map[string]error{
		"bare":    typedNil(),
		"wrapped": fmt.Errorf("ban: %w", typedNil()),
		"joined":  errors.Join(typedNil(), context.DeadlineExceeded),
	}
}

// TestTypedNilFailure: a typed-nil *rest.Error, bare, wrapped or joined, is neither definite nor
// transient, and neither missing permissions nor an unknown member (G15).
func TestTypedNilFailure(t *testing.T) {
	t.Parallel()
	for name, err := range typedNils() {
		f := Classify(err)
		if f.Definite() || f.Transient() {
			t.Errorf("%s: Definite = %v, Transient = %v, want both false", name, f.Definite(), f.Transient())
		}
		if MissingPermissions(err) {
			t.Errorf("%s: MissingPermissions = true, want false", name)
		}
		if UnknownMember(err) {
			t.Errorf("%s: UnknownMember = true, want false", name)
		}
	}
}

// TestTypedNilStdlibLimit pins the limit G15 documents: a typed nil of a type with Unwrap panics
// in the standard library's chain walk, before Classify reads anything (G20 closes it at the
// source).
func TestTypedNilStdlibLimit(t *testing.T) {
	t.Parallel()
	var ue *url.Error
	err := fmt.Errorf("post: %w", ue)
	defer func() {
		if recover() == nil {
			t.Error("Classify on a wrapped nil *url.Error didn't panic; update the G15 limit and the package doc")
		}
	}()
	Classify(err)
}

func TestDefiniteTransient(t *testing.T) {
	t.Parallel()
	tests := []struct {
		kind                Kind
		definite, transient bool
	}{
		{0, false, false},
		{Refused, true, false},
		{RateLimited, true, true},
		{ServerError, false, true},
		{Network, false, true},
		{Timeout, false, true},
		{Cancelled, false, false},
		{Other, false, false},
	}
	for _, tt := range tests {
		f := Failure{Kind: tt.kind}
		if got := f.Definite(); got != tt.definite {
			t.Errorf("Failure{Kind: %d}.Definite() = %v, want %v", tt.kind, got, tt.definite)
		}
		if got := f.Transient(); got != tt.transient {
			t.Errorf("Failure{Kind: %d}.Transient() = %v, want %v", tt.kind, got, tt.transient)
		}
	}
}

func formErr(errs string) *rest.Error {
	e := restErr(http.StatusBadRequest, rest.JSONErrorCodeInvalidFormBody)
	e.Errors = []byte(errs)
	return e
}

func TestUnknownReference(t *testing.T) {
	t.Parallel()
	// unknownRef is Discord's answer to a reply to a deleted message, as captured on a test
	// server on 2026-12-13: 400, code 50035, errors.message_reference._errors[0].code.
	const unknownRef = `{"message_reference":{"_errors":[{"code":"MESSAGE_REFERENCE_UNKNOWN_MESSAGE","message":"Unknown message"}]}}`
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"unknown referenced message", fmt.Errorf("send: %w", formErr(unknownRef)), true},
		{"unknown message", restErr(http.StatusNotFound, rest.JSONErrorCodeUnknownMessage), true},
		{"another form error", formErr(`{"embeds":{"0":{"title":{"_errors":[{"code":"BASE_TYPE_MAX_LENGTH"}]}}}}`), false},
		{"older code", formErr(`{"message_reference":{"_errors":[{"code":"REPLIES_UNKNOWN_MESSAGE"}]}}`), true},
		{"another reference error", formErr(`{"message_reference":{"_errors":[{"code":"REPLIES_CANNOT_REFERENCE_SYSTEM_MESSAGE"}]}}`), false},
		{"the code under another field", formErr(`{"content":{"_errors":[{"code":"MESSAGE_REFERENCE_UNKNOWN_MESSAGE"}]}}`), false},
		{"form error without errors", formErr(``), false},
		{"form error with bad errors", formErr(`[1]`), false},
		{"missing permissions", restErr(http.StatusForbidden, rest.JSONErrorCodeLackPermissionsToPerformAction), false},
		{"deadline", context.DeadlineExceeded, false},
		{"typed nil", typedNil(), false},
		{"typed nil wrapped", fmt.Errorf("send: %w", typedNil()), false},
		{"typed nil joined with a deadline", errors.Join(typedNil(), context.DeadlineExceeded), false},
	}
	for _, tt := range tests {
		if got := UnknownReference(tt.err); got != tt.want {
			t.Errorf("%s: UnknownReference = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestMissingPermissions(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"50001", fmt.Errorf("send: %w", restErr(http.StatusForbidden, rest.JSONErrorCodeMissingAccess)), true},
		{"50013", restErr(http.StatusForbidden, rest.JSONErrorCodeLackPermissionsToPerformAction), true},
		{"403 without a code", restErr(http.StatusForbidden, 0), false},
		{"unknown channel", restErr(http.StatusNotFound, rest.JSONErrorCodeUnknownChannel), false},
		{"5xx", restErr(http.StatusInternalServerError, 0), false},
	}
	for _, tt := range tests {
		if got := MissingPermissions(tt.err); got != tt.want {
			t.Errorf("%s: MissingPermissions = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestUnknownMember(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"10007", fmt.Errorf("fetch member: %w", restErr(http.StatusNotFound, rest.JSONErrorCodeUnknownMember)), true},
		{"10013", restErr(http.StatusNotFound, rest.JSONErrorCodeUnknownUser), false},
		{"10004", restErr(http.StatusNotFound, rest.JSONErrorCodeUnknownGuild), false},
		{"404 without a code", restErr(http.StatusNotFound, 0), false},
		{"10007 without a response", &rest.Error{Code: rest.JSONErrorCodeUnknownMember}, false},
		{"5xx", restErr(http.StatusInternalServerError, 0), false},
		{"deadline", context.DeadlineExceeded, false},
	}
	for _, tt := range tests {
		if got := UnknownMember(tt.err); got != tt.want {
			t.Errorf("%s: UnknownMember = %v, want %v", tt.name, got, tt.want)
		}
	}
}
